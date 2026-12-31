package runtime

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/internal/llm"
	"goru/internal/store"
	"goru/internal/version"
)

type quotaScriptedProvider struct {
	*scriptedProvider
	quotaFn func(context.Context) (llm.Quota, error)
}

func (p *quotaScriptedProvider) Quota(ctx context.Context) (llm.Quota, error) {
	if p.quotaFn == nil {
		return llm.Quota{}, errors.New("unexpected quota call")
	}
	return p.quotaFn(ctx)
}

func newQuotaHarness(t *testing.T, cfg store.Config, providers map[string]provider) *harness {
	t.Helper()
	deps := buildDependencies(t, "", "", nil)
	deps.factory = func(name string, _ store.ProviderConfig) (provider, error) {
		p := providers[name]
		if p == nil {
			return nil, fmt.Errorf("unknown test provider %q", name)
		}
		return p, nil
	}
	original := cfg.Providers
	defaults := quotaTestConfig().Providers
	cfg.Providers = make(map[string]store.ProviderConfig)
	for name := range providers {
		if pcfg, ok := original[name]; ok {
			cfg.Providers[name] = pcfg
			continue
		}
		cfg.Providers[name] = defaults[name]
	}
	deps.writeConfig(t, cfg)
	return startHarness(t, deps, nil)
}

func quotaTestConfig() store.Config {
	cfg := store.DefaultConfig()
	cfg.Providers = map[string]store.ProviderConfig{
		"alpha": {Type: store.ProviderTypeOpenAI, BaseURL: "https://alpha.example/v1"},
		"beta":  {Type: store.ProviderTypeOpenAI, BaseURL: "https://beta.example/prefix/v1"},
		"plain": {Type: store.ProviderTypeOpenAI, BaseURL: "https://plain.example/v1"},
	}
	cfg.Models = map[string]store.ModelConfig{}
	cfg.Agent.DefaultModel = ""
	return cfg
}

func TestProviderQuotasReportsPartialResultsAndSanitizesErrors(t *testing.T) {
	reset := time.Date(2026, 11, 21, 15, 0, 0, 0, time.UTC)
	alpha := &quotaScriptedProvider{
		scriptedProvider: &scriptedProvider{},
		quotaFn: func(context.Context) (llm.Quota, error) {
			return llm.Quota{Windows: []llm.QuotaWindow{
				{Key: "rolling", Label: "5-hour", UsedPct: 30, ResetsAt: &reset},
				{Key: "weekly", Label: "Weekly", UsedPct: 100, Limited: true},
			}}, nil
		},
	}
	beta := &quotaScriptedProvider{
		scriptedProvider: &scriptedProvider{},
		quotaFn: func(context.Context) (llm.Quota, error) {
			return llm.Quota{}, &llm.QuotaError{
				Code:    llm.QuotaErrorUnauthorized,
				Message: "rejected at https://beta.example/prefix/v1/usage",
			}
		},
	}
	plain := &scriptedProvider{}
	providers := map[string]provider{"alpha": alpha, "beta": beta, "plain": plain}
	h := newQuotaHarness(t, quotaTestConfig(), providers)

	quotas, err := h.rt.ProviderQuotas(context.Background(), false)
	if err != nil {
		t.Fatalf("provider quotas: %v", err)
	}
	if len(quotas) != 2 || quotas[0].Provider != "alpha" || quotas[1].Provider != "beta" {
		t.Fatalf("expected sorted quota-capable providers only, got %+v", quotas)
	}
	if len(quotas[0].Windows) != 2 || quotas[0].Windows[0].Key != "rolling" || quotas[0].Windows[0].UsedPct != 30 || quotas[0].Windows[0].ResetsAt == nil || !quotas[0].Windows[0].ResetsAt.Equal(reset) {
		t.Fatalf("unexpected alpha windows: %+v", quotas[0].Windows)
	}
	if !quotas[0].Windows[1].Limited {
		t.Fatalf("expected limited weekly window: %+v", quotas[0].Windows[1])
	}
	if quotas[1].Error == nil || quotas[1].Error.Code != llm.QuotaErrorUnauthorized {
		t.Fatalf("expected unauthorized beta error, got %+v", quotas[1])
	}
	if strings.Contains(quotas[1].Error.Message, "prefix") || !strings.Contains(quotas[1].Error.Message, "https://beta.example") {
		t.Fatalf("expected the base URL path to be stripped, got %q", quotas[1].Error.Message)
	}
}

