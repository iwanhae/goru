package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"goru/internal/agent"
	"goru/internal/llm"
	"goru/internal/store"
)

func blockingOnceHook() (chan struct{}, func(), func()) {
	started := make(chan struct{})
	release := make(chan struct{})
	var enterOnce sync.Once
	var releaseOnce sync.Once
	hook := func() {
		enterOnce.Do(func() {
			close(started)
			<-release
		})
	}
	unblock := func() {
		releaseOnce.Do(func() {
			close(release)
		})
	}
	return started, unblock, hook
}

func waitOAuthSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for signal")
	}
}

func oauthLoginCount(rt *Runtime) int {
	rt.oauthMu.Lock()
	defer rt.oauthMu.Unlock()
	return len(rt.logins)
}

func authCounts(auth *oauthTestAuth) (int, int, int, int) {
	return auth.counts()
}

func authLastRefreshToken(auth *oauthTestAuth) string {
	auth.mu.Lock()
	defer auth.mu.Unlock()
	value, _ := auth.lastRefresh["refresh_token"].(string)
	return value
}

func authSetRefreshResponse(auth *oauthTestAuth, status int, body string) {
	auth.mu.Lock()
	defer auth.mu.Unlock()
	auth.refreshResp = oauthTestResponse{status: status, body: body}
}

