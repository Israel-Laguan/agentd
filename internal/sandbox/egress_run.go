package sandbox

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"agentd/internal/sandbox/egress"
)

// EgressRun is one external agent run's jail (T-042): Executor is a copy of
// the daemon's executor whose Egress gives the run a home of its own and a
// proxy that reaches only its preset's hosts.
type EgressRun struct {
	Executor *BashExecutor
	Home     string
	// Close stops the proxy, ends its tunnels and waits for them (B-104),
	// then removes the home with the login copied into it. Call it once the
	// agent process has exited; later calls do nothing.
	Close func()
}

// StartEgressRun serves a proxy allowing only allow on a socket in a fresh
// owner-only directory, next to the run's home, and binds both into a copy of
// e with mcpSocket (agentd's MCP server), forwarder (the agentd binary) and
// executable (the agent's binary). endpoint, when set, is the one host:port on
// the host's loopback the jail reaches, at JailModelAddr.
func (e *BashExecutor) StartEgressRun(allow []string, mcpSocket, forwarder, executable, endpoint string) (EgressRun, error) {
	dir, err := os.MkdirTemp("", egressRunPrefix)
	if err != nil {
		return EgressRun{}, fmt.Errorf("egress run: %w", err)
	}
	lock, err := lockRunDir(dir)
	if err != nil { // the mark only serves a later start's sweep, so the run goes on
		slog.Warn("agent run directory not marked; if this agentd is killed, remove it by hand", "dir", dir, "error", err)
	}
	home := filepath.Join(dir, egressRunHome)
	remove := func() {
		if os.RemoveAll(home) == nil { // the login first: while the mark is there, the next start tries again
			_ = os.RemoveAll(dir)
		}
		_ = lock.Close()
	}
	socket := filepath.Join(dir, "egress.sock")
	ln, err := listenRun(home, socket)
	if err != nil {
		remove()
		return EgressRun{}, fmt.Errorf("egress run: %w", err)
	}
	modelSocket, closeModel, err := serveModel(dir, endpoint)
	if err != nil {
		_ = ln.Close()
		remove()
		return EgressRun{}, fmt.Errorf("egress run: %w", err)
	}
	proxy := &egress.Proxy{Allow: allow}
	go func() { _ = proxy.Serve(ln) }()
	run := *e
	run.Egress = &Egress{Forwarder: forwarder, ProxySocket: socket, MCPSocket: mcpSocket, ModelSocket: modelSocket, Home: home, Executable: executable}
	return EgressRun{Executor: &run, Home: home, Close: sync.OnceFunc(func() {
		_ = proxy.Close()
		_ = ln.Close()
		closeModel()
		remove()
	})}, nil
}

func listenRun(home, socket string) (net.Listener, error) {
	if err := os.Mkdir(home, 0o700); err != nil {
		return nil, err
	}
	return net.Listen("unix", socket)
}

// serveModel serves endpoint on a socket in dir, or nothing when it is empty.
// It is a reverse proxy, not a raw forward: the target is fixed whatever the
// agent sends, and http.Server ends every connection it holds on close. An
// upgrade would hand the connection over and outlive that, so none is passed on.
func serveModel(dir, endpoint string) (socket string, stop func(), err error) {
	if endpoint == "" {
		return "", func() {}, nil
	}
	socket = filepath.Join(dir, "model.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		return "", nil, err
	}
	transport := &http.Transport{} // no Proxy: the host's proxy variables must not apply
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1, // a model streams its answer
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(&url.URL{Scheme: "http", Host: endpoint})
			r.Out.Header.Del("Connection")
			r.Out.Header.Del("Upgrade")
		},
	}}
	go func() { _ = server.Serve(ln) }()
	return socket, func() {
		_ = server.Close()
		transport.CloseIdleConnections()
	}, nil
}
