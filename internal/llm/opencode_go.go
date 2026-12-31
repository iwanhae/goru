package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

const openCodeGoSessionHeader = "x-opencode-session"

type OpenCodeGoConfig struct {
	BaseURL          string
	APIKey           string
	OrgID            string
	UserAgent        string
	HTTPClient       *http.Client
	HeaderTimeout    time.Duration
	ChunkIdleTimeout time.Duration
}

type OpenCodeGoProvider struct {
	modelsURL string
	usageURL  string
	orgID     string
	chat      *OpenAIProvider
}

func NewOpenCodeGoProvider(cfg OpenCodeGoConfig) (*OpenCodeGoProvider, error) {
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
	chat := NewOpenAIProvider(OpenAIConfig{
		BaseURL:          chatBase,
		APIKey:           cfg.APIKey,
		HTTPClient:       cfg.HTTPClient,
		HeaderTimeout:    cfg.HeaderTimeout,
		ChunkIdleTimeout: cfg.ChunkIdleTimeout,
		UserAgent:        cfg.UserAgent,
		SessionHeader:    openCodeGoSessionHeader,
		ExtraHeaders:     extraHeaders,
	})
	return &OpenCodeGoProvider{
		modelsURL: modelsURL,
		usageURL:  usageURL,
		orgID:     orgID,
		chat:      chat,
	}, nil
}

func (p *OpenCodeGoProvider) Chat(ctx context.Context, req ChatRequest, onDelta func(StreamDelta)) (ChatResponse, error) {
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

func (p *OpenCodeGoProvider) ListModels(ctx context.Context) ([]ModelInfo, error) {
	resp, err := p.get(ctx, p.modelsURL, "opencode-go provider: list models")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, p.chat.statusError(resp, "opencode-go provider: list models HTTP", maxModelsErrorBodyBytes)
	}

	var parsed openCodeGoModelsResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxModelsResponseBytes)).Decode(&parsed); err != nil {
		return nil, fmt.Errorf("opencode-go provider: decode models response: %w", p.chat.redactErr(err))
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return nil, fmt.Errorf("opencode-go provider: API error: %s", p.chat.redact(parsed.Error.Message))
	}

	seen := make(map[string]struct{}, len(parsed.Data))
	models := make([]ModelInfo, 0, len(parsed.Data))
	for _, m := range parsed.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" || m.Type != "chat" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, ModelInfo{
			ID:            id,
			Name:          strings.TrimSpace(m.Name),
			ContextWindow: m.Limit.Context,
		})
	}
	slices.SortFunc(models, func(a, b ModelInfo) int { return strings.Compare(a.ID, b.ID) })
	return models, nil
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

func (p *OpenCodeGoProvider) Quota(ctx context.Context) (Quota, error) {
	req, err := p.newRequest(ctx, p.usageURL)
	if err != nil {
		return Quota{}, quotaError(QuotaErrorUnavailable, "opencode-go provider: create quota request: %v", err)
	}
	resp, err := p.chat.client.Do(req)
	if err != nil {
		return Quota{}, quotaError(QuotaErrorUnavailable, "opencode-go provider: quota request failed: %v", p.chat.redactErr(err))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		message := p.quotaErrorMessage(resp, resp.StatusCode)
		return Quota{}, &QuotaError{Code: QuotaErrorUnauthorized, Message: message}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		statusErr := p.chat.statusError(resp, "opencode-go provider: quota HTTP", maxModelsErrorBodyBytes)
		return Quota{}, &QuotaError{Code: QuotaErrorUnavailable, Message: statusErr.Error()}
	}

	var parsed openCodeGoUsageResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxModelsResponseBytes)).Decode(&parsed); err != nil {
		return Quota{}, quotaError(QuotaErrorInvalidResponse, "opencode-go provider: decode quota response: %v", p.chat.redactErr(err))
	}
	if parsed.Error != nil && parsed.Error.Message != "" {
		return Quota{}, &QuotaError{Code: QuotaErrorInvalidResponse, Message: p.chat.redact(parsed.Error.Message)}
	}
	if parsed.Usage == nil || parsed.Usage.Rolling == nil || parsed.Usage.Weekly == nil || parsed.Usage.Monthly == nil {
		return Quota{}, &QuotaError{Code: QuotaErrorInvalidResponse, Message: "opencode-go provider: quota response is missing usage meters"}
	}

	windows := make([]QuotaWindow, 0, 3)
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
			return Quota{}, err
		}
		windows = append(windows, window)
	}
	return Quota{Windows: windows}, nil
}

func convertQuotaWindow(key, label string, meter *openCodeGoUsageMeter) (QuotaWindow, error) {
	if meter.Percent == nil {
		return QuotaWindow{}, &QuotaError{Code: QuotaErrorInvalidResponse, Message: fmt.Sprintf("opencode-go provider: quota window %q is missing percent", key)}
	}
	var limited bool
	switch strings.TrimSpace(meter.Status) {
	case "ok":
	case "rate-limited":
		limited = true
	default:
		return QuotaWindow{}, &QuotaError{Code: QuotaErrorInvalidResponse, Message: fmt.Sprintf("opencode-go provider: quota window %q has unexpected status %q", key, meter.Status)}
	}
	pct := *meter.Percent
	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	return QuotaWindow{
		Key:      key,
		Label:    label,
		UsedPct:  pct,
		Limited:  limited,
		ResetsAt: meter.ResetsAt,
	}, nil
}

func (p *OpenCodeGoProvider) quotaErrorMessage(resp *http.Response, status int) string {
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsErrorBodyBytes))
	if err == nil {
		var parsed openCodeGoUsageResponse
		if json.Unmarshal(body, &parsed) == nil && parsed.Error != nil && parsed.Error.Message != "" {
			return p.chat.redact(parsed.Error.Message)
		}
	}
	return fmt.Sprintf("opencode-go provider: quota request unauthorized (HTTP %d)", status)
}

func quotaError(code, format string, args ...any) *QuotaError {
	return &QuotaError{Code: code, Message: fmt.Sprintf(format, args...)}
}

func (p *OpenCodeGoProvider) get(ctx context.Context, endpoint, prefix string) (*http.Response, error) {
	req, err := p.newRequest(ctx, endpoint)
	if err != nil {
		return nil, fmt.Errorf("%s: create request: %w", prefix, err)
	}
	resp, err := p.chat.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s failed: %w", prefix, p.chat.redactErr(err))
	}
	return resp, nil
}

func (p *OpenCodeGoProvider) newRequest(ctx context.Context, endpoint string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if p.chat.userAgent != "" {
		req.Header.Set("User-Agent", p.chat.userAgent)
	}
	if p.chat.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.chat.apiKey)
	}
	if p.orgID != "" {
		req.Header.Set("x-opencode-org-id", p.orgID)
	}
	return req, nil
}
