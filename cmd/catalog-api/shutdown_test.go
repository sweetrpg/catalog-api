package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func startServe(t *testing.T, handler http.Handler, timeout time.Duration) (addr string, stop context.CancelFunc, done <-chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- serve(ctx, &http.Server{Handler: handler}, ln, timeout) }()
	t.Cleanup(cancel)
	return ln.Addr().String(), cancel, result
}

func TestShutdownLetsAnInFlightRequestFinish(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	addr, stop, done := startServe(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		_, _ = io.WriteString(w, "done")
	}), 5*time.Second)

	type reply struct {
		body string
		err  error
	}
	got := make(chan reply, 1)
	go func() {
		resp, err := http.Get("http://" + addr)
		if err != nil {
			got <- reply{err: err}
			return
		}
		defer func() { _ = resp.Body.Close() }()
		b, err := io.ReadAll(resp.Body)
		got <- reply{string(b), err}
	}()
	<-started

	stop()
	// Once shutdown begins the listener closes, so a new connection is refused.
	refused := false
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond); err != nil {
			refused = true
			break
		} else {
			_ = conn.Close()
		}
	}
	if !refused {
		t.Fatal("a new connection was still accepted after shutdown started")
	}

	close(release)
	if r := <-got; r.err != nil || r.body != "done" {
		t.Fatalf("in-flight request = %q, %v; want it to complete", r.body, r.err)
	}
	if err := <-done; err != nil {
		t.Fatalf("serve() = %v, want nil after a clean drain", err)
	}
}

func TestShutdownGivesUpAfterTheTimeout(t *testing.T) {
	started := make(chan struct{})
	addr, stop, done := startServe(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}), 100*time.Millisecond)
	go func() {
		if resp, err := http.Get("http://" + addr); err == nil {
			_ = resp.Body.Close()
		}
	}()
	<-started

	stop()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("serve() = nil, want the drain timeout error")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("serve() did not return after the drain timeout")
	}
}
