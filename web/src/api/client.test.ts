import test from 'node:test';
import assert from 'node:assert/strict';
import {
  SettingsApiError,
  cancelProviderOAuth,
  cancelSession,
  createModelAlias,
  createProvider,
  createSession,
  deleteModelAlias,
  deleteProvider,
  deleteSession,
  discoverProvider,
  fetchConfig,
  fetchProviderQuotas,
  fetchSettings,
  getSession,
  listSessions,
  patchSession,
  pollProviderOAuth,
  selectProviderOAuthOrg,
  signOutProviderOAuth,
  startChat,
  startCompact,
  startProviderOAuth,
  subscribeSession,
  testProvider,
  updateAgentSettings,
  updateModelAlias,
  updateModelContextWindow,
  updateProvider,
  updateServerSettings,
  updateToolsSettings,
} from './client.ts';
import type { Config } from '../state/types.ts';

interface FetchCall {
  url: string;
  init: RequestInit | undefined;
}

type FetchStub = (url: string, init?: RequestInit) => Response | Promise<Response>;

const CONFIG: Config = {
  default_model: 'fast',
  workdir: '/tmp',
  tools: ['read'],
  shells: ['bash', 'sh'],
  default_shell: 'bash',
  max_steps: 12,
};

function jsonResponse(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status });
}

async function withFetch(
  stub: FetchStub,
  run: (calls: FetchCall[]) => Promise<void>,
): Promise<void> {
  const calls: FetchCall[] = [];
  const original = globalThis.fetch;
  globalThis.fetch = ((input: RequestInfo | URL, init?: RequestInit) => {
    const url = typeof input === 'string' ? input : input.toString();
    calls.push({ url, init });
    return Promise.resolve(stub(url, init));
  }) as typeof fetch;
  try {
    await run(calls);
  } finally {
    globalThis.fetch = original;
  }
}

test('JSON requests parse the body, hit the expected URL, and default to GET', async () => {
  await withFetch(
    () => jsonResponse(200, CONFIG),
    async (calls) => {
      assert.deepEqual(await fetchConfig(), CONFIG);
      await fetchConfig(true);
      assert.deepEqual(
        calls.map((call) => [call.url, call.init?.method, call.init?.body, call.init?.headers]),
        [
          ['/api/config', 'GET', undefined, undefined],
          ['/api/config?refresh=1', 'GET', undefined, undefined],
        ],
      );
    },
  );

  const sessions = [{ id: 'a' }, { id: 'b' }];
  await withFetch(
    () => jsonResponse(200, sessions),
    async (calls) => {
      assert.deepEqual(await listSessions(), sessions);
      assert.equal(calls[0].url, '/api/sessions');
      assert.equal(calls[0].init?.method, 'GET');
    },
  );
});

test('provider quota fetches use the quota route and force refresh query', async () => {
  const quotas = [{ provider: 'opencode-go', windows: [{ key: 'rolling', label: '5-hour', used_pct: 30 }] }];
  await withFetch(
    () => jsonResponse(200, quotas),
    async (calls) => {
      assert.deepEqual(await fetchProviderQuotas(), quotas);
      await fetchProviderQuotas(true);
      assert.deepEqual(
        calls.map((call) => [call.url, call.init?.method]),
        [
          ['/api/quotas', 'GET'],
          ['/api/quotas?refresh=1', 'GET'],
        ],
      );
    },
  );
});

test('non-2xx responses surface the trimmed server error text for every endpoint', async () => {
  const failure = () => new Response('session store is locked\n', { status: 500 });
  const expected = { message: 'HTTP 500: session store is locked' };

  await withFetch(failure, async () => {
    await assert.rejects(fetchConfig(), expected);
    await assert.rejects(listSessions(), expected);
    await assert.rejects(createSession('fast'), expected);
    await assert.rejects(getSession('abc'), expected);
    await assert.rejects(patchSession('abc', { title: 't' }), expected);
    await assert.rejects(deleteSession('abc'), expected);
    await assert.rejects(cancelSession('abc'), expected);
    await assert.rejects(startChat('abc', 'hello'), expected);
    await assert.rejects(startCompact('abc'), expected);
    await assert.rejects(fetchProviderQuotas(), expected);
  });

  await withFetch(
    () => new Response('run already active', { status: 409 }),
    async () => {
      await assert.rejects(startChat('abc', 'hello'), { message: 'HTTP 409: run already active' });
    },
  );
});

