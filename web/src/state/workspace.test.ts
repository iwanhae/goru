import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import {
  applyIfNewest,
  contextWindowFromConfig,
  createModelPickQueue,
  createRequestSequence,
  effectiveSessionModel,
  ensureActivation,
  initErrorMessage,
  isMobileViewport,
  isSameSessionModel,
  mergeSessionSummary,
  pickInitialSession,
  renameCommit,
  reportedWorkspaceAlert,
  runActivation,
  sessionListRefreshFailed,
  activeSessionDeleted,
  sessionInTree,
  settleDeletion,
  settleFailedPick,
  settlePersistedPick,
  shellDisplayLabel,
  shellOptions,
  toggleGlobalExpand,
  type ModelPick,
  type ModelSettlement,
  type ModelView,
  type RenameCommit,
  type RenameTarget,
} from './workspace.ts';
import type { Config, ConfigLoad, SessionDetail, SessionSummary } from './types.ts';

const ACTIVATION_SUPERSEDED =
  'The active session changed while a new one was being created. Send the message again.';

interface Deferred<T> {
  promise: Promise<T>;
  resolve: (value: T) => void;
  reject: (reason: unknown) => void;
}

function deferred<T>(): Deferred<T> {
  let settle: (value: T) => void = () => undefined;
  let fail: (reason: unknown) => void = () => undefined;
  const promise = new Promise<T>((resolve, reject) => {
    settle = resolve;
    fail = reject;
  });
  return { promise, resolve: (value) => settle(value), reject: (reason) => fail(reason) };
}

const flush = () => new Promise<void>((resolve) => setTimeout(resolve, 0));

test('request sequences hand out monotonic tickets and honor only the latest one', () => {
  const sequence = createRequestSequence();
  const first = sequence.next();
  const second = sequence.next();
  assert.ok(second > first);
  assert.equal(sequence.isCurrent(first), false);
  assert.equal(sequence.isCurrent(second), true);
  assert.equal(sequence.isCurrent(second + 1), false);
  assert.equal(sequence.isCurrent(0), false);

  const other = createRequestSequence();
  assert.equal(other.next(), first);
  assert.equal(other.isCurrent(first), true);
  assert.equal(other.isCurrent(second), false);
  assert.equal(sequence.isCurrent(first), false);
});

const appliedTo = (applied: string[]) => (id: string) => {
  applied.push(id);
};

test('only the latest of two overlapping activations applies its response', async () => {
  const sequence = createRequestSequence();
  const applied: string[] = [];
  const activate = (response: Promise<string>) =>
    runActivation(sequence, sequence.next(), () => response, appliedTo(applied));

  const solo = deferred<string>();
  const loading = activate(solo.promise);
  solo.resolve('only');
  assert.deepEqual(await loading, { status: 'applied', value: 'only' });
  assert.deepEqual(applied, ['only']);

  const stale = deferred<string>();
  const fresh = deferred<string>();
  const opening = activate(stale.promise);
  const starting = activate(fresh.promise);
  stale.resolve('stale');
  assert.deepEqual(await opening, { status: 'superseded' });
  assert.deepEqual(applied, ['only']);
  fresh.resolve('fresh');
  assert.deepEqual(await starting, { status: 'applied', value: 'fresh' });
  assert.deepEqual(applied, ['only', 'fresh']);

  const slow = deferred<string>();
  const quick = deferred<string>();
  const first = activate(slow.promise);
  const second = activate(quick.promise);
  quick.resolve('quick');
  assert.deepEqual(await second, { status: 'applied', value: 'quick' });
  slow.resolve('slow');
  assert.deepEqual(await first, { status: 'superseded' });
  assert.deepEqual(applied, ['only', 'fresh', 'quick']);
});

