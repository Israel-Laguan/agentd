package sandbox

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	osexec "os/exec"
	"strings"
	"testing"
	"time"
)

// T-073: a jailed agent reaches the one model server its adapter declares, at
// a fixed address, and still nothing else on the host's loopback.
func TestBubblewrapReachesOnlyTheDeclaredModelEndpoint(t *testing.T) {
	requireJail(t)
	if _, err := osexec.LookPath("curl"); err != nil {
		t.Skip("curl unavailable")
	}
	say := func(text string) string {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, text+r.URL.Path) }))
		t.Cleanup(srv.Close)
		return srv.Listener.Addr().String()
	}
	model, other := say("model"), say("other")
	base, workspace := testExecutor(t, nil)
	run, err := base.StartEgressRun(nil, "", os.Args[0], "", model)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(run.Close)

	curl := "curl -sS --max-time 10 http://"
	result, err := run.Executor.Execute(context.Background(), testPayload(workspace, curl+JailModelAddr+"/v1/models"))
	if err != nil || !result.Success || !strings.Contains(result.Stdout, "model/v1/models") {
		t.Fatalf("declared endpoint: err = %v, stdout = %q, stderr = %q", err, result.Stdout, result.Stderr)
	}
	for _, via := range []string{"--noproxy '*' ", "--noproxy '' ", "--noproxy '' --proxytunnel "} {
		result, _ = run.Executor.Execute(context.Background(), testPayload(workspace, "curl -sS --max-time 10 "+via+"http://"+other+"/"))
		if strings.Contains(result.Stdout, "other/") {
			t.Errorf("%s reached an undeclared host port: %q", via, result.Stdout)
		}
	}
}

func dialModel(t *testing.T, run EgressRun, request string) (net.Conn, *http.Response) {
	t.Helper()
	conn, err := net.Dial("unix", run.Executor.Egress.ModelSocket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = fmt.Fprint(conn, request)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return conn, resp
}

// A model streams its answer, so each part must arrive as it is sent, and
// Close must end an answer still in flight at both ends (B-104).
func TestClosingARunEndsAStreamingModelAnswer(t *testing.T) {
	t.Parallel()
	gone := make(chan struct{})
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "first")
		_ = http.NewResponseController(w).Flush()
		<-r.Context().Done()
		close(gone)
	}))
	defer model.Close()
	run, err := (&BashExecutor{}).StartEgressRun(nil, "", "/opt/agentd", "/opt/agent", model.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer run.Close()
	_, resp := dialModel(t, run, "GET / HTTP/1.1\r\nHost: x\r\n\r\n")
	first := make([]byte, len("first"))
	if _, err := io.ReadFull(resp.Body, first); err != nil || string(first) != "first" {
		t.Fatalf("first part = %q, %v; want it before the answer ends", first, err)
	}
	socket := run.Executor.Egress.ModelSocket
	run.Close()
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("the model still serves the answer after Close")
	}
	if _, err := io.ReadAll(resp.Body); err == nil {
		t.Error("the agent's side ended cleanly; want it cut")
	}
	if _, err := os.Stat(socket); !os.IsNotExist(err) {
		t.Errorf("socket survived Close: %v", err)
	}
}

// An upgraded connection is a raw tunnel the server no longer tracks, so it
// would outlive Close: the upgrade is never passed on.
func TestTheModelEndpointPassesNoUpgrade(t *testing.T) {
	t.Parallel()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" {
			w.WriteHeader(http.StatusSwitchingProtocols)
		}
	}))
	defer model.Close()
	run, err := (&BashExecutor{}).StartEgressRun(nil, "", "/opt/agentd", "/opt/agent", model.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer run.Close()
	if _, resp := dialModel(t, run, "GET / HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: raw\r\n\r\n"); resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %s; want a plain 200", resp.Status)
	}
}

func TestARunWithNoEndpointForwardsNone(t *testing.T) {
	t.Parallel()
	run, err := (&BashExecutor{}).StartEgressRun(nil, "", "/opt/agentd", "/opt/agent", "")
	if err != nil {
		t.Fatal(err)
	}
	defer run.Close()
	flat := strings.Join(jailArgv("/usr/bin/bwrap", "/tmp/ws/p", false, nil, nil, run.Executor.Egress, "agent"), " ")
	if run.Executor.Egress.ModelSocket != "" || strings.Contains(flat, "model.sock") || strings.Contains(flat, JailModelAddr) {
		t.Fatalf("argv = %s; want no model forward", flat)
	}
}
