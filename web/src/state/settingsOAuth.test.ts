import test from 'node:test';
import assert from 'node:assert/strict';
import {
  OAuthFlowController,
  type OAuthFlow,
  type OAuthFlowControllerOptions,
  type OAuthFlowState,
} from './settingsOAuth.ts';
import { createOAuthFlowBinding } from './settingsOAuthBinding.ts';
import { oauthLogin, settingsSnapshot } from '../../test/settingsFixtures.ts';
import type {
  OAuthPollOutcome,
  OAuthStartOutcome,
  SettingsMutationFailure,
  SettingsMutationResult,
} from './settingsTypes.ts';

function phaseOf(state: OAuthFlowState): OAuthFlow['phase'] {
  return state.flow.phase;
}

const flush = () => new Promise<void>((resolve) => setTimeout(resolve, 0));

function timerHarness() {
  let nextId = 1;
  const entries = new Map<number, { callback: () => void; delayMs: number }>();
  return {
    setTimer: (callback: () => void, delayMs: number) => {
      const id = nextId++;
      entries.set(id, { callback, delayMs });
      return id;
    },
    clearTimer: (handle: unknown) => {
      entries.delete(handle as number);
    },
    fire: () => {
      const current = [...entries.values()];
      entries.clear();
      current.forEach((entry) => entry.callback());
    },
    size: () => entries.size,
    delays: () => [...entries.values()].map((entry) => entry.delayMs),
  };
}

function baseActions(
  overrides: Partial<OAuthFlowControllerOptions['actions']> = {},
): OAuthFlowControllerOptions['actions'] {
  return {
    startProviderOAuth: () => Promise.resolve<OAuthStartOutcome>({ ok: true, login: oauthLogin }),
    pollProviderOAuth: () =>
      Promise.resolve<OAuthPollOutcome>({ ok: true, status: { status: 'pending', interval: 5 } }),
    cancelProviderOAuth: () => Promise.resolve(null),
    selectProviderOAuthOrg: () => Promise.resolve<SettingsMutationResult>({ ok: true }),
    signOutProviderOAuth: () => Promise.resolve<SettingsMutationResult>({ ok: true }),
    ...overrides,
  };
}

function makeController(options: Partial<OAuthFlowControllerOptions> = {}) {
  const latest: { state: OAuthFlowState; error: SettingsMutationFailure | null } = {
    state: { flow: { phase: 'idle' }, busy: false },
    error: null,
  };
  const timers = timerHarness();
  const controller = new OAuthFlowController({
    actions: baseActions(),
    providerName: 'go',
    onChange: (state) => {
      latest.state = state;
    },
    onError: (failure) => {
      latest.error = failure;
    },
    now: () => 1000,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
    ...options,
  });
  return { controller, latest, timers };
}

test('device login polls with clamped intervals and finishes on completion', async () => {
  let pollOutcome: OAuthPollOutcome = { ok: true, status: { status: 'pending', interval: 0.5 } };
  const pollCalls: Array<[string, string]> = [];
  const { controller, latest, timers } = makeController({
    actions: baseActions({
      startProviderOAuth: () =>
        Promise.resolve<OAuthStartOutcome>({
          ok: true,
          login: { ...oauthLogin, interval: 0.5, expires_in: 60 },
        }),
      pollProviderOAuth: (name, loginId) => {
        pollCalls.push([name, loginId]);
        return Promise.resolve(pollOutcome);
      },
    }),
  });
  controller.start();
  assert.equal(phaseOf(latest.state), 'starting');
  await flush();
  assert.equal(phaseOf(latest.state), 'waiting');
  assert.deepEqual(timers.delays(), [1000]);
  timers.fire();
  await flush();
  assert.deepEqual(pollCalls, [['go', 'l1']]);
  assert.deepEqual(timers.delays(), [1000]);
  pollOutcome = { ok: true, status: { status: 'complete', snapshot: settingsSnapshot(2) } };
  timers.fire();
  await flush();
  assert.equal(phaseOf(latest.state), 'idle');
  assert.equal(latest.error, null);
  assert.equal(timers.size(), 0);
  controller.dispose();
});

