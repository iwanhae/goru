package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	defaultOpenCodeAuthBaseURL    = "https://opencode.ai"
	defaultOpenCodeAuthClientID   = "opencode-cli"
	defaultOpenCodeAuthTimeout    = 30 * time.Second
	maxOpenCodeAuthBodyBytes      = 1 << 20
	openCodeDeviceGrantType       = "urn:ietf:params:oauth:grant-type:device_code"
	defaultOpenCodeDeviceInterval = 5
)

var (
	ErrOAuthAccessDenied = errors.New("opencode auth: access denied")
	ErrOAuthExpired      = errors.New("opencode auth: device code expired")
	ErrOAuthRateLimited  = errors.New("opencode auth: rate limited")
)

type OpenCodeAuthError struct {
	StatusCode int
	Code       string
	Message    string
	Err        error
}

func (e *OpenCodeAuthError) Error() string {
	return e.Message
}

func (e *OpenCodeAuthError) Unwrap() error {
	return e.Err
}

type OpenCodeAuthClient struct {
	BaseURL    string
	HTTPClient *http.Client
	ClientID   string
}

type OpenCodeDeviceLogin struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type OpenCodeAuthToken struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
}

type OpenCodeDeviceTokenResult struct {
	Pending  bool
	SlowDown bool
	Token    OpenCodeAuthToken
}

type OpenCodeOrg struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Blocked bool   `json:"blocked"`
}

func NewOpenCodeAuthClient() *OpenCodeAuthClient {
	return &OpenCodeAuthClient{
		BaseURL:    defaultOpenCodeAuthBaseURL,
		HTTPClient: &http.Client{Timeout: defaultOpenCodeAuthTimeout},
		ClientID:   defaultOpenCodeAuthClientID,
	}
}

func (c *OpenCodeAuthClient) effectiveBaseURL() string {
	base := strings.TrimSpace(c.BaseURL)
	if base == "" {
		return defaultOpenCodeAuthBaseURL
	}
	return strings.TrimRight(base, "/")
}

func (c *OpenCodeAuthClient) effectiveHTTPClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: defaultOpenCodeAuthTimeout}
}

func (c *OpenCodeAuthClient) effectiveClientID() string {
	clientID := strings.TrimSpace(c.ClientID)
	if clientID == "" {
		return defaultOpenCodeAuthClientID
	}
	return clientID
}

func (c *OpenCodeAuthClient) endpoint(path string) string {
	return c.effectiveBaseURL() + path
}

func (c *OpenCodeAuthClient) do(ctx context.Context, method, endpoint string, payload any, bearer string, secrets ...string) (int, []byte, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, fmt.Errorf("opencode auth: encode request: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return 0, nil, authRedactedError(fmt.Errorf("opencode auth: create request: %w", err), secrets...)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Client-Id", c.effectiveClientID())
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.effectiveHTTPClient().Do(req)
	if err != nil {
		return 0, nil, authRedactedError(fmt.Errorf("opencode auth: request failed: %w", err), secrets...)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxOpenCodeAuthBodyBytes+1))
	if readErr != nil {
		return 0, nil, authRedactedError(fmt.Errorf("opencode auth: read response: %w", readErr), secrets...)
	}
	if len(raw) > maxOpenCodeAuthBodyBytes {
		return 0, nil, fmt.Errorf("opencode auth: response exceeds %d bytes", maxOpenCodeAuthBodyBytes)
	}
	return resp.StatusCode, raw, nil
}

