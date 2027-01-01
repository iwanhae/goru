import test from 'node:test';
import assert from 'node:assert/strict';
import {
  clampQuotaPercent,
  createProviderQuotaController,
  formatQuotaResetTime,
  quotaWindowLimited,
} from './providerQuota.ts';
import type { ProviderQuota, ProviderQuotaState } from './types.ts';

function deferred<T>() {
  let resolve: (value: T) => void = () => undefined;
  let reject: (reason: unknown) => void = () => undefined;
  const promise = new Promise<T>((res, rej) => {
    resolve = res;
    reject = rej;
  });
  return { promise, resolve, reject };
}

const WINDOWS: ProviderQuota = {
  provider: 'opencode-go',
  windows: [{ key: 'rolling', label: '5-hour', used_pct: 30 }],
};

test('quota controller coalesces in-flight fetches and reruns once for a forced refresh', async () => {
  const calls: boolean[] = [];
  const first = deferred<ProviderQuota[]>();
  const committed: ProviderQuotaState[] = [];
  const controller = createProviderQuotaController({
    fetchQuotas: (refresh) => {
      calls.push(refresh);
      if (calls.length === 1) return first.promise;
      return Promise.resolve([{
        provider: 'opencode-go',
        windows: [{ key: 'rolling', label: '5-hour', used_pct: 70 }],
      }]);
    },
    commit: (state) => committed.push(state),
  });

  const plain = controller.refresh(false);
  const shared = controller.refresh(false);
  const forced = controller.refresh(true);
  assert.deepEqual(calls, [false]);

  first.resolve([WINDOWS]);
  await Promise.all([plain, shared, forced]);

  assert.deepEqual(calls, [false, true]);
  const last = committed[committed.length - 1];
  assert.equal(last.status, 'ready');
  assert.deepEqual(last.providers[0].windows, [
    { key: 'rolling', label: '5-hour', used_pct: 70 },
  ]);
  assert.ok(committed.some((state) => state.status === 'loading'));
});

test('failed quota refreshes keep previous windows and provider errors preserve last known windows', async () => {
  let rejectNext = false;
  let respondWithError = false;
  const committed: ProviderQuotaState[] = [];
  const controller = createProviderQuotaController({
    fetchQuotas: async () => {
      if (rejectNext) throw new Error('offline');
      if (respondWithError) {
        return [{
          provider: 'opencode-go',
          error: { code: 'unavailable', message: 'upstream down' },
        }];
      }
      return [WINDOWS];
    },
    commit: (state) => committed.push(state),
  });

  await controller.refresh(false);
  rejectNext = true;
  await controller.refresh(true);
  let last = committed[committed.length - 1];
  assert.equal(last.status, 'error');
  assert.equal(last.error, 'offline');
  assert.deepEqual(last.providers, [WINDOWS]);

  rejectNext = false;
  respondWithError = true;
  await controller.refresh(true);
  last = committed[committed.length - 1];
  assert.equal(last.status, 'ready');
  assert.deepEqual(last.providers[0].windows, WINDOWS.windows);
  assert.equal(last.providers[0].error?.code, 'unavailable');
});

test('provider quota refreshes replace updated providers and keep prior windows for failed ones', async () => {
  let providers: ProviderQuota[] = [
    WINDOWS,
    { provider: 'other', windows: [{ key: 'weekly', label: 'Weekly', used_pct: 50 }] },
  ];
  const committed: ProviderQuotaState[] = [];
  const controller = createProviderQuotaController({
    fetchQuotas: async () => providers,
    commit: (state) => committed.push(state),
  });
  await controller.refresh(false);
  providers = [
    {
      provider: 'opencode-go',
      error: { code: 'unauthorized', message: 'bad key' },
    },
    { provider: 'other', windows: [{ key: 'weekly', label: 'Weekly', used_pct: 10 }] },
  ];
  await controller.refresh(true);
  const last = committed[committed.length - 1];
  assert.equal(last.status, 'ready');
  assert.deepEqual(last.providers[0].windows, WINDOWS.windows);
  assert.equal(last.providers[0].error?.code, 'unauthorized');
  assert.equal(last.providers[1].windows?.[0].used_pct, 10);
});

test('quota window helpers clamp malformed percentages and format resets', () => {
  assert.equal(clampQuotaPercent(150), 100);
  assert.equal(clampQuotaPercent(-5), 0);
  assert.equal(clampQuotaPercent(Number.NaN), 0);
  assert.equal(clampQuotaPercent(30.6), 31);
  assert.equal(quotaWindowLimited({ key: 'a', label: 'A', used_pct: 100 }), true);
  assert.equal(quotaWindowLimited({ key: 'a', label: 'A', used_pct: 10, limited: true }), true);
  assert.equal(quotaWindowLimited({ key: 'a', label: 'A', used_pct: 10 }), false);
  assert.equal(formatQuotaResetTime('2026-11-21T15:00:00.000Z'), 'Resets 2026-11-21 15:00 UTC');
  assert.equal(formatQuotaResetTime('not-a-date'), '');
  assert.equal(formatQuotaResetTime(undefined), '');
});
