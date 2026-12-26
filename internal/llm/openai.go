package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultHeaderTimeout    = 5 * time.Minute
	defaultChunkIdleTimeout = 5 * time.Minute
)

// OpenAIConfig configures an OpenAI-compatible chat completions provider.
type OpenAIConfig struct {
	BaseURL          string
	APIKey           string
	HTTPClient       *http.Client
	HeaderTimeout    time.Duration
	ChunkIdleTimeout time.Duration
}

// OpenAIProvider implements Provider using the OpenAI /chat/completions API.
type OpenAIProvider struct {
	baseURL          string
	apiKey           string
	client           *http.Client
	chunkIdleTimeout time.Duration
}

// NewOpenAIProvider constructs a new OpenAI-compatible provider.
func NewOpenAIProvider(cfg OpenAIConfig) *OpenAIProvider {
	headerTimeout := cfg.HeaderTimeout
	if headerTimeout <= 0 {
		headerTimeout = defaultHeaderTimeout
	}
	chunkIdleTimeout := cfg.ChunkIdleTimeout
	if chunkIdleTimeout <= 0 {
		chunkIdleTimeout = defaultChunkIdleTimeout
	}

	client := cfg.HTTPClient
	if client == nil {
		if dt, ok := http.DefaultTransport.(*http.Transport); ok {
			tr := dt.Clone()
			tr.ResponseHeaderTimeout = headerTimeout
			client = &http.Client{Transport: tr}
		} else {
			client = &http.Client{
				Transport: &http.Transport{
					ResponseHeaderTimeout: headerTimeout,
				},
			}
		}
	}
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	return &OpenAIProvider{
		baseURL:          baseURL,
		apiKey:           cfg.APIKey,
		client:           client,
		chunkIdleTimeout: chunkIdleTimeout,
	}
}

type openAIStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type openAIChatRequest struct {
	Model         string               `json:"model"`
	Messages      []openAIMessage      `json:"messages"`
	Tools         []openAITool         `json:"tools,omitempty"`
	Stream        bool                 `json:"stream,omitempty"`
	StreamOptions *openAIStreamOptions `json:"stream_options,omitempty"`
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    any              `json:"content,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	Name       string           `json:"name,omitempty"`
}

type openAITool struct {
	Type     string             `json:"type"`
	Function openAIToolFunction `json:"function"`
}

type openAIToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
}

type openAIToolCall struct {
	ID       string                 `json:"id"`
	Type     string                 `json:"type"`
	Function openAIToolCallFunction `json:"function"`
}

type openAIToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAIChatResponse struct {
	Choices []struct {
		Message struct {
			Role             string           `json:"role"`
			Content          *string          `json:"content"`
			ReasoningContent *string          `json:"reasoning_content,omitempty"`
			Reasoning        *string          `json:"reasoning,omitempty"`
			ToolCalls        []openAIToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Usage *Usage `json:"usage,omitempty"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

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

// Chat sends a streaming chat completion request to <BaseURL>/chat/completions.
func (p *OpenAIProvider) Chat(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (ChatResponse, error) {
	if p.baseURL == "" {
		return ChatResponse{}, fmt.Errorf("openai provider: base URL is empty")
	}

	msgs := make([]openAIMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		om := openAIMessage{
			Role: string(m.Role),
		}
		switch m.Role {
		case RoleTool:
			om.ToolCallID = m.ToolCallID
			om.Content = m.Content
			if m.ToolName != "" {
				om.Name = m.ToolName
			}
		case RoleAssistant:
			if m.Content != "" {
				om.Content = m.Content
			}
			if len(m.ToolCalls) > 0 {
				om.ToolCalls = make([]openAIToolCall, 0, len(m.ToolCalls))
				for _, tc := range m.ToolCalls {
					args := tc.Arguments
					if strings.TrimSpace(args) == "" {
						args = "{}"
					}
					om.ToolCalls = append(om.ToolCalls, openAIToolCall{
						ID:   tc.ID,
						Type: "function",
						Function: openAIToolCallFunction{
							Name:      tc.Name,
							Arguments: args,
						},
					})
				}
			}
		default:
			om.Content = m.Content
		}
		msgs = append(msgs, om)
	}

	payload := openAIChatRequest{
		Model:         req.Model,
		Messages:      msgs,
		Stream:        true,
		StreamOptions: &openAIStreamOptions{IncludeUsage: true},
	}
	if len(req.Tools) > 0 {
		payload.Tools = make([]openAITool, 0, len(req.Tools))
		for _, t := range req.Tools {
			payload.Tools = append(payload.Tools, openAITool{
				Type: "function",
				Function: openAIToolFunction{
					Name:        t.Name,
					Description: t.Description,
					Parameters:  t.Parameters,
				},
			})
		}
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return ChatResponse{}, fmt.Errorf("openai provider: marshal request: %w", err)
	}

	endpoint := p.baseURL + "/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return ChatResponse{}, fmt.Errorf("openai provider: create request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if p.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	}

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return ChatResponse{}, fmt.Errorf("openai provider: request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
		if readErr != nil {
			return ChatResponse{}, fmt.Errorf("openai provider: HTTP %d (read body failed: %v)", resp.StatusCode, readErr)
		}
		snippet := strings.TrimSpace(string(respBody))
		if len(snippet) > 512 {
			snippet = snippet[:512] + "..."
		}
		return ChatResponse{}, fmt.Errorf("openai provider: HTTP %d: %s", resp.StatusCode, snippet)
	}

	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "application/json") {
		return p.decodeJSONResponse(resp.Body, onDelta)
	}

	return p.decodeSSEResponse(ctx, resp.Body, onDelta)
}