func (c *OpenCodeAuthClient) StartDeviceLogin(ctx context.Context) (OpenCodeDeviceLogin, error) {
	payload := struct {
		ClientID string `json:"client_id"`
	}{ClientID: c.effectiveClientID()}
	status, body, err := c.do(ctx, http.MethodPost, c.endpoint("/console/auth/device/code"), payload, "")
	if err != nil {
		return OpenCodeDeviceLogin{}, err
	}
	code, message := parseOpenCodeAuthError(body)
	if status == http.StatusTooManyRequests {
		return OpenCodeDeviceLogin{}, openCodeRateLimitedError(status)
	}
	if status < 200 || status >= 300 || code != "" {
		return OpenCodeDeviceLogin{}, openCodeHTTPError(status, code, message)
	}
	var login OpenCodeDeviceLogin
	if err := json.Unmarshal(body, &login); err != nil {
		return OpenCodeDeviceLogin{}, openCodeMalformedResponse(status, "decode device code response: %v", err)
	}
	login.DeviceCode = strings.TrimSpace(login.DeviceCode)
	login.UserCode = strings.TrimSpace(login.UserCode)
	if login.DeviceCode == "" || login.UserCode == "" {
		return OpenCodeDeviceLogin{}, openCodeMalformedResponse(status, "device code response is missing required fields")
	}
	if login.ExpiresIn <= 0 {
		return OpenCodeDeviceLogin{}, openCodeMalformedResponse(status, "device code response has invalid expires_in")
	}
	if login.Interval <= 0 {
		login.Interval = defaultOpenCodeDeviceInterval
	}
	login.VerificationURI, err = c.resolveVerificationURI(login.VerificationURI)
	if err != nil {
		return OpenCodeDeviceLogin{}, err
	}
	login.VerificationURIComplete, err = c.resolveVerificationURI(login.VerificationURIComplete)
	if err != nil {
		return OpenCodeDeviceLogin{}, err
	}
	if login.VerificationURI == "" && login.VerificationURIComplete == "" {
		return OpenCodeDeviceLogin{}, openCodeMalformedResponse(status, "device code response is missing verification URI")
	}
	return login, nil
}

func (c *OpenCodeAuthClient) verificationBaseURL() (*url.URL, error) {
	base, err := url.Parse(c.effectiveBaseURL())
	if err != nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") {
		return nil, openCodeMalformedResponse(0, "invalid auth base URL")
	}
	return base, nil
}

func (c *OpenCodeAuthClient) resolveVerificationURI(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	base, err := c.verificationBaseURL()
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(raw, "//") {
		return "", openCodeMalformedResponse(0, "verification URI must not be protocol-relative")
	}
	ref, err := url.Parse(raw)
	if err != nil {
		return "", openCodeMalformedResponse(0, "invalid verification URI")
	}
	if ref.Scheme != "" && ref.Scheme != "http" && ref.Scheme != "https" {
		return "", openCodeMalformedResponse(0, "verification URI has an unsupported scheme")
	}
	if ref.Host != "" && ref.Scheme == "" {
		return "", openCodeMalformedResponse(0, "verification URI must not be protocol-relative")
	}
	resolved := ref
	if !ref.IsAbs() {
		baseCopy := *base
		if !strings.HasSuffix(baseCopy.Path, "/") {
			baseCopy.Path += "/"
		}
		resolved = baseCopy.ResolveReference(ref)
	}
	if resolved.User != nil || resolved.Host == "" {
		return "", openCodeMalformedResponse(0, "invalid verification URI")
	}
	if base.Scheme == "https" {
		if resolved.Scheme != "https" {
			return "", openCodeMalformedResponse(0, "verification URI must use https")
		}
	} else if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return "", openCodeMalformedResponse(0, "verification URI has an unsupported scheme")
	}
	if !strings.EqualFold(resolved.Host, base.Host) {
		return "", openCodeMalformedResponse(0, "verification URI host must match auth base URL")
	}
	return resolved.String(), nil
}