func TestOAuthCancelDuringInflightPollDiscardsResult(t *testing.T) {
	t.Run("token poll", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		h, cap := newOAuthRuntime(t, signedOutOAuthConfig(), auth.client(), nil)
		before := settingsOf(t, h).Revision
		start, err := h.rt.StartProviderOAuth(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		started, unblock, hook := blockingOnceHook()
		auth.setPollHook(hook)
		done := make(chan error, 1)
		var pollStatus OAuthLoginStatus
		go func() {
			status, pollErr := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
			pollStatus = status
			done <- pollErr
		}()
		waitOAuthSignal(t, started)
		cancelDone := make(chan error, 1)
		go func() {
			cancelDone <- h.rt.CancelProviderOAuth(context.Background(), "go", start.LoginID)
		}()
		select {
		case err := <-cancelDone:
			if err != nil {
				t.Fatalf("cancel: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("cancel blocked on in-flight poll")
		}
		if oauthLoginCount(h.rt) != 0 {
			t.Fatalf("cancel must remove login immediately, remaining=%d", oauthLoginCount(h.rt))
		}
		unblock()
		pollErr := waitForOAuthCall(t, done)
		if pollErr == nil {
			t.Fatalf("cancelled poll must fail, got status=%+v", pollStatus)
		}
		_ = requireSettingsError(t, pollErr, SettingsCodeNotFound, "")
		cfg, loadErr := h.st.LoadConfig()
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if cfg.Providers["go"].OAuth != nil {
			t.Fatalf("cancelled poll persisted credentials: %+v", cfg.Providers["go"].OAuth)
		}
		if settingsOf(t, h).Revision != before {
			t.Fatalf("cancelled poll changed revision: %d -> %d", before, settingsOf(t, h).Revision)
		}
		if cap.callCount() != 0 {
			t.Fatalf("cancelled poll built providers: %d", cap.callCount())
		}
	})

	t.Run("org fetch", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		h, _ := newOAuthRuntime(t, signedOutOAuthConfig(), auth.client(), nil)
		before := settingsOf(t, h).Revision
		start, err := h.rt.StartProviderOAuth(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		started, unblock, hook := blockingOnceHook()
		auth.setOrgHook(hook)
		done := make(chan error, 1)
		go func() {
			_, pollErr := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
			done <- pollErr
		}()
		waitOAuthSignal(t, started)
		if err := h.rt.CancelProviderOAuth(context.Background(), "go", start.LoginID); err != nil {
			t.Fatal(err)
		}
		if oauthLoginCount(h.rt) != 0 {
			t.Fatal("cancel must remove login during org fetch")
		}
		unblock()
		pollErr := waitForOAuthCall(t, done)
		if pollErr == nil {
			t.Fatal("cancelled org poll must fail")
		}
		_ = requireSettingsError(t, pollErr, SettingsCodeNotFound, "")
		cfg, loadErr := h.st.LoadConfig()
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if cfg.Providers["go"].OAuth != nil || settingsOf(t, h).Revision != before {
			t.Fatalf("cancelled org poll persisted credentials: rev=%d before=%d cred=%+v", settingsOf(t, h).Revision, before, cfg.Providers["go"].OAuth)
		}
	})
}

func TestOAuthSignOutDuringInflightPollKeepsSignedOut(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		block func(*oauthTestAuth, func()) func(func())
	}{
		{
			name: "token poll",
			block: func(auth *oauthTestAuth, hook func()) func(func()) {
				auth.setPollHook(hook)
				return func(func()) {}
			},
		},
		{
			name: "org fetch",
			block: func(auth *oauthTestAuth, hook func()) func(func()) {
				auth.setOrgHook(hook)
				return func(func()) {}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auth := newOAuthTestAuth(t)
			h, _ := newOAuthRuntime(t, signedInOAuthConfig(now.Add(time.Hour)), auth.client(), &scriptedProvider{})
			h.rt.now = func() time.Time { return now }
			before := settingsOf(t, h).Revision
			start, err := h.rt.StartProviderOAuth(context.Background(), "go")
			if err != nil {
				t.Fatal(err)
			}
			started, unblock, hook := blockingOnceHook()
			tc.block(auth, hook)
			done := make(chan error, 1)
			go func() {
				_, pollErr := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
				done <- pollErr
			}()
			waitOAuthSignal(t, started)
			signOutDone := make(chan struct {
				snapshot SettingsSnapshot
				err      error
			}, 1)
			go func() {
				snapshot, signOutErr := h.rt.SignOutProviderOAuth(context.Background(), "go", before)
				signOutDone <- struct {
					snapshot SettingsSnapshot
					err      error
				}{snapshot: snapshot, err: signOutErr}
			}()
			var signOutResult struct {
				snapshot SettingsSnapshot
				err      error
			}
			select {
			case signOutResult = <-signOutDone:
			case <-time.After(2 * time.Second):
				t.Fatal("signout blocked on in-flight poll")
			}
			if signOutResult.err != nil {
				t.Fatalf("signout: %v", signOutResult.err)
			}
			if signOutResult.snapshot.Revision != before+1 {
				t.Fatalf("signout revision = %d, want %d", signOutResult.snapshot.Revision, before+1)
			}
			if oauthLoginCount(h.rt) != 0 {
				t.Fatal("signout must remove pending logins")
			}
			unblock()
			pollErr := waitForOAuthCall(t, done)
			if pollErr == nil {
				t.Fatal("poll after signout must fail")
			}
			_ = requireSettingsError(t, pollErr, SettingsCodeNotFound, "")
			settings := settingsOf(t, h)
			if settings.Revision != before+1 {
				t.Fatalf("in-flight poll changed revision after signout: %d", settings.Revision)
			}
			p := snapshotProvider(settings, "go")
			if p == nil || p.OAuth == nil || p.OAuth.SignedIn {
				t.Fatalf("provider must remain signed out: %+v", p)
			}
			cfg, loadErr := h.st.LoadConfig()
			if loadErr != nil {
				t.Fatal(loadErr)
			}
			if cfg.Providers["go"].OAuth != nil {
				t.Fatalf("in-flight poll recreated credentials after signout: %+v", cfg.Providers["go"].OAuth)
			}
		})
	}
}

func TestOAuthDeleteUpdateSignOutDuringInflightStartDiscardLogin(t *testing.T) {
	t.Run("delete provider", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		cfg := signedOutOAuthConfig()
		cfg.Providers["p"] = store.ProviderConfig{Type: store.ProviderTypeOpenAI, BaseURL: "http://p/v1", AuthMethod: store.ProviderAuthMethodAPIKey, APIKey: "key"}
		cfg.Models["local"] = store.ModelConfig{Provider: "p", Model: "m1"}
		cfg.Agent.DefaultModel = "local"
		h, _ := newOAuthRuntime(t, cfg, auth.client(), &scriptedProvider{})
		started, unblock, hook := blockingOnceHook()
		auth.setStartHook(hook)
		done := make(chan error, 1)
		go func() {
			_, startErr := h.rt.StartProviderOAuth(context.Background(), "go")
			done <- startErr
		}()
		waitOAuthSignal(t, started)
		rev := settingsOf(t, h).Revision
		if _, err := h.rt.DeleteProvider(context.Background(), "go", rev); err != nil {
			t.Fatalf("delete provider: %v", err)
		}
		unblock()
		startErr := waitForOAuthCall(t, done)
		if startErr == nil {
			t.Fatal("start must fail when provider was deleted")
		}
		_ = requireSettingsError(t, startErr, SettingsCodeNotFound, "")
		if oauthLoginCount(h.rt) != 0 {
			t.Fatalf("start stored login for deleted provider: %d", oauthLoginCount(h.rt))
		}
	})

	t.Run("update auth method", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		h, _ := newOAuthRuntime(t, signedOutOAuthConfig(), auth.client(), &scriptedProvider{})
		started, unblock, hook := blockingOnceHook()
		auth.setStartHook(hook)
		done := make(chan error, 1)
		go func() {
			_, startErr := h.rt.StartProviderOAuth(context.Background(), "go")
			done <- startErr
		}()
		waitOAuthSignal(t, started)
		rev := settingsOf(t, h).Revision
		if _, err := h.rt.UpdateProvider(context.Background(), "go", ProviderUpdateRequest{
			BaseRevision: u64Ptr(rev),
			Type:         store.ProviderTypeOpenAI,
			BaseURL:      "http://p/v1",
			AuthMethod:   store.ProviderAuthMethodAPIKey,
			APIKey:       secretWrite("set", "key"),
		}); err != nil {
			t.Fatalf("update provider: %v", err)
		}
		unblock()
		startErr := waitForOAuthCall(t, done)
		if startErr == nil {
			t.Fatal("start must fail after auth method switch")
		}
		_ = requireSettingsError(t, startErr, SettingsCodeValidationFailed, "auth_method")
		if oauthLoginCount(h.rt) != 0 {
			t.Fatalf("start stored login after auth switch: %d", oauthLoginCount(h.rt))
		}
	})

	t.Run("sign out", func(t *testing.T) {
		now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
		auth := newOAuthTestAuth(t)
		h, _ := newOAuthRuntime(t, signedInOAuthConfig(now.Add(time.Hour)), auth.client(), &scriptedProvider{})
		h.rt.now = func() time.Time { return now }
		started, unblock, hook := blockingOnceHook()
		auth.setStartHook(hook)
		done := make(chan error, 1)
		go func() {
			_, startErr := h.rt.StartProviderOAuth(context.Background(), "go")
			done <- startErr
		}()
		waitOAuthSignal(t, started)
		rev := settingsOf(t, h).Revision
		if _, err := h.rt.SignOutProviderOAuth(context.Background(), "go", rev); err != nil {
			t.Fatalf("signout: %v", err)
		}
		unblock()
		startErr := waitForOAuthCall(t, done)
		if startErr == nil {
			t.Fatal("start must fail after signout")
		}
		_ = requireSettingsError(t, startErr, SettingsCodeAuthFailed, "")
		if oauthLoginCount(h.rt) != 0 {
			t.Fatalf("start stored login after signout: %d", oauthLoginCount(h.rt))
		}
		cfg, loadErr := h.st.LoadConfig()
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if cfg.Providers["go"].OAuth != nil {
			t.Fatalf("signout was undone by start: %+v", cfg.Providers["go"].OAuth)
		}
	})
}

