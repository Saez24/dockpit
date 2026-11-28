package helperapi

import (
	"context"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/Saez24/dockpit/internal/dockeredit"
)

func TestShutdownGraceCoversCheckedStart(t *testing.T) {
	if ShutdownGrace < dockeredit.CheckedStartBudget+5*time.Second {
		t.Errorf("ShutdownGrace %v below checked start budget %v + 5 s", ShutdownGrace, dockeredit.CheckedStartBudget)
	}
}

// TestServeWaitsForCheckedStart is E-5: SIGTERM (ctx end) during a
// checked start lets the request finish its check or stop before Serve
// returns; only then may main end.
func TestServeWaitsForCheckedStart(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	inStart := make(chan struct{})
	checked := make(chan struct{})
	hs := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(inStart)                     // Docker start issued
		time.Sleep(300 * time.Millisecond) // mount check after the start
		close(checked)
		w.WriteHeader(http.StatusNoContent)
	})}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, hs, ln, ShutdownGrace) }()

	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
	resp := make(chan int, 1)
	go func() {
		r, err := client.Post("http://helper/containers/x/start", "", nil)
		if err != nil {
			resp <- 0
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		r.Body.Close()
		resp <- r.StatusCode
	}()
	<-inStart
	cancel() // SIGTERM
	if err := <-served; err != nil {
		t.Fatalf("Serve = %v", err)
	}
	select {
	case <-checked:
	default:
		t.Fatal("Serve returned before the checked start finished")
	}
	if code := <-resp; code != http.StatusNoContent {
		t.Errorf("start answer = %d", code)
	}
}

func TestServeGraceExpires(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "h.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	defer close(release)
	inside := make(chan struct{})
	hs := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(inside)
		<-release
	})}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- Serve(ctx, hs, ln, 100*time.Millisecond) }()
	go func() {
		c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		}}}
		if r, err := c.Get("http://helper/"); err == nil {
			r.Body.Close()
		}
	}()
	<-inside
	cancel()
	if err := <-served; err == nil {
		t.Error("Serve = nil after the grace expired, want deadline error")
	}
}
