package runtime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"goru/internal/llm"
	"goru/internal/store"
)

const defaultOAuthPollInterval = 5

type oauthLogin struct {
	id          string
	provider    string
	deviceCode  string
	expiresAt   time.Time
	interval    int
	nextPoll    time.Time
	busy        bool
	token       *llm.OpenCodeAuthToken
	orgs        []OAuthOrg
	orgsFetched bool
}

func errSettingsAuthFailed(message string) *SettingsError {
	return &SettingsError{Code: SettingsCodeAuthFailed, Message: message}
}

func newOAuthLoginID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate login id: %w", err)
	}
	return hex.EncodeToString(raw[:]), nil
}

func (l *oauthLogin) intervalDuration() time.Duration {
	interval := l.interval
	if interval <= 0 {
		interval = defaultOAuthPollInterval
	}
	return time.Duration(interval) * time.Second
}

func (r *Runtime) pruneExpiredLoginsLocked(now time.Time) {
	for id, login := range r.logins {
		if !login.expiresAt.After(now) {
			delete(r.logins, id)
		}
	}
}

func (r *Runtime) deleteProviderLoginsLocked(name string) {
	for id, login := range r.logins {
		if login.provider == name {
			delete(r.logins, id)
		}
	}
}

func (r *Runtime) bumpOAuthEpochLocked(name string) {
	r.oauthEpoch[name]++
}

func (r *Runtime) cancelProviderLogins(name string) {
	r.oauthMu.Lock()
	defer r.oauthMu.Unlock()
	r.pruneExpiredLoginsLocked(r.currentTime())
	r.deleteProviderLoginsLocked(name)
	r.bumpOAuthEpochLocked(name)
}

func (r *Runtime) pollLoginActiveLocked(login *oauthLogin, now time.Time) bool {
	if r.logins[login.id] != login {
		return false
	}
	if !login.expiresAt.After(now) {
		delete(r.logins, login.id)
		return false
	}
	return true
}

func loginSecrets(login *oauthLogin) []string {
	secrets := make([]string, 0, 3)
	if login.deviceCode != "" {
		secrets = append(secrets, login.deviceCode)
	}
	if login.token != nil {
		if login.token.AccessToken != "" {
			secrets = append(secrets, login.token.AccessToken)
		}
		if login.token.RefreshToken != "" {
			secrets = append(secrets, login.token.RefreshToken)
		}
	}
	return secrets
}

func oauthUpstreamFailure(prefix string, err error, secrets ...string) string {
	if errors.Is(err, llm.ErrOAuthRateLimited) {
		return "OpenCode sign-in is rate limited; try again shortly"
	}
	return llm.RedactSecrets(fmt.Sprintf("%s: %v", prefix, err), secrets...)
}

