package opencode

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"goru/core/llm"
)

const (
	openCodeGoSessionHeader = "x-opencode-session"
	defaultHeaderTimeout    = 5 * time.Minute
	maxModelsErrorBodyBytes = 1 << 20
	maxModelsResponseBytes  = 10 << 20
	maxErrorSnippetBytes    = 512
)

type Config struct {
	BaseURL          string
	APIKey           string
	OrgID            string
	UserAgent        string
	HTTPClient       *http.Client
	HeaderTimeout    time.Duration
	ChunkIdleTimeout time.Duration
}

type Provider struct {
	modelsURL    string
	usageURL     string
	apiKey       string
	userAgent    string
	extraHeaders map[string]string
	client       *http.Client
	chat         *llm.OpenAIProvider
}

func NewProvider(cfg Config) (*Provider, error) {
	root := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if root == "" {
		return nil, fmt.Errorf("opencode-go provider: base URL is empty")
	}
	chatBase, err := url.JoinPath(root, "openai", "v1")
	if err != nil {
		return nil, fmt.Errorf("opencode-go provider: chat base URL: %w", err)
	}
	modelsURL, err := url.JoinPath(root, "v1", "models")
	if err != nil {
		return nil, fmt.Errorf("opencode-go provider: models URL: %w", err)
	}
	usageURL, err := url.JoinPath(root, "v1", "usage")
	if err != nil {
		return nil, fmt.Errorf("opencode-go provider: usage URL: %w", err)
	}
	orgID := strings.TrimSpace(cfg.OrgID)
	extraHeaders := map[string]string{}
	if orgID != "" {
		extraHeaders["x-opencode-org-id"] = orgID
	}
	headerTimeout := cfg.HeaderTimeout
	if headerTimeout <= 0 {
		headerTimeout = defaultHeaderTimeout
	}
	client := cfg.HTTPClient
	if client == nil {
		if dt, ok := http.DefaultTransport.(*http.Transport); ok {
			tr := dt.Clone()
			tr.ResponseHeaderTimeout = headerTimeout
			client = &http.Client{Transport: tr}
		} else {
			client = &http.Client{Transport: &http.Transport{ResponseHeaderTimeout: headerTimeout}}
		}
	}
	chat := llm.NewOpenAIProvider(llm.OpenAIConfig{
		BaseURL:          chatBase,
		APIKey:           cfg.APIKey,
		HTTPClient:       client,
		HeaderTimeout:    headerTimeout,
		ChunkIdleTimeout: cfg.ChunkIdleTimeout,
		UserAgent:        cfg.UserAgent,
		SessionHeader:    openCodeGoSessionHeader,
		ExtraHeaders:     extraHeaders,
	})
	return &Provider{
		modelsURL:    modelsURL,
		usageURL:     usageURL,
		apiKey:       cfg.APIKey,
		userAgent:    strings.TrimSpace(cfg.UserAgent),
		extraHeaders: extraHeaders,
		client:       client,
		chat:         chat,
	}, nil
}

func (p *Provider) Chat(ctx context.Context, req llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
	return p.chat.Chat(ctx, req, onDelta)
}

type openCodeGoModel struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Limit struct {
		Context int `json:"context"`
	} `json:"limit"`
}

type openCodeGoModelsResponse struct {
	Data  []openCodeGoModel `json:"data"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (p *Provider) ListModels(ctx context.Context) ([]llm.ModelInfo, error) {
	resp, err := p.get(ctx, p.modelsURL, "opencode-go provider: list models")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, p.statusError(resp, "opencode-go provider: list models HTTP")
	}

	var parsed openCodeGoModelsResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxModelsResponseBytes)).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("opencode-go provider: decode models response: %w", llm.RedactError(err, p.apiKey))
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return nil, fmt.Errorf("opencode-go provider: API error: %s", llm.RedactSecrets(parsed.Error.Message, p.apiKey))
	}

	models := make([]llm.ModelInfo, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		if m.Type != "chat" {
			continue
		}
		models = append(models, llm.ModelInfo{
			ID:            m.ID,
			Name:          strings.TrimSpace(m.Name),
			ContextWindow: m.Limit.Context,
		})
	}
	return normalizeModels(models), nil
}

type openCodeGoUsageMeter struct {
	Status   string     `json:"status"`
	Percent  *int       `json:"percent"`
	ResetsAt *time.Time `json:"resetsAt"`
}

type openCodeGoUsageResponse struct {
	Usage *struct {
		Rolling *openCodeGoUsageMeter `json:"rolling"`
		Weekly  *openCodeGoUsageMeter `json:"weekly"`
		Monthly *openCodeGoUsageMeter `json:"monthly"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (p *Provider) Quota(ctx context.Context) (llm.Quota, error) {
	req, err := p.newRequest(ctx, http.MethodGet, p.usageURL)
	if err != nil {
		return llm.Quota{}, quotaError(llm.QuotaErrorUnavailable, "opencode-go provider: create quota request: %v", err)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return llm.Quota{}, quotaError(llm.QuotaErrorUnavailable, "opencode-go provider: quota request failed: %v", llm.RedactError(err, p.apiKey))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		message := p.quotaErrorMessage(resp, resp.StatusCode)
		return llm.Quota{}, &llm.QuotaError{Code: llm.QuotaErrorUnauthorized, Message: message}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		statusErr := p.statusError(resp, "opencode-go provider: quota HTTP")
		return llm.Quota{}, &llm.QuotaError{Code: llm.QuotaErrorUnavailable, Message: statusErr.Error()}
	}

	var parsed openCodeGoUsageResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxModelsResponseBytes)).Decode(&parsed); err != nil {
		return llm.Quota{}, quotaError(llm.QuotaErrorInvalidResponse, "opencode-go provider: decode quota response: %v", llm.RedactError(err, p.apiKey))
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return llm.Quota{}, &llm.QuotaError{Code: llm.QuotaErrorInvalidResponse, Message: llm.RedactSecrets(parsed.Error.Message, p.apiKey)}
	}
	if parsed.Usage == nil || parsed.Usage.Rolling == nil || parsed.Usage.Weekly == nil || parsed.Usage.Monthly == nil {
		return llm.Quota{}, &llm.QuotaError{Code: llm.QuotaErrorInvalidResponse, Message: "opencode-go provider: quota response is missing usage meters"}
	}

	windows := make([]llm.QuotaWindow, 0, 3)
	for _, entry := range []struct {
		key   string
		label string
		meter *openCodeGoUsageMeter
	}{
		{key: "rolling", label: "5-hour", meter: parsed.Usage.Rolling},
		{key: "weekly", label: "Weekly", meter: parsed.Usage.Weekly},
		{key: "monthly", label: "Monthly", meter: parsed.Usage.Monthly},
	} {
		window, err := convertQuotaWindow(entry.key, entry.label, entry.meter)
		if err != nil {
			return llm.Quota{}, err
		}
		windows = append(windows, window)
	}
	return llm.Quota{Windows: windows}, nil
}