func TestOAuthPendingLoginExpiryAndCleanup(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	t.Run("cancel prunes expired logins", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		auth.setStart(1, 5)
		cfg := signedOutOAuthConfig()
		cfg.Providers["go2"] = cfg.Providers["go"]
		h, _ := newOAuthRuntime(t, cfg, auth.client(), nil)
		h.rt.now = func() time.Time { return now }
		one, err := h.rt.StartProviderOAuth(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		two, err := h.rt.StartProviderOAuth(context.Background(), "go2")
		if err != nil {
			t.Fatal(err)
		}
		if oauthLoginCount(h.rt) != 2 {
			t.Fatalf("login count = %d, want 2", oauthLoginCount(h.rt))
		}
		now = now.Add(2 * time.Second)
		if err := h.rt.CancelProviderOAuth(context.Background(), "go", one.LoginID); err != nil {
			t.Fatal(err)
		}
		if oauthLoginCount(h.rt) != 0 {
			t.Fatalf("cancel must prune expired logins, remaining=%d", oauthLoginCount(h.rt))
		}
		if _, err := h.rt.PollProviderOAuth(context.Background(), "go2", two.LoginID); err == nil {
			t.Fatal("expired login must not poll")
		} else {
			_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
		}
	})

	t.Run("start prunes expired and replaces provider login", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		auth.setStart(1, 5)
		h, _ := newOAuthRuntime(t, signedOutOAuthConfig(), auth.client(), nil)
		h.rt.now = func() time.Time { return now }
		old, err := h.rt.StartProviderOAuth(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		now = now.Add(2 * time.Second)
		auth.setStart(600, 5)
		fresh, err := h.rt.StartProviderOAuth(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		if oauthLoginCount(h.rt) != 1 {
			t.Fatalf("login count = %d, want 1", oauthLoginCount(h.rt))
		}
		if _, err := h.rt.PollProviderOAuth(context.Background(), "go", old.LoginID); err == nil {
			t.Fatal("old expired login must be pruned")
		} else {
			_ = requireSettingsError(t, err, SettingsCodeNotFound, "")
		}
		if _, err := h.rt.PollProviderOAuth(context.Background(), "go", fresh.LoginID); err != nil {
			t.Fatalf("fresh login poll: %v", err)
		}
	})
}

func TestOAuthRefreshedTokensRedactedInChatToolEventsAndErrors(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	auth := newOAuthTestAuth(t)
	provider := &scriptedProvider{}
	sentinel := errors.New("refreshed sentinel")
	provider.setHandler(func(ctx context.Context, call int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if call == 1 {
			return llm.ChatResponse{Message: llm.Message{
				Role: llm.RoleAssistant,
				ToolCalls: []llm.ToolCall{{
					ID:        "tc1",
					Name:      "read",
					Arguments: `{"path":"access-refreshed/refresh-refreshed/access-old/refresh-old"}`,
				}},
			}}, nil
		}
		return llm.ChatResponse{}, fmt.Errorf("model rejected access-refreshed refresh-refreshed access-old refresh-old: %w", sentinel)
	})
	h, _ := newOAuthRuntime(t, signedInOAuthConfig(now.Add(2*time.Minute)), auth.client(), provider)
	h.rt.now = func() time.Time { return now }
	session := h.createSession(t, "local")
	var events []Event
	err := h.rt.Chat(context.Background(), session.ID, "hello", func() {}, func(ev Event) {
		events = append(events, ev)
	})
	if err == nil {
		t.Fatal("chat must return provider error")
	}
	for _, token := range []string{"access-refreshed", "refresh-refreshed", "access-old", "refresh-old"} {
		if strings.Contains(err.Error(), token) {
			t.Fatalf("returned chat error leaked %q: %v", token, err)
		}
	}
	if !strings.Contains(err.Error(), "***") || !errors.Is(err, sentinel) {
		t.Fatalf("returned chat error must be redacted and preserve unwrap: %v", err)
	}
	if _, _, refreshCalls, _ := authCounts(auth); refreshCalls != 1 {
		t.Fatalf("refresh calls = %d, want 1", refreshCalls)
	}
	foundTool := false
	foundErrorEvent := false
	for _, ev := range events {
		for _, token := range []string{"access-refreshed", "refresh-refreshed", "access-old", "refresh-old"} {
			if strings.Contains(ev.Output, token) || strings.Contains(ev.Error, token) || strings.Contains(ev.Text, token) {
				t.Fatalf("event leaked %q: %+v", token, ev)
			}
		}
		if ev.Type == agent.EventToolResult {
			foundTool = true
			if !ev.IsError || !strings.Contains(ev.Output, "***") {
				t.Fatalf("tool error output must be redacted: %+v", ev)
			}
		}
		if ev.Type == agent.EventError {
			foundErrorEvent = true
			if !strings.Contains(ev.Error, "***") {
				t.Fatalf("error event must be redacted: %+v", ev)
			}
		}
	}
	if !foundTool {
		t.Fatalf("expected a tool result event, got %v", eventTypes(events))
	}
	if !foundErrorEvent {
		t.Fatalf("expected an error event, got %v", eventTypes(events))
	}

	compactAuth := newOAuthTestAuth(t)
	compactProvider := &scriptedProvider{}
	compactSentinel := errors.New("compact refreshed sentinel")
	compactProvider.setHandler(func(context.Context, int, llm.ChatRequest, func(llm.StreamDelta)) (llm.ChatResponse, error) {
		return llm.ChatResponse{}, fmt.Errorf("compaction rejected access-refreshed refresh-refreshed access-old refresh-old: %w", compactSentinel)
	})
	hCompact, _ := newOAuthRuntime(t, signedInOAuthConfig(now.Add(2*time.Minute)), compactAuth.client(), compactProvider)
	hCompact.rt.now = func() time.Time { return now }
	detail := hCompact.createSession(t, "local")
	sess, lookupErr := hCompact.rt.lookup(detail.ID)
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	hCompact.rt.mu.Lock()
	sess.entries = measuredTranscript()
	hCompact.rt.mu.Unlock()
	_, compactErr := hCompact.rt.CompactSession(context.Background(), detail.ID, "")
	if compactErr == nil {
		t.Fatal("compaction must fail")
	}
	for _, token := range []string{"access-refreshed", "refresh-refreshed", "access-old", "refresh-old"} {
		if strings.Contains(compactErr.Error(), token) {
			t.Fatalf("compaction error leaked %q: %v", token, compactErr)
		}
	}
	if !strings.Contains(compactErr.Error(), "***") || !errors.Is(compactErr, compactSentinel) {
		t.Fatalf("compaction error must be redacted and preserve unwrap: %v", compactErr)
	}
}

func TestOAuthShortTokensRedactedEverywhere(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	access := "abc"
	refresh := "xyz"
	cfg := signedInOAuthConfig(now.Add(time.Hour))
	p := cfg.Providers["go"]
	p.OAuth.AccessToken = access
	p.OAuth.RefreshToken = refresh
	p.AutoDiscover = true
	cfg.Providers["go"] = p
	sentinel := errors.New("short token sentinel")
	provider := &quotaScriptedProvider{
		scriptedProvider: &scriptedProvider{},
		quotaFn: func(context.Context) (llm.Quota, error) {
			return llm.Quota{}, &llm.QuotaError{Code: llm.QuotaErrorUnauthorized, Message: "quota rejected " + access + " " + refresh}
		},
	}
	provider.setHandler(func(_ context.Context, call int, _ llm.ChatRequest, _ func(llm.StreamDelta)) (llm.ChatResponse, error) {
		if call == 1 {
			return llm.ChatResponse{Message: llm.Message{
				Role:      llm.RoleAssistant,
				ToolCalls: []llm.ToolCall{{ID: "tc1", Name: "read", Arguments: `{"path":"abc-xyz"}`}},
			}}, nil
		}
		return llm.ChatResponse{}, fmt.Errorf("provider rejected %s %s: %w", access, refresh, sentinel)
	})
	h, _ := newOAuthRuntime(t, cfg, newOAuthTestAuth(t).client(), provider)
	h.rt.now = func() time.Time { return now }
	session := h.createSession(t, "local")
	var events []Event
	err := h.rt.Chat(context.Background(), session.ID, "hello", func() {}, func(ev Event) {
		events = append(events, ev)
	})
	if err == nil || strings.Contains(err.Error(), access) || strings.Contains(err.Error(), refresh) || !strings.Contains(err.Error(), "***") || !errors.Is(err, sentinel) {
		t.Fatalf("short token chat error redaction failed: %v", err)
	}
	foundTool := false
	foundError := false
	for _, ev := range events {
		if strings.Contains(ev.Output, access) || strings.Contains(ev.Output, refresh) || strings.Contains(ev.Error, access) || strings.Contains(ev.Error, refresh) {
			t.Fatalf("short token event leaked: %+v", ev)
		}
		if ev.Type == agent.EventToolResult {
			foundTool = true
			if !ev.IsError || !strings.Contains(ev.Output, "***") {
				t.Fatalf("short token tool output must be redacted: %+v", ev)
			}
		}
		if ev.Type == agent.EventError {
			foundError = true
			if !strings.Contains(ev.Error, "***") {
				t.Fatalf("short token error event must be redacted: %+v", ev)
			}
		}
	}
	if !foundTool || !foundError {
		t.Fatalf("expected tool and error events, got %v", eventTypes(events))
	}

	provider.listErr = fmt.Errorf("discover failed %s %s", access, refresh)
	configSnapshot, err := h.rt.Config(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if len(configSnapshot.DiscoveryErrors) == 0 || strings.Contains(configSnapshot.DiscoveryErrors[0].Error, access) || strings.Contains(configSnapshot.DiscoveryErrors[0].Error, refresh) {
		t.Fatalf("short token discovery error leaked: %+v", configSnapshot.DiscoveryErrors)
	}
	quotas, err := h.rt.ProviderQuotas(context.Background(), true)
	if err != nil || len(quotas) != 1 || quotas[0].Error == nil {
		t.Fatalf("unexpected quotas: %+v err=%v", quotas, err)
	}
	if strings.Contains(quotas[0].Error.Message, access) || strings.Contains(quotas[0].Error.Message, refresh) || !strings.Contains(quotas[0].Error.Message, "***") {
		t.Fatalf("short token quota error leaked: %+v", quotas[0].Error)
	}
	result, err := h.rt.TestProvider(context.Background(), ProviderTestRequest{
		Name:       "go",
		Type:       store.ProviderTypeOpenCodeGo,
		BaseURL:    store.DefaultOpenCodeGoBaseURL,
		AuthMethod: store.ProviderAuthMethodOAuth,
	})
	if err != nil || result.OK || strings.Contains(result.Error, access) || strings.Contains(result.Error, refresh) || !strings.Contains(result.Error, "***") {
		t.Fatalf("short token test provider error leaked: result=%+v err=%v", result, err)
	}
}

func TestOAuthMixedHealthyAndSignedOutProviders(t *testing.T) {
	cfg := oauthBaseConfig()
	cfg.Providers["healthy"] = store.ProviderConfig{
		Type:         store.ProviderTypeOpenAI,
		BaseURL:      "http://healthy/v1",
		AuthMethod:   store.ProviderAuthMethodAPIKey,
		APIKey:       "healthy-key",
		AutoDiscover: true,
	}
	cfg.Providers["go"] = store.ProviderConfig{
		Type:         store.ProviderTypeOpenCodeGo,
		BaseURL:      store.DefaultOpenCodeGoBaseURL,
		AuthMethod:   store.ProviderAuthMethodOAuth,
		AutoDiscover: true,
	}
	cfg.Models["healthy-local"] = store.ModelConfig{Provider: "healthy", Model: "m1"}
	cfg.Models["go-local"] = store.ModelConfig{Provider: "go", Model: "m1"}
	cfg.Agent.DefaultModel = "healthy-local"
	healthy := &quotaScriptedProvider{
		scriptedProvider: &scriptedProvider{models: infos("m1")},
		quotaFn: func(context.Context) (llm.Quota, error) {
			return llm.Quota{Windows: []llm.QuotaWindow{{Key: "rolling", Label: "5-hour", UsedPct: 10}}}, nil
		},
	}
	healthy.setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
		return respond(ctx, textReply("healthy-ok", llm.Usage{}), onDelta)
	})
	deps := buildDependencies(t, "", "", nil)
	deps.factory = func(name string, _ store.ProviderConfig) (provider, error) {
		if name == "healthy" {
			return healthy, nil
		}
		return nil, fmt.Errorf("unexpected factory call for %q", name)
	}
	deps.auth = newOAuthTestAuth(t).client()
	deps.writeConfig(t, cfg)
	h := startHarness(t, deps, nil)

	configSnapshot, err := h.rt.Config(context.Background(), false)
	if err != nil {
		t.Fatalf("config with signed-out oauth provider must succeed: %v", err)
	}
	if findOption(configSnapshot, "healthy/m1") == nil {
		t.Fatalf("healthy provider discovery missing: %+v", configSnapshot.Models)
	}
	foundSignedOut := false
	for _, discoveryErr := range configSnapshot.DiscoveryErrors {
		if discoveryErr.Provider == "go" && strings.Contains(discoveryErr.Error, "OpenCode account is not signed in") {
			foundSignedOut = true
		}
	}
	if !foundSignedOut {
		t.Fatalf("expected isolated signed-out discovery error, got %+v", configSnapshot.DiscoveryErrors)
	}
	quotas, err := h.rt.ProviderQuotas(context.Background(), true)
	if err != nil || len(quotas) != 2 {
		t.Fatalf("quotas: %+v err=%v", quotas, err)
	}
	if quotas[0].Provider != "go" || quotas[0].Error == nil || !strings.Contains(quotas[0].Error.Message, "OpenCode account is not signed in") {
		t.Fatalf("signed-out quota error not isolated: %+v", quotas[0])
	}
	if quotas[1].Provider != "healthy" || quotas[1].Error != nil || len(quotas[1].Windows) != 1 {
		t.Fatalf("healthy quota failed: %+v", quotas[1])
	}
	healthySession := h.createSession(t, "healthy-local")
	h.chat(t, healthySession.ID, "hello")
	goSession := h.createSession(t, "go-local")
	err = h.rt.Chat(context.Background(), goSession.ID, "hello", func() {}, func(Event) {})
	if err == nil || !strings.Contains(err.Error(), "OpenCode account is not signed in") {
		t.Fatalf("signed-out chat error mismatch: %v", err)
	}
}