func (r *Runtime) StartProviderOAuth(ctx context.Context, name string) (OAuthLoginStart, error) {
	cfg, _ := r.config.CurrentWithGeneration()
	pcfg, ok := cfg.Providers[name]
	if !ok {
		return OAuthLoginStart{}, errSettingsNotFound(fmt.Sprintf("provider %q not found", name))
	}
	if pcfg.Type != store.ProviderTypeOpenCodeGo || effectiveAuthMethod(pcfg.AuthMethod) != store.ProviderAuthMethodOAuth {
		return OAuthLoginStart{}, errSettingsValidation("auth_method", fmt.Sprintf("provider %q must use type %q and auth_method %q", name, store.ProviderTypeOpenCodeGo, store.ProviderAuthMethodOAuth))
	}
	if r.AnyRunning() {
		return OAuthLoginStart{}, &SettingsError{Code: SettingsCodeInUse, Message: settingsRunningMessage}
	}
	r.oauthMu.Lock()
	r.pruneExpiredLoginsLocked(r.currentTime())
	epoch := r.oauthEpoch[name]
	r.oauthMu.Unlock()
	device, err := r.auth.StartDeviceLogin(ctx)
	if err != nil {
		message := oauthUpstreamFailure("OpenCode sign-in could not be started", err, providerSecrets(pcfg)...)
		return OAuthLoginStart{}, errSettingsAuthFailed(message)
	}
	if device.ExpiresIn <= 0 {
		return OAuthLoginStart{}, errSettingsAuthFailed("OpenCode sign-in response is missing expires_in")
	}
	interval := device.Interval
	if interval <= 0 {
		interval = defaultOAuthPollInterval
	}
	loginID, err := newOAuthLoginID()
	if err != nil {
		return OAuthLoginStart{}, errSettingsAuthFailed("OpenCode sign-in could not be started")
	}
	r.oauthMu.Lock()
	current, _ := r.config.CurrentWithGeneration()
	currentProvider, exists := current.Providers[name]
	if !exists {
		r.oauthMu.Unlock()
		return OAuthLoginStart{}, errSettingsNotFound(fmt.Sprintf("provider %q not found", name))
	}
	if currentProvider.Type != store.ProviderTypeOpenCodeGo || effectiveAuthMethod(currentProvider.AuthMethod) != store.ProviderAuthMethodOAuth {
		r.oauthMu.Unlock()
		return OAuthLoginStart{}, errSettingsValidation("auth_method", fmt.Sprintf("provider %q must use type %q and auth_method %q", name, store.ProviderTypeOpenCodeGo, store.ProviderAuthMethodOAuth))
	}
	if r.oauthEpoch[name] != epoch {
		r.oauthMu.Unlock()
		return OAuthLoginStart{}, errSettingsAuthFailed("OpenCode sign-in was canceled")
	}
	if r.AnyRunning() {
		r.oauthMu.Unlock()
		return OAuthLoginStart{}, &SettingsError{Code: SettingsCodeInUse, Message: settingsRunningMessage}
	}
	now := r.currentTime()
	r.pruneExpiredLoginsLocked(now)
	r.deleteProviderLoginsLocked(name)
	login := &oauthLogin{
		id:         loginID,
		provider:   name,
		deviceCode: device.DeviceCode,
		expiresAt:  now.Add(time.Duration(device.ExpiresIn) * time.Second),
		interval:   interval,
	}
	r.logins[loginID] = login
	r.oauthMu.Unlock()
	return OAuthLoginStart{
		LoginID:                 loginID,
		UserCode:                device.UserCode,
		VerificationURI:         device.VerificationURI,
		VerificationURIComplete: device.VerificationURIComplete,
		ExpiresIn:               device.ExpiresIn,
		Interval:                interval,
	}, nil
}

