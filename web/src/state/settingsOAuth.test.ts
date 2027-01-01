import test from 'node:test';
import assert from 'node:assert/strict';
import {
  OAuthFlowController,
  type OAuthFlowControllerOptions,
  type OAuthFlowState,
} from './settingsOAuth.ts';
import { createOAuthFlowBinding } from './settingsOAuthBinding.ts';
import { oauthLogin, settingsSnapshot } from './settingsFixtures.ts';
import type {
  OAuthPollOutcome,
  OAuthStartOutcome,
  SettingsMutationFailure,
  SettingsMutationResult,
} from './settingsTypes.ts';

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
  const states: OAuthFlowState[] = [];
  const errors: Array<SettingsMutationFailure | null> = [];
  const timers = timerHarness();
  const controller = new OAuthFlowController({
    actions: baseActions(),
    providerName: 'go',
    onChange: (state) => states.push(state),
    onError: (failure) => errors.push(failure),
    now: () => 1000,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
    ...options,
  });
  return { controller, states, errors, timers };
}

test('device login polls with clamped intervals and finishes on completion', async () => {
  let pollOutcome: OAuthPollOutcome = { ok: true, status: { status: 'pending', interval: 0.5 } };
  const pollCalls: Array<[string, string]> = [];
  const { controller, states, errors, timers } = makeController({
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
  assert.equal(states[states.length - 1].flow.phase, 'starting');
  await flush();
  assert.equal(states[states.length - 1].flow.phase, 'waiting');
  assert.deepEqual(timers.delays(), [1000]);
  timers.fire();
  await flush();
  assert.deepEqual(pollCalls, [['go', 'l1']]);
  assert.deepEqual(timers.delays(), [1000]);
  pollOutcome = { ok: true, status: { status: 'complete', snapshot: settingsSnapshot(2) } };
  timers.fire();
  await flush();
  assert.equal(states[states.length - 1].flow.phase, 'idle');
  assert.deepEqual(errors, [null, null]);
  assert.equal(timers.size(), 0);
  controller.dispose();
});

test('device login clamps zero interval to one second', async () => {
  const { controller, states, timers } = makeController({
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
  assert.equal(states[states.length - 1].flow.phase, 'waiting');
  assert.deepEqual(timers.delays(), [1000]);
  controller.dispose();
});

test('first poll delay is capped at the remaining login deadline', async () => {
  const { controller, states, timers } = makeController({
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
  assert.equal(states[states.length - 1].flow.phase, 'waiting');
  assert.deepEqual(timers.delays(), [2000]);
  controller.dispose();
});

test('non-finite login expiry expires immediately and cancels the login', async () => {
  const cancelCalls: Array<[string, string]> = [];
  const { controller, states, timers } = makeController({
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
  assert.equal(states[states.length - 1].flow.phase, 'expired');
  controller.dispose();
});

test('flow expiration at the deadline cancels the active login', async () => {
  let now = 1000;
  const cancelCalls: Array<[string, string]> = [];
  const { controller, states, errors, timers } = makeController({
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
  assert.equal(states[states.length - 1].flow.phase, 'expired');
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
  assert.deepEqual(errors, [null, null]);
  assert.equal(timers.size(), 0);
  controller.dispose();
});

test('dispose cancels an active login and ignores stale poll responses', async () => {
  let pollResolve!: (outcome: OAuthPollOutcome) => void;
  const cancelCalls: Array<[string, string]> = [];
  const { controller, states, timers } = makeController({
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
  const stateCount = states.length;
  pollResolve({ ok: true, status: { status: 'pending', interval: 1 } });
  await flush();
  assert.equal(states.length, stateCount);
  assert.equal(timers.size(), 0);
});

test('dispose cancels a login that starts after disposal', async () => {
  let startResolve!: (outcome: OAuthStartOutcome) => void;
  const cancelCalls: Array<[string, string]> = [];
  const { controller, states, timers } = makeController({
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
  assert.equal(states[states.length - 1].flow.phase, 'starting');
  controller.dispose();
  startResolve({ ok: true, login: oauthLogin });
  await flush();
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
  assert.equal(states.some((state) => state.flow.phase === 'waiting'), false);
  assert.equal(timers.size(), 0);
});

test('cancel waits for the API, keeps the flow on failure, retries, and reports errors', async () => {
  let cancelResolve!: (failure: SettingsMutationFailure | null) => void;
  const cancelCalls: Array<[string, string]> = [];
  const { controller, states, errors, timers } = makeController({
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
  assert.equal(states[states.length - 1].busy, true);
  cancelResolve({ code: 'in_use', message: 'provider is busy' });
  await firstCancel;
  assert.deepEqual(errors[errors.length - 1], { code: 'in_use', message: 'provider is busy' });
  assert.equal(states[states.length - 1].flow.phase, 'waiting');
  assert.equal(states[states.length - 1].busy, false);
  assert.equal(timers.size(), 1);
  const secondCancel = controller.cancel();
  cancelResolve(null);
  await secondCancel;
  assert.equal(states[states.length - 1].flow.phase, 'idle');
  assert.equal(errors[errors.length - 1], null);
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
  const choosing = orgFlow.states[orgFlow.states.length - 1].flow;
  assert.equal(choosing.phase, 'choosing');
  if (choosing.phase === 'choosing') {
    assert.deepEqual(choosing.orgs.map((org) => org.id), ['org-2', 'org-1']);
  }
  await orgFlow.controller.selectOrg('org-2');
  assert.deepEqual(orgFlow.errors[orgFlow.errors.length - 1], { message: 'org rejected' });
  assert.equal(orgFlow.states[orgFlow.states.length - 1].flow.phase, 'choosing');
  assert.equal(orgFlow.states[orgFlow.states.length - 1].busy, false);
  assert.equal(orgFlow.timers.size(), 1);
  await orgFlow.controller.selectOrg('org-1');
  assert.deepEqual(selectCalls, [
    ['go', 'l1', 'org-2'],
    ['go', 'l1', 'org-1'],
  ]);
  assert.equal(orgFlow.states[orgFlow.states.length - 1].flow.phase, 'idle');
  assert.equal(orgFlow.errors[orgFlow.errors.length - 1], null);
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
  assert.equal(expiring.states[expiring.states.length - 1].busy, true);
  expiring.timers.fire();
  assert.equal(expiring.states[expiring.states.length - 1].flow.phase, 'expired');
  assert.deepEqual(expiryCancelCalls, [['go', 'l1']]);
  const flowCount = expiring.states.length;
  selectResolve({ ok: true });
  await selection;
  assert.equal(expiring.states[expiring.states.length - 1].flow.phase, 'expired');
  assert.equal(expiring.states[expiring.states.length - 1].busy, false);
  assert.equal(expiring.states.length, flowCount + 1);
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
  assert.equal(choosing.states[choosing.states.length - 1].flow.phase, 'choosing');
  assert.equal(choosing.timers.size(), 1);
  const canceling = choosing.controller.cancel();
  assert.equal(choosing.timers.size(), 0);
  cancelResolve({ code: 'in_use', message: 'provider is busy' });
  await canceling;
  assert.deepEqual(choosing.errors[choosing.errors.length - 1], {
    code: 'in_use',
    message: 'provider is busy',
  });
  assert.equal(choosing.states[choosing.states.length - 1].flow.phase, 'choosing');
  assert.equal(choosing.timers.size(), 1);
  now = 61000;
  choosing.timers.fire();
  assert.equal(choosing.states[choosing.states.length - 1].flow.phase, 'expired');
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
  assert.equal(signingOut.states[signingOut.states.length - 1].busy, false);
  assert.equal(signingOut.errors[signingOut.errors.length - 1], null);
  signOutOutcome = { ok: false, failure: { message: 'sign out failed', code: 'auth_failed' } };
  await signingOut.controller.signOut(8);
  assert.deepEqual(signOutCalls, [
    ['go', 7],
    ['go', 8],
  ]);
  assert.deepEqual(signingOut.errors[signingOut.errors.length - 1], {
    message: 'sign out failed',
    code: 'auth_failed',
  });
  assert.equal(signingOut.states[signingOut.states.length - 1].busy, false);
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
  assert.equal(disposedSignOut.states[disposedSignOut.states.length - 1].busy, true);
  const stateCount = disposedSignOut.states.length;
  const errorCount = disposedSignOut.errors.length;
  disposedSignOut.controller.dispose();
  signOutResolve({ ok: false, failure: { message: 'late failure' } });
  await pendingSignOut;
  assert.equal(disposedSignOut.states.length, stateCount);
  assert.equal(disposedSignOut.errors.length, errorCount);
});

test('binding reuses the controller for the same context and replaces it on context change', async () => {
  const cancelCalls: Array<[string, string]> = [];
  const starts: string[] = [];
  const states: OAuthFlowState[] = [];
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
    onChange: (state) => states.push(state),
    onError: () => undefined,
    now: () => 1000,
    setTimer: timers.setTimer,
    clearTimer: timers.clearTimer,
  });
  const goContext = { name: 'go', type: 'opencode-go' as const, authMethod: 'oauth' as const };
  const otherContext = { name: 'other', type: 'opencode-go' as const, authMethod: 'oauth' as const };
  const first = binding.bind(goContext);
  assert.equal(binding.bind(goContext), first);
  first.start();
  await flush();
  assert.equal(timers.size(), 1);
  const second = binding.bind(otherContext);
  assert.notEqual(second, first);
  assert.deepEqual(cancelCalls, [['go', 'go']]);
  assert.equal(timers.size(), 0);
  const stateCount = states.length;
  first.start();
  await flush();
  assert.equal(states.length, stateCount);
  second.start();
  await flush();
  assert.deepEqual(starts, ['go', 'other']);
  assert.equal(states[states.length - 1].flow.phase, 'waiting');
  binding.dispose();
  assert.deepEqual(cancelCalls, [
    ['go', 'go'],
    ['other', 'other'],
  ]);
  assert.equal(binding.currentController(), null);
});

test('binding context change cancels active login and drops stale poll callbacks', async () => {
  let pollResolve!: (outcome: OAuthPollOutcome) => void;
  const cancelCalls: Array<[string, string]> = [];
  const states: OAuthFlowState[] = [];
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
    onChange: (state) => states.push(state),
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
  binding.bind({ name: 'other', type: 'opencode-go', authMethod: 'oauth' });
  assert.deepEqual(cancelCalls, [['go', 'l1']]);
  const stateCount = states.length;
  pollResolve({ ok: true, status: { status: 'pending', interval: 1 } });
  await flush();
  assert.equal(states.length, stateCount);
  assert.equal(timers.size(), 0);
  binding.dispose();
});

test('binding dispose cancels active login and ignores late callbacks', async () => {
  let pollResolve!: (outcome: OAuthPollOutcome) => void;
  const cancelCalls: Array<[string, string]> = [];
  const states: OAuthFlowState[] = [];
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
    onChange: (state) => states.push(state),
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
  assert.equal(binding.currentController(), null);
  const stateCount = states.length;
  pollResolve({ ok: true, status: { status: 'pending', interval: 1 } });
  await flush();
  assert.equal(states.length, stateCount);
  assert.equal(timers.size(), 0);
});
