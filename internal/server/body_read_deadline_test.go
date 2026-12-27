package server

import (
	"bufio"
	"context"
	"encoding/json"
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

func setReadDeadline(t *testing.T, conn net.Conn, tolerance time.Duration) {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(tolerance)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
}

func writeRequest(t *testing.T, conn net.Conn, request string) {
	t.Helper()
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatalf("send request: %v", err)
	}
}

func readResponseHead(t *testing.T, conn net.Conn, reader *bufio.Reader, tolerance time.Duration) *http.Response {
	t.Helper()
	setReadDeadline(t, conn, tolerance)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatalf("no response within %v: %v", tolerance, err)
	}
	return resp
}

func exchange(t *testing.T, conn net.Conn, reader *bufio.Reader, request string, tolerance time.Duration) rawResponse {
	t.Helper()
	writeRequest(t, conn, request)
	return readResponse(t, conn, reader, tolerance)
}

func readResponse(t *testing.T, conn net.Conn, reader *bufio.Reader, tolerance time.Duration) rawResponse {
	t.Helper()
	head := readResponseHead(t, conn, reader, tolerance)
	body, err := io.ReadAll(head.Body)
	_ = head.Body.Close()
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return rawResponse{status: head.StatusCode, contentType: head.Header.Get("Content-Type"), body: string(body), closeAfter: head.Close}
}

func assertConnectionReleased(t *testing.T, conn net.Conn, reader *bufio.Reader, tolerance time.Duration) {
	t.Helper()
	setReadDeadline(t, conn, tolerance)
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("the connection was not released within %v after the response: %v", tolerance, err)
	}
}

func rawChatRequest(message string) string {
	return "POST /api/sessions/abc/chat HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Type: application/json\r\nContent-Length: " + strconv.Itoa(len(message)) + "\r\n\r\n" + message
}

func readSSEEvent(t *testing.T, conn net.Conn, stream *bufio.Reader, tolerance time.Duration) runtime.Event {
	t.Helper()
	setReadDeadline(t, conn, tolerance)
	line, err := stream.ReadString('\n')
	if err != nil {
		t.Fatalf("no event within %v, every event must be flushed as soon as it is sent: %v", tolerance, err)
	}
	if blank, err := stream.ReadString('\n'); err != nil || blank != "\n" {
		t.Fatalf("expected the empty line that ends the event, got %q: %v", blank, err)
	}
	if !strings.HasPrefix(line, "data: ") {
		t.Fatalf("expected an SSE data line, got %q", line)
	}
	var ev runtime.Event
	if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(line, "data: "), "\n")), &ev); err != nil {
		t.Fatalf("decode event %q: %v", line, err)
	}
	return ev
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
	const readTimeout = time.Second
	const handledBound = readTimeout / 4
	const answerBound = readTimeout + readTimeout/4
	const tolerance = 10 * readTimeout
	const underSentBody = "HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 40\r\n\r\n{}"
	type probe struct {
		name        string
		request     string
		servicePath string
		want        rawResponse
		svc         *fakeService
		conn        net.Conn
		reader      *bufio.Reader
		sentAt      time.Time
	}
	probes := []probe{
		{name: "list sessions", request: "GET /api/sessions " + underSentBody, servicePath: "list", want: rawResponse{status: http.StatusOK, body: "[]\n"}},
		{name: "delete session", request: "DELETE /api/sessions/abc " + underSentBody, servicePath: "delete", want: rawResponse{status: http.StatusNoContent}},
		{name: "cancel session", request: "POST /api/sessions/abc/cancel " + underSentBody, servicePath: "cancel", want: rawResponse{status: http.StatusOK, body: "{\"cancelled\":false}\n"}},
		{name: "unknown api path", request: "GET /api/nope " + underSentBody, want: rawResponse{status: http.StatusNotFound, body: "404 page not found\n"}},
		{name: "static index", request: "GET / " + underSentBody, want: rawResponse{status: http.StatusOK, contentType: "text/html; charset=utf-8", body: string(index)}},
		{name: "chunked list sessions", request: "GET /api/sessions HTTP/1.1\r\nHost: 127.0.0.1\r\nTransfer-Encoding: chunked\r\n\r\n28\r\n{}", servicePath: "list", want: rawResponse{status: http.StatusOK, body: "[]\n"}},
	}
	for i := range probes {
		p := &probes[i]
		p.svc = &fakeService{list: []runtime.SessionSummary{}, reached: make(chan time.Time, 1)}
		ts := newTestServerWithReadTimeout(t, p.svc, readTimeout)
		p.conn = dialTestServer(t, ts.Listener.Addr().String())
		p.reader = bufio.NewReader(p.conn)
		p.sentAt = time.Now()
		writeRequest(t, p.conn, p.request)
	}
	for _, p := range probes {
		t.Run(p.name, func(t *testing.T) {
			if p.servicePath != "" {
				select {
				case at := <-p.svc.reached:
					if handled := at.Sub(p.sentAt); handled > handledBound {
						t.Fatalf("the endpoint must be handled at once despite the unread body, the service was reached after %v (bound %v)", handled, handledBound)
					}
					if last := p.svc.lastCall(); last.path != p.servicePath {
						t.Fatalf("expected the %s call, got %+v", p.servicePath, last)
					}
				case <-time.After(handledBound):
					t.Fatalf("the endpoint must be handled at once despite the unread body, the service was not reached within %v", handledBound)
				}
			}

			resp := readResponse(t, p.conn, p.reader, answerBound)
			if answered := time.Since(p.sentAt); answered > answerBound {
				t.Fatalf("the response must arrive as soon as the %v read deadline passes, it arrived after %v (bound %v)", readTimeout, answered, answerBound)
			}
			if resp.status != p.want.status || resp.body != p.want.body {
				t.Fatalf("expected the normal %d %q response despite the unread body, got %d %q", p.want.status, p.want.body, resp.status, resp.body)
			}
			if p.want.contentType != "" && resp.contentType != p.want.contentType {
				t.Fatalf("expected Content-Type %q, got %q", p.want.contentType, resp.contentType)
			}
			assertConnectionReleased(t, p.conn, p.reader, tolerance)
		})
	}
}