test('a superseded activation swallows its failure while the latest one reports it', async () => {
  const sequence = createRequestSequence();
  const applied: string[] = [];
  const activate = (response: Promise<string>) =>
    runActivation(sequence, sequence.next(), () => response, appliedTo(applied));

  const solo = deferred<string>();
  const loading = activate(solo.promise);
  solo.reject(new Error('solo failure'));
  await assert.rejects(loading, { message: 'solo failure' });

  const stale = deferred<string>();
  const fresh = deferred<string>();
  const opening = activate(stale.promise);
  const starting = activate(fresh.promise);
  stale.reject(new Error('stale failure'));
  assert.deepEqual(await opening, { status: 'superseded' });
  fresh.reject(new Error('latest failure'));
  await assert.rejects(starting, { message: 'latest failure' });
  assert.deepEqual(applied, []);

  const slow = deferred<string>();
  const first = activate(slow.promise);
  const second = activate(Promise.resolve('second'));
  assert.deepEqual(await second, { status: 'applied', value: 'second' });
  slow.reject(new Error('failure after the replacement applied'));
  assert.deepEqual(await first, { status: 'superseded' });
  assert.deepEqual(applied, ['second']);

  const immediate = runActivation(
    sequence,
    sequence.next(),
    () => {
      throw new Error('failure before awaiting');
    },
    appliedTo(applied),
  );
  await assert.rejects(immediate, { message: 'failure before awaiting' });
  assert.deepEqual(applied, ['second']);
});

test('runActivation awaits an asynchronous apply before it reports and rejects when the apply itself fails', async () => {
  const sequence = createRequestSequence();
  const order: string[] = [];
  let finishApply: () => void = () => undefined;
  let settled = false;
  const applying = runActivation(
    sequence,
    sequence.next(),
    async () => 'current',
    async (value) => {
      order.push(`applying:${value}`);
      await new Promise<void>((resolve) => {
        finishApply = resolve;
      });
      order.push(`applied:${value}`);
    },
  ).then((result) => {
    settled = true;
    return result;
  });

  await flush();
  assert.deepEqual(order, ['applying:current']);
  assert.equal(settled, false);
  finishApply();
  assert.deepEqual(await applying, { status: 'applied', value: 'current' });
  assert.deepEqual(order, ['applying:current', 'applied:current']);

  await assert.rejects(
    runActivation(sequence, sequence.next(), async () => 'current', () => {
      throw new Error('apply failed');
    }),
    { message: 'apply failed' },
  );
});

test('a refresh applies its response unless a newer one was already applied, so it survives a newer failure', async () => {
  const sequence = createRequestSequence();
  const applied: string[] = [];
  const refresh = async (response: Promise<string>) => {
    const ticket = sequence.next();
    return applyIfNewest(sequence, ticket, await response, appliedTo(applied));
  };

  assert.deepEqual(await refresh(Promise.resolve('solo')), { status: 'applied', value: 'solo' });
  assert.deepEqual(applied, ['solo']);

  const afterTurn = deferred<string>();
  const afterRename = deferred<string>();
  const finishingTurn = refresh(afterTurn.promise);
  const renaming = refresh(afterRename.promise);
  afterRename.resolve('renamed');
  assert.deepEqual(await renaming, { status: 'applied', value: 'renamed' });
  afterTurn.resolve('listed before the rename');
  assert.deepEqual(await finishingTurn, { status: 'superseded' });
  assert.deepEqual(applied, ['solo', 'renamed']);

  const slow = deferred<string>();
  const failing = deferred<string>();
  const finishingSlow = refresh(slow.promise);
  const failingRefresh = refresh(failing.promise);
  failing.reject(new Error('HTTP 500: list failed'));
  await assert.rejects(failingRefresh, { message: 'HTTP 500: list failed' });
  slow.resolve('listed before the failed refresh');
  assert.deepEqual(await finishingSlow, {
    status: 'applied',
    value: 'listed before the failed refresh',
  });
  assert.deepEqual(applied, ['solo', 'renamed', 'listed before the failed refresh']);

  const oldest = deferred<string>();
  const middle = deferred<string>();
  const newest = deferred<string>();
  const finishingOldest = refresh(oldest.promise);
  const finishingMiddle = refresh(middle.promise);
  const finishingNewest = refresh(newest.promise);
  newest.resolve('newest');
  assert.deepEqual(await finishingNewest, { status: 'applied', value: 'newest' });
  middle.resolve('middle');
  oldest.resolve('oldest');
  assert.deepEqual(await finishingMiddle, { status: 'superseded' });
  assert.deepEqual(await finishingOldest, { status: 'superseded' });
  assert.deepEqual(applied, ['solo', 'renamed', 'listed before the failed refresh', 'newest']);

  const other = createRequestSequence();
  assert.equal(other.claimNewest(7), true);
  assert.equal(other.claimNewest(7), false);
  assert.equal(other.claimNewest(6), false);
  assert.equal(other.claimNewest(8), true);
});