func convertQuotaWindow(key, label string, meter *openCodeGoUsageMeter) (llm.QuotaWindow, error) {
	if meter.Percent == nil {
		return llm.QuotaWindow{}, &llm.QuotaError{Code: llm.QuotaErrorInvalidResponse, Message: fmt.Sprintf("opencode-go provider: quota window %q is missing percent", key)}
	}
	var limited bool
	switch strings.TrimSpace(meter.Status) {
	case "ok":
	case "rate-limited":
		limited = true
	default:
		return llm.QuotaWindow{}, &llm.QuotaError{Code: llm.QuotaErrorInvalidResponse, Message: fmt.Sprintf("opencode-go provider: quota window %q has unexpected status %q", key, meter.Status)}
	}
	pct := *meter.Percent
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return llm.QuotaWindow{
		Key:      key,
		Label:    label,
		UsedPct:  pct,
		Limited:  limited,
		ResetsAt: meter.ResetsAt,
	}, nil
}

func (p *Provider) quotaErrorMessage(resp *http.Response, status int) string {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsErrorBodyBytes))
	if err == nil {
		var parsed openCodeGoUsageResponse
		if json.Unmarshal(body, &parsed) == nil && parsed.Error != nil && parsed.Error.Message != "" {
			return llm.RedactSecrets(parsed.Error.Message, p.apiKey)
		}
	}
	return fmt.Sprintf("opencode-go provider: quota request unauthorized (HTTP %d)", status)
}

func quotaError(code, format string, args ...any) *llm.QuotaError {
	return &llm.QuotaError{Code: code, Message: fmt.Sprintf(format, args...)}
}

func (p *Provider) newRequest(ctx context.Context, method, endpoint string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range p.extraHeaders {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept", "application/json")
	if p.userAgent != "" {
		req.Header.Set("User-Agent", p.userAgent)
	}
	if p.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	return req, nil
}

func (p *Provider) get(ctx context.Context, endpoint, prefix string) (*http.Response, error) {
	req, err := p.newRequest(ctx, http.MethodGet, endpoint)
	if err != nil {
		return nil, fmt.Errorf("%s: create request: %w", prefix, err)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s failed: %w", prefix, llm.RedactError(err, p.apiKey))
	}
	return resp, nil
}

func (p *Provider) statusError(resp *http.Response, prefix string) error {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsErrorBodyBytes))
	if err != nil {
		return fmt.Errorf("%s %d (failed reading error body: %w)", prefix, resp.StatusCode, llm.RedactError(err, p.apiKey))
	}
	snippet := strings.TrimSpace(string(body))
	if len(snippet) > maxErrorSnippetBytes {
		snippet = snippet[:maxErrorSnippetBytes] + "..."
	}
	snippet = llm.RedactSecrets(snippet, p.apiKey)
	if snippet == "" {
		return fmt.Errorf("%s %d", prefix, resp.StatusCode)
	}
	return fmt.Errorf("%s %d: %s", prefix, resp.StatusCode, snippet)
}

func normalizeModels(models []llm.ModelInfo) []llm.ModelInfo {
	seen := make(map[string]struct{}, len(models))
	out := make([]llm.ModelInfo, 0, len(models))
	for _, m := range models {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		m.ID = id
		out = append(out, m)
	}
	slices.SortFunc(out, func(a, b llm.ModelInfo) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return out
}