func TestProviderQuotasSanitizesUnstructuredErrors(t *testing.T) {
	beta := &quotaScriptedProvider{
		scriptedProvider: &scriptedProvider{},
		quotaFn: func(context.Context) (llm.Quota, error) {
			return llm.Quota{}, &url.Error{
				Op:  "Get",
				URL: "https://beta.example/secret-path/v1/usage",
				Err: errors.New("dial failed"),
			}
		},
	}
	h := newQuotaHarness(t, quotaTestConfig(), map[string]provider{"beta": beta})

	quotas, err := h.rt.ProviderQuotas(context.Background(), false)
	if err != nil {
		t.Fatalf("provider quotas: %v", err)
	}
	if len(quotas) != 1 || quotas[0].Error == nil || quotas[0].Error.Code != llm.QuotaErrorUnavailable {
		t.Fatalf("expected an unavailable error, got %+v", quotas)
	}
	if strings.Contains(quotas[0].Error.Message, "secret-path") {
		t.Fatalf("error leaked the URL path: %q", quotas[0].Error.Message)
	}
}

func TestProviderQuotasRedactsShortAPIKeys(t *testing.T) {
	p := &quotaScriptedProvider{
		scriptedProvider: &scriptedProvider{},
		quotaFn: func(context.Context) (llm.Quota, error) {
			return llm.Quota{}, errors.New("quota rejected key abc at https://alpha.example/v1/usage")
		},
	}
	cfg := quotaTestConfig()
	cfg.Providers = map[string]store.ProviderConfig{
		"alpha": {Type: store.ProviderTypeOpenAI, BaseURL: "https://alpha.example/v1", APIKey: "abc"},
	}
	h := newQuotaHarness(t, cfg, map[string]provider{"alpha": p})
	quotas, err := h.rt.ProviderQuotas(context.Background(), false)
	if err != nil {
		t.Fatalf("provider quotas: %v", err)
	}
	if len(quotas) != 1 || quotas[0].Error == nil {
		t.Fatalf("expected one quota error, got %+v", quotas)
	}
	if message := quotas[0].Error.Message; strings.Contains(message, "abc") || !strings.Contains(message, "***") {
		t.Fatalf("short api key leaked in quota error: %q", message)
	}
}

func TestProviderQuotasCachesWithinTTLAndForceBypasses(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	prov := &quotaScriptedProvider{
		scriptedProvider: &scriptedProvider{},
		quotaFn: func(context.Context) (llm.Quota, error) {
			mu.Lock()
			defer mu.Unlock()
			calls++
			return llm.Quota{Windows: []llm.QuotaWindow{{Key: "rolling", Label: "5-hour", UsedPct: calls}}}, nil
		},
	}
	h := newQuotaHarness(t, quotaTestConfig(), map[string]provider{"alpha": prov})
	now := time.Now()
	h.rt.quotas.now = func() time.Time { return now }

	first, err := h.rt.ProviderQuotas(context.Background(), false)
	if err != nil || len(first) != 1 || first[0].Windows[0].UsedPct != 1 {
		t.Fatalf("first quotas: %+v err=%v", first, err)
	}
	second, err := h.rt.ProviderQuotas(context.Background(), false)
	if err != nil || second[0].Windows[0].UsedPct != 1 {
		t.Fatalf("cached quotas: %+v err=%v", second, err)
	}
	now = now.Add(quotaCacheTTL)
	third, err := h.rt.ProviderQuotas(context.Background(), false)
	if err != nil || third[0].Windows[0].UsedPct != 2 {
		t.Fatalf("expired quotas: %+v err=%v", third, err)
	}
	forced, err := h.rt.ProviderQuotas(context.Background(), true)
	if err != nil || forced[0].Windows[0].UsedPct != 3 {
		t.Fatalf("forced quotas: %+v err=%v", forced, err)
	}
	snapshot := settingsOf(t, h)
	if _, err := h.rt.UpdateProvider(context.Background(), "alpha", ProviderUpdateRequest{
		AuthMethod:       store.ProviderAuthMethodAPIKey,
		BaseRevision:     u64Ptr(snapshot.Revision),
		Type:             store.ProviderTypeOpenAI,
		BaseURL:          "https://alpha.example/v1",
		HeaderTimeoutSec: 42,
	}); err != nil {
		t.Fatalf("update provider: %v", err)
	}
	reloaded, err := h.rt.ProviderQuotas(context.Background(), false)
	if err != nil || reloaded[0].Windows[0].UsedPct != 4 {
		t.Fatalf("quotas after provider config change: %+v err=%v", reloaded, err)
	}
}

