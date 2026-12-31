import type { SettingsActions } from './settingsDrafts.ts';
import type {
  OAuthLoginStart,
  OAuthLoginStatus,
  OAuthOrg,
  OAuthView,
  ProviderAuthMethod,
  ProviderType,
  SettingsMutationFailure,
} from './types.ts';

export type OAuthFlow =
  | { phase: 'idle' }
  | { phase: 'starting' }
  | { phase: 'waiting'; login: OAuthLoginStart; deadline: number }
  | { phase: 'choosing'; login: OAuthLoginStart; deadline: number; orgs: OAuthOrg[] }
  | { phase: 'expired' };

export type OAuthWaitingFlow = Extract<OAuthFlow, { phase: 'waiting' }>;
export type OAuthChoosingFlow = Extract<OAuthFlow, { phase: 'choosing' }>;

export type OAuthPollStep =
  | { kind: 'wait'; flow: OAuthWaitingFlow; delayMs: number }
  | { kind: 'choose'; flow: OAuthChoosingFlow }
  | { kind: 'complete' }
  | { kind: 'expired'; flow: OAuthFlow };

export type OAuthFlowActions = Pick<
  SettingsActions,
  'startProviderOAuth' | 'pollProviderOAuth' | 'cancelProviderOAuth' | 'selectProviderOAuthOrg'
>;

export interface OAuthFlowContext {
  name: string;
  type: ProviderType;
  authMethod: ProviderAuthMethod;
}

export interface OAuthFlowControllerOptions {
  actions: OAuthFlowActions;
  onChange: (flow: OAuthFlow) => void;
  onError: (failure: SettingsMutationFailure | null) => void;
  now?: () => number;
  setTimer?: (callback: () => void, delayMs: number) => unknown;
  clearTimer?: (handle: unknown) => void;
}

export function oauthPollDelayMs(intervalSeconds: number): number {
  const seconds = Number.isFinite(intervalSeconds) ? intervalSeconds : 1;
  return Math.max(1, seconds) * 1000;
}

export function oauthLoginDeadline(login: OAuthLoginStart, nowMs: number): number {
  const seconds = Number.isFinite(login.expires_in) ? Math.max(0, login.expires_in) : 0;
  return nowMs + seconds * 1000;
}

export function isOAuthExpired(deadlineMs: number, nowMs: number): boolean {
  return nowMs >= deadlineMs;
}

export function oauthWaitingFlow(login: OAuthLoginStart, nowMs: number): OAuthWaitingFlow {
  return { phase: 'waiting', login, deadline: oauthLoginDeadline(login, nowMs) };
}

export function nextOAuthPollStep(
  flow: OAuthWaitingFlow,
  status: OAuthLoginStatus,
  nowMs: number,
): OAuthPollStep {
  if (status.status === 'complete') return { kind: 'complete' };
  if (isOAuthExpired(flow.deadline, nowMs)) return { kind: 'expired', flow: { phase: 'expired' } };
  if (status.status === 'choose_org') {
    return {
      kind: 'choose',
      flow: {
        phase: 'choosing',
        login: flow.login,
        deadline: flow.deadline,
        orgs: status.orgs,
      },
    };
  }
  return { kind: 'wait', flow, delayMs: oauthPollDelayMs(status.interval) };
}

export function safeOAuthLink(
  start: Pick<OAuthLoginStart, 'verification_uri_complete' | 'verification_uri'>,
): string | null {
  const raw = (start.verification_uri_complete || start.verification_uri || '').trim();
  if (!raw) return null;
  try {
    const parsed = new URL(raw);
    if (parsed.protocol !== 'https:' && parsed.protocol !== 'http:') return null;
    return raw;
  } catch {
    return null;
  }
}

