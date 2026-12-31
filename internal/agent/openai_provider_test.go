package agent

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"

	"goru/internal/llm"
	"goru/internal/tool"
)

func startRawUpstream(t *testing.T, contentType string, bodies ...string) string {
	t.Helper()
	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for _, body := range bodies {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				_ = answerRawRequest(conn, contentType, body)
			}()
		}
	}()
	return "http://" + listener.Addr().String() + "/v1"
}

func answerRawRequest(conn net.Conn, contentType, body string) error {
	reader := bufio.NewReader(conn)
	length := 0
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return err
		}
		if line == "\r\n" {
			break
		}
		if value, ok := strings.CutPrefix(line, "Content-Length: "); ok {
			if length, err = strconv.Atoi(strings.TrimSpace(value)); err != nil {
				return err
			}
		}
	}
	if _, err := io.CopyN(io.Discard, reader, int64(length)); err != nil {
		return err
	}
	_, err := fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", contentType, len(body), body)
	return err
}

func TestRunFillsTheIDOfAToolCallTheProviderOmits(t *testing.T) {
	const (
		firstCall  = `{"index":0,"id":"call_2","type":"function","function":{"name":"write","arguments":"{\"path\":\"a.txt\",\"content\":\"a\"}"}}`
		secondCall = `{"index":1,"type":"function","function":{"name":"write","arguments":"{\"path\":\"b.txt\",\"content\":\"b\"}"}}`
	)
	cases := []struct {
		name        string
		contentType string
		toolStep    string
		finalStep   string
	}{
		{
			name:        "json body",
			contentType: "application/json",
			toolStep:    `{"choices":[{"message":{"role":"assistant","tool_calls":[` + firstCall + `,` + secondCall + `]}}]}`,
			finalStep:   `{"choices":[{"message":{"role":"assistant","content":"done"}}]}`,
		},
		{
			name:        "sse stream",
			contentType: "text/event-stream",
			toolStep: "data: {\"choices\":[{\"delta\":{\"tool_calls\":[" + firstCall + `]}}]}` + "\n\n" +
				"data: {\"choices\":[{\"delta\":{\"tool_calls\":[" + secondCall + `]}}]}` + "\n\n" +
				"data: [DONE]\n\n",
			finalStep: "data: {\"choices\":[{\"delta\":{\"content\":\"done\"}}]}\n\n" +
				"data: [DONE]\n\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeDir := t.TempDir()
			provider := llm.NewOpenAIProvider(llm.OpenAIConfig{BaseURL: startRawUpstream(t, tc.contentType, tc.toolStep, tc.finalStep)})
			reg := tool.NewRegistry(tool.NewWriteTool(writeDir))
			ag := mustNewAgent(t, Config{})
			var eventIDs []string
			steps := &stepRecorder{}
			if _, err := ag.Run(context.Background(), RunRequest{
				Provider:       provider,
				Model:          "test",
				Registry:       reg,
				History:        MessagesHistory(llm.Message{Role: llm.RoleUser, Content: "write twice"}),
				OnStepMessages: steps.onStep,
			}, func(ev Event) {
				if ev.Type == EventToolCall {
					eventIDs = append(eventIDs, ev.ToolCallID)
				}
			}); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got, want := toolCallIDs(steps.batches[0][0].Message), "call_2,call_1_2"; got != want {
				t.Fatalf("the provider's id must be kept and the omitted one filled per step, got %q want %q", got, want)
			}
			if got, want := strings.Join(eventIDs, ","), "call_2,call_1_2"; got != want {
				t.Fatalf("the tool_call events must carry the recorded ids, got %q want %q", got, want)
			}
			if got, want := toolResultIDs(steps.messages()[1:3]), "call_2,call_1_2"; got != want {
				t.Fatalf("each call must be answered once under its own id, got %q want %q", got, want)
			}
			assertToolPairing(t, steps.messages())
		})
	}
}