test('an empty error body falls back to the failure label of the request', async () => {
  await withFetch(
    () => new Response('', { status: 502 }),
    async () => {
      await assert.rejects(fetchConfig(), { message: 'HTTP 502: failed to load config' });
      await assert.rejects(getSession('abc'), { message: 'HTTP 502: failed to load session' });
      await assert.rejects(cancelSession('abc'), { message: 'HTTP 502: failed to cancel the run' });
      await assert.rejects(startChat('abc', 'hello'), {
        message: 'HTTP 502: failed to send the message',
      });
    },
  );
});

test('requests with a body send JSON while bodyless requests send no content type', async () => {
  await withFetch(
    () => jsonResponse(200, {}),
    async (calls) => {
      await createSession('fast');
      await createSession();
      await patchSession('a b', { model: 'fast' });
      await patchSession('a b', { shell: 'powershell' });
      await cancelSession('a b');
      await startCompact('abc', 'focus on tests');
      await startCompact('abc');
      await deleteSession('a b');

      assert.deepEqual(
        calls.map((call) => [
          call.url,
          call.init?.method,
          call.init?.headers,
          call.init?.body,
        ]),
        [
          ['/api/sessions', 'POST', { 'Content-Type': 'application/json' }, '{"model":"fast"}'],
          ['/api/sessions', 'POST', { 'Content-Type': 'application/json' }, '{}'],
          [
            '/api/sessions/a%20b',
            'PATCH',
            { 'Content-Type': 'application/json' },
            '{"model":"fast"}',
          ],
          [
            '/api/sessions/a%20b',
            'PATCH',
            { 'Content-Type': 'application/json' },
            '{"shell":"powershell"}',
          ],
          ['/api/sessions/a%20b/cancel', 'POST', undefined, undefined],
          [
            '/api/sessions/abc/compact',
            'POST',
            { 'Content-Type': 'application/json' },
            '{"instructions":"focus on tests"}',
          ],
          ['/api/sessions/abc/compact', 'POST', { 'Content-Type': 'application/json' }, '{}'],
          ['/api/sessions/a%20b', 'DELETE', undefined, undefined],
        ],
      );
    },
  );
});

test('deleteSession treats 404 as already gone and other statuses as failures', async () => {
  await withFetch(
    () => new Response('session not found', { status: 404 }),
    async (calls) => {
      await deleteSession('abc');
      assert.equal(calls[0].url, '/api/sessions/abc');
      assert.equal(calls[0].init?.method, 'DELETE');
    },
  );
  await withFetch(
    () => new Response('disk full', { status: 500 }),
    async () => {
      await assert.rejects(deleteSession('abc'), { message: 'HTTP 500: disk full' });
    },
  );
});

test('cancelSession reports whether the server actually cancelled an active run', async () => {
  await withFetch(
    () => jsonResponse(200, { cancelled: true }),
    async () => {
      assert.equal(await cancelSession('abc'), true);
    },
  );
  await withFetch(
    () => jsonResponse(200, { cancelled: false }),
    async () => {
      assert.equal(await cancelSession('abc'), false);
    },
  );
});

test('startChat and startCompact return the accepted turn view', async () => {
  const turn = { id: 'turn-1', kind: 'chat', state: 'running' };
  await withFetch(
    () => jsonResponse(202, turn),
    async (calls) => {
      assert.deepEqual(await startChat('a b', 'hello'), turn);
      assert.deepEqual(await startCompact('abc', 'focus'), { ...turn });
      assert.deepEqual(
        calls.map((call) => [call.url, call.init?.method, call.init?.body]),
        [
          ['/api/sessions/a%20b/chat', 'POST', '{"message":"hello"}'],
          ['/api/sessions/abc/compact', 'POST', '{"instructions":"focus"}'],
        ],
      );
    },
  );
});

test('subscribeSession parses session events and closes its EventSource', async () => {
  const created: FakeEventSource[] = [];
  class FakeEventSource {
    url: string;
    onmessage: ((event: { data: string }) => void) | null = null;
    onerror: (() => void) | null = null;
    closed = false;
    constructor(url: string) {
      this.url = url;
      created.push(this);
    }
    close() {
      this.closed = true;
    }
  }
  const original = globalThis.EventSource;
  globalThis.EventSource = FakeEventSource as unknown as typeof EventSource;
  try {
    const events: unknown[] = [];
    const errors: Error[] = [];
    const close = subscribeSession(
      'a b',
      (event) => events.push(event),
      (error) => errors.push(error),
    );
    const source = created[0];
    assert.equal(source.url, '/api/sessions/a%20b/events');
    source.onmessage?.({ data: '{"type":"snapshot","session":{"id":"a b"}}' });
    source.onmessage?.({ data: '{"type":"turn","turn":{"id":"t1","state":"running"}}' });
    source.onmessage?.({ data: '{nope' });
    source.onerror?.();
    assert.equal(events.length, 2);
    assert.equal(errors.length, 2);
    close();
    assert.equal(source.closed, true);
  } finally {
    globalThis.EventSource = original;
  }
});