func TestOAuthOrgSwitchInvalidatesKnownModelMetadata(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	t.Run("org switch", func(t *testing.T) {
		cfg := signedInOAuthConfig(now.Add(time.Hour))
		p := cfg.Providers["go"]
		p.AutoDiscover = true
		cfg.Providers["go"] = p
		provider := &scriptedProvider{models: []llm.ModelInfo{{ID: "m1", ContextWindow: 100000}}}
		h, _ := newOAuthRuntime(t, cfg, newOAuthTestAuth(t).client(), provider)
		h.rt.now = func() time.Time { return now }
		snapshot, err := h.rt.Config(context.Background(), false)
		if err != nil {
			t.Fatal(err)
		}
		local := findOption(snapshot, "local")
		if local == nil || local.ContextWindow != 100000 || local.ContextWindowDefault {
			t.Fatalf("expected discovered metadata for alias: %+v", local)
		}
		if _, _, err := h.mgr.UpdateLatest(func(cfg *store.Config) error {
			p := cfg.Providers["go"]
			cred := *p.OAuth
			cred.OrgID = "org-new"
			p.OAuth = &cred
			cfg.Providers["go"] = p
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		model := snapshotModel(settingsOf(t, h), "local")
		if model == nil || model.EffectiveContextWindow != store.DefaultContextWindow {
			t.Fatalf("org switch must invalidate cached metadata: %+v", model)
		}
	})

	t.Run("auth method switch", func(t *testing.T) {
		cfg := oauthBaseConfig()
		cfg.Providers["go"] = store.ProviderConfig{
			Type:         store.ProviderTypeOpenCodeGo,
			BaseURL:      store.DefaultOpenCodeGoBaseURL,
			AuthMethod:   store.ProviderAuthMethodAPIKey,
			APIKey:       "key",
			AutoDiscover: true,
		}
		cfg.Models["local"] = store.ModelConfig{Provider: "go", Model: "m1"}
		cfg.Agent.DefaultModel = "local"
		provider := &scriptedProvider{models: []llm.ModelInfo{{ID: "m1", ContextWindow: 100000}}}
		h, _ := newOAuthRuntime(t, cfg, newOAuthTestAuth(t).client(), provider)
		h.rt.now = func() time.Time { return now }
		snapshot, err := h.rt.Config(context.Background(), false)
		if err != nil {
			t.Fatal(err)
		}
		local := findOption(snapshot, "local")
		if local == nil || local.ContextWindow != 100000 || local.ContextWindowDefault {
			t.Fatalf("expected discovered metadata for alias: %+v", local)
		}
		if _, _, err := h.mgr.UpdateLatest(func(cfg *store.Config) error {
			p := cfg.Providers["go"]
			p.AuthMethod = store.ProviderAuthMethodOAuth
			p.APIKey = ""
			p.OAuth = &store.OAuthCredential{
				AccessToken:  "access",
				RefreshToken: "refresh",
				ExpiresAt:    now.Add(time.Hour),
				OrgID:        "org",
			}
			cfg.Providers["go"] = p
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		model := snapshotModel(settingsOf(t, h), "local")
		if model == nil || model.EffectiveContextWindow != store.DefaultContextWindow {
			t.Fatalf("auth method switch must invalidate cached metadata: %+v", model)
		}
	})
}

func TestOAuthTestProviderInvalidDraftSkipsRefresh(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	auth := newOAuthTestAuth(t)
	provider := &scriptedProvider{models: infos("m1")}
	h, cap := newOAuthRuntime(t, signedInOAuthConfig(now.Add(2*time.Minute)), auth.client(), provider)
	h.rt.now = func() time.Time { return now }
	before := settingsOf(t, h)
	cases := []struct {
		name  string
		req   ProviderTestRequest
		field string
	}{
		{
			name: "custom base url",
			req: ProviderTestRequest{
				Name:       "go",
				Type:       store.ProviderTypeOpenCodeGo,
				BaseURL:    "https://evil.example/go",
				AuthMethod: store.ProviderAuthMethodOAuth,
			},
			field: "base_url",
		},
		{
			name: "wrong type",
			req: ProviderTestRequest{
				Name:       "go",
				Type:       store.ProviderTypeOpenAI,
				BaseURL:    "http://p/v1",
				AuthMethod: store.ProviderAuthMethodOAuth,
			},
			field: "auth_method",
		},
		{
			name: "negative timeout",
			req: ProviderTestRequest{
				Name:             "go",
				Type:             store.ProviderTypeOpenCodeGo,
				BaseURL:          store.DefaultOpenCodeGoBaseURL,
				AuthMethod:       store.ProviderAuthMethodOAuth,
				HeaderTimeoutSec: -1,
			},
			field: "header_timeout_sec",
		},
		{
			name: "invalid auth method",
			req: ProviderTestRequest{
				Name:       "go",
				Type:       store.ProviderTypeOpenCodeGo,
				BaseURL:    store.DefaultOpenCodeGoBaseURL,
				AuthMethod: "cookie",
			},
			field: "auth_method",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := h.rt.TestProvider(context.Background(), tc.req); err == nil {
				t.Fatal("expected validation error")
			} else {
				_ = requireSettingsError(t, err, SettingsCodeValidationFailed, tc.field)
			}
		})
	}
	if _, _, refreshCalls, orgCalls := authCounts(auth); refreshCalls != 0 || orgCalls != 0 {
		t.Fatalf("invalid draft triggered auth calls: refresh=%d orgs=%d", refreshCalls, orgCalls)
	}
	if cap.callCount() != 0 {
		t.Fatalf("invalid draft built providers: %d", cap.callCount())
	}
	if settingsOf(t, h).Revision != before.Revision {
		t.Fatalf("invalid draft changed revision: %d -> %d", before.Revision, settingsOf(t, h).Revision)
	}
	cfg, err := h.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Providers["go"].OAuth.AccessToken != "access-old" {
		t.Fatalf("invalid draft changed stored tokens: %+v", cfg.Providers["go"].OAuth)
	}
}

func TestUpdateProviderRequiresAuthMethodAndPreservesOAuth(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	auth := newOAuthTestAuth(t)
	h, _ := newOAuthRuntime(t, signedInOAuthConfig(now.Add(time.Hour)), auth.client(), &scriptedProvider{})
	h.rt.now = func() time.Time { return now }
	before := settingsOf(t, h)
	if _, err := h.rt.UpdateProvider(context.Background(), "go", ProviderUpdateRequest{
		BaseRevision:     u64Ptr(before.Revision),
		Type:             store.ProviderTypeOpenCodeGo,
		BaseURL:          store.DefaultOpenCodeGoBaseURL,
		HeaderTimeoutSec: 10,
	}); err == nil {
		t.Fatal("update without auth_method must fail")
	} else {
		sErr := requireSettingsError(t, err, SettingsCodeValidationFailed, "auth_method")
		if sErr.Message != "auth_method is required" {
			t.Fatalf("unexpected message: %q", sErr.Message)
		}
	}
	after := settingsOf(t, h)
	if after.Revision != before.Revision {
		t.Fatalf("rejected update changed revision: %d -> %d", before.Revision, after.Revision)
	}
	cfg, err := h.st.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Providers["go"].OAuth == nil || cfg.Providers["go"].OAuth.AccessToken != "access-old" || cfg.Providers["go"].HeaderTimeoutSec != 0 {
		t.Fatalf("rejected update changed config: %+v", cfg.Providers["go"])
	}
}

func TestOAuthPollOrgFailureBackoffAndRateLimitMessage(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	t.Run("server failure backoff", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		auth.pushOrgs(500, `{"message":"orgs unavailable"}`)
		h, _ := newOAuthRuntime(t, signedOutOAuthConfig(), auth.client(), nil)
		h.rt.now = func() time.Time { return now }
		start, err := h.rt.StartProviderOAuth(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID); err == nil {
			t.Fatal("expected org failure")
		} else {
			_ = requireSettingsError(t, err, SettingsCodeAuthFailed, "")
		}
		_, pollCalls, _, orgCalls := authCounts(auth)
		if pollCalls != 1 || orgCalls != 1 {
			t.Fatalf("calls after org failure: poll=%d orgs=%d", pollCalls, orgCalls)
		}
		status, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
		if err != nil || status.Status != "pending" || status.Interval != 5 {
			t.Fatalf("backoff poll status=%+v err=%v", status, err)
		}
		_, pollCalls, _, orgCalls = authCounts(auth)
		if pollCalls != 1 || orgCalls != 1 {
			t.Fatalf("backoff poll hit upstream: poll=%d orgs=%d", pollCalls, orgCalls)
		}
		now = now.Add(6 * time.Second)
		status, err = h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
		if err != nil || status.Status != "complete" || status.Snapshot == nil {
			t.Fatalf("poll after org backoff status=%+v err=%v", status, err)
		}
		_, pollCalls, _, orgCalls = authCounts(auth)
		if pollCalls != 1 || orgCalls != 2 {
			t.Fatalf("calls after org retry: poll=%d orgs=%d", pollCalls, orgCalls)
		}
	})

	t.Run("rate limited orgs", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		auth.pushOrgs(429, `{"error":"slow_down"}`)
		h, _ := newOAuthRuntime(t, signedOutOAuthConfig(), auth.client(), nil)
		h.rt.now = func() time.Time { return now }
		start, err := h.rt.StartProviderOAuth(context.Background(), "go")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID); err == nil {
			t.Fatal("expected rate limit error")
		} else {
			sErr := requireSettingsError(t, err, SettingsCodeAuthFailed, "")
			if !strings.Contains(strings.ToLower(sErr.Message), "rate limit") {
				t.Fatalf("unexpected rate limit message: %q", sErr.Message)
			}
		}
		status, err := h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
		if err != nil || status.Status != "pending" {
			t.Fatalf("rate limit backoff status=%+v err=%v", status, err)
		}
		_, _, _, orgCalls := authCounts(auth)
		if orgCalls != 1 {
			t.Fatalf("rate limit retried immediately, org calls=%d", orgCalls)
		}
		now = now.Add(6 * time.Second)
		status, err = h.rt.PollProviderOAuth(context.Background(), "go", start.LoginID)
		if err != nil || status.Status != "complete" {
			t.Fatalf("poll after rate limit backoff status=%+v err=%v", status, err)
		}
	})
}

