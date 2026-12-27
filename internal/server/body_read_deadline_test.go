package server

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestStalledRequestBodyIsAnsweredWithinReadTimeoutAndConnectionReleased(t *testing.T) {
	oversized := `{"model":"` + strings.Repeat("x", maxBodyBytes) + `"`
	for _, tc := range []struct {
		name          string
		readTimeout   time.Duration
		contentLength int
		prefix        string
		status        int
		message       string
	}{
		{name: "syntax error prefix", readTimeout: 200 * time.Millisecond, contentLength: 40, prefix: `{bad`, status: http.StatusBadRequest, message: "invalid JSON body\n"},
		{name: "incomplete value prefix", readTimeout: 200 * time.Millisecond, contentLength: 40, prefix: `{"message":`, status: http.StatusBadRequest, message: "invalid JSON body\n"},
		{name: "oversized body", readTimeout: time.Second, contentLength: len(oversized) + 100_000, prefix: oversized, status: http.StatusRequestEntityTooLarge, message: "request body exceeds 1 MiB\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tolerance := 10 * tc.readTimeout
			svc := &fakeService{}
			ts := newTestServerWithReadTimeout(t, svc, tc.readTimeout)
			conn := dialTestServer(t, ts.Listener.Addr().String())

			request := "POST /api/sessions HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Type: application/json\r\nContent-Length: " + strconv.Itoa(tc.contentLength) + "\r\n\r\n" + tc.prefix
			start := time.Now()
			if _, err := io.WriteString(conn, request); err != nil {
				t.Fatalf("send request with a stalled body: %v", err)
			}

			reader := bufio.NewReader(conn)
			if err := conn.SetReadDeadline(start.Add(tolerance)); err != nil {
				t.Fatalf("set read deadline: %v", err)
			}
			resp, err := http.ReadResponse(reader, nil)
			if err != nil {
				t.Fatalf("no response to the stalled body within %v: %v", time.Since(start), err)
			}
			body, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				t.Fatalf("read error response: %v", err)
			}
			if resp.StatusCode != tc.status || string(body) != tc.message {
				t.Fatalf("expected %d %q after %v, got %d %q", tc.status, tc.message, time.Since(start), resp.StatusCode, body)
			}
			if svc.callCount() != 0 {
				t.Fatalf("service must not be called for a rejected body: %+v", svc.lastCall())
			}

			if err := conn.SetReadDeadline(time.Now().Add(tolerance)); err != nil {
				t.Fatalf("set read deadline: %v", err)
			}
			if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
				t.Fatalf("connection was not released within %v after the error response (%v): %v", tolerance, time.Since(start), err)
			}
		})
	}
}

func dialTestServer(t *testing.T, addr string) net.Conn {
	t.Helper()
	dialer := net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialer.DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}