test('ensureActivation returns the applied value or rejects with ACTIVATION_SUPERSEDED once superseded', async () => {
  const sequence = createRequestSequence();
  const applied: string[] = [];
  const refreshed: string[] = [];
  const ensure = (response: Promise<string>) =>
    ensureActivation(
      sequence,
      sequence.next(),
      () => response,
      appliedTo(applied),
      () => {
        refreshed.push('refreshed');
      },
    );

  const solo = deferred<string>();
  const creating = ensure(solo.promise);
  solo.resolve('solo');
  assert.equal(await creating, 'solo');
  assert.deepEqual(applied, ['solo']);
  assert.deepEqual(refreshed, []);

  const stale = deferred<string>();
  const losing = ensure(stale.promise);
  const winning = ensure(Promise.resolve('winner'));
  assert.equal(await winning, 'winner');
  stale.resolve('stale');
  await assert.rejects(losing, { message: ACTIVATION_SUPERSEDED });
  assert.deepEqual(applied, ['solo', 'winner']);
  assert.deepEqual(refreshed, ['refreshed']);

  const failing = deferred<string>();
  const losingEarly = ensure(failing.promise);
  sequence.next();
  failing.reject(new Error('HTTP 500: create failed'));
  await assert.rejects(losingEarly, { message: ACTIVATION_SUPERSEDED });
  assert.deepEqual(refreshed, ['refreshed', 'refreshed']);

  const current = deferred<string>();
  const failingCurrent = ensure(current.promise);
  current.reject(new Error('HTTP 500: create failed'));
  await assert.rejects(failingCurrent, { message: 'HTTP 500: create failed' });
  assert.deepEqual(applied, ['solo', 'winner']);
  assert.deepEqual(refreshed, ['refreshed', 'refreshed']);
});

test('settleDeletion replaces the deleted active session, or clears it and reports a failed refresh', async () => {
  const calls: string[] = [];
  const replacement = deferred<void>();
  const effects = {
    clearActiveSession: () => {
      calls.push('clear');
    },
    report: (message: string) => {
      calls.push(`report:${message}`);
    },
    replaceActiveSession: async (sessions: SessionSummary[]) => {
      calls.push(`replace:${sessions.map((session) => session.id).join('+')}`);
      await replacement.promise;
      calls.push('replaced');
    },
  };
  const summary = (id: string): SessionSummary => ({
    id,
    title: id,
    shell: 'auto',
    created_at: '',
    updated_at: '',
  });
  const remaining = [summary('b'), summary('c')];
  const refreshFailed =
    'report:The session was deleted, but the session list could not be refreshed (HTTP 500: list failed). ' +
    'Reload the page to see the remaining sessions.';
  let settled = false;
  const settling = settleDeletion({ ok: true, sessions: remaining }, true, effects).then(() => {
    settled = true;
  });

  await flush();
  assert.equal(settled, false);
  assert.deepEqual(calls, ['replace:b+c']);
  replacement.resolve();
  await settling;
  assert.deepEqual(calls, ['replace:b+c', 'replaced']);

  await settleDeletion({ ok: true, sessions: [] }, false, effects);
  await settleDeletion({ ok: false, reason: 'HTTP 500: list failed' }, false, effects);
  assert.deepEqual(calls, ['replace:b+c', 'replaced', refreshFailed]);

  await settleDeletion({ ok: false, reason: 'HTTP 500: list failed' }, true, effects);
  assert.deepEqual(calls, ['replace:b+c', 'replaced', refreshFailed, 'clear', refreshFailed]);

  await settleDeletion({ ok: true, sessions: [] }, true, effects);
  assert.deepEqual(calls.slice(-2), ['replace:', 'replaced']);
});