func (c *OpenCodeAuthClient) PollDeviceToken(ctx context.Context, deviceCode string) (OpenCodeDeviceTokenResult, error) {
	payload := struct {
		GrantType  string `json:"grant_type"`
		DeviceCode string `json:"device_code"`
		ClientID   string `json:"client_id"`
	}{
		GrantType:  openCodeDeviceGrantType,
		DeviceCode: deviceCode,
		ClientID:   c.effectiveClientID(),
	}
	status, body, err := c.do(ctx, http.MethodPost, c.endpoint("/console/auth/device/token"), payload, "", deviceCode)
	if err != nil {
		return OpenCodeDeviceTokenResult{}, err
	}
	code, message := parseOpenCodeAuthError(body)
	if status == http.StatusTooManyRequests {
		return OpenCodeDeviceTokenResult{}, openCodeRateLimitedError(status)
	}
	switch strings.ToLower(code) {
	case "authorization_pending":
		return OpenCodeDeviceTokenResult{Pending: true}, nil
	case "slow_down":
		return OpenCodeDeviceTokenResult{SlowDown: true}, nil
	case "access_denied":
		return OpenCodeDeviceTokenResult{}, &OpenCodeAuthError{
			StatusCode: status,
			Code:       "access_denied",
			Message:    "opencode auth: authorization was denied (access_denied)",
			Err:        ErrOAuthAccessDenied,
		}
	case "expired_token":
		return OpenCodeDeviceTokenResult{}, &OpenCodeAuthError{
			StatusCode: status,
			Code:       "expired_token",
			Message:    "opencode auth: device code expired (expired_token)",
			Err:        ErrOAuthExpired,
		}
	}
	if status < 200 || status >= 300 || code != "" {
		return OpenCodeDeviceTokenResult{}, openCodeHTTPError(status, code, message, deviceCode)
	}
	token, err := decodeOpenCodeToken(body, deviceCode)
	if err != nil {
		return OpenCodeDeviceTokenResult{}, err
	}
	if token.RefreshToken == "" {
		return OpenCodeDeviceTokenResult{}, openCodeMalformedResponse(status, "token response is missing refresh_token")
	}
	return OpenCodeDeviceTokenResult{Token: token}, nil
}

func (c *OpenCodeAuthClient) RefreshToken(ctx context.Context, refreshToken string) (OpenCodeAuthToken, error) {
	payload := struct {
		GrantType    string `json:"grant_type"`
		RefreshToken string `json:"refresh_token"`
		ClientID     string `json:"client_id"`
	}{
		GrantType:    "refresh_token",
		RefreshToken: refreshToken,
		ClientID:     c.effectiveClientID(),
	}
	status, body, err := c.do(ctx, http.MethodPost, c.endpoint("/console/auth/device/token"), payload, "", refreshToken)
	if err != nil {
		return OpenCodeAuthToken{}, err
	}
	code, message := parseOpenCodeAuthError(body)
	if status == http.StatusTooManyRequests {
		return OpenCodeAuthToken{}, openCodeRateLimitedError(status)
	}
	if status < 200 || status >= 300 || code != "" {
		return OpenCodeAuthToken{}, openCodeHTTPError(status, code, message, refreshToken)
	}
	token, err := decodeOpenCodeToken(body, refreshToken)
	if err != nil {
		return OpenCodeAuthToken{}, err
	}
	if token.RefreshToken == "" {
		token.RefreshToken = strings.TrimSpace(refreshToken)
	}
	if token.RefreshToken == "" {
		return OpenCodeAuthToken{}, openCodeMalformedResponse(status, "token response is missing refresh_token")
	}
	return token, nil
}

func (c *OpenCodeAuthClient) ListOrgs(ctx context.Context, accessToken string) ([]OpenCodeOrg, error) {
	status, body, err := c.do(ctx, http.MethodGet, c.endpoint("/console/api/orgs"), nil, accessToken, accessToken)
	if err != nil {
		return nil, err
	}
	code, message := parseOpenCodeAuthError(body)
	if status == http.StatusTooManyRequests {
		return nil, openCodeRateLimitedError(status)
	}
	if status < 200 || status >= 300 || code != "" {
		return nil, openCodeHTTPError(status, code, message, accessToken)
	}
	var orgs []OpenCodeOrg
	if err := json.Unmarshal(body, &orgs); err != nil {
		return nil, openCodeMalformedResponse(status, "decode organizations response: %v", redactOpenCodeSecrets(err.Error(), accessToken))
	}
	return orgs, nil
}

