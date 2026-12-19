package egress

import (
	"context"
	"io"
	"net"
	"net/http"
	"runtime"
	"sync"
	"testing"
	"time"
)

// B-104: Close ends a tunnel whose client half-closed and whose upstream
// stays idle, and every proxy goroutine with it.
func TestProxyCloseEndsIdleTunnels(t *testing.T) {
	upstream := listenIdle(t)
	before := runtime.NumGoroutine()
	proxy := &Proxy{Allow: []string{"api.example:443"}, Dial: dialTo(upstream)}
	conn, reply, status := connect(t, serve(t, proxy), "api.example:443")
	if status != http.StatusOK {
		t.Fatalf("CONNECT status = %d, want 200", status)
	}
	if err := conn.(*net.UnixConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	closeWithin(t, proxy, 2*time.Second)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := reply.ReadByte(); err == nil || isTimeout(err) {
		t.Fatalf("client read after Close = %v, want the tunnel closed", err)
	}
	_ = conn.Close()
	waitGoroutines(t, before)
}

// A dial still in flight when Close runs must not leave a tunnel behind.
func TestProxyCloseDropsATunnelDialedDuringShutdown(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	near, far := net.Pipe()
	proxy := &Proxy{Allow: []string{"api.example:443"}, Dial: func(context.Context, string, string) (net.Conn, error) {
		close(entered)
		<-release
		return near, nil
	}}
	socket := serve(t, proxy)
	go func() {
		if c, err := net.Dial("unix", socket); err == nil {
			_, _ = io.WriteString(c, "CONNECT api.example:443 HTTP/1.1\r\nHost: api.example:443\r\n\r\n")
			_, _ = io.Copy(io.Discard, c)
			_ = c.Close()
		}
	}()
	<-entered
	closed := make(chan struct{})
	go func() { _ = proxy.Close(); close(closed) }()
	time.Sleep(50 * time.Millisecond)
	close(release)
	_ = far.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := far.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("upstream read = %v, want EOF: a tunnel dialed during shutdown survived", err)
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not return")
	}
}

func TestProxyCloseTwice(t *testing.T) {
	proxy := &Proxy{}
	serve(t, proxy)
	closeWithin(t, proxy, time.Second)
	closeWithin(t, proxy, time.Second)
}

func closeWithin(t *testing.T, p *Proxy, limit time.Duration) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- p.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Close = %v", err)
		}
	case <-time.After(limit):
		t.Fatalf("Close did not return within %s", limit)
	}
}

// listenIdle accepts connections and holds them open without answering.
func listenIdle(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = c.Close() })
		}
	}()
	return ln.Addr().String()
}

func dialTo(address string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		var dialer net.Dialer
		return dialer.DialContext(ctx, network, address)
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

// waitGoroutines waits for the goroutine count to fall back to before.
func waitGoroutines(t *testing.T, before int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Fatalf("%d goroutines after Close, %d before: proxy goroutines outlived the run", n, before)
	}
}

// A second Close returns only once the first has finished shutting down.
func TestProxyConcurrentCloseWaitsForShutdown(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := &stallingListener{Listener: inner, accepting: make(chan struct{}), closing: make(chan struct{}), release: make(chan struct{})}
	proxy := &Proxy{}
	go func() { _ = proxy.Serve(ln) }()
	<-ln.accepting
	go func() { _ = proxy.Close() }()
	<-ln.closing // the first Close is stalled mid-shutdown
	second := make(chan struct{})
	go func() { _ = proxy.Close(); close(second) }()
	select {
	case <-second:
		t.Fatal("the second Close returned before the first finished")
	case <-time.After(100 * time.Millisecond):
	}
	close(ln.release)
	select {
	case <-second:
	case <-time.After(2 * time.Second):
		t.Fatal("the second Close never returned")
	}
}

// stallingListener holds its Close until release.
type stallingListener struct {
	net.Listener
	once                        sync.Once
	accepting, closing, release chan struct{}
}

func (l *stallingListener) Accept() (net.Conn, error) {
	l.once.Do(func() { close(l.accepting) })
	return l.Listener.Accept()
}

func (l *stallingListener) Close() error {
	select {
	case <-l.closing:
	default:
		close(l.closing)
	}
	<-l.release
	return l.Listener.Close()
}