test('activeSessionDeleted detects a cascaded child delete that removed the active session', () => {
  const summary = (id: string): SessionSummary => ({
    id,
    title: id,
    shell: 'auto',
    created_at: '',
    updated_at: '',
  });
  assert.equal(activeSessionDeleted({ ok: true, sessions: [summary('parent')] }, 'child', 'parent'), true);
  assert.equal(activeSessionDeleted({ ok: true, sessions: [summary('parent'), summary('child')] }, 'child', 'parent'), false);
  assert.equal(activeSessionDeleted({ ok: true, sessions: [summary('parent')] }, null, 'parent'), false);
  assert.equal(activeSessionDeleted({ ok: false, reason: 'HTTP 500: list failed' }, 'child', 'parent'), false);
  assert.equal(activeSessionDeleted({ ok: false, reason: 'HTTP 500: list failed' }, 'child', 'parent', true), true);
  assert.equal(activeSessionDeleted({ ok: false, reason: 'HTTP 500: list failed' }, 'parent', 'parent'), true);
  const cascaded = [
    { ...summary('parent'), parent_id: undefined },
    { ...summary('child'), parent_id: 'parent' },
    { ...summary('grandchild'), parent_id: 'child' },
  ];
  assert.equal(sessionInTree(cascaded, 'grandchild', 'parent'), true);
  assert.equal(sessionInTree(cascaded, 'other', 'parent'), false);
  assert.equal(sessionInTree(cascaded, null, 'parent'), false);
});

test('a failed session list refresh names the completed action and what a reload shows', () => {
  assert.equal(
    sessionListRefreshFailed('renamed', 'the new title', 'HTTP 500: list failed'),
    'The session was renamed, but the session list could not be refreshed (HTTP 500: list failed). ' +
      'Reload the page to see the new title.',
  );
});

test('pickInitialSession prefers the hash session, then the stored one, then the newest listed', () => {
  const summary = (id: string): SessionSummary => ({
    id,
    title: id,
    shell: 'auto',
    created_at: '',
    updated_at: '',
  });
  const list = [summary('a'), summary('b'), summary('c')];

  assert.equal(pickInitialSession(list, 'b', 'c'), 'b');
  assert.equal(pickInitialSession(list, null, 'c'), 'c');
  assert.equal(pickInitialSession(list, 'gone', 'c'), 'c');
  assert.equal(pickInitialSession(list, 'b', null), 'b');
  assert.equal(pickInitialSession(list, 'gone', 'missing'), 'a');
  assert.equal(pickInitialSession(list, null, null), 'a');
  assert.equal(pickInitialSession(list, '', ''), 'a');
  assert.equal(pickInitialSession([summary('b'), summary('a')], null, null), 'b');
  assert.equal(pickInitialSession(list, 'a', 'a'), 'a');
  assert.equal(pickInitialSession([], 'a', 'b'), null);
  assert.equal(pickInitialSession([], null, null), null);
});

test('initErrorMessage shows a failed config load over a session error and otherwise the session error', () => {
  const pending: ConfigLoad = { status: 'pending' };
  const ready: ConfigLoad = {
    status: 'ready',
    config: {
      default_model: 'fast',
      workdir: '',
      tools: [],
      shells: [],
      default_shell: '',
      max_steps: 0,
    },
  };
  const failed: ConfigLoad = { status: 'failed', error: 'HTTP 500: config' };

  assert.equal(initErrorMessage(pending, null), null);
  assert.equal(initErrorMessage(pending, 'HTTP 404: session'), 'HTTP 404: session');
  assert.equal(initErrorMessage(ready, null), null);
  assert.equal(initErrorMessage(ready, 'HTTP 404: session'), 'HTTP 404: session');
  assert.equal(initErrorMessage(failed, null), 'HTTP 500: config');
  assert.equal(initErrorMessage(failed, 'HTTP 404: session'), 'HTTP 500: config');
});

