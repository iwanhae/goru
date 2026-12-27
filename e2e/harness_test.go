//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHarnessServerRetriesOnAFreshPortWhenTheAllocatedPortIsTaken(t *testing.T) {
	t.Parallel()
	mock := newMockOpenAI(t)
	listenCtx, cancelListen := context.WithTimeout(context.Background(), 5*time.Second)
	taken, err := (&net.ListenConfig{}).Listen(listenCtx, "tcp", "127.0.0.1:0")
	cancelListen()
	if err != nil {
		t.Fatalf("occupy a port: %v", err)
	}
	t.Cleanup(func() { _ = taken.Close() })

	ts := startServer(t, ServerOptions{
		Addr:               taken.Addr().String(),
		Config:             defaultMockConfig(mock.BaseURL()),
		RetryWhenPortTaken: true,
	})
	if ts.Addr == taken.Addr().String() {
		t.Fatalf("the harness must move off the taken port, got %s", ts.Addr)
	}
	raw, err := os.ReadFile(filepath.Join(ts.GoruHome, "config.json"))
	if err != nil {
		t.Fatalf("read config.json: %v", err)
	}
	var disk ConfigSpec
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("parse config.json: %v", err)
	}
	if disk.Server.Addr != ts.Addr {
		t.Fatalf("config.json must follow the retried address, got %q want %q", disk.Server.Addr, ts.Addr)
	}
	if sess, _ := ts.CreateSession(t, ""); sess.ID == "" {
		t.Fatalf("the retried server must serve requests on %s, got %+v", ts.Addr, sess)
	}
}