export function oauthAccountSummary(oauth: OAuthView | undefined): string {
  if (!oauth?.signed_in) return 'Account: not signed in';
  const org =
    oauth.org_name && oauth.org_id
      ? `${oauth.org_name} (${oauth.org_id})`
      : oauth.org_name || oauth.org_id;
  return org ? `Account: signed in - ${org}` : 'Account: signed in';
}

export class OAuthFlowController {
  private readonly actions: OAuthFlowActions;
  private readonly onChange: (flow: OAuthFlow) => void;
  private readonly onError: (failure: SettingsMutationFailure | null) => void;
  private readonly now: () => number;
  private readonly setTimer: (callback: () => void, delayMs: number) => unknown;
  private readonly clearTimer: (handle: unknown) => void;
  private disposed = false;
  private contextKey: string | null = null;
  private providerName: string | null = null;
  private flow: OAuthFlow = { phase: 'idle' };
  private generation = 0;
  private activeLogin: { name: string; loginId: string } | null = null;
  private timer: unknown = null;
  private lastPollDelayMs = 1000;

  constructor(options: OAuthFlowControllerOptions) {
    this.actions = options.actions;
    this.onChange = options.onChange;
    this.onError = options.onError;
    this.now = options.now ?? (() => Date.now());
    this.setTimer = options.setTimer ?? ((callback, delayMs) => setTimeout(callback, delayMs));
    this.clearTimer =
      options.clearTimer ??
      ((handle) => clearTimeout(handle as ReturnType<typeof setTimeout>));
  }

  activate(): void {
    this.disposed = false;
  }

  dispose(): void {
    if (this.disposed) return;
    this.disposed = true;
    this.generation += 1;
    this.clearFlowTimer();
    const active = this.activeLogin;
    this.activeLogin = null;
    if (active) this.cancelQuietly(active.name, active.loginId);
  }

  setContext(context: OAuthFlowContext | null): void {
    const key = context
      ? `${context.type}\u0000${context.authMethod}\u0000${context.name}`
      : null;
    if (key === this.contextKey) return;
    this.contextKey = key;
    this.providerName = context?.name ?? null;
    this.generation += 1;
    this.clearFlowTimer();
    const active = this.activeLogin;
    this.activeLogin = null;
    if (active) this.cancelQuietly(active.name, active.loginId);
    if (!this.disposed && this.flow.phase !== 'idle') this.setState({ phase: 'idle' });
  }

  start(): void {
    if (this.disposed || this.providerName === null) return;
    if (this.flow.phase === 'starting' || this.flow.phase === 'waiting') return;
    if (this.flow.phase === 'choosing') return;
    const name = this.providerName;
    const generation = this.generation + 1;
    this.generation = generation;
    this.onError(null);
    this.setState({ phase: 'starting' });
    void Promise.resolve(this.actions.startProviderOAuth(name)).then((outcome) => {
      if (this.disposed || generation !== this.generation) {
        if (outcome.ok) this.cancelQuietly(name, outcome.login.login_id);
        return;
      }
      if (!outcome.ok) {
        this.setState({ phase: 'idle' });
        this.onError(outcome.failure);
        return;
      }
      this.activeLogin = { name, loginId: outcome.login.login_id };
      const waiting = oauthWaitingFlow(outcome.login, this.now());
      this.setState(waiting);
      this.schedulePoll(waiting, oauthPollDelayMs(outcome.login.interval));
    });
  }

  async cancel(): Promise<void> {
    const active = this.activeLogin;
    if (this.disposed || !active) return;
    const flow = this.flow;
    this.clearFlowTimer();
    const generation = this.generation + 1;
    this.generation = generation;
    const failure = await Promise.resolve(
      this.actions.cancelProviderOAuth(active.name, active.loginId),
    ).catch(() => ({ message: 'Failed to cancel OpenCode sign-in.' }));
    if (this.disposed || generation !== this.generation) return;
    if (failure) {
      this.onError(failure);
      if (flow.phase === 'waiting') this.schedulePoll(flow, this.lastPollDelayMs);
      else if (flow.phase === 'choosing') this.scheduleChoosingExpiry(flow, generation);
      return;
    }
    this.activeLogin = null;
    this.setState({ phase: 'idle' });
    this.onError(null);
  }