func (r *Runtime) PollProviderOAuth(ctx context.Context, name, loginID string) (OAuthLoginStatus, error) {
	for {
		now := r.currentTime()
		r.oauthMu.Lock()
		r.pruneExpiredLoginsLocked(now)
		login, ok := r.logins[loginID]
		if !ok || login.provider != name {
			r.oauthMu.Unlock()
			return OAuthLoginStatus{}, errSettingsNotFound("OpenCode sign-in session not found")
		}
		if !login.expiresAt.After(now) {
			delete(r.logins, loginID)
			r.oauthMu.Unlock()
			return OAuthLoginStatus{}, errSettingsNotFound("OpenCode sign-in session not found")
		}
		if login.token == nil {
			if login.busy || login.nextPoll.After(now) {
				status := OAuthLoginStatus{Status: "pending", Interval: login.interval}
				r.oauthMu.Unlock()
				return status, nil
			}
			login.busy = true
			deviceCode := login.deviceCode
			r.oauthMu.Unlock()

			result, err := r.auth.PollDeviceToken(ctx, deviceCode)
			after := r.currentTime()
			r.oauthMu.Lock()
			if !r.pollLoginActiveLocked(login, after) {
				r.oauthMu.Unlock()
				return OAuthLoginStatus{}, errSettingsNotFound("OpenCode sign-in session not found")
			}
			login.busy = false
			if err != nil {
				switch {
				case errors.Is(err, llm.ErrOAuthAccessDenied):
					delete(r.logins, loginID)
					r.oauthMu.Unlock()
					return OAuthLoginStatus{}, errSettingsValidation("oauth", "OpenCode sign-in was denied")
				case errors.Is(err, llm.ErrOAuthExpired):
					delete(r.logins, loginID)
					r.oauthMu.Unlock()
					return OAuthLoginStatus{}, errSettingsValidation("oauth", "OpenCode sign-in expired; start sign-in again")
				default:
					login.nextPoll = after.Add(login.intervalDuration())
					message := oauthUpstreamFailure("OpenCode sign-in failed", err, loginSecrets(login)...)
					r.oauthMu.Unlock()
					return OAuthLoginStatus{}, errSettingsAuthFailed(message)
				}
			}
			if result.Pending {
				login.nextPoll = after.Add(login.intervalDuration())
				status := OAuthLoginStatus{Status: "pending", Interval: login.interval}
				r.oauthMu.Unlock()
				return status, nil
			}
			if result.SlowDown {
				login.interval += 5
				if login.interval > 30 {
					login.interval = 30
				}
				login.nextPoll = after.Add(login.intervalDuration())
				status := OAuthLoginStatus{Status: "pending", Interval: login.interval}
				r.oauthMu.Unlock()
				return status, nil
			}
			token := result.Token
			if strings.TrimSpace(token.AccessToken) == "" || strings.TrimSpace(token.RefreshToken) == "" || token.ExpiresIn <= 0 {
				login.nextPoll = after.Add(login.intervalDuration())
				r.oauthMu.Unlock()
				return OAuthLoginStatus{}, errSettingsAuthFailed("OpenCode sign-in did not return complete credentials")
			}
			login.token = &token
			login.expiresAt = after.Add(time.Duration(token.ExpiresIn) * time.Second)
			login.nextPoll = time.Time{}
			r.oauthMu.Unlock()
			continue
		}
		if r.AnyRunning() {
			status := OAuthLoginStatus{Status: "pending", Interval: login.interval}
			r.oauthMu.Unlock()
			return status, nil
		}
		if !login.orgsFetched {
			if login.busy || login.nextPoll.After(now) {
				status := OAuthLoginStatus{Status: "pending", Interval: login.interval}
				r.oauthMu.Unlock()
				return status, nil
			}
			login.busy = true
			accessToken := login.token.AccessToken
			r.oauthMu.Unlock()

			orgs, err := r.auth.ListOrgs(ctx, accessToken)
			after := r.currentTime()
			r.oauthMu.Lock()
			if !r.pollLoginActiveLocked(login, after) {
				r.oauthMu.Unlock()
				return OAuthLoginStatus{}, errSettingsNotFound("OpenCode sign-in session not found")
			}
			login.busy = false
			if err != nil {
				login.nextPoll = after.Add(login.intervalDuration())
				message := oauthUpstreamFailure("OpenCode sign-in failed", err, loginSecrets(login)...)
				r.oauthMu.Unlock()
				return OAuthLoginStatus{}, errSettingsAuthFailed(message)
			}
			filtered := make([]OAuthOrg, 0, len(orgs))
			for _, org := range orgs {
				if org.Blocked {
					continue
				}
				id := strings.TrimSpace(org.ID)
				if id == "" {
					continue
				}
				filtered = append(filtered, OAuthOrg{ID: id, Name: strings.TrimSpace(org.Name)})
			}
			login.orgs = filtered
			login.orgsFetched = true
			r.oauthMu.Unlock()
			continue
		}
		if len(login.orgs) == 0 {
			delete(r.logins, loginID)
			r.oauthMu.Unlock()
			return OAuthLoginStatus{}, errSettingsValidation("oauth", "No available OpenCode workspace was found for this account")
		}
		if len(login.orgs) > 1 {
			orgs := slices.Clone(login.orgs)
			r.oauthMu.Unlock()
			return OAuthLoginStatus{Status: "choose_org", Orgs: orgs}, nil
		}
		snapshot, err := r.persistOAuthCredential(name, *login.token, login.orgs[0])
		if err != nil {
			delete(r.logins, loginID)
			r.oauthMu.Unlock()
			return OAuthLoginStatus{}, err
		}
		delete(r.logins, loginID)
		r.oauthMu.Unlock()
		return OAuthLoginStatus{Status: "complete", Snapshot: &snapshot}, nil
	}
}

