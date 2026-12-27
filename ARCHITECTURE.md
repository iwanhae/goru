# Architecture

## What goru is

- `main.go` wires store, `config.json`, tool registry, agent, runtime, and server into one `http.Server` with graceful shutdown. `internal/server` embeds the built web
  bundle (`//go:embed all:web/dist`), serves the SPA plus a JSON API with chat over SSE, and reaches `internal/runtime` only through the `Service` interface, serializing
  its DTOs (`internal/runtime/types.go`) directly.
- Tools execute automatically, without approval prompts or path sandboxing: `resolvePath` (`internal/tool/tool.go`) accepts absolute paths (README).
- State lives on disk under the goru home (layout in README), owned by `internal/store`: `config.json` (written atomically, reloaded when its mtime or size changes —
  README) and `sessions/<id>.jsonl` (`0600`, append-only; record types `meta`, `message` (legacy single), `messages` (one step, so a torn write drops or keeps the whole
  step), `compaction`).

## Layers as a dependency direction

- Dependencies point downward: backend `main.go` → `internal/server` → `internal/runtime` → `{internal/agent, internal/store, internal/llm, internal/tool}` → `internal/llm`;
  frontend `state ← api/client.ts ← hooks ← App.tsx` and `state ← components ← App.tsx`. A new layer is registered, with the layers it may import, in `allowedLayerImports`
  (`tools/gorulint/rules_arch.go`) or `LAYERS`/`ALLOWED_LAYER_IMPORTS` (`web/eslint.config.js`), enforced by `arch/layer-imports` and `goru/layer-boundaries`.
- `internal/server` is transport only; `internal/runtime` orchestrates and owns the session registry; `internal/agent` runs the ReAct loop; `internal/llm` alone talks to a
  provider, as an HTTP client (`arch/no-http-in-core`).

## One chat turn, end to end

1. `POST /api/sessions/{id}/chat` reaches `handleChat`, which checks the body and calls `Service.Chat` with `r.Context()` (so a client disconnect cancels the run like
   `/cancel`) and the stream's `start` and `send` callbacks, each flushed immediately; `send` frames each `agent.Event` as an SSE event.
2. `Runtime.Chat` looks up the session, loads its transcript on first use, and `beginRun` reserves it (`ErrSessionRunning` for a second concurrent run). `openTurnLocked`
   persists the user message, plus the derived title while untitled, as one `store.AppendTurn` batch and updates `sess.entries` and `sess.meta` only after it succeeds.
   Only then does `start` open the SSE stream, which is why a failed opening write still gets a plain reply and only a failed later write ends an open stream (README).
3. `Agent.Run` loops per step: emit `step_start`; run pre-step auto compaction once the context estimate crosses the reserve threshold (README); stream `Provider.Chat` as
   `reasoning_delta`/`assistant_delta`; then either `tool_call` → `Registry.Execute` (live `tool_output_delta` for `bash`) → `tool_result`, or the final answer and `done`.
4. The agent never persists: it reports each step's messages through `OnStepMessages` and compactions through `OnCompaction`, and the runtime turns those into
   `store.AppendMessages` (one `messages` record per step) and `store.AppendCompaction` before touching memory; a failed write fails the run (README).
5. Transcripts are append-only JSONL: before every append `repairTornTail` truncates a crash-cut trailing record and refuses an append to a non-empty file with no record
   boundary (a 0-byte file passes); loading drops an unterminated last line and stops at the first unparseable one.
6. A step that ends with unanswered tool calls (`closeStep`) records an error tool result for each, so no `tool_call` is left dangling; on the request side
   (`appendCompletedToolResults`) they get a synthetic `[not run: …]` result, and a call recorded without an id takes the id of the result at its position only when no
   other call of the step holds it (otherwise a generated one), so every call pairs with exactly one result under a non-empty id; `messagesToTimeline`
   (`web/src/state/restore.ts`) applies the same adoption rule and shows an id-less call that cannot adopt as interrupted.