func (p *OpenAIProvider) decodeJSONResponse(r io.Reader, onDelta func(StreamDelta)) (ChatResponse, error) {
	respBody, err := io.ReadAll(io.LimitReader(r, 10<<20))
	if err != nil {
		return ChatResponse{}, fmt.Errorf("openai provider: read response: %w", err)
	}

	var parsed openAIChatResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return ChatResponse{}, fmt.Errorf("openai provider: decode response: %w", err)
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return ChatResponse{}, fmt.Errorf("openai provider: API error: %s", parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 {
		return ChatResponse{}, fmt.Errorf("openai provider: empty choices in response")
	}

	choiceMsg := parsed.Choices[0].Message
	out := Message{
		Role: RoleAssistant,
	}
	if choiceMsg.Content != nil {
		out.Content = *choiceMsg.Content
	}
	if choiceMsg.ReasoningContent != nil && *choiceMsg.ReasoningContent != "" {
		out.Reasoning = *choiceMsg.ReasoningContent
	} else if choiceMsg.Reasoning != nil && *choiceMsg.Reasoning != "" {
		out.Reasoning = *choiceMsg.Reasoning
	}
	if onDelta != nil && (out.Content != "" || out.Reasoning != "") {
		onDelta(StreamDelta{
			Content:   out.Content,
			Reasoning: out.Reasoning,
		})
	}
	if len(choiceMsg.ToolCalls) > 0 {
		out.ToolCalls = make([]ToolCall, 0, len(choiceMsg.ToolCalls))
		for i, tc := range choiceMsg.ToolCalls {
			id := tc.ID
			if id == "" {
				id = fmt.Sprintf("call_%d", i+1)
			}
			args := strings.TrimSpace(tc.Function.Arguments)
			if args == "" {
				args = "{}"
			}
			out.ToolCalls = append(out.ToolCalls, ToolCall{
				ID:        id,
				Name:      tc.Function.Name,
				Arguments: args,
			})
		}
	}

	var usage Usage
	if parsed.Usage != nil {
		usage = *parsed.Usage
	}
	return ChatResponse{Message: out, Usage: usage}, nil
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

func (p *OpenAIProvider) decodeSSEResponse(ctx context.Context, body io.ReadCloser, onDelta func(StreamDelta)) (ChatResponse, error) {
	var r io.Reader = body
	var idle *idleTimeoutReader
	if p.chunkIdleTimeout > 0 {
		idle = newIdleTimeoutReader(body, p.chunkIdleTimeout)
		defer idle.Close()
		r = idle
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)

	type toolCallAcc struct {
		id   string
		name string
		args strings.Builder
	}

	var contentBuilder strings.Builder
	var reasoningBuilder strings.Builder
	var usage Usage
	toolCalls := make(map[int]*toolCallAcc)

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
		if strings.TrimSpace(data) == "[DONE]" {
			break
		}
		if strings.TrimSpace(data) == "" {
			continue
		}

		var chunk openAIStreamChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return ChatResponse{}, fmt.Errorf("openai provider: decode stream chunk: %w", err)
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			return ChatResponse{}, fmt.Errorf("openai provider: API error: %s", chunk.Error.Message)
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
		return ChatResponse{}, fmt.Errorf("openai provider: read stream: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return ChatResponse{}, fmt.Errorf("openai provider: %w", err)
	}
	if idle != nil && idle.TimedOut() {
		return ChatResponse{}, fmt.Errorf("openai provider: stream idle timeout after %s", p.chunkIdleTimeout)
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

var nonOverflowPatterns = []string{
	"rate limit",
	"rate_limit",
	"too many requests",
	"http 429",
	"quota exceeded",
}

var overflowPatterns = []string{
	"context length",
	"maximum context",
	"context_length_exceeded",
	"too many tokens",
	"prompt is too long",
	"exceeds the context",
	"input is too long",
	"max_tokens_exceeded",
	"http 413",
	"request too large",
	"context window",
	"token limit",
}

// IsContextOverflowError reports whether err looks like a provider context-length overflow error.
func IsContextOverflowError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, pat := range nonOverflowPatterns {
		if strings.Contains(msg, pat) {
			return false
		}
	}
	for _, pat := range overflowPatterns {
		if strings.Contains(msg, pat) {
			return true
		}
	}
	return false
}

type openAIModelsResponse struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
}

// ListModels fetches available model IDs from <BaseURL>/models.
func (p *OpenAIProvider) ListModels(ctx context.Context) ([]string, error) {
	if p.baseURL == "" {
		return nil, fmt.Errorf("openai provider: base URL is empty")
	}

	endpoint := p.baseURL + "/models"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("openai provider: create models request: %w", err)
	}
	httpReq.Header.Set("Accept", "application/json")
	if p.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	}

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("openai provider: list models failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if readErr != nil {
			return nil, fmt.Errorf("openai provider: list models HTTP %d (read body failed: %v)", resp.StatusCode, readErr)
		}
		snippet := strings.TrimSpace(string(respBody))
		if len(snippet) > 512 {
			snippet = snippet[:512] + "..."
		}
		return nil, fmt.Errorf("openai provider: list models HTTP %d: %s", resp.StatusCode, snippet)
	}

	var parsed openAIModelsResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 10<<20)).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("openai provider: decode models response: %w", err)
	}

	seen := make(map[string]struct{}, len(parsed.Data))
	ids := make([]string, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}