test('isSameSessionModel requires both the session and the model to match', () => {
  const target = { sessionId: 's1', model: 'm1' };
  assert.equal(isSameSessionModel(target, { sessionId: 's1', model: 'm1' }), true);
  assert.equal(isSameSessionModel(target, { sessionId: 's2', model: 'm1' }), false);
  assert.equal(isSameSessionModel(target, { sessionId: 's1', model: 'm2' }), false);
  assert.equal(
    isSameSessionModel({ sessionId: null, model: '' }, { sessionId: null, model: '' }),
    true,
  );
  assert.equal(
    isSameSessionModel({ sessionId: null, model: 'm1' }, { sessionId: 's1', model: 'm1' }),
    false,
  );
});

test('effectiveSessionModel falls back to the default model for a legacy empty session model', () => {
  assert.equal(effectiveSessionModel('chosen', 'default-model'), 'chosen');
  assert.equal(effectiveSessionModel('', 'default-model'), 'default-model');
  assert.equal(effectiveSessionModel('', undefined), '');
  assert.equal(effectiveSessionModel('', null), '');
});

test('shell options label auto with the default shell and keep an unknown current shell selectable', () => {
  assert.equal(shellDisplayLabel('auto', 'bash'), 'Auto (bash)');
  assert.equal(shellDisplayLabel('auto', ''), 'Auto');
  assert.equal(shellDisplayLabel('powershell', 'bash'), 'powershell');
  assert.deepEqual(shellOptions(['bash', 'sh'], 'auto', 'bash'), [
    { value: 'auto', label: 'Auto (bash)' },
    { value: 'bash', label: 'bash' },
    { value: 'sh', label: 'sh' },
  ]);
  assert.deepEqual(shellOptions(['bash', 'sh'], 'cmd', ''), [
    { value: 'auto', label: 'Auto' },
    { value: 'bash', label: 'bash' },
    { value: 'sh', label: 'sh' },
    { value: 'cmd', label: 'cmd' },
  ]);
  assert.deepEqual(shellOptions([], 'auto', ''), [{ value: 'auto', label: 'Auto' }]);
});

test('isMobileViewport treats the CSS responsive breakpoint itself and everything narrower as mobile', () => {
  const css = fs.readFileSync(path.resolve(import.meta.dirname, '../styles/responsive.css'), 'utf8');
  const breakpoint = Number(css.match(/@media \(width <= (\d+)px\)/)?.[1]);
  assert.ok(Number.isFinite(breakpoint) && breakpoint > 0, 'responsive.css declares a mobile breakpoint');
  assert.equal(isMobileViewport(breakpoint), true);
  assert.equal(isMobileViewport(breakpoint - 1), true);
  assert.equal(isMobileViewport(0), true);
  assert.equal(isMobileViewport(breakpoint + 1), false);
  assert.equal(isMobileViewport(1920), false);
});

test('toggleGlobalExpand bumps the version, flips the open flag, and never mutates its input', () => {
  const initial = { version: 0, open: false };
  const expanded = toggleGlobalExpand(initial);
  assert.deepEqual(expanded, { version: 1, open: true });
  assert.deepEqual(initial, { version: 0, open: false });
  assert.deepEqual(toggleGlobalExpand(expanded), { version: 2, open: false });
  assert.deepEqual(toggleGlobalExpand({ version: 9, open: true }), { version: 10, open: false });
});

test('reportedWorkspaceAlert replaces the current alert with a freshly identified one', () => {
  assert.deepEqual(reportedWorkspaceAlert(null, 'HTTP 400: title too long'), {
    id: 1,
    message: 'HTTP 400: title too long',
  });

  const current = { id: 1, message: 'HTTP 400: title too long' };
  assert.deepEqual(reportedWorkspaceAlert(current, 'HTTP 500: list failed'), {
    id: 2,
    message: 'HTTP 500: list failed',
  });
  assert.deepEqual(current, { id: 1, message: 'HTTP 400: title too long' });

  assert.deepEqual(reportedWorkspaceAlert({ id: 2, message: 'same' }, 'same'), {
    id: 3,
    message: 'same',
  });
  assert.deepEqual(reportedWorkspaceAlert({ id: 41, message: 'stale' }, ''), { id: 42, message: '' });
});

