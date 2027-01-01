import { useEffect, useId, useRef, useState } from 'react';
import { RefreshCw } from 'lucide-react';
import {
  INITIAL_OAUTH_FLOW_STATE,
  safeOAuthLink,
  type OAuthFlow,
  type OAuthFlowState,
} from '../state/settingsOAuth';
import { createOAuthFlowBinding } from '../state/settingsOAuthBinding';
import type { SettingsActions } from '../state/settingsDrafts';
import type { ProviderSettings, SettingsMutationFailure } from '../state/settingsTypes';
import { Notice } from './SettingsForm';

interface ProviderOAuthFieldProps {
  provider: ProviderSettings | null;
  actions: SettingsActions;
  revision: number;
  pending: boolean;
  stale: boolean;
  canMutate: boolean;
  dirty: boolean;
  onError: (failure: SettingsMutationFailure | null) => void;
}

export function ProviderOAuthField({
  provider,
  actions,
  revision,
  pending,
  stale,
  canMutate,
  dirty,
  onError,
}: ProviderOAuthFieldProps) {
  const [oauthState, setOAuthState] = useState<OAuthFlowState>(INITIAL_OAUTH_FLOW_STATE);
  const actionsRef = useRef(actions);
  actionsRef.current = actions;
  const onErrorRef = useRef(onError);
  onErrorRef.current = onError;
  const bindingRef = useRef<ReturnType<typeof createOAuthFlowBinding> | null>(null);
  const labelId = useId();
  const primaryRef = useRef<HTMLButtonElement | null>(null);
  const flowContainerRef = useRef<HTMLDivElement | null>(null);
  const linkRef = useRef<HTMLAnchorElement | null>(null);
  const firstOrgRef = useRef<HTMLButtonElement | null>(null);
  const savedProvider = provider && provider.auth_method === 'oauth' ? provider : null;
  const contextName = savedProvider?.name ?? null;
  const contextType = savedProvider?.type ?? null;
  const contextAuth = savedProvider?.auth_method ?? null;

  useEffect(() => {
    const binding = createOAuthFlowBinding({
      actions: {
        startProviderOAuth: (name) => actionsRef.current.startProviderOAuth(name),
        pollProviderOAuth: (name, loginId) => actionsRef.current.pollProviderOAuth(name, loginId),
        cancelProviderOAuth: (name, loginId) =>
          actionsRef.current.cancelProviderOAuth(name, loginId),
        selectProviderOAuthOrg: (name, loginId, orgId) =>
          actionsRef.current.selectProviderOAuthOrg(name, loginId, orgId),
        signOutProviderOAuth: (name, baseRevision) =>
          actionsRef.current.signOutProviderOAuth(name, baseRevision),
      },
      onChange: setOAuthState,
      onError: (failure) => onErrorRef.current(failure),
      now: () => Date.now(),
      setTimer: (callback, delayMs) => window.setTimeout(callback, delayMs),
      clearTimer: (handle) => window.clearTimeout(handle as number),
    });
    bindingRef.current = binding;
    return () => {
      if (bindingRef.current === binding) bindingRef.current = null;
      binding.dispose();
    };
  }, []);

  useEffect(() => {
    bindingRef.current?.bind(
      contextName && contextType && contextAuth
        ? { name: contextName, type: contextType, authMethod: contextAuth }
        : null,
    );
    setOAuthState(INITIAL_OAUTH_FLOW_STATE);
  }, [contextName, contextType, contextAuth]);

  const { flow, busy } = oauthState;
  const phase = flow.phase;
  const prevPhaseRef = useRef<OAuthFlow['phase']>(phase);
  useEffect(() => {
    const previous = prevPhaseRef.current;
    prevPhaseRef.current = phase;
    if (phase === 'waiting') {
      (linkRef.current ?? flowContainerRef.current)?.focus();
      return;
    }
    if (phase === 'choosing') {
      const firstOrg = firstOrgRef.current;
      if (firstOrg && !firstOrg.disabled) firstOrg.focus();
      else flowContainerRef.current?.focus();
      return;
    }
    const wasActive = previous === 'starting' || previous === 'waiting' || previous === 'choosing';
    const settled = phase === 'idle' || phase === 'expired';
    if (wasActive && settled) primaryRef.current?.focus();
  }, [phase]);

  const flowActive = phase === 'starting' || phase === 'waiting' || phase === 'choosing';
  const controlsDisabled = pending || busy || dirty || stale || !canMutate;
  const orgDisabled = pending || busy || stale || !canMutate;
  const startDisabled = controlsDisabled || flowActive;
  const signedIn = savedProvider?.oauth?.signed_in === true;
  const orgName = savedProvider?.oauth?.org_name;
  const orgId = savedProvider?.oauth?.org_id;
  const verificationLink = flow.phase === 'waiting' ? safeOAuthLink(flow.login) : null;

  const startSignIn = () => {
    if (startDisabled) return;
    bindingRef.current?.currentController()?.start();
  };

  const signOut = () => {
    if (!savedProvider || controlsDisabled || flowActive) return;
    void bindingRef.current?.currentController()?.signOut(revision);
  };

  const runCancel = () => {
    if (!savedProvider || pending || busy) return;
    void bindingRef.current?.currentController()?.cancel();
  };

  const runSelectOrg = (orgIdValue: string) => {
    if (!savedProvider || pending || stale || !canMutate || busy) return;
    void bindingRef.current?.currentController()?.selectOrg(orgIdValue);
  };

  return (
    <div className="settings-field" role="group" aria-labelledby={labelId}>
      <span id={labelId} className="settings-label">
        OpenCode account
      </span>
      <div className="settings-oauth">
        {!savedProvider ? (
          <div className="settings-oauth-state" aria-live="polite">
            Save this provider with OpenCode account authentication before signing in.
          </div>
        ) : (
          <>
            {signedIn ? (
              <>
                <div className="settings-oauth-status" role="status">
                  <span className="settings-oauth-dot" aria-hidden="true" />
                  <span>Signed in</span>
                  {orgName && <span className="settings-oauth-org">{orgName}</span>}
                  {orgId && <span className="settings-oauth-org-id">{orgId}</span>}
                </div>
                <div className="settings-oauth-actions">
                  <button
                    ref={primaryRef}
                    type="button"
                    className="settings-btn settings-btn-secondary"
                    disabled={controlsDisabled || flowActive}
                    onClick={signOut}
                  >
                    Sign out
                  </button>
                </div>
              </>
            ) : (
              <>
                <div className="settings-oauth-status" role="status">
                  Not signed in
                </div>
                <div className="settings-oauth-actions">
                  <button
                    ref={primaryRef}
                    type="button"
                    className="settings-btn settings-btn-primary"
                    disabled={startDisabled}
                    onClick={startSignIn}
                  >
                    Sign in with OpenCode
                  </button>
                </div>
              </>
            )}
            {dirty && !flowActive && (
              <div className="settings-help">
                {signedIn
                  ? 'Save or discard your changes before signing out.'
                  : 'Save or discard your changes before signing in.'}
              </div>
            )}
            {flow.phase === 'starting' && (
              <div className="settings-test-loading" role="status">
                <RefreshCw size={13} className="spin" />
                <span>Starting OpenCode sign-in…</span>
              </div>
            )}
            {flow.phase === 'expired' && (
              <Notice tone="warning">This sign-in code expired. Start a new sign-in.</Notice>
            )}
            {flow.phase === 'waiting' && (
              <div
                ref={flowContainerRef}
                className="settings-oauth-flow"
                tabIndex={-1}
                aria-live="polite"
              >
                {verificationLink ? (
                  <>
                    <p className="settings-oauth-step">Open this link and approve the sign-in:</p>
                    <a
                      ref={linkRef}
                      className="settings-oauth-link"
                      href={verificationLink}
                      target="_blank"
                      rel="noreferrer"
                    >
                      {verificationLink}
                    </a>
                  </>
                ) : (
                  <p className="settings-oauth-step">
                    Enter this code on the OpenCode sign-in page:
                  </p>
                )}
                <p className="settings-oauth-step">Sign-in code</p>
                <code className="settings-oauth-code">{flow.login.user_code}</code>
                <p className="settings-oauth-step">
                  Enter the code if asked. This page updates automatically after you approve access.
                </p>
                <div className="settings-oauth-actions">
                  <button
                    type="button"
                    className="settings-btn settings-btn-secondary"
                    disabled={pending || busy}
                    onClick={runCancel}
                  >
                    Cancel
                  </button>
                </div>
              </div>
            )}
            {flow.phase === 'choosing' && (
              <div
                ref={flowContainerRef}
                className="settings-oauth-flow"
                tabIndex={-1}
                aria-live="polite"
              >
                <p className="settings-oauth-step">Choose an organization:</p>
                <ul className="settings-oauth-orgs">
                  {flow.orgs.map((org, index) => (
                    <li key={org.id}>
                      <button
                        ref={index === 0 ? firstOrgRef : undefined}
                        type="button"
                        className="settings-oauth-org-btn"
                        disabled={orgDisabled}
                        onClick={() => runSelectOrg(org.id)}
                      >
                        <span>{org.name}</span>
                        <span className="settings-oauth-org-id">{org.id}</span>
                      </button>
                    </li>
                  ))}
                </ul>
                <div className="settings-oauth-actions">
                  <button
                    type="button"
                    className="settings-btn settings-btn-secondary"
                    disabled={pending || busy}
                    onClick={runCancel}
                  >
                    Cancel
                  </button>
                </div>
              </div>
            )}
          </>
        )}
      </div>
    </div>
  );
}
