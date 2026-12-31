package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

const (
	defaultHeaderTimeout    = 5 * time.Minute
	defaultChunkIdleTimeout = 5 * time.Minute
	maxChatErrorBodyBytes   = 10 << 20
	maxModelsErrorBodyBytes = 1 << 20
	maxChatResponseBytes    = 10 << 20
	maxModelsResponseBytes  = 10 << 20
	maxErrorSnippetBytes    = 512
)

type OpenAIConfig struct {
	BaseURL          string
	APIKey           string
	HTTPClient       *http.Client
	HeaderTimeout    time.Duration
	ChunkIdleTimeout time.Duration
	UserAgent        string
	SessionHeader    string
	ExtraHeaders     map[string]string
}

type OpenAIProvider struct {
	baseURL          string
	apiKey           string
	client           *http.Client
	chunkIdleTimeout time.Duration
	userAgent        string
	sessionHeader    string
	extraHeaders     map[string]string
}

const minRedactableKeyLength = 8

func (p *OpenAIProvider) redact(text string) string {
	if len(p.apiKey) < minRedactableKeyLength {
		return text
	}
	return strings.ReplaceAll(text, p.apiKey, "***")
}

func (p *OpenAIProvider) redactErr(err error) error {
	if len(p.apiKey) < minRedactableKeyLength || !strings.Contains(err.Error(), p.apiKey) {
		return err
	}
	return &redactedError{err: err, msg: p.redact(err.Error())}
}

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
	extraHeaders := make(map[string]string, len(cfg.ExtraHeaders))
	for key, value := range cfg.ExtraHeaders {
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key == "" || value == "" || strings.EqualFold(key, "Authorization") || strings.EqualFold(key, "Content-Type") {
			continue
		}
		extraHeaders[key] = value
	}
	return &OpenAIProvider{
		baseURL:          baseURL,
		apiKey:           cfg.APIKey,
		client:           client,
		chunkIdleTimeout: chunkIdleTimeout,
		userAgent:        strings.TrimSpace(cfg.UserAgent),
		sessionHeader:    strings.TrimSpace(cfg.SessionHeader),
		extraHeaders:     extraHeaders,
	}
}

func (p *OpenAIProvider) applyExtraHeaders(req *http.Request) {
	for key, value := range p.extraHeaders {
		req.Header.Set(key, value)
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
				Type:     "function",
				Function: openAIToolFunction(t),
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
	p.applyExtraHeaders(httpReq)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	if p.userAgent != "" {
		httpReq.Header.Set("User-Agent", p.userAgent)
	}
	if p.sessionHeader != "" && req.SessionID != "" {
		httpReq.Header.Set(p.sessionHeader, req.SessionID)
	}
	if p.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	}

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return ChatResponse{}, fmt.Errorf("openai provider: request failed: %w", p.redactErr(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ChatResponse{}, p.statusError(resp, "openai provider: HTTP", maxChatErrorBodyBytes)
	}

	ct := strings.ToLower(p.redact(resp.Header.Get("Content-Type")))
	if strings.Contains(ct, "application/json") {
		return p.decodeJSONResponse(resp.Body, onDelta)
	}

	return p.decodeSSEResponse(ctx, resp.Body, ct, onDelta)
}

func (p *OpenAIProvider) statusError(resp *http.Response, prefix string, bodyLimit int64) error {
	respBody, readErr := io.ReadAll(io.LimitReader(resp.Body, bodyLimit))
	if readErr != nil {
		return fmt.Errorf("%s %d (read body failed: %w)", prefix, resp.StatusCode, p.redactErr(readErr))
	}
	snippet := p.redact(strings.TrimSpace(string(respBody)))
	if len(snippet) > maxErrorSnippetBytes {
		snippet = snippet[:maxErrorSnippetBytes] + "..."
	}
	return fmt.Errorf("%s %d: %s", prefix, resp.StatusCode, snippet)
}

func (p *OpenAIProvider) decodeJSONResponse(r io.Reader, onDelta func(StreamDelta)) (ChatResponse, error) {
	respBody, err := io.ReadAll(io.LimitReader(r, maxChatResponseBytes))
	if err != nil {
		return ChatResponse{}, fmt.Errorf("openai provider: read response: %w", p.redactErr(err))
	}

	var parsed openAIChatResponse
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return ChatResponse{}, fmt.Errorf("openai provider: decode response: %w", p.redactErr(err))
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return ChatResponse{}, fmt.Errorf("openai provider: API error: %s", p.redact(parsed.Error.Message))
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
		for _, tc := range choiceMsg.ToolCalls {
			args := strings.TrimSpace(tc.Function.Arguments)
			if args == "" {
				args = "{}"
			}
			out.ToolCalls = append(out.ToolCalls, ToolCall{
				ID:        tc.ID,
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

type openAIModelsResponse struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (p *OpenAIProvider) ListModels(ctx context.Context) ([]ModelInfo, error) {
	if p.baseURL == "" {
		return nil, fmt.Errorf("openai provider: base URL is empty")
	}

	endpoint := p.baseURL + "/models"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("openai provider: create models request: %w", err)
	}
	p.applyExtraHeaders(httpReq)
	httpReq.Header.Set("Accept", "application/json")
	if p.userAgent != "" {
		httpReq.Header.Set("User-Agent", p.userAgent)
	}
	if p.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+p.apiKey)
	}

	resp, err := p.client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("openai provider: list models failed: %w", p.redactErr(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, p.statusError(resp, "openai provider: list models HTTP", maxModelsErrorBodyBytes)
	}

	var parsed openAIModelsResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxModelsResponseBytes)).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("openai provider: decode models response: %w", p.redactErr(err))
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return nil, fmt.Errorf("openai provider: API error: %s", p.redact(parsed.Error.Message))
	}

	seen := make(map[string]struct{}, len(parsed.Data))
	models := make([]ModelInfo, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, ModelInfo{ID: id})
	}
	slices.SortFunc(models, func(a, b ModelInfo) int { return strings.Compare(a.ID, b.ID) })
	return models, nil
}