7. `POST .../cancel` cancels the run context; `Agent.Run` observes the cancellation at the next check — before a step, between tool calls (step 6's unanswered-call path),
   or as the provider's read error — and aborts (event in README). `DELETE` is disk-first too: the registry entry is dropped and the run cancelled only after the
   transcript is gone (`fs.ErrNotExist` tolerated); the contract is in README.

## Frontend state ownership (`web/src`)

- Only `api/client.ts` calls `fetch`; only `state/storage.ts` touches `localStorage`, `sessionStorage`, `location`, and `history`.
- `state/timeline.ts` holds the pure timeline reducers, switching exhaustively over the `AgentEvent` union (`state/types.ts`); `state/stream.ts` settles how a stream ends
  (failure or cancel); `state/workspace.ts` holds the pure workspace helpers.
- Latest-value refs are assigned during render (`ref.current = value` right after `useRef`) or where a change starts; that is safe only because no render is ever discarded,
  which is why concurrent features are banned (`no-restricted-imports`, `no-restricted-syntax`).

## Conventions a lint cannot check

- Disk-first ordering: write through `internal/store` before mutating in-memory state, and surface write failures as errors that fail the run or request.
- `api_key` is persisted only in `internal/store` and reaches `internal/llm` only through `OpenAIProviderFactory` (`internal/runtime/catalog.go`); it never appears in
  runtime/server DTOs or HTTP responses (`security/no-apikey-json-leak`; the e2e suite's `assertNoSecretLeak`).
- Exemptions are deliberate and few, and what no lint sees is reviewed by hand:
  - Exempt: test files, from the size caps, `arch/no-swallowed-error` (production `internal/` files only), `arch/no-direct-persistence`, and `goru/no-raw-colors`;
    and the owner tests (`src/api/*.test.ts`, `state/storage.test.ts`), from the fetch/storage bans.
  - Exempt: the pre-paint theme script in `web/index.html` may read `localStorage`; gosec excludes live in `.golangci.yml` (G705 only for `internal/server/server.go`).
  - Exempt: `arch/no-http-in-core` lets core tests import `net/http/httptest` and skips `internal/llm` tests entirely.
  - Exempt: `arch/no-fatal-outside-main` skips any `package main` file named `main.go` and, in test-only files (`*_test.go` and files outside the default build,
    such as the `//go:build e2e` helpers), `TestMain` and `Fatal*` on a testing handle.
  - Unseen by `arch/no-swallowed-error`: the accepted skip-and-continue in list/load loops and bare `return`, `log.New`/`slog` loggers, and `else` branches.
  - Unseen by `arch/no-init-func`: package-level `var` initialisers, which run like `init()`.
  - Unseen by `security/no-apikey-json-leak`: a credential renamed without `apikey`; a DTO built in another package; a store config in an `any` or interface field, a
    map value in a composite literal, or a function-typed field (`func(store.Config)`).
  - Unseen by `arch/no-direct-persistence`: a file handle handed into `internal/agent` through `any` or an interface.
  - Unseen by the web global bans: a `window` alias, member chains other than `frames[…]`, computed access.
  - Unseen by `goru/no-raw-colors`: a named colour inside another function, a `data:` URL, or a template with expressions; URL-encoded colour functions inside a `data:`
    URL; a non-hex CSS escape (`r\g b(`).
  - Unseen by the `setTimeline` check: an alias through a function parameter or `React.useState`; a concurrent name re-aliased from a local.
  - Unseen by every lint: `web/index.html`, whose theme key is pinned by `TestEmbeddedIndexHTMLThemeKeyMatchesStorageThemeKey`.

## Security posture

By deliberate owner decision the HTTP layer does no HTTP-security work; README states the contract and the net/http-written exceptions. Every error response of goru's own
handlers is therefore written by `writePlainText` in `internal/server/server.go`, never by `http.Error`/`http.NotFound`, which would add `X-Content-Type-Options: nosniff`.
What is validated serves correctness and robustness, not HTTP security; tool limits bound resource use only (numbers in README):

- `base_url` (`validateBaseURL` in `internal/store/config.go`): `/chat/completions` and `/models` are appended to its path and credentials belong in `api_key` (rule in README).
- Request bodies (`decodeJSON`): JSON syntax, no trailing data, and a size cap; the `http.Server` timeouts (`newHTTPServer` in `main.go`, pinned by `main_test.go`;
  numbers in README) bound every request, so neither a rejected nor an unread body can hold a connection open.
- API keys (`internal/llm/openai.go`): a key of at least `minRedactableKeyLength` characters is replaced by `***` in upstream error text; `OpenAIProviderFactory` emits the
  cleartext-key warning README documents.

## How to extend

- **Tool**: implement `tool.Tool` (`Spec`, `Execute`) in `internal/tool` and register it in `buildRegistry` (`main.go`); live output reaches the agent through the
  package-private `emitOutput`.
- **API endpoint**: add a handler and route in `routes()`, a `Runtime` method, and its signature on `Service`.
- **SSE event field**: add it to `agent.Event` (`internal/agent/agent.go`), then to `AgentEvent` in `web/src/state/types.ts` and the matching reducer case in
  `web/src/state/timeline.ts`.
- **Config field**: add it to the config structs in `internal/store/config.go` and to `normalizeAndValidate`, which fills the defaults; the default `config.json` block
  in `README.md` is pinned to `DefaultConfig()` by a store test.
- **Lint rule**: add the check to `tools/gorulint` with passing and failing fixtures in `tools/gorulint/main_test.go`; add e2e probes only for what the CLI can prove.
