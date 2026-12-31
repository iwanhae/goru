package runtime

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"goru/internal/llm"
)

const (
	quotaCacheTTL     = time.Minute
	quotaFetchTimeout = 5 * time.Second
)

type quotaManager struct {
	mu     sync.Mutex
	states map[string]*quotaProviderState
	now    func() time.Time
}

func newQuotaManager() *quotaManager {
	return &quotaManager{
		states: make(map[string]*quotaProviderState),
		now:    time.Now,
	}
}

func (m *quotaManager) state(name string) *quotaProviderState {
	m.mu.Lock()
	defer m.mu.Unlock()
	state := m.states[name]
	if state == nil {
		state = &quotaProviderState{}
		m.states[name] = state
	}
	return state
}

type quotaCacheEntry struct {
	cfgFingerprint string
	windows        []llm.QuotaWindow
	fetchedAt      time.Time
}

type quotaCall struct {
	cfgFingerprint string
	seq            uint64
	done           chan struct{}
	windows        []llm.QuotaWindow
	err            error
}

type quotaProviderState struct {
	mu     sync.Mutex
	seq    uint64
	flight *quotaCall
	cache  *quotaCacheEntry
}

func (s *quotaProviderState) get(
	ctx context.Context,
	cfgFingerprint string,
	force bool,
	now func() time.Time,
	fetch func(context.Context) ([]llm.QuotaWindow, error),
) ([]llm.QuotaWindow, error) {
	s.mu.Lock()
	requiredAfter := s.seq
	for {
		if !force && s.cache != nil && s.cache.cfgFingerprint == cfgFingerprint && now().Sub(s.cache.fetchedAt) < quotaCacheTTL {
			windows := slices.Clone(s.cache.windows)
			s.mu.Unlock()
			return windows, nil
		}
		if s.flight == nil {
			if err := ctx.Err(); err != nil {
				s.mu.Unlock()
				return nil, err
			}
			s.seq++
			call := &quotaCall{cfgFingerprint: cfgFingerprint, seq: s.seq, done: make(chan struct{})}
			s.flight = call
			s.mu.Unlock()

			fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), quotaFetchTimeout)
			windows, err := fetch(fetchCtx)
			cancel()

			s.mu.Lock()
			call.windows = slices.Clone(windows)
			call.err = err
			if err == nil {
				s.cache = &quotaCacheEntry{cfgFingerprint: cfgFingerprint, windows: slices.Clone(windows), fetchedAt: now()}
			}
			s.flight = nil
			close(call.done)
			s.mu.Unlock()
			if err != nil {
				return nil, err
			}
			return slices.Clone(windows), nil
		}

		call := s.flight
		s.mu.Unlock()
		select {
		case <-call.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}

		s.mu.Lock()
		switch {
		case call.cfgFingerprint != cfgFingerprint:
			continue
		case force && call.seq <= requiredAfter:
			continue
		case call.err != nil:
			s.mu.Unlock()
			return nil, call.err
		default:
			windows := slices.Clone(call.windows)
			s.mu.Unlock()
			return windows, nil
		}
	}
}

func (r *Runtime) ProviderQuotas(ctx context.Context, forceRefresh bool) ([]ProviderQuota, error) {
	cfg, gen := r.config.CurrentWithGeneration()
	providers, err := r.catalog.snapshot(cfg, gen)
	if err != nil {
		return nil, err
	}

	type quotaTarget struct {
		name           string
		baseURL        string
		secrets        []string
		cfgFingerprint string
		reporter       llm.QuotaReporter
	}
	var targets []quotaTarget
	for _, name := range slices.Sorted(maps.Keys(providers)) {
		reporter, ok := providers[name].(llm.QuotaReporter)
		if !ok {
			continue
		}
		pcfg := cfg.Providers[name]
		targets = append(targets, quotaTarget{
			name:           name,
			baseURL:        pcfg.BaseURL,
			secrets:        providerSecrets(pcfg),
			cfgFingerprint: providerConfigFingerprint(pcfg),
			reporter:       reporter,
		})
	}

	results := make([]ProviderQuota, len(targets))
	var wg sync.WaitGroup
	for i, target := range targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			now := func() time.Time { return r.quotas.now() }
			windows, err := r.quotas.state(target.name).get(ctx, target.cfgFingerprint, forceRefresh, now, func(fetchCtx context.Context) ([]llm.QuotaWindow, error) {
				quota, err := target.reporter.Quota(fetchCtx)
				if err != nil {
					return nil, err
				}
				return quota.Windows, nil
			})
			result := ProviderQuota{Provider: target.name}
			if err != nil {
				secrets := target.secrets
				if latest, _ := r.config.CurrentWithGeneration(); latest.Providers != nil {
					if pcfg, ok := latest.Providers[target.name]; ok {
						secrets = append(append([]string{}, secrets...), providerSecrets(pcfg)...)
					}
				}
				result.Error = quotaDTOError(err, target.baseURL, secrets...)
			} else {
				result.Windows = quotaWindowsDTO(windows)
			}
			results[i] = result
		}()
	}
	wg.Wait()
	return results, nil
}

func quotaWindowsDTO(windows []llm.QuotaWindow) []QuotaWindow {
	out := make([]QuotaWindow, 0, len(windows))
	for _, window := range windows {
		var resetsAt *time.Time
		if window.ResetsAt != nil {
			value := *window.ResetsAt
			resetsAt = &value
		}
		out = append(out, QuotaWindow{
			Key:      window.Key,
			Label:    window.Label,
			UsedPct:  window.UsedPct,
			Limited:  window.Limited,
			ResetsAt: resetsAt,
		})
	}
	return out
}

func quotaDTOError(err error, baseURL string, secrets ...string) *ProviderQuotaError {
	var quotaErr *llm.QuotaError
	if errors.As(err, &quotaErr) {
		return &ProviderQuotaError{
			Code:    quotaErr.Code,
			Message: redactSecretsText(sanitizeProviderError(quotaErr, baseURL), secrets...),
		}
	}
	return &ProviderQuotaError{
		Code:    llm.QuotaErrorUnavailable,
		Message: redactSecretsText(sanitizeProviderError(err, baseURL), secrets...),
	}
}