test('model picks persist one at a time and a newer pick for the same session supersedes the older one', async () => {
  const persisted: string[] = [];
  const failures: string[] = [];
  let outcome: (pick: ModelPick) => Promise<unknown> = async () => undefined;
  const label = (pick: ModelPick) => `${pick.sessionId}:${pick.model}`;
  const queue = createModelPickQueue(
    (pick) => {
      persisted.push(label(pick));
      return outcome(pick);
    },
    (pick, reason) => failures.push(`${label(pick)}:${String(reason)}`),
  );

  queue.enqueue('s1', 'first');
  queue.enqueue('s1', 'second');
  await flush();
  assert.deepEqual(persisted, ['s1:second']);
  assert.deepEqual(failures, []);

  const gate = deferred<void>();
  outcome = (pick) => (pick.model === 'slow' ? gate.promise : Promise.resolve());
  queue.enqueue('s1', 'slow');
  await flush();
  queue.enqueue('s2', 'other-session');
  queue.enqueue('s1', 'after-slow');
  await flush();
  assert.deepEqual(persisted, ['s1:second', 's1:slow']);
  gate.resolve();
  await flush();
  assert.deepEqual(persisted, ['s1:second', 's1:slow', 's2:other-session', 's1:after-slow']);

  outcome = async (pick) => {
    if (pick.model === 'bad') throw new Error('HTTP 400: invalid model');
  };
  queue.enqueue('s2', 'bad');
  queue.enqueue('s3', 'bad');
  queue.enqueue('s3', 'good');
  await flush();
  assert.deepEqual(persisted.slice(-2), ['s2:bad', 's3:good']);
  assert.deepEqual(failures, ['s2:bad:Error: HTTP 400: invalid model']);

  const failing = deferred<never>();
  outcome = (pick) => (pick.model === 'slow-bad' ? failing.promise : Promise.resolve());
  queue.enqueue('s1', 'slow-bad');
  await flush();
  queue.enqueue('s1', 'replacement');
  await flush();
  assert.deepEqual(persisted.slice(-1), ['s1:slow-bad']);
  failing.reject(new Error('HTTP 500'));
  await flush();
  assert.deepEqual(persisted.slice(-1), ['s1:replacement']);
  assert.deepEqual(failures, ['s2:bad:Error: HTTP 400: invalid model']);
});

test('the pick queue reports whether a pick is still the latest of its session, before and after its persistence', async () => {
  const gate = deferred<void>();
  const seen: Array<[string, boolean, boolean]> = [];
  const picks = createModelPickQueue(
    async (pick) => {
      const before = picks.isLatest(pick);
      if (pick.model === 'slow') await gate.promise;
      seen.push([pick.model, before, picks.isLatest(pick)]);
    },
    () => undefined,
  );

  picks.enqueue('s1', 'slow');
  await flush();
  picks.enqueue('s1', 'next');
  picks.enqueue('s2', 'other');
  await flush();
  assert.deepEqual(seen, []);

  gate.resolve();
  await flush();
  assert.deepEqual(seen, [
    ['slow', true, false],
    ['next', true, true],
    ['other', true, true],
  ]);

  picks.enqueue('s2', 'skipped');
  picks.enqueue('s2', 'kept');
  await flush();
  assert.deepEqual(seen.slice(-1), [['kept', true, true]]);
});

