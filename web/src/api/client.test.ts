import test from 'node:test';
import assert from 'node:assert/strict';
import {
  SettingsApiError,
  cancelSession,
  compactSession,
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
  streamChat,
  testProvider,
  updateAgentSettings,
  updateModelAlias,
  updateModelContextWindow,
  updateProvider,
  updateServerSettings,
  updateToolsSettings,
} from './client.ts';
import type { AgentEvent, Config } from '../state/types.ts';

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

function chunkedResponse(chunks: string[]): Response {
  const encoder = new TextEncoder();
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) {
        controller.enqueue(encoder.encode(chunk));
      }
      controller.close();
    },
  });
  return new Response(stream, { status: 200 });
}

async function collectEvents(): Promise<AgentEvent[]> {
  const events: AgentEvent[] = [];
  await streamChat('abc', 'hello', (event) => events.push(event));
  return events;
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
    await assert.rejects(compactSession('abc'), expected);
    await assert.rejects(fetchProviderQuotas(), expected);
  });

  await withFetch(
    () => new Response('run already active', { status: 409 }),
    async () => {
      await assert.rejects(collectEvents(), { message: 'HTTP 409: run already active' });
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
      await assert.rejects(collectEvents(), {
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
      await compactSession('abc', 'focus on tests');
      await compactSession('abc');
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

test('compactSession forwards its abort signal so Stop can cancel a manual compaction', async () => {
  const controller = new AbortController();
  const entry = { id: 'c1', trigger: 'manual', first_kept_index: 1, at_message_index: 2, tokens_before: 10, summary: 's' };
  await withFetch(
    () => jsonResponse(200, entry),
    async (calls) => {
      assert.deepEqual(await compactSession('abc', 'focus', controller.signal), entry);
      assert.equal(calls[0].init?.signal, controller.signal);
      assert.equal(calls[0].init?.body, '{"instructions":"focus"}');
      await compactSession('abc');
      assert.equal(calls[1].init?.signal, undefined);
      assert.equal(calls[1].init?.body, '{}');
    },
  );
});

test('streamChat parses SSE frames split across chunk boundaries and forwards the signal', async () => {
  const controller = new AbortController();
  const seen: FetchCall[] = [];
  await withFetch(
    (url, init) => {
      seen.push({ url, init });
      return chunkedResponse([
        ': keep-alive\n\n',
        'data: {"type":"step_',
        'start","step":1,"max_steps":4}\n',
        '\ndata: {"type":"tool_output_delta","tool_call_id":"c1","output":"a\\nb"}\r\n\r\n',
        'data: {"type":"error",\ndata: "error":"boom"}\n\n',
        'data: {"type":"done"}',
      ]);
    },
    async () => {
      const events: AgentEvent[] = [];
      await streamChat('a b', 'hello', (event) => events.push(event), controller.signal);
      assert.deepEqual(events, [
        { type: 'step_start', step: 1, max_steps: 4 },
        { type: 'tool_output_delta', tool_call_id: 'c1', output: 'a\nb' },
        { type: 'error', error: 'boom' },
        { type: 'done' },
      ]);
      assert.equal(seen[0].url, '/api/sessions/a%20b/chat');
      assert.equal(seen[0].init?.method, 'POST');
      assert.equal(seen[0].init?.body, '{"message":"hello"}');
      assert.equal(seen[0].init?.signal, controller.signal);
    },
  );
});

test('streamChat rejects a stream that closes without a terminal event and malformed payloads', async () => {
  await withFetch(
    () => chunkedResponse(['data: {"type":"step_start"}\n\n', 'data: {"type":"done"}\n\n']),
    async () => {
      assert.deepEqual(await collectEvents(), [{ type: 'step_start' }, { type: 'done' }]);
    },
  );
  await withFetch(
    () => chunkedResponse(['data: {"type":"assistant_delta","text":"partial"}\n\n']),
    async () => {
      await assert.rejects(collectEvents(), {
        message: 'Stream closed before the run finished',
      });
    },
  );
  await withFetch(
    () => chunkedResponse(['data: {"type":"done"}\n\ndata: {nope}\n\n']),
    async () => {
      await assert.rejects(collectEvents(), { message: 'Malformed server event: {nope}' });
    },
  );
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
      const failure = await createProvider({
        base_revision: 1,
        name: 'p',
        type: 'openai',
        base_url: 'https://x.test/v1',
        auto_discover: true,
        header_timeout_sec: 0,
        chunk_idle_timeout_sec: 0,
        api_key: { action: 'clear' },
      }).catch((err: unknown) => err);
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

test('every settings endpoint uses the expected method, encoded URL, headers, and body', async () => {
  const json = { 'Content-Type': 'application/json' };
  await withFetch(
    () => jsonResponse(200, { revision: 1 }),
    async (calls) => {
      await fetchSettings();
      await createProvider({
        base_revision: 1,
        name: 'p',
        type: 'openai',
        base_url: 'https://x.test/v1',
        auto_discover: true,
        header_timeout_sec: 0,
        chunk_idle_timeout_sec: 0,
        api_key: { action: 'clear' },
      });
      await updateProvider('a b', {
        base_revision: 2,
        type: 'openai',
        base_url: 'https://x.test/v1',
        auto_discover: false,
        header_timeout_sec: 0,
        chunk_idle_timeout_sec: 0,
        api_key: { action: 'keep' },
      });
      await deleteProvider('a b', 3);
      await testProvider({
        name: 'p',
        type: 'openai',
        base_url: 'https://x.test/v1',
        auto_discover: true,
        header_timeout_sec: 0,
        chunk_idle_timeout_sec: 0,
        api_key: { action: 'set', value: 'k' },
      });
      await discoverProvider('a b');
      await createModelAlias({
        base_revision: 4,
        alias: 'fast',
        provider: 'p',
        model: 'm',
        name: '',
        context_window: 0,
      });
      await updateModelAlias('a/b', {
        base_revision: 5,
        provider: 'p',
        model: 'm',
        name: 'N',
        context_window: 64000,
      });
      await deleteModelAlias('a/b', 6);
      await updateModelContextWindow('p/dynamic', 32000, 7);
      await updateAgentSettings({
        base_revision: 8,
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
      });
      await updateToolsSettings({
        base_revision: 9,
        shell: { default_timeout_sec: 1, max_timeout_sec: 2, spill_retention_days: 3 },
      });
      await updateServerSettings({ base_revision: 10, addr: '127.0.0.1:8080' });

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
            '/api/settings/providers',
            'POST',
            json,
            '{"base_revision":1,"name":"p","type":"openai","base_url":"https://x.test/v1","auto_discover":true,"header_timeout_sec":0,"chunk_idle_timeout_sec":0,"api_key":{"action":"clear"}}',
            undefined,
          ],
          [
            '/api/settings/providers/a%20b',
            'PATCH',
            json,
            '{"base_revision":2,"type":"openai","base_url":"https://x.test/v1","auto_discover":false,"header_timeout_sec":0,"chunk_idle_timeout_sec":0,"api_key":{"action":"keep"}}',
            undefined,
          ],
          ['/api/settings/providers/a%20b?base_revision=3', 'DELETE', undefined, undefined, undefined],
          [
            '/api/settings/providers/test',
            'POST',
            json,
            '{"name":"p","type":"openai","base_url":"https://x.test/v1","auto_discover":true,"header_timeout_sec":0,"chunk_idle_timeout_sec":0,"api_key":{"action":"set","value":"k"}}',
            undefined,
          ],
          ['/api/settings/providers/a%20b/discover', 'POST', undefined, undefined, undefined],
          [
            '/api/settings/models',
            'POST',
            json,
            '{"base_revision":4,"alias":"fast","provider":"p","model":"m","name":"","context_window":0}',
            undefined,
          ],
          [
            '/api/settings/models/a%2Fb',
            'PATCH',
            json,
            '{"base_revision":5,"provider":"p","model":"m","name":"N","context_window":64000}',
            undefined,
          ],
          ['/api/settings/models/a%2Fb?base_revision=6', 'DELETE', undefined, undefined, undefined],
          [
            '/api/settings/model-context',
            'PATCH',
            json,
            '{"base_revision":7,"model":"p/dynamic","context_window":32000}',
            undefined,
          ],
          [
            '/api/settings/agent',
            'PATCH',
            json,
            '{"base_revision":8,"default_model":"","max_steps":12,"system_prompt":"s","append_system_prompt":"a","compaction":{"enabled":true,"reserve_tokens":1,"keep_recent_tokens":2,"model":""}}',
            undefined,
          ],
          [
            '/api/settings/tools',
            'PATCH',
            json,
            '{"base_revision":9,"shell":{"default_timeout_sec":1,"max_timeout_sec":2,"spill_retention_days":3}}',
            undefined,
          ],
          [
            '/api/settings/server',
            'PATCH',
            json,
            '{"base_revision":10,"addr":"127.0.0.1:8080"}',
            undefined,
          ],
        ],
      );
    },
  );
});
