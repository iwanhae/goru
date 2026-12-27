package main

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestNewHTTPServerBoundsEveryRequestAndRootsItInTheRunContext(t *testing.T) {
	runCtx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	srv := newHTTPServer("127.0.0.1:8080", http.NotFoundHandler(), runCtx)

	if srv.ReadHeaderTimeout != 10*time.Second || srv.ReadTimeout != 30*time.Second || srv.IdleTimeout != 2*time.Minute {
		t.Fatalf("README promises headers within 10 s, headers plus body within 30 s, and a 2 min idle timeout; got read_header=%s read=%s idle=%s", srv.ReadHeaderTimeout, srv.ReadTimeout, srv.IdleTimeout)
	}
	if srv.WriteTimeout != 0 {
		t.Fatalf("a write timeout would cut SSE streams short, got %s", srv.WriteTimeout)
	}
	if srv.BaseContext(nil) != runCtx {
		t.Fatal("every connection must inherit the run context so a shutdown cancels in-flight runs")
	}
}
