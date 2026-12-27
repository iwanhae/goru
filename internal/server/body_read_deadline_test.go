package server

import (
	"bufio"
	"context"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"goru/internal/runtime"
)

const shortReadTimeout = 200 * time.Millisecond

type rawResponse struct {
	status      int
	contentType string
	body        string
	closeAfter  bool
}

func newTestServerWithReadTimeout(t *testing.T, svc Service, readTimeout time.Duration) *httptest.Server {
	t.Helper()
	handler, err := New(svc, "127.0.0.1:8080")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewUnstartedServer(handler)
	ts.Config.ReadTimeout = readTimeout
	ts.Config.IdleTimeout = time.Minute
	ts.Start()
	t.Cleanup(ts.Close)
	return ts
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

func exchange(t *testing.T, conn net.Conn, reader *bufio.Reader, request string, tolerance time.Duration) rawResponse {
	t.Helper()
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatalf("send request: %v", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(tolerance)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("no response within %v: %v", tolerance, err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return rawResponse{status: resp.StatusCode, contentType: resp.Header.Get("Content-Type"), body: string(body), closeAfter: resp.Close}
}

func assertConnectionReleased(t *testing.T, conn net.Conn, reader *bufio.Reader, tolerance time.Duration) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(tolerance)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("the connection was not released within %v after the response: %v", tolerance, err)
	}
}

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
		{name: "syntax error prefix", readTimeout: shortReadTimeout, contentLength: 40, prefix: `{bad`, status: http.StatusBadRequest, message: "invalid JSON body\n"},
		{name: "incomplete value prefix", readTimeout: shortReadTimeout, contentLength: 40, prefix: `{"message":`, status: http.StatusBadRequest, message: "invalid JSON body\n"},
		{name: "oversized body", readTimeout: time.Second, contentLength: len(oversized) + 100_000, prefix: oversized, status: http.StatusRequestEntityTooLarge, message: "request body exceeds 1 MiB\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tolerance := 10 * tc.readTimeout
			svc := &fakeService{}
			ts := newTestServerWithReadTimeout(t, svc, tc.readTimeout)
			conn := dialTestServer(t, ts.Listener.Addr().String())
			reader := bufio.NewReader(conn)

			request := "POST /api/sessions HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Type: application/json\r\nContent-Length: " + strconv.Itoa(tc.contentLength) + "\r\n\r\n" + tc.prefix
			resp := exchange(t, conn, reader, request, tolerance)
			if resp.status != tc.status || resp.body != tc.message {
				t.Fatalf("expected %d %q within %v, got %d %q", tc.status, tc.message, tolerance, resp.status, resp.body)
			}
			if svc.callCount() != 0 {
				t.Fatalf("service must not be called for a rejected body: %+v", svc.lastCall())
			}
			assertConnectionReleased(t, conn, reader, tolerance)
		})
	}
}

func TestUnreadRequestBodyIsAnsweredWithinReadTimeoutAndConnectionReleased(t *testing.T) {
	index, err := fs.ReadFile(webDist, "web/dist/index.html")
	if err != nil {
		t.Fatalf("read the embedded index.html: %v", err)
	}
	const readTimeout = shortReadTimeout
	const tolerance = 10 * readTimeout
	const underSentBody = "HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 40\r\n\r\n{}"
	for _, tc := range []struct {
		name    string
		request string
		want    rawResponse
	}{
		{name: "list sessions", request: "GET /api/sessions " + underSentBody, want: rawResponse{status: http.StatusOK, body: "[]\n"}},
		{name: "delete session", request: "DELETE /api/sessions/abc " + underSentBody, want: rawResponse{status: http.StatusNoContent}},
		{name: "cancel session", request: "POST /api/sessions/abc/cancel " + underSentBody, want: rawResponse{status: http.StatusOK, body: "{\"cancelled\":false}\n"}},
		{name: "unknown api path", request: "GET /api/nope " + underSentBody, want: rawResponse{status: http.StatusNotFound, body: "404 page not found\n"}},
		{name: "static index", request: "GET / " + underSentBody, want: rawResponse{status: http.StatusOK, contentType: "text/html; charset=utf-8", body: string(index)}},
		{name: "chunked list sessions", request: "GET /api/sessions HTTP/1.1\r\nHost: 127.0.0.1\r\nTransfer-Encoding: chunked\r\n\r\n28\r\n{}", want: rawResponse{status: http.StatusOK, body: "[]\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeService{list: []runtime.SessionSummary{}}
			ts := newTestServerWithReadTimeout(t, svc, readTimeout)
			conn := dialTestServer(t, ts.Listener.Addr().String())
			reader := bufio.NewReader(conn)

			resp := exchange(t, conn, reader, tc.request, tolerance)
			if resp.status != tc.want.status || resp.body != tc.want.body {
				t.Fatalf("expected the normal %d %q response within %v despite the unread body, got %d %q", tc.want.status, tc.want.body, tolerance, resp.status, resp.body)
			}
			if tc.want.contentType != "" && resp.contentType != tc.want.contentType {
				t.Fatalf("expected Content-Type %q, got %q", tc.want.contentType, resp.contentType)
			}
			assertConnectionReleased(t, conn, reader, tolerance)
		})
	}
}

