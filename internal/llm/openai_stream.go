package llm

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type openAIStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *Usage `json:"usage,omitempty"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type idleTimeoutReader struct {
	body          io.ReadCloser
	resetCh       chan struct{}
	done          chan struct{}
	closeOnce     sync.Once
	bodyCloseOnce sync.Once
	bodyCloseErr  error
	timedOut      atomic.Bool
}

func newIdleTimeoutReader(body io.ReadCloser, timeout time.Duration) *idleTimeoutReader {
	r := &idleTimeoutReader{
		body:    body,
		resetCh: make(chan struct{}, 1),
		done:    make(chan struct{}),
	}
	go func() {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		for {
			select {
			case <-r.done:
				return
			case <-r.resetCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(timeout)
			case <-timer.C:
				r.timedOut.Store(true)
				_ = r.closeBody()
				return
			}
		}
	}()
	return r
}

func (r *idleTimeoutReader) closeBody() error {
	r.bodyCloseOnce.Do(func() {
		r.bodyCloseErr = r.body.Close()
	})
	return r.bodyCloseErr
}

func (r *idleTimeoutReader) Read(p []byte) (int, error) {
	n, err := r.body.Read(p)
	if n > 0 {
		select {
		case r.resetCh <- struct{}{}:
		default:
		}
	}
	return n, err
}

func (r *idleTimeoutReader) Close() error {
	r.closeOnce.Do(func() {
		close(r.done)
	})
	return r.closeBody()
}

func (r *idleTimeoutReader) TimedOut() bool {
	return r.timedOut.Load()
}

const maxSSELineBytes = 64 << 20

func (p *OpenAIProvider) decodeSSEResponse(ctx context.Context, body io.ReadCloser, contentType string, onDelta func(StreamDelta)) (ChatResponse, error) {
	var r io.Reader = body
	var idle *idleTimeoutReader
	if p.chunkIdleTimeout > 0 {
		idle = newIdleTimeoutReader(body, p.chunkIdleTimeout)
		defer func() { _ = idle.Close() }()
		r = idle
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), maxSSELineBytes)

	type toolCallAcc struct {
		id   string
		name string
		args strings.Builder
	}

	var contentBuilder strings.Builder
	var reasoningBuilder strings.Builder
	var usage Usage
	toolCalls := make(map[int]*toolCallAcc)
	sawData := false

	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return ChatResponse{}, fmt.Errorf("openai provider: %w", err)
		}

		line := scanner.Text()
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimPrefix(line, "data:")
		data = strings.TrimPrefix(data, " ")
		sawData = true
		if strings.TrimSpace(data) == "[DONE]" {
			break
		}
		if strings.TrimSpace(data) == "" {
			continue
		}

		var chunk openAIStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return ChatResponse{}, fmt.Errorf("openai provider: decode stream chunk: %w", p.redactErr(err))
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			return ChatResponse{}, fmt.Errorf("openai provider: API error: %s", p.redact(chunk.Error.Message))
		}
		if chunk.Usage != nil {
			usage = *chunk.Usage
		}
		if len(chunk.Choices) == 0 {
			continue
		}

		delta := chunk.Choices[0].Delta
		reasoning := delta.ReasoningContent
		if reasoning == "" {
			reasoning = delta.Reasoning
		}
		if delta.Content != "" || reasoning != "" {
			contentBuilder.WriteString(delta.Content)
			reasoningBuilder.WriteString(reasoning)
			if onDelta != nil {
				onDelta(StreamDelta{
					Content:   delta.Content,
					Reasoning: reasoning,
				})
			}
		}

		for _, tc := range delta.ToolCalls {
			acc, ok := toolCalls[tc.Index]
			if !ok {
				acc = &toolCallAcc{}
				toolCalls[tc.Index] = acc
			}
			if tc.ID != "" {
				acc.id = tc.ID
			}
			if tc.Function.Name != "" {
				acc.name += tc.Function.Name
			}
			if tc.Function.Arguments != "" {
				acc.args.WriteString(tc.Function.Arguments)
			}
		}
	}

	if err := scanner.Err(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ChatResponse{}, fmt.Errorf("openai provider: %w", ctxErr)
		}
		if idle != nil && idle.TimedOut() {
			return ChatResponse{}, fmt.Errorf("openai provider: stream idle timeout after %s", p.chunkIdleTimeout)
		}
		return ChatResponse{}, fmt.Errorf("openai provider: read stream: %w", p.redactErr(err))
	}
	if err := ctx.Err(); err != nil {
		return ChatResponse{}, fmt.Errorf("openai provider: %w", err)
	}
	if idle != nil && idle.TimedOut() {
		return ChatResponse{}, fmt.Errorf("openai provider: stream idle timeout after %s", p.chunkIdleTimeout)
	}
	if !sawData {
		return ChatResponse{}, fmt.Errorf("openai provider: unexpected response (content-type %q, no SSE data)", contentType)
	}

	out := Message{
		Role:      RoleAssistant,
		Content:   contentBuilder.String(),
		Reasoning: reasoningBuilder.String(),
	}

	if len(toolCalls) > 0 {
		indices := make([]int, 0, len(toolCalls))
		for idx := range toolCalls {
			indices = append(indices, idx)
		}
		sort.Ints(indices)

		out.ToolCalls = make([]ToolCall, 0, len(indices))
		for i, idx := range indices {
			acc := toolCalls[idx]
			id := acc.id
			if id == "" {
				id = fmt.Sprintf("call_%d", i+1)
			}
			args := strings.TrimSpace(acc.args.String())
			if args == "" {
				args = "{}"
			}
			out.ToolCalls = append(out.ToolCalls, ToolCall{
				ID:        id,
				Name:      acc.name,
				Arguments: args,
			})
		}
	}

	return ChatResponse{Message: out, Usage: usage}, nil
}