  async selectOrg(orgId: string): Promise<void> {
    const flow = this.flow;
    const active = this.activeLogin;
    if (this.disposed || flow.phase !== 'choosing' || !active) return;
    if (isOAuthExpired(flow.deadline, this.now())) {
      this.expire();
      return;
    }
    const generation = this.generation;
    this.onError(null);
    const outcome = await this.actions.selectProviderOAuthOrg(
      active.name,
      active.loginId,
      orgId,
    );
    if (this.disposed || generation !== this.generation) return;
    if (!outcome.ok) {
      this.onError(outcome.failure);
      return;
    }
    this.finishFlow();
  }

  private schedulePoll(waiting: OAuthWaitingFlow, delayMs: number): void {
    this.clearFlowTimer();
    this.lastPollDelayMs = delayMs;
    const remaining = Math.max(0, waiting.deadline - this.now());
    const generation = this.generation;
    this.timer = this.setTimer(
      () => this.poll(waiting, generation),
      Math.min(delayMs, remaining),
    );
  }

  private scheduleChoosingExpiry(flow: OAuthChoosingFlow, generation: number): void {
    this.clearFlowTimer();
    const remaining = Math.max(0, flow.deadline - this.now());
    this.timer = this.setTimer(() => {
      if (this.disposed || generation !== this.generation) return;
      this.expire();
    }, remaining);
  }

  private poll(waiting: OAuthWaitingFlow, generation: number): void {
    if (this.disposed || generation !== this.generation) return;
    const active = this.activeLogin;
    if (!active) return;
    if (isOAuthExpired(waiting.deadline, this.now())) {
      this.expire();
      return;
    }
    void Promise.resolve(this.actions.pollProviderOAuth(active.name, active.loginId)).then(
      (outcome) => {
        if (this.disposed || generation !== this.generation) return;
        if (!outcome.ok) {
          this.finishWithError(active, outcome.failure);
          return;
        }
        const step = nextOAuthPollStep(waiting, outcome.status, this.now());
        if (step.kind === 'complete') {
          this.finishFlow();
          return;
        }
        if (step.kind === 'expired') {
          this.expire();
          return;
        }
        if (step.kind === 'choose') {
          this.setState(step.flow);
          this.scheduleChoosingExpiry(step.flow, generation);
          return;
        }
        this.schedulePoll(step.flow, step.delayMs);
      },
    );
  }

  private finishWithError(
    active: { name: string; loginId: string },
    failure: SettingsMutationFailure,
  ): void {
    this.clearFlowTimer();
    this.generation += 1;
    this.activeLogin = null;
    this.setState({ phase: 'idle' });
    this.onError(failure);
    this.cancelQuietly(active.name, active.loginId);
  }

  private finishFlow(): void {
    this.clearFlowTimer();
    this.generation += 1;
    this.activeLogin = null;
    this.setState({ phase: 'idle' });
    this.onError(null);
  }

  private expire(): void {
    const active = this.activeLogin;
    this.clearFlowTimer();
    this.generation += 1;
    this.activeLogin = null;
    this.setState({ phase: 'expired' });
    this.onError(null);
    if (active) this.cancelQuietly(active.name, active.loginId);
  }

  private clearFlowTimer(): void {
    if (this.timer === null) return;
    this.clearTimer(this.timer);
    this.timer = null;
  }

  private cancelQuietly(name: string, loginId: string): void {
    const request = this.actions.cancelProviderOAuth(name, loginId);
    void Promise.resolve(request).catch(() => undefined);
  }

  private setState(next: OAuthFlow): void {
    this.flow = next;
    if (!this.disposed) this.onChange(next);
  }
}