test('settings requests use no-store GET and encode delete revisions', async () => {
  await withFetch(
    () => jsonResponse(200, { revision: 1 }),
    async (calls) => {
      await fetchSettings();
      await deleteProvider('my provider', 4);
      await deleteModelAlias('a/b', 9);
      assert.deepEqual(
        calls.map((call) => [call.url, call.init?.method, call.init?.cache]),
        [
          ['/api/settings', 'GET', 'no-store'],
          ['/api/settings/providers/my%20provider?base_revision=4', 'DELETE', undefined],
          ['/api/settings/models/a%2Fb?base_revision=9', 'DELETE', undefined],
        ],
      );
    },
  );
});

test('settings JSON errors map to SettingsApiError while non-JSON errors keep the HTTP text', async () => {
  await withFetch(
    () =>
      new Response(
        JSON.stringify({
          code: 'in_use',
          message: 'provider is referenced',
          field: 'name',
          used_by: ['models.fast'],
        }),
        { status: 409 },
      ),
    async () => {
      const failure = await createProvider(
        {
          name: 'p',
          type: 'openai',
          auth_method: 'api_key',
          base_url: 'https://x.test/v1',
          auto_discover: true,
          header_timeout_sec: 0,
          chunk_idle_timeout_sec: 0,
          api_key: { action: 'clear' },
        },
        1,
      ).catch((err: unknown) => err);
      assert.ok(failure instanceof SettingsApiError);
      assert.equal(failure.code, 'in_use');
      assert.equal(failure.message, 'provider is referenced');
      assert.equal(failure.field, 'name');
      assert.deepEqual(failure.usedBy, ['models.fast']);
    },
  );
  await withFetch(
    () => new Response('disk full\n', { status: 500 }),
    async () => {
      await assert.rejects(fetchSettings(), { message: 'HTTP 500: disk full' });
    },
  );
});

test('provider oauth endpoints encode names and login ids, and cancel accepts 204', async () => {
  const login = {
    login_id: 'login-1',
    user_code: 'ABCD',
    verification_uri: 'https://verify.test',
    verification_uri_complete: 'https://verify.test?code=ABCD',
    expires_in: 600,
    interval: 5,
  };
  await withFetch(
    () => jsonResponse(200, login),
    async (calls) => {
      assert.deepEqual(await startProviderOAuth('my provider'), login);
      assert.equal(calls[0].url, '/api/settings/providers/my%20provider/oauth/device');
      assert.equal(calls[0].init?.method, 'POST');
      assert.equal(calls[0].init?.body, undefined);
    },
  );
  await withFetch(
    () => jsonResponse(200, { status: 'pending', interval: 5 }),
    async (calls) => {
      assert.deepEqual(await pollProviderOAuth('p/q', 'login 1'), { status: 'pending', interval: 5 });
      assert.equal(calls[0].url, '/api/settings/providers/p%2Fq/oauth/device/login%201');
      assert.equal(calls[0].init?.method, 'GET');
      assert.equal(calls[0].init?.cache, 'no-store');
    },
  );
  await withFetch(
    () => jsonResponse(200, { revision: 3 }),
    async (calls) => {
      assert.deepEqual(await selectProviderOAuthOrg('p q', 'l/1', 'org-1'), { revision: 3 });
      assert.equal(calls[0].url, '/api/settings/providers/p%20q/oauth/device/l%2F1/org');
      assert.equal(calls[0].init?.method, 'POST');
      assert.deepEqual(calls[0].init?.headers, { 'Content-Type': 'application/json' });
      assert.equal(calls[0].init?.body, '{"org_id":"org-1"}');
    },
  );
  await withFetch(
    () => new Response(null, { status: 204 }),
    async (calls) => {
      assert.equal(await cancelProviderOAuth('a b', 'l 1'), undefined);
      assert.equal(calls[0].url, '/api/settings/providers/a%20b/oauth/device/l%201');
      assert.equal(calls[0].init?.method, 'DELETE');
      assert.equal(calls[0].init?.body, undefined);
    },
  );
  await withFetch(
    () => jsonResponse(200, { revision: 4 }),
    async (calls) => {
      assert.deepEqual(await signOutProviderOAuth('a b', 7), { revision: 4 });
      assert.equal(calls[0].url, '/api/settings/providers/a%20b/oauth?base_revision=7');
      assert.equal(calls[0].init?.method, 'DELETE');
      assert.equal(calls[0].init?.cache, undefined);
    },
  );
});