test('a stale pick landing after a newer one was queued refreshes the persisted model without moving the shown model', async () => {
  const gates = new Map<string, Deferred<void>>();
  const gateFor = (model: string): Deferred<void> => {
    const gate = gates.get(model) ?? deferred<void>();
    gates.set(model, gate);
    return gate;
  };
  let view: ModelView = { shown: { sessionId: 's1', model: 'a' }, persistedModel: 'a' };
  const apply = ({ persistedModel, shownModel }: ModelSettlement) => {
    view = {
      shown: { sessionId: 's1', model: shownModel ?? view.shown.model },
      persistedModel: persistedModel ?? view.persistedModel,
    };
  };
  const picks = createModelPickQueue(
    async (pick) => {
      await gateFor(pick.model).promise;
      apply(settlePersistedPick(view, pick, pick.model, picks.isLatest(pick)));
    },
    (pick) => apply(settleFailedPick(view, pick)),
  );
  const choose = (model: string) => {
    view = { ...view, shown: { sessionId: 's1', model } };
    picks.enqueue('s1', model);
  };
  const current = (): ModelView => view;

  choose('b');
  await flush();
  choose('c');
  gateFor('b').resolve();
  await flush();
  assert.equal(current().shown.model, 'c', 'the stale pick must not replace the newer pick on screen');
  assert.equal(current().persistedModel, 'b', 'the stale pick still refreshes the persisted model');

  gateFor('c').resolve();
  await flush();
  assert.deepEqual(current(), { shown: { sessionId: 's1', model: 'c' }, persistedModel: 'c' });

  choose('d');
  await flush();
  view = { ...current(), shown: { sessionId: 's1', model: 'a' } };
  gateFor('d').resolve();
  await flush();
  assert.deepEqual(
    current(),
    { shown: { sessionId: 's1', model: 'd' }, persistedModel: 'd' },
    'a reload during the latest pick still follows the model that was persisted',
  );

  choose('e');
  await flush();
  gateFor('e').reject(new Error('HTTP 400: invalid model'));
  await flush();
  assert.deepEqual(
    current(),
    { shown: { sessionId: 's1', model: 'd' }, persistedModel: 'd' },
    'the latest pick failing rolls back to the model that is persisted',
  );
});

const noModelChange: ModelSettlement = { persistedModel: null, shownModel: null };

const view = (sessionId: string | null, model: string, persistedModel = 'm1'): ModelView => ({
  shown: { sessionId, model },
  persistedModel,
});

test('settleFailedPick rolls back to the persisted model only while the failed pick is still shown', () => {
  const pick: ModelPick = { sessionId: 's1', model: 'm2', ticket: 3 };
  const rollback = (shownModel: string): ModelSettlement => ({ persistedModel: null, shownModel });
  const cases: Array<[string, ModelView, ModelSettlement]> = [
    ['active session still shows the pick', view('s1', 'm2'), rollback('m1')],
    ['nothing was persisted for the active session yet', view('s1', 'm2', ''), rollback('')],
    ['active session moved on to another model', view('s1', 'm3'), noModelChange],
    ['another session is active', view('s2', 'm2'), noModelChange],
    ['no session is active', view(null, 'm2'), noModelChange],
  ];
  for (const [name, current, expected] of cases) {
    const before = structuredClone(current);
    assert.deepEqual(settleFailedPick(current, pick), expected, name);
    assert.deepEqual(current, before, `${name}: leaves the view untouched`);
  }
});

test('settlePersistedPick refreshes the persisted model only for the active session and follows it only when another model is shown and no newer pick is queued', () => {
  const pick: ModelPick = { sessionId: 's1', model: 'm2', ticket: 1 };
  const remembers = (persistedModel: string): ModelSettlement => ({
    persistedModel,
    shownModel: null,
  });
  const follows = (persistedModel: string): ModelSettlement => ({
    persistedModel,
    shownModel: persistedModel,
  });
  const cases: Array<[string, ModelView, string, boolean, ModelSettlement]> = [
    ['active session shows the pick', view('s1', 'm2'), 'm2', true, remembers('m2')],
    [
      'active session shows the pick and the server normalised it',
      view('s1', 'm2'),
      'm2-alias',
      true,
      remembers('m2-alias'),
    ],
    ['active session shows another model', view('s1', 'm1'), 'm2', true, follows('m2')],
    [
      'active session shows another model and the server normalised the pick',
      view('s1', 'm1'),
      'm2-alias',
      true,
      follows('m2-alias'),
    ],
    [
      'a newer pick of the active session is queued and shown',
      view('s1', 'm3'),
      'm2',
      false,
      remembers('m2'),
    ],
    [
      'a newer pick of the active session is queued and the server normalised the stale pick',
      view('s1', 'm3'),
      'm2-alias',
      false,
      remembers('m2-alias'),
    ],
    [
      'a newer pick is queued while an older model is shown',
      view('s1', 'm1'),
      'm2',
      false,
      remembers('m2'),
    ],
    ['another session is active', view('s2', 'm1'), 'm2', true, noModelChange],
    ['another session is active and shows the pick', view('s2', 'm2'), 'm2', true, noModelChange],
    ['no session is active', view(null, ''), 'm2', true, noModelChange],
    [
      'another session is active and a newer pick is queued',
      view('s2', 'm3'),
      'm2',
      false,
      noModelChange,
    ],
  ];
  for (const [name, current, persistedModel, latest, expected] of cases) {
    const before = structuredClone(current);
    assert.deepEqual(settlePersistedPick(current, pick, persistedModel, latest), expected, name);
    assert.deepEqual(current, before, `${name}: leaves the view untouched`);
  }
});