func TestLargeUnreadRequestBodyIsAnsweredAtOnceAndConnectionClosed(t *testing.T) {
	const readTimeout = time.Second
	const handledBound = readTimeout / 4
	const tolerance = 10 * readTimeout
	svc := &fakeService{list: []runtime.SessionSummary{}, reached: make(chan time.Time, 1)}
	ts := newTestServerWithReadTimeout(t, svc, readTimeout)
	conn := dialTestServer(t, ts.Listener.Addr().String())
	reader := bufio.NewReader(conn)

	sentAt := time.Now()
	writeRequest(t, conn, "GET /api/sessions HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 262144\r\n\r\n{}")
	select {
	case at := <-svc.reached:
		if handled := at.Sub(sentAt); handled > handledBound {
			t.Fatalf("the endpoint must be handled at once despite the unread body, the service was reached after %v (bound %v)", handled, handledBound)
		}
	case <-time.After(handledBound):
		t.Fatalf("the endpoint must be handled at once despite the unread body, the service was not reached within %v", handledBound)
	}

	resp := readResponse(t, conn, reader, handledBound)
	if answered := time.Since(sentAt); answered > handledBound {
		t.Fatalf("net/http must answer at once instead of waiting for the %v read deadline or draining a body of 256 KiB or more, the response arrived after %v (bound %v)", readTimeout, answered, handledBound)
	}
	if resp.status != http.StatusOK || resp.body != "[]\n" {
		t.Fatalf("expected the normal 200 %q response despite the unread body, got %d %q", "[]\n", resp.status, resp.body)
	}
	if !resp.closeAfter {
		t.Fatalf("net/http must announce Connection: close instead of draining an unread body of 256 KiB or more, got %+v", resp)
	}
	assertConnectionReleased(t, conn, reader, tolerance)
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
	const tolerance = 10 * readTimeout
	const steps = 3
	var events []runtime.Event
	for step := 1; step <= steps; step++ {
		events = append(events, runtime.Event{Type: "step_start", Step: step})
	}
	events = append(events, runtime.Event{Type: "done"})

	release := make(chan struct{})
	svc := &fakeService{list: []runtime.SessionSummary{}}
	svc.chatFn = func(_ context.Context, onStart func(), onEvent func(runtime.Event)) error {
		onStart()
		for _, ev := range events {
			select {
			case <-release:
			case <-t.Context().Done():
				return t.Context().Err()
			}
			onEvent(ev)
		}
		return nil
	}
	ts := newTestServerWithReadTimeout(t, svc, readTimeout)
	conn := dialTestServer(t, ts.Listener.Addr().String())
	reader := bufio.NewReader(conn)

	writeRequest(t, conn, rawChatRequest(`{"message":"hello"}`))
	head := readResponseHead(t, conn, reader, tolerance)
	if head.StatusCode != http.StatusOK || !strings.HasPrefix(head.Header.Get("Content-Type"), "text/event-stream") || head.Close {
		t.Fatalf("the stream headers must be flushed while the run is still waiting to send its first event, got %d %q close=%v", head.StatusCode, head.Header.Get("Content-Type"), head.Close)
	}

	stream := bufio.NewReader(head.Body)
	start := time.Now()
	for i, want := range events {
		if i > 0 {
			time.Sleep(readTimeout)
		}
		release <- struct{}{}
		if got := readSSEEvent(t, conn, stream, tolerance); got.Type != want.Type || got.Step != want.Step {
			t.Fatalf("event %d must be flushed as soon as it is sent, before the next one is released, got %+v, want %+v", i, got, want)
		}
	}
	if elapsed := time.Since(start); elapsed < steps*readTimeout {
		t.Fatalf("the stream must outlive the %v read timeout, it ended after %v", readTimeout, elapsed)
	}
	setReadDeadline(t, conn, tolerance)
	if trailing, err := io.ReadAll(stream); err != nil || len(trailing) > 0 {
		t.Fatalf("the stream must end cleanly after done, got trailing %q: %v", trailing, err)
	}
	_ = head.Body.Close()

	resp := exchange(t, conn, reader, "GET /api/sessions HTTP/1.1\r\nHost: 127.0.0.1\r\n\r\n", tolerance)
	if resp.status != http.StatusOK || resp.body != "[]\n" {
		t.Fatalf("expected the connection to stay usable after the stream, got %+v", resp)
	}
}