func decodeOpenCodeToken(body []byte, secrets ...string) (OpenCodeAuthToken, error) {
	var parsed OpenCodeAuthToken
	if err := json.Unmarshal(body, &parsed); err != nil {
		message := redactOpenCodeSecrets(err.Error(), secrets...)
		return OpenCodeAuthToken{}, &OpenCodeAuthError{Code: "malformed_response", Message: "opencode auth: decode token response: " + message}
	}
	parsed.AccessToken = strings.TrimSpace(parsed.AccessToken)
	parsed.RefreshToken = strings.TrimSpace(parsed.RefreshToken)
	if parsed.AccessToken == "" {
		return OpenCodeAuthToken{}, openCodeMalformedResponse(0, "token response is missing access_token")
	}
	if parsed.ExpiresIn <= 0 {
		return OpenCodeAuthToken{}, openCodeMalformedResponse(0, "token response has invalid expires_in")
	}
	return parsed, nil
}

func openCodeMalformedResponse(status int, format string, args ...any) *OpenCodeAuthError {
	return &OpenCodeAuthError{
		StatusCode: status,
		Code:       "malformed_response",
		Message:    "opencode auth: " + fmt.Sprintf(format, args...),
	}
}

type openCodeAuthErrorBody struct {
	Error            json.RawMessage `json:"error"`
	ErrorDescription string          `json:"error_description"`
	Message          string          `json:"message"`
	Code             string          `json:"code"`
	Type             string          `json:"type"`
}

func parseOpenCodeAuthError(body []byte) (string, string) {
	var raw openCodeAuthErrorBody
	if err := json.Unmarshal(body, &raw); err != nil {
		return "", openCodeBodySnippet(body)
	}
	code := ""
	message := ""
	if len(raw.Error) > 0 && string(bytes.TrimSpace(raw.Error)) != "null" {
		var text string
		if json.Unmarshal(raw.Error, &text) == nil {
			code = text
		} else {
			var obj struct {
				Code    string `json:"code"`
				Message string `json:"message"`
				Type    string `json:"type"`
				Error   string `json:"error"`
			}
			if json.Unmarshal(raw.Error, &obj) == nil {
				code = obj.Code
				if code == "" {
					code = obj.Type
				}
				if code == "" {
					code = obj.Error
				}
				message = obj.Message
			}
		}
	}
	if code == "" {
		code = raw.Code
	}
	if code == "" {
		code = raw.Type
	}
	if message == "" {
		message = raw.ErrorDescription
	}
	if message == "" {
		message = raw.Message
	}
	return strings.TrimSpace(code), strings.TrimSpace(message)
}

func openCodeBodySnippet(body []byte) string {
	snippet := strings.TrimSpace(string(body))
	if len(snippet) > 512 {
		snippet = snippet[:512] + "..."
	}
	return snippet
}

func openCodeHTTPError(status int, code, message string, secrets ...string) *OpenCodeAuthError {
	cleanMessage := redactOpenCodeSecrets(strings.TrimSpace(message), secrets...)
	cleanCode := strings.TrimSpace(code)
	if cleanMessage == "" {
		cleanMessage = cleanCode
	}
	if cleanMessage == "" {
		cleanMessage = http.StatusText(status)
	}
	if cleanMessage == "" {
		cleanMessage = "request failed"
	}
	text := fmt.Sprintf("opencode auth: %s (HTTP %d)", cleanMessage, status)
	if cleanCode != "" && !strings.Contains(strings.ToLower(cleanMessage), strings.ToLower(cleanCode)) {
		text += " [" + cleanCode + "]"
	}
	return &OpenCodeAuthError{StatusCode: status, Code: cleanCode, Message: redactOpenCodeSecrets(text, secrets...)}
}

func openCodeRateLimitedError(status int) *OpenCodeAuthError {
	return &OpenCodeAuthError{
		StatusCode: status,
		Code:       "rate_limited",
		Message:    fmt.Sprintf("opencode auth: rate limited (HTTP %d)", status),
		Err:        ErrOAuthRateLimited,
	}
}

func redactOpenCodeSecrets(text string, secrets ...string) string {
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		text = strings.ReplaceAll(text, secret, "***")
	}
	return text
}

func authRedactedError(err error, secrets ...string) error {
	if err == nil {
		return nil
	}
	sanitized := redactOpenCodeSecrets(err.Error(), secrets...)
	if sanitized == err.Error() {
		return err
	}
	return &redactedError{err: err, msg: sanitized}
}