func TestOAuthRefreshRotationAndMidRefreshChanges(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	t.Run("rotation uses rotated refresh token", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		provider := &scriptedProvider{}
		provider.setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			return respond(ctx, textReply("ok", llm.Usage{}), onDelta)
		})
		h, cap := newOAuthRuntime(t, signedInOAuthConfig(now.Add(2*time.Minute)), auth.client(), provider)
		h.rt.now = func() time.Time { return now }
		session := h.createSession(t, "local")
		h.chat(t, session.ID, "first")
		firstCfg, err := h.st.LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if firstCfg.Providers["go"].OAuth.AccessToken != "access-refreshed" || firstCfg.Providers["go"].OAuth.RefreshToken != "refresh-refreshed" {
			t.Fatalf("unexpected first refresh: %+v", firstCfg.Providers["go"].OAuth)
		}
		now = now.Add(3600*time.Second - 2*time.Minute)
		auth.pushRefresh(200, oauthTokenBody("access-rotated", "refresh-rotated", 3600))
		h.chat(t, session.ID, "second")
		if _, _, refreshCalls, _ := authCounts(auth); refreshCalls != 2 {
			t.Fatalf("refresh calls = %d, want 2", refreshCalls)
		}
		if got := authLastRefreshToken(auth); got != "refresh-refreshed" {
			t.Fatalf("second refresh used token %q", got)
		}
		secondCfg, err := h.st.LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if secondCfg.Providers["go"].OAuth.AccessToken != "access-rotated" || secondCfg.Providers["go"].OAuth.RefreshToken != "refresh-rotated" {
			t.Fatalf("unexpected rotated credential: %+v", secondCfg.Providers["go"].OAuth)
		}
		if got := cap.lastConfig().AccessToken; got != "access-rotated" {
			t.Fatalf("factory received token %q", got)
		}
	})

	t.Run("external token change with far expiry discards in-flight refresh", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		provider := &scriptedProvider{}
		provider.setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			return respond(ctx, textReply("ok", llm.Usage{}), onDelta)
		})
		h, cap := newOAuthRuntime(t, signedInOAuthConfig(now.Add(2*time.Minute)), auth.client(), provider)
		h.rt.now = func() time.Time { return now }
		session := h.createSession(t, "local")
		started, unblock, hook := blockingOnceHook()
		auth.mu.Lock()
		auth.refreshHook = hook
		auth.mu.Unlock()
		done := make(chan error, 1)
		go func() {
			done <- h.rt.Chat(context.Background(), session.ID, "hello", func() {}, func(Event) {})
		}()
		waitOAuthSignal(t, started)
		if _, _, err := h.mgr.UpdateLatest(func(cfg *store.Config) error {
			p := cfg.Providers["go"]
			p.OAuth.RefreshToken = "refresh-external"
			p.OAuth.ExpiresAt = now.Add(time.Hour)
			cfg.Providers["go"] = p
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		unblock()
		if err := waitForOAuthCall(t, done); err != nil {
			t.Fatalf("chat after external update: %v", err)
		}
		if _, _, refreshCalls, _ := authCounts(auth); refreshCalls != 1 {
			t.Fatalf("refresh calls = %d, want 1", refreshCalls)
		}
		cfgAfter, err := h.st.LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		cred := cfgAfter.Providers["go"].OAuth
		if cred.AccessToken != "access-old" || cred.RefreshToken != "refresh-external" {
			t.Fatalf("external credential was overwritten: %+v", cred)
		}
		if got := cap.lastConfig().AccessToken; got != "access-old" {
			t.Fatalf("factory received stale refreshed token %q", got)
		}
	})

	t.Run("external token change with near expiry retries with new token", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		provider := &scriptedProvider{}
		provider.setHandler(func(ctx context.Context, _ int, _ llm.ChatRequest, onDelta func(llm.StreamDelta)) (llm.ChatResponse, error) {
			return respond(ctx, textReply("ok", llm.Usage{}), onDelta)
		})
		h, cap := newOAuthRuntime(t, signedInOAuthConfig(now.Add(2*time.Minute)), auth.client(), provider)
		h.rt.now = func() time.Time { return now }
		session := h.createSession(t, "local")
		started, unblock, hook := blockingOnceHook()
		auth.mu.Lock()
		auth.refreshHook = hook
		auth.mu.Unlock()
		done := make(chan error, 1)
		go func() {
			done <- h.rt.Chat(context.Background(), session.ID, "hello", func() {}, func(Event) {})
		}()
		waitOAuthSignal(t, started)
		if _, _, err := h.mgr.UpdateLatest(func(cfg *store.Config) error {
			p := cfg.Providers["go"]
			p.OAuth.RefreshToken = "refresh-external"
			p.OAuth.ExpiresAt = now.Add(2 * time.Minute)
			cfg.Providers["go"] = p
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		authSetRefreshResponse(auth, 200, oauthTokenBody("access-second", "refresh-second", 3600))
		unblock()
		if err := waitForOAuthCall(t, done); err != nil {
			t.Fatalf("chat after external near-expiry update: %v", err)
		}
		if _, _, refreshCalls, _ := authCounts(auth); refreshCalls != 2 {
			t.Fatalf("refresh calls = %d, want 2", refreshCalls)
		}
		if got := authLastRefreshToken(auth); got != "refresh-external" {
			t.Fatalf("retry refresh used token %q", got)
		}
		cfgAfter, err := h.st.LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		cred := cfgAfter.Providers["go"].OAuth
		if cred.AccessToken != "access-second" || cred.RefreshToken != "refresh-second" {
			t.Fatalf("unexpected retried credential: %+v", cred)
		}
		if got := cap.lastConfig().AccessToken; got != "access-second" {
			t.Fatalf("factory received token %q", got)
		}
	})

	t.Run("provider switched to api key mid refresh", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		provider := &scriptedProvider{}
		h, cap := newOAuthRuntime(t, signedInOAuthConfig(now.Add(2*time.Minute)), auth.client(), provider)
		h.rt.now = func() time.Time { return now }
		session := h.createSession(t, "local")
		started, unblock, hook := blockingOnceHook()
		auth.mu.Lock()
		auth.refreshHook = hook
		auth.mu.Unlock()
		done := make(chan error, 1)
		go func() {
			done <- h.rt.Chat(context.Background(), session.ID, "hello", func() {}, func(Event) {})
		}()
		waitOAuthSignal(t, started)
		if _, _, err := h.mgr.UpdateLatest(func(cfg *store.Config) error {
			p := cfg.Providers["go"]
			p.AuthMethod = store.ProviderAuthMethodAPIKey
			p.OAuth = nil
			p.APIKey = "fallback-key"
			cfg.Providers["go"] = p
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		unblock()
		err := waitForOAuthCall(t, done)
		if err == nil || !errors.Is(err, errOAuthSignedOut) || !strings.Contains(err.Error(), "OpenCode account is not signed in") {
			t.Fatalf("unexpected api key switch error: %v", err)
		}
		if cap.callCount() != 0 {
			t.Fatalf("refresh fallback built provider: %d", cap.callCount())
		}
		cfgAfter, loadErr := h.st.LoadConfig()
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if cfgAfter.Providers["go"].AuthMethod != store.ProviderAuthMethodAPIKey || cfgAfter.Providers["go"].OAuth != nil || cfgAfter.Providers["go"].APIKey != "fallback-key" {
			t.Fatalf("api key switch overwritten: %+v", cfgAfter.Providers["go"])
		}
	})

	t.Run("provider signed out mid refresh", func(t *testing.T) {
		auth := newOAuthTestAuth(t)
		provider := &scriptedProvider{}
		h, cap := newOAuthRuntime(t, signedInOAuthConfig(now.Add(2*time.Minute)), auth.client(), provider)
		h.rt.now = func() time.Time { return now }
		session := h.createSession(t, "local")
		started, unblock, hook := blockingOnceHook()
		auth.mu.Lock()
		auth.refreshHook = hook
		auth.mu.Unlock()
		done := make(chan error, 1)
		go func() {
			done <- h.rt.Chat(context.Background(), session.ID, "hello", func() {}, func(Event) {})
		}()
		waitOAuthSignal(t, started)
		if _, _, err := h.mgr.UpdateLatest(func(cfg *store.Config) error {
			p := cfg.Providers["go"]
			p.OAuth = nil
			cfg.Providers["go"] = p
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		unblock()
		err := waitForOAuthCall(t, done)
		if err == nil || !errors.Is(err, errOAuthSignedOut) {
			t.Fatalf("unexpected signed-out mid-refresh error: %v", err)
		}
		if cap.callCount() != 0 {
			t.Fatalf("signed-out refresh built provider: %d", cap.callCount())
		}
		cfgAfter, loadErr := h.st.LoadConfig()
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		if cfgAfter.Providers["go"].OAuth != nil {
			t.Fatalf("signed-out provider credential resurrected: %+v", cfgAfter.Providers["go"].OAuth)
		}
	})
}