func (r *Runtime) SelectProviderOAuthOrg(_ context.Context, name, loginID, orgID string) (SettingsSnapshot, error) {
	r.oauthMu.Lock()
	defer r.oauthMu.Unlock()
	now := r.currentTime()
	r.pruneExpiredLoginsLocked(now)
	login, ok := r.logins[loginID]
	if !ok || login.provider != name {
		return SettingsSnapshot{}, errSettingsNotFound("OpenCode sign-in session not found")
	}
	if !login.expiresAt.After(now) {
		delete(r.logins, loginID)
		return SettingsSnapshot{}, errSettingsNotFound("OpenCode sign-in session not found")
	}
	if login.token == nil || !login.orgsFetched || len(login.orgs) <= 1 {
		return SettingsSnapshot{}, errSettingsValidation("oauth", "OpenCode sign-in is not waiting for workspace selection")
	}
	trimmedOrgID := strings.TrimSpace(orgID)
	var chosen *OAuthOrg
	for i := range login.orgs {
		if login.orgs[i].ID == trimmedOrgID {
			chosen = &login.orgs[i]
			break
		}
	}
	if chosen == nil {
		return SettingsSnapshot{}, errSettingsValidation("org_id", "workspace is not available for this OpenCode account")
	}
	if r.AnyRunning() {
		return SettingsSnapshot{}, &SettingsError{Code: SettingsCodeInUse, Message: settingsRunningMessage}
	}
	snapshot, err := r.persistOAuthCredential(name, *login.token, *chosen)
	if err != nil {
		delete(r.logins, loginID)
		return SettingsSnapshot{}, err
	}
	delete(r.logins, loginID)
	return snapshot, nil
}

func (r *Runtime) persistOAuthCredential(name string, token llm.OpenCodeAuthToken, org OAuthOrg) (SettingsSnapshot, error) {
	expiresAt := r.currentTime().UTC().Add(time.Duration(token.ExpiresIn) * time.Second)
	updated, revision, err := r.config.UpdateLatest(func(cfg *store.Config) error {
		p, ok := cfg.Providers[name]
		if !ok {
			return errSettingsNotFound(fmt.Sprintf("provider %q not found", name))
		}
		if effectiveAuthMethod(p.AuthMethod) != store.ProviderAuthMethodOAuth {
			return errSettingsValidation("auth_method", fmt.Sprintf("provider %q no longer uses OpenCode account authentication", name))
		}
		p.APIKey = ""
		p.OAuth = &store.OAuthCredential{
			AccessToken:  token.AccessToken,
			RefreshToken: token.RefreshToken,
			ExpiresAt:    expiresAt,
			OrgID:        org.ID,
			OrgName:      org.Name,
		}
		cfg.Providers[name] = p
		return nil
	})
	if err != nil {
		var settingsErr *SettingsError
		if errors.As(err, &settingsErr) {
			return SettingsSnapshot{}, settingsErr
		}
		return SettingsSnapshot{}, settingsErrorFromField(err)
	}
	return r.settingsSnapshot(updated, revision), nil
}

func (r *Runtime) CancelProviderOAuth(_ context.Context, name, loginID string) error {
	r.oauthMu.Lock()
	defer r.oauthMu.Unlock()
	r.pruneExpiredLoginsLocked(r.currentTime())
	login, ok := r.logins[loginID]
	if ok && login.provider == name {
		delete(r.logins, loginID)
	}
	return nil
}

func (r *Runtime) SignOutProviderOAuth(_ context.Context, name string, baseRevision uint64) (SettingsSnapshot, error) {
	r.oauthMu.Lock()
	defer r.oauthMu.Unlock()
	r.pruneExpiredLoginsLocked(r.currentTime())
	snapshot, err := r.mutateSettingsRevision(baseRevision, func(cfg *store.Config) error {
		p, ok := cfg.Providers[name]
		if !ok {
			return errSettingsNotFound(fmt.Sprintf("provider %q not found", name))
		}
		if effectiveAuthMethod(p.AuthMethod) != store.ProviderAuthMethodOAuth {
			return errSettingsValidation("auth_method", fmt.Sprintf("provider %q does not use auth_method oauth", name))
		}
		p.OAuth = nil
		p.APIKey = ""
		cfg.Providers[name] = p
		return nil
	})
	if err == nil {
		r.deleteProviderLoginsLocked(name)
		r.bumpOAuthEpochLocked(name)
	}
	return snapshot, err
}