func TestProviderQuotaStateDetachesSharedFetchFromLeaderCancellation(t *testing.T) {
	var state quotaProviderState
	now := time.Now()
	next := func() time.Time { return now }

	var mu sync.Mutex
	var once sync.Once
	calls := 0
	started := make(chan struct{})
	release := make(chan struct{})
	fetch := func(ctx context.Context) ([]llm.QuotaWindow, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		once.Do(func() { close(started) })
		<-release
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return []llm.QuotaWindow{{Key: "rolling", Label: "5-hour", UsedPct: 42}}, nil
	}

	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderDone := make(chan error, 1)
	go func() {
		_, err := state.get(leaderCtx, "go-config", false, next, fetch)
		leaderDone <- err
	}()
	<-started
	followerDone := make(chan []llm.QuotaWindow, 1)
	go func() {
		windows, _ := state.get(context.Background(), "go-config", false, next, fetch)
		followerDone <- windows
	}()
	cancelLeader()
	close(release)

	select {
	case err := <-leaderDone:
		if err != nil {
			t.Fatalf("leader get: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("leader get did not finish")
	}
	select {
	case windows := <-followerDone:
		if len(windows) != 1 || windows[0].UsedPct != 42 {
			t.Fatalf("follower get returned %+v", windows)
		}
	case <-time.After(time.Second):
		t.Fatal("follower get did not finish")
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("expected one shared upstream fetch, got %d", calls)
	}
}

func TestDefaultProviderFactoryWiresOpenCodeGo(t *testing.T) {
	previous := version.Version
	version.Version = "test-version"
	t.Cleanup(func() { version.Version = previous })

	type capturedRequest struct {
		path    string
		agent   string
		session string
	}
	captured := make(chan capturedRequest, 1)
	var listenConfig net.ListenConfig
	ln, err := listenConfig.Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		reader := bufio.NewReader(conn)
		requestLine, readErr := reader.ReadString('\n')
		if readErr != nil {
			return
		}
		req := capturedRequest{path: strings.Fields(requestLine)[1]}
		for {
			line, lineErr := reader.ReadString('\n')
			if lineErr != nil || line == "\r\n" || line == "\n" {
				break
			}
			key, value, found := strings.Cut(line, ":")
			if !found {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(key)) {
			case "user-agent":
				req.agent = strings.TrimSpace(value)
			case "x-opencode-session":
				req.session = strings.TrimSpace(value)
			}
		}
		captured <- req
		body := `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`
		_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
	}()

	p, err := DefaultProviderFactory("go", store.ProviderConfig{
		Type:    store.ProviderTypeOpenCodeGo,
		BaseURL: "http://" + ln.Addr().String() + "/",
		APIKey:  "key",
	})
	if err != nil {
		t.Fatalf("factory: %v", err)
	}
	if _, ok := p.(llm.QuotaReporter); !ok {
		t.Fatal("opencode-go provider must implement QuotaReporter")
	}
	if _, err := p.Chat(context.Background(), llm.ChatRequest{Model: "m", SessionID: "session-1"}, nil); err != nil {
		t.Fatalf("chat: %v", err)
	}
	request := <-captured
	if request.path != "/openai/v1/chat/completions" || request.agent != "goru/test-version" || request.session != "session-1" {
		t.Fatalf("unexpected request wiring: %+v", request)
	}
}

func TestProviderQuotaStateCoalescesInFlightAndRerunsForcedAfterIt(t *testing.T) {
	var state quotaProviderState
	now := time.Now()
	next := func() time.Time { return now }

	var mu sync.Mutex
	calls := 0
	started := make(chan struct{}, 2)
	release := make(chan struct{}, 2)
	fetch := func(ctx context.Context) ([]llm.QuotaWindow, error) {
		mu.Lock()
		calls++
		call := calls
		mu.Unlock()
		started <- struct{}{}
		<-release
		return []llm.QuotaWindow{{Key: "rolling", Label: "5-hour", UsedPct: call}}, nil
	}
	firstDone := make(chan error, 1)
	go func() {
		_, err := state.get(context.Background(), "go-config", false, next, fetch)
		firstDone <- err
	}()
	<-started

	secondDone := make(chan []llm.QuotaWindow, 1)
	go func() {
		windows, _ := state.get(context.Background(), "go-config", false, next, fetch)
		secondDone <- windows
	}()
	forcedDone := make(chan []llm.QuotaWindow, 1)
	go func() {
		windows, _ := state.get(context.Background(), "go-config", true, next, fetch)
		forcedDone <- windows
	}()
	release <- struct{}{}

	select {
	case err := <-firstDone:
		if err != nil {
			t.Fatalf("first get: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("first get did not finish")
	}
	select {
	case windows := <-secondDone:
		if len(windows) != 1 || windows[0].UsedPct != 1 {
			t.Fatalf("coalesced get returned %+v", windows)
		}
	case <-time.After(time.Second):
		t.Fatal("coalesced get did not finish")
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("forced get did not start a follow-up fetch")
	}
	release <- struct{}{}
	select {
	case windows := <-forcedDone:
		if len(windows) != 1 || windows[0].UsedPct != 2 {
			t.Fatalf("forced get returned %+v", windows)
		}
	case <-time.After(time.Second):
		t.Fatal("forced get did not finish")
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatalf("expected 2 upstream fetches, got %d", calls)
	}
}