const sessionRow = (id: string, title = ''): SessionSummary => ({
  id,
  title,
  shell: 'auto',
  created_at: '',
  updated_at: '',
});

test('renameCommit commits only the session being edited, and only a title that changed and is not blank', () => {
  const target = sessionRow('a', 'First message');
  const cases: Array<[string, string | null, string, RenameTarget, RenameCommit]> = [
    ['nothing is being edited', null, 'Renamed', target, { status: 'ignored' }],
    ['another session is being edited', 'b', 'Renamed', target, { status: 'ignored' }],
    ['blank title', 'a', ' \t ', target, { status: 'dismissed' }],
    ['unchanged title', 'a', ' First message ', target, { status: 'dismissed' }],
    ['blank title for an untitled session', 'a', '', { id: 'a' }, { status: 'dismissed' }],
    [
      'first title for an untitled session',
      'a',
      'Title',
      { id: 'a' },
      { status: 'committed', title: 'Title' },
    ],
    ['changed title', 'a', '  Renamed  ', target, { status: 'committed', title: 'Renamed' }],
  ];
  for (const [name, editingId, editingTitle, sess, expected] of cases) {
    assert.deepEqual(renameCommit(editingId, editingTitle, sess), expected, name);
  }
});

test('contextWindowFromConfig follows the effective model and ignores unknown options', () => {
  const config: Config = {
    default_model: 'fast',
    workdir: '/tmp',
    tools: [],
    shells: [],
    default_shell: 'bash',
    max_steps: 1,
    models: [
      { id: 'fast', name: 'Fast', provider: 'p', model: 'm', context_window: 64000 },
      {
        id: 'p/direct',
        name: 'Direct',
        provider: 'p',
        model: 'direct',
        context_window: 128000,
        context_window_default: true,
      },
    ],
  };
  assert.deepEqual(contextWindowFromConfig(config, ''), {
    contextWindow: 64000,
    isDefault: false,
  });
  assert.deepEqual(contextWindowFromConfig(config, 'p/direct'), {
    contextWindow: 128000,
    isDefault: true,
  });
  assert.equal(contextWindowFromConfig(config, 'missing'), null);
  assert.equal(contextWindowFromConfig(null, 'fast'), null);
});

test('mergeSessionSummary takes child execution context from the loaded detail', () => {
  const listed: SessionSummary = {
    id: 'child',
    title: 'Child',
    workdir: '/old',
    model: 'old',
    shell: 'auto',
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    parent_id: 'parent',
    agent: 'general',
    status: 'running',
  };
  const detail: SessionDetail = {
    id: 'child',
    title: 'Child title',
    workdir: '/repo',
    model: 'alt',
    shell: 'sh',
    context_window: 128000,
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    parent_id: 'parent',
    agent: 'general',
    status: 'idle',
    messages: [],
  };
  const merged = mergeSessionSummary(listed, detail);
  assert.equal(merged?.workdir, '/repo');
  assert.equal(merged?.model, 'alt');
  assert.equal(merged?.shell, 'sh');
  assert.equal(merged?.status, 'idle');
  assert.equal(mergeSessionSummary(listed, null)?.workdir, '/old');
  const cleared = mergeSessionSummary(listed, { ...detail, workdir: undefined, model: undefined });
  assert.equal(cleared?.workdir, '');
  assert.equal(cleared?.model, '');
});