test('device login clamps zero interval to one second', async () => {
  const { controller, latest, timers } = makeController({
    actions: baseActions({
      startProviderOAuth: () =>
        Promise.resolve<OAuthStartOutcome>({
          ok: true,
          login: { ...oauthLogin, interval: 0 },
        }),
    }),
  });
  controller.start();
  await flush();
  assert.equal(phaseOf(latest.state), 'waiting');
  assert.deepEqual(timers.delays(), [1000]);
  controller.dispose();
});

test('first poll delay is capped at the remaining login deadline', async () => {
  const { controller, latest, timers } = makeController({
    actions: baseActions({
      startProviderOAuth: () =>
        Promise.resolve<OAuthStartOutcome>({
          ok: true,
          login: { ...oauthLogin, interval: 5, expires_in: 2 },
        }),
    }),
  });
  controller.start();
  await flush();
  assert.equal(phaseOf(latest.state), 'waiting');
  assert.deepEqual(timers.delays(), [2000]);
  controller.dispose();
});

test('non-finite login expiry expires immediately and cancels the login', async () => {
  const cancelCalls: Array<[string, string]> = [];
  const { controller, latest, timers } = makeController({
    actions: baseActions({
      startProviderOAuth: () =>
        Promise.resolve<OAuthStartOutcome>({
          ok: true,
          login: { ...oauthLogin, expires_in: Number.NaN },
        }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
    }),
  });
  controller.start();
  await flush();
  assert.deepEqual(timers.delays(), [0]);
  timers.fire();
  await flush();
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
  assert.equal(phaseOf(latest.state), 'expired');
  controller.dispose();
});

test('flow expiration at the deadline cancels the active login', async () => {
  let now = 1000;
  const cancelCalls: Array<[string, string]> = [];
  const { controller, latest, timers } = makeController({
    actions: baseActions({
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
    }),
    now: () => now,
  });
  controller.start();
  await flush();
  now = 61000;
  timers.fire();
  await flush();
  assert.equal(phaseOf(latest.state), 'expired');
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
  assert.equal(latest.error, null);
  assert.equal(timers.size(), 0);
  controller.dispose();
});

test('dispose cancels an active login and ignores stale poll responses', async () => {
  let pollResolve!: (outcome: OAuthPollOutcome) => void;
  const cancelCalls: Array<[string, string]> = [];
  const { controller, latest, timers } = makeController({
    actions: baseActions({
      pollProviderOAuth: () =>
        new Promise<OAuthPollOutcome>((resolve) => {
          pollResolve = resolve;
        }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
    }),
  });
  controller.start();
  await flush();
  timers.fire();
  controller.dispose();
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
  const frozenState = latest.state;
  pollResolve({ ok: true, status: { status: 'pending', interval: 1 } });
  await flush();
  assert.deepEqual(latest.state, frozenState);
  assert.equal(timers.size(), 0);
});

test('dispose cancels a login that starts after disposal', async () => {
  let startResolve!: (outcome: OAuthStartOutcome) => void;
  const cancelCalls: Array<[string, string]> = [];
  const { controller, latest, timers } = makeController({
    actions: baseActions({
      startProviderOAuth: () =>
        new Promise<OAuthStartOutcome>((resolve) => {
          startResolve = resolve;
        }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
    }),
  });
  controller.start();
  assert.equal(phaseOf(latest.state), 'starting');
  controller.dispose();
  startResolve({ ok: true, login: oauthLogin });
  await flush();
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
  assert.notEqual(phaseOf(latest.state), 'waiting');
  assert.equal(timers.size(), 0);
});

test('cancel waits for the API, keeps the flow on failure, retries, and reports errors', async () => {
  let cancelResolve!: (failure: SettingsMutationFailure | null) => void;
  const cancelCalls: Array<[string, string]> = [];
  const { controller, latest, timers } = makeController({
    actions: baseActions({
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return new Promise<SettingsMutationFailure | null>((resolve) => {
          cancelResolve = resolve;
        });
      },
    }),
  });
  controller.start();
  await flush();
  const firstCancel = controller.cancel();
  assert.equal(latest.state.busy, true);
  cancelResolve({ code: 'in_use', message: 'provider is busy' });
  await firstCancel;
  assert.deepEqual(latest.error, { code: 'in_use', message: 'provider is busy' });
  assert.equal(phaseOf(latest.state), 'waiting');
  assert.equal(latest.state.busy, false);
  assert.equal(timers.size(), 1);
  const secondCancel = controller.cancel();
  cancelResolve(null);
  await secondCancel;
  assert.equal(phaseOf(latest.state), 'idle');
  assert.equal(latest.error, null);
  assert.equal(cancelCalls.length, 2);
  assert.equal(timers.size(), 0);
  controller.dispose();
  assert.equal(cancelCalls.length, 2);
});

test('organization selection preserves order, retries after failure, and succeeds', async () => {
  let attempts = 0;
  const selectCalls: Array<[string, string, string]> = [];
  const cancelCalls: Array<[string, string]> = [];
  const orgFlow = makeController({
    actions: baseActions({
      pollProviderOAuth: () =>
        Promise.resolve<OAuthPollOutcome>({
          ok: true,
          status: {
            status: 'choose_org',
            orgs: [
              { id: 'org-2', name: 'Org Two' },
              { id: 'org-1', name: 'Org One' },
            ],
          },
        }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
      selectProviderOAuthOrg: (name, loginId, orgId) => {
        selectCalls.push([name, loginId, orgId]);
        attempts += 1;
        if (attempts === 1) {
          return Promise.resolve<SettingsMutationResult>({
            ok: false,
            failure: { message: 'org rejected' },
          });
        }
        return Promise.resolve<SettingsMutationResult>({ ok: true });
      },
    }),
  });
  orgFlow.controller.start();
  await flush();
  orgFlow.timers.fire();
  await flush();
  const choosing = orgFlow.latest.state.flow;
  assert.equal(choosing.phase, 'choosing');
  if (choosing.phase === 'choosing') {
    assert.deepEqual(choosing.orgs.map((org) => org.id), ['org-2', 'org-1']);
  }
  await orgFlow.controller.selectOrg('org-2');
  assert.deepEqual(orgFlow.latest.error, { message: 'org rejected' });
  assert.equal(phaseOf(orgFlow.latest.state), 'choosing');
  assert.equal(orgFlow.latest.state.busy, false);
  assert.equal(orgFlow.timers.size(), 1);
  await orgFlow.controller.selectOrg('org-1');
  assert.deepEqual(selectCalls, [
    ['go', 'l1', 'org-2'],
    ['go', 'l1', 'org-1'],
  ]);
  assert.equal(phaseOf(orgFlow.latest.state), 'idle');
  assert.equal(orgFlow.latest.error, null);
  assert.equal(orgFlow.timers.size(), 0);
  orgFlow.controller.dispose();
  assert.deepEqual(cancelCalls, []);
});

test('organization selection expiry discards an in-flight result', async () => {
  let selectResolve!: (outcome: SettingsMutationResult) => void;
  const expiryCancelCalls: Array<[string, string]> = [];
  const expiring = makeController({
    actions: baseActions({
      pollProviderOAuth: () =>
        Promise.resolve<OAuthPollOutcome>({
          ok: true,
          status: { status: 'choose_org', orgs: [{ id: 'org-1', name: 'Org One' }] },
        }),
      cancelProviderOAuth: (name, loginId) => {
        expiryCancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
      selectProviderOAuthOrg: () =>
        new Promise<SettingsMutationResult>((resolve) => {
          selectResolve = resolve;
        }),
    }),
    now: () => 1000,
  });
  expiring.controller.start();
  await flush();
  expiring.timers.fire();
  await flush();
  const selection = expiring.controller.selectOrg('org-1');
  assert.equal(expiring.latest.state.busy, true);
  expiring.timers.fire();
  assert.equal(phaseOf(expiring.latest.state), 'expired');
  assert.deepEqual(expiryCancelCalls, [['go', 'l1']]);
  selectResolve({ ok: true });
  await selection;
  assert.equal(phaseOf(expiring.latest.state), 'expired');
  assert.equal(expiring.latest.state.busy, false);
  assert.equal(expiring.timers.size(), 0);
  expiring.controller.dispose();
  assert.deepEqual(expiryCancelCalls, [['go', 'l1']]);
});

test('cancel failure while choosing reschedules expiry', async () => {
  let cancelResolve!: (failure: SettingsMutationFailure | null) => void;
  const cancelCalls: Array<[string, string]> = [];
  let now = 1000;
  const choosing = makeController({
    actions: baseActions({
      pollProviderOAuth: () =>
        Promise.resolve<OAuthPollOutcome>({
          ok: true,
          status: { status: 'choose_org', orgs: [{ id: 'org-1', name: 'Org One' }] },
        }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return new Promise<SettingsMutationFailure | null>((resolve) => {
          cancelResolve = resolve;
        });
      },
    }),
    now: () => now,
  });
  choosing.controller.start();
  await flush();
  choosing.timers.fire();
  await flush();
  assert.equal(phaseOf(choosing.latest.state), 'choosing');
  assert.equal(choosing.timers.size(), 1);
  const canceling = choosing.controller.cancel();
  assert.equal(choosing.timers.size(), 0);
  cancelResolve({ code: 'in_use', message: 'provider is busy' });
  await canceling;
  assert.deepEqual(choosing.latest.error, {
    code: 'in_use',
    message: 'provider is busy',
  });
  assert.equal(phaseOf(choosing.latest.state), 'choosing');
  assert.equal(choosing.timers.size(), 1);
  now = 61000;
  choosing.timers.fire();
  assert.equal(phaseOf(choosing.latest.state), 'expired');
  assert.equal(cancelCalls.length, 2);
  choosing.controller.dispose();
  assert.equal(cancelCalls.length, 2);
});

test('sign-out owns busy state and reports success or failure', async () => {
  const signOutCalls: Array<[string, number]> = [];
  let signOutOutcome: SettingsMutationResult = { ok: true };
  const signingOut = makeController({
    actions: baseActions({
      signOutProviderOAuth: (name, revision) => {
        signOutCalls.push([name, revision]);
        return Promise.resolve(signOutOutcome);
      },
    }),
  });
  await signingOut.controller.signOut(7);
  assert.deepEqual(signOutCalls, [['go', 7]]);
  assert.equal(signingOut.latest.state.busy, false);
  assert.equal(signingOut.latest.error, null);
  signOutOutcome = { ok: false, failure: { message: 'sign out failed', code: 'auth_failed' } };
  await signingOut.controller.signOut(8);
  assert.deepEqual(signOutCalls, [
    ['go', 7],
    ['go', 8],
  ]);
  assert.deepEqual(signingOut.latest.error, {
    message: 'sign out failed',
    code: 'auth_failed',
  });
  assert.equal(signingOut.latest.state.busy, false);
  signingOut.controller.dispose();
});

test('dispose ignores a late sign-out result', async () => {
  let signOutResolve!: (outcome: SettingsMutationResult) => void;
  const disposedSignOut = makeController({
    actions: baseActions({
      signOutProviderOAuth: () =>
        new Promise<SettingsMutationResult>((resolve) => {
          signOutResolve = resolve;
        }),
    }),
  });
  const pendingSignOut = disposedSignOut.controller.signOut(9);
  assert.equal(disposedSignOut.latest.state.busy, true);
  const busyState = disposedSignOut.latest.state;
  disposedSignOut.controller.dispose();
  signOutResolve({ ok: false, failure: { message: 'late failure' } });
  await pendingSignOut;
  assert.deepEqual(disposedSignOut.latest.state, busyState);
  assert.equal(disposedSignOut.latest.error, null);
});

test('binding keeps one flow per context and replaces it on context change', async () => {
  const cancelCalls: Array<[string, string]> = [];
  const starts: string[] = [];
  let state: OAuthFlowState = { flow: { phase: 'idle' }, busy: false };
  const timers = timerHarness();
  const binding = createOAuthFlowBinding({
    actions: baseActions({
      startProviderOAuth: (name) => {
        starts.push(name);
        return Promise.resolve<OAuthStartOutcome>({
          ok: true,
          login: { ...oauthLogin, login_id: name },
        });
      },
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
    }),
    onChange: (next) => {
      state = next;
    },
    onError: () => undefined,
    now: () => 1000,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
  });
  const goContext = { name: 'go', type: 'opencode-go' as const, authMethod: 'oauth' as const };
  const otherContext = { name: 'other', type: 'opencode-go' as const, authMethod: 'oauth' as const };
  const first = binding.bind(goContext);
  first.start();
  await flush();
  assert.equal(phaseOf(state), 'waiting');
  assert.deepEqual(starts, ['go']);
  assert.equal(timers.size(), 1);

  binding.bind(goContext).start();
  await flush();
  assert.deepEqual(starts, ['go']);
  assert.deepEqual(cancelCalls, []);
  assert.equal(phaseOf(state), 'waiting');
  assert.equal(timers.size(), 1);

  const second = binding.bind(otherContext);
  assert.deepEqual(cancelCalls, [['go', 'go']]);
  assert.equal(timers.size(), 0);
  first.start();
  await flush();
  assert.deepEqual(starts, ['go']);
  second.start();
  await flush();
  assert.deepEqual(starts, ['go', 'other']);
  assert.equal(phaseOf(state), 'waiting');
  assert.equal(timers.size(), 1);

  binding.dispose();
  assert.deepEqual(cancelCalls, [
    ['go', 'go'],
    ['other', 'other'],
  ]);
  assert.equal(timers.size(), 0);
  assert.throws(() => binding.bind(goContext), /disposed/);
});

test('binding context change cancels the active login and drops stale poll callbacks', async () => {
  let pollResolve!: (outcome: OAuthPollOutcome) => void;
  const cancelCalls: Array<[string, string]> = [];
  let state: OAuthFlowState = { flow: { phase: 'idle' }, busy: false };
  const timers = timerHarness();
  const binding = createOAuthFlowBinding({
    actions: baseActions({
      pollProviderOAuth: () =>
        new Promise<OAuthPollOutcome>((resolve) => {
          pollResolve = resolve;
        }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
    }),
    onChange: (next) => {
      state = next;
    },
    onError: () => undefined,
    now: () => 1000,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
  });
  const oldController = binding.bind({
    name: 'go',
    type: 'opencode-go',
    authMethod: 'oauth',
  });
  oldController.start();
  await flush();
  timers.fire();
  const otherContext = { name: 'other', type: 'opencode-go' as const, authMethod: 'oauth' as const };
  const newController = binding.bind(otherContext);
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
  assert.equal(timers.size(), 0);
  newController.start();
  await flush();
  assert.equal(phaseOf(state), 'waiting');
  assert.equal(timers.size(), 1);
  const waitingState = state;
  pollResolve({ ok: true, status: { status: 'complete', snapshot: settingsSnapshot(2) } });
  await flush();
  assert.deepEqual(state, waitingState);
  assert.equal(timers.size(), 1);
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
  binding.dispose();
  assert.deepEqual(cancelCalls, [
    ['go', 'l1'],
    ['other', 'l1'],
  ]);
  assert.equal(timers.size(), 0);
});

test('binding dispose cancels the active login and ignores late callbacks', async () => {
  let pollResolve!: (outcome: OAuthPollOutcome) => void;
  const cancelCalls: Array<[string, string]> = [];
  let state: OAuthFlowState = { flow: { phase: 'idle' }, busy: false };
  const timers = timerHarness();
  const binding = createOAuthFlowBinding({
    actions: baseActions({
      pollProviderOAuth: () =>
        new Promise<OAuthPollOutcome>((resolve) => {
          pollResolve = resolve;
        }),
      cancelProviderOAuth: (name, loginId) => {
        cancelCalls.push([name, loginId]);
        return Promise.resolve(null);
      },
    }),
    onChange: (next) => {
      state = next;
    },
    onError: () => undefined,
    now: () => 1000,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
  });
  binding
    .bind({ name: 'go', type: 'opencode-go', authMethod: 'oauth' })
    .start();
  await flush();
  timers.fire();
  binding.dispose();
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
  assert.equal(phaseOf(state), 'waiting');
  pollResolve({ ok: true, status: { status: 'pending', interval: 1 } });
  await flush();
  assert.equal(phaseOf(state), 'waiting');
  assert.equal(timers.size(), 0);
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
});