func TestRejectedCompleteBodyKeepsTheKeepAliveConnectionUsable(t *testing.T) {
	const readTimeout = shortReadTimeout
	const tolerance = 10 * readTimeout
	svc := &fakeService{list: []runtime.SessionSummary{}}
	ts := newTestServerWithReadTimeout(t, svc, readTimeout)
	conn := dialTestServer(t, ts.Listener.Addr().String())
	reader := bufio.NewReader(conn)

	resp := exchange(t, conn, reader, "POST /api/sessions HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 4\r\n\r\n{bad", tolerance)
	if resp.status != http.StatusBadRequest || resp.body != "invalid JSON body\n" || resp.closeAfter {
		t.Fatalf("expected a 400 that keeps the connection open, got %+v", resp)
	}
	resp = exchange(t, conn, reader, "GET /api/sessions HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", tolerance)
	if resp.status != http.StatusOK || resp.body != "[]\n" {
		t.Fatalf("expected the keep-alive connection to serve a second request, got %+v", resp)
	}
	if got := svc.callCount(); got != 1 {
		t.Fatalf("only the second request may reach the service, got %+v", svc.calls)
	}
}

func TestChatStreamLongerThanReadTimeoutIsNotCut(t *testing.T) {
	const readTimeout = shortReadTimeout
	const steps = 3
	svc := &fakeService{list: []runtime.SessionSummary{}}
	svc.chatFn = func(_ context.Context, onStart func(), onEvent func(runtime.Event)) error {
		onStart()
		for step := 1; step <= steps; step++ {
			time.Sleep(readTimeout)
			onEvent(runtime.Event{Type: "step_start", Step: step})
		}
		onEvent(runtime.Event{Type: "done"})
		return nil
	}
	ts := newTestServerWithReadTimeout(t, svc, readTimeout)
	conn := dialTestServer(t, ts.Listener.Addr().String())
	reader := bufio.NewReader(conn)
	tolerance := 10 * readTimeout

	message := `{"message":"hello"}`
	request := "POST /api/sessions/abc/chat HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Type: application/json\r\nContent-Length: " + strconv.Itoa(len(message)) + "\r\n\r\n" + message
	start := time.Now()
	resp := exchange(t, conn, reader, request, tolerance)
	if elapsed := time.Since(start); elapsed < steps*readTimeout {
		t.Fatalf("the stream must outlive the %v read timeout, it ended after %v", readTimeout, elapsed)
	}
	if resp.status != http.StatusOK || !strings.HasPrefix(resp.contentType, "text/event-stream") || resp.closeAfter {
		t.Fatalf("expected an open 200 text/event-stream, got %+v", resp)
	}
	if types := sseEventTypes(t, strings.NewReader(resp.body)); strings.Join(types, ",") != strings.Repeat("step_start,", steps)+"done" {
		t.Fatalf("the stream must carry every event, got %v", types)
	}

	resp = exchange(t, conn, reader, "GET /api/sessions HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", tolerance)
	if resp.status != http.StatusOK || resp.body != "[]\n" {
		t.Fatalf("expected the connection to stay usable after the stream, got %+v", resp)
	}
}