test('signOutProviderOAuth surfaces revision conflicts as SettingsApiError', async () => {
  await withFetch(
    () =>
      new Response(
        JSON.stringify({ code: 'revision_conflict', message: 'settings changed' }),
        { status: 409 },
      ),
    async () => {
      const failure = await signOutProviderOAuth('go', 5).catch((err: unknown) => err);
      assert.ok(failure instanceof SettingsApiError);
      assert.equal(failure.code, 'revision_conflict');
      assert.equal(failure.message, 'settings changed');
    },
  );
});

test('settings auth_failed errors map to SettingsApiError and cancel propagates errors', async () => {
  const authFailed = () =>
    new Response(JSON.stringify({ code: 'auth_failed', message: 'OpenCode sign-in failed' }), {
      status: 502,
    });
  await withFetch(authFailed, async () => {
    const failure = await startProviderOAuth('go').catch((err: unknown) => err);
    assert.ok(failure instanceof SettingsApiError);
    assert.equal(failure.code, 'auth_failed');
    assert.equal(failure.message, 'OpenCode sign-in failed');
    const pollFailure = await pollProviderOAuth('go', 'l1').catch((err: unknown) => err);
    assert.ok(pollFailure instanceof SettingsApiError);
    assert.equal(pollFailure.code, 'auth_failed');
    const cancelFailure = await cancelProviderOAuth('go', 'l1').catch((err: unknown) => err);
    assert.ok(cancelFailure instanceof SettingsApiError);
    assert.equal(cancelFailure.code, 'auth_failed');
  });
});

test('every settings endpoint uses the expected method, encoded URL, headers, and body', async () => {
  const json = { 'Content-Type': 'application/json' };
  await withFetch(
    () => jsonResponse(200, { revision: 1 }),
    async (calls) => {
      await fetchSettings();
      await createProvider(
        {
          name: 'p',
          type: 'openai',
          auth_method: 'api_key',
          base_url: 'https://x.test/v1',
          auto_discover: true,
          header_timeout_sec: 0,
          chunk_idle_timeout_sec: 0,
          api_key: { action: 'clear' },
        },
        1,
      );
      await updateProvider(
        'a b',
        {
          type: 'openai',
          auth_method: 'api_key',
          base_url: 'https://x.test/v1',
          auto_discover: false,
          header_timeout_sec: 0,
          chunk_idle_timeout_sec: 0,
          api_key: { action: 'keep' },
        },
        2,
      );
      await deleteProvider('a b', 3);
      await testProvider({
        name: 'p',
        type: 'openai',
        auth_method: 'api_key',
        base_url: 'https://x.test/v1',
        auto_discover: true,
        header_timeout_sec: 0,
        chunk_idle_timeout_sec: 0,
        api_key: { action: 'set', value: 'k' },
      });
      await discoverProvider('a b');
      await createModelAlias(
        {
          alias: 'fast',
          provider: 'p',
          model: 'm',
          name: '',
          context_window: 0,
        },
        4,
      );
      await updateModelAlias(
        'a/b',
        {
          provider: 'p',
          model: 'm',
          name: 'N',
          context_window: 64000,
        },
        5,
      );
      await deleteModelAlias('a/b', 6);
      await updateModelContextWindow('p/dynamic', 32000, 7);
      await updateAgentSettings(
        {
          default_model: '',
          max_steps: 12,
          system_prompt: 's',
          append_system_prompt: 'a',
          compaction: {
            enabled: true,
            reserve_tokens: 1,
            keep_recent_tokens: 2,
            model: '',
          },
          subagents: { max_depth: 2 },
        },
        8,
      );
      await updateToolsSettings(
        {
          shell: { default_timeout_sec: 1, max_timeout_sec: 2, spill_retention_days: 3 },
        },
        9,
      );
      await updateServerSettings({ addr: '127.0.0.1:8080' }, 10);

      assert.deepEqual(
        calls.map((call) => [
          call.url,
          call.init?.method,
          call.init?.headers,
          call.init?.body,
          call.init?.cache,
        ]),
        [
          ['/api/settings', 'GET', undefined, undefined, 'no-store'],
          [
            '/api/settings/providers?base_revision=1',
            'POST',
            json,
            '{"name":"p","type":"openai","auth_method":"api_key","base_url":"https://x.test/v1","auto_discover":true,"header_timeout_sec":0,"chunk_idle_timeout_sec":0,"api_key":{"action":"clear"}}',
            undefined,
          ],
          [
            '/api/settings/providers/a%20b?base_revision=2',
            'PATCH',
            json,
            '{"type":"openai","auth_method":"api_key","base_url":"https://x.test/v1","auto_discover":false,"header_timeout_sec":0,"chunk_idle_timeout_sec":0,"api_key":{"action":"keep"}}',
            undefined,
          ],
          ['/api/settings/providers/a%20b?base_revision=3', 'DELETE', undefined, undefined, undefined],
          [
            '/api/settings/providers/test',
            'POST',
            json,
            '{"name":"p","type":"openai","auth_method":"api_key","base_url":"https://x.test/v1","auto_discover":true,"header_timeout_sec":0,"chunk_idle_timeout_sec":0,"api_key":{"action":"set","value":"k"}}',
            undefined,
          ],
          ['/api/settings/providers/a%20b/discover', 'POST', undefined, undefined, undefined],
          [
            '/api/settings/models?base_revision=4',
            'POST',
            json,
            '{"alias":"fast","provider":"p","model":"m","name":"","context_window":0}',
            undefined,
          ],
          [
            '/api/settings/models/a%2Fb?base_revision=5',
            'PATCH',
            json,
            '{"provider":"p","model":"m","name":"N","context_window":64000}',
            undefined,
          ],
          ['/api/settings/models/a%2Fb?base_revision=6', 'DELETE', undefined, undefined, undefined],
          [
            '/api/settings/model-context?base_revision=7',
            'PATCH',
            json,
            '{"model":"p/dynamic","context_window":32000}',
            undefined,
          ],
          [
            '/api/settings/agent?base_revision=8',
            'PATCH',
            json,
            '{"default_model":"","max_steps":12,"system_prompt":"s","append_system_prompt":"a","compaction":{"enabled":true,"reserve_tokens":1,"keep_recent_tokens":2,"model":""},"subagents":{"max_depth":2}}',
            undefined,
          ],
          [
            '/api/settings/tools?base_revision=9',
            'PATCH',
            json,
            '{"shell":{"default_timeout_sec":1,"max_timeout_sec":2,"spill_retention_days":3}}',
            undefined,
          ],
          [
            '/api/settings/server?base_revision=10',
            'PATCH',
            json,
            '{"addr":"127.0.0.1:8080"}',
            undefined,
          ],
        ],
      );
    },
  );
});

test('general requests pass the abort signal through and propagate an abort rejection', async () => {
  const controller = new AbortController();
  const seen: Array<AbortSignal | undefined> = [];
  await withFetch(
    (_url, init) => {
      seen.push(init?.signal ?? undefined);
      return new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener('abort', () => {
          reject(new DOMException('The operation was aborted.', 'AbortError'));
        });
      });
    },
    async () => {
      const pending = getSession('abc', controller.signal);
      controller.abort();
      await assert.rejects(pending, { name: 'AbortError' });
      assert.equal(seen[0], controller.signal);
    },
  );
});

test('settings requests without a body send no JSON content type and still decode settings errors', async () => {
  await withFetch(
    () =>
      new Response(JSON.stringify({ code: 'not_found', message: 'missing', field: 'name' }), {
        status: 404,
      }),
    async (calls) => {
      const failure = await cancelProviderOAuth('a b', 'login 1').catch((err: unknown) => err);
      assert.ok(failure instanceof SettingsApiError);
      assert.equal(failure.code, 'not_found');
      assert.equal(failure.field, 'name');
      assert.equal(calls[0].url, '/api/settings/providers/a%20b/oauth/device/login%201');
      assert.equal(calls[0].init?.method, 'DELETE');
      assert.equal(calls[0].init?.headers, undefined);
      assert.equal(calls[0].init?.body, undefined);
    },
  );
});
