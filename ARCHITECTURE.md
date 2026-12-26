# Architecture

The big-picture design of goru for contributors and coding agents. `README.md` stays the source of truth for usage and configuration, and every rule a linter can check is enforced by `make lint` with an actionable message; this file documents once what a lint cannot check.

## What goru is

- One Go binary built from the standard library only (`go.mod` has no `require`; `arch/zero-external-deps`). `main.go` is the composition root: it opens the store, ensures `config.json`, builds the tool registry, wires agent → runtime → server into an `http.Server`, and shuts down gracefully on SIGINT/SIGTERM.
- `internal/server` embeds the built web bundle (`//go:embed all:web/dist` in `internal/server/server.go`) and serves the SPA plus a JSON API; chat streams over SSE.
- `internal/server` reaches `internal/runtime` through the `Service` interface and serializes its DTOs (`internal/runtime/types.go`) directly.
- `internal/llm` talks to OpenAI-compatible endpoints: streaming `POST {base_url}/chat/completions` and `GET {base_url}/models` discovery (`internal/llm/openai.go`).
- State lives on disk under the goru home (`$GORU_HOME`, else `$HOME/.goru`; `internal/store/store.go`): `config.json` (0600, written atomically via temp file + rename, hot-reloaded when its mtime or size changes), `sessions/<id>.jsonl` (0600, append-only records of type `meta`, `message`, or `compaction`), and `tmp/bash/goru-bash-*.log` spill files pruned at startup.

## Backend layers and the enforced import DAG

`allowedLayerImports` in `tools/gorulint/rules_arch.go` enforces exactly: `server → runtime`; `runtime → {agent, store, llm, tool}`; `agent → {llm, tool}`; `store → llm`; `tool → llm`; `llm →` no internal package. Never import upward or sideways; an `internal/<package>` missing from that map fails `arch/layer-imports`.

- `main.go` sits outside `internal/` and is exempt because it wires every layer; it also holds the only `log.Fatal` (`arch/no-fatal-outside-main`).
- `arch/no-http-in-core`: `runtime`, `agent`, `store`, and `tool` never import `net/http` (tests may import `net/http/httptest`); `llm` uses `net/http` only as a client, so handlers, muxes, servers, and `httptest` in production files are rejected.
- Test files obey the same import rules as production files.

## One chat turn, end to end

1. `POST /api/sessions/{id}/chat` reaches `handleChat` (`internal/server/server.go`); `decodeJSON` enforces JSON syntax and the 1 MiB cap, then calls `Service.Chat` with the stream's `start` and `send` callbacks. Each event is one `data: <JSON>\n\n` frame of `agent.Event`.
2. `Runtime.Chat` (`internal/runtime/session_run.go`) looks up the session, loads its transcript on first use, and `beginRun` reserves it, so a second concurrent run gets `409`. `modelCatalog` (`internal/runtime/catalog.go`) resolves the model and builds one `llm` provider per configured provider; `OpenAIProviderFactory` (same file, the only `llm.NewOpenAIProvider` caller outside `internal/llm`) is the single place a resolved `api_key` passes from `store` to `llm`.
3. A turn opens with one durable write: `openTurnLocked` persists the user message, plus the derived title while the session is untitled, as a single `store.AppendTurn` batch and updates `sess.entries` and `sess.meta` only after it succeeds. Only then does `start` open the SSE stream, so a failed write fails the request with a plain error status (`500`, or `404` once the transcript file is gone) instead of a mid-stream `error` event.
4. `Agent.Run` (`internal/agent/agent.go`) loops per step: emit `step_start`; run auto compaction when the estimated context exceeds `context_window - reserve_tokens`; stream `Provider.Chat` as `reasoning_delta`/`assistant_delta`; then either `tool_call` → `Registry.Execute` (live `tool_output_delta` for `bash`) → `tool_result`, or the final answer and `done`.
5. The agent never persists. It reports each step's messages through `OnStepMessages` and compactions through `OnCompaction`; the runtime turns those into `store.AppendMessages` and `store.AppendCompaction` before touching memory. A failed write fails the run with a terminal `error` event; every stream ends with exactly one `done` or `error`.
6. Transcripts are append-only JSONL (`internal/store/session.go`). Before every append `repairTornTail` drops a record cut short by a crash; loading stops at the first line that still does not parse (logged, later records ignored).
7. `POST .../cancel` cancels the run context, which also kills child process groups; the loop ends with an `error` event containing `context canceled`. `DELETE` removes the transcript first (`fs.ErrNotExist` tolerated) and only then drops the registry entry and cancels the run; if the file cannot be removed the session stays registered, its run keeps going, and the request fails with `500`.

## Frontend layers (`web/src`)

- `ALLOWED_LAYER_IMPORTS` in `web/eslint.config.js` enforces `state ← api/client.ts ← hooks ← App.tsx` and `state ← components ← App.tsx` (`goru/layer-boundaries`): `state` imports only itself and `node:` builtins, `api` may import `state`, `hooks` may import `state` and `api`, and `components` may import only `state` and other components. Hooks and components are siblings, so hooks used only by components (`usePopoverDismiss`, `useTicker`, `useCopyFeedback`) live under `components/`; `App.tsx` and `main.tsx` sit at the root and may import every layer.
- Only `api/client.ts` calls `fetch`; only `state/storage.ts` touches `localStorage`, `sessionStorage`, `location`, and `history`. The single exception is the pre-paint theme script in `web/index.html`, which reads `goru.theme` directly and must stay in sync with `THEME_KEY`.
- Timeline logic lives in pure reducers in `state/timeline.ts` (`reduceAgentEvent`, `finalizeStream`, …), unit-tested with `node --test`; `AgentEvent` (`state/types.ts`) is a discriminated union on `type` that `reduceAgentEvent` switches over exhaustively. `state/errors.ts` holds `errorMessage` and `state/workspace.ts` the activation sequence (`createRequestSequence`) whose tickets let hooks drop superseded requests. Hooks apply reducers through `timelineRef.current` and `commit` (`hooks/useChatStream.ts`), never through updater functions passed to `setState`.
- Latest-value refs are refreshed in two ways: during render (`ref.current = value` right after `useRef`, e.g. `callbacksRef` in `hooks/useWorkspace.ts`, `keyCancelRef` in `App.tsx`) and synchronously in the code that starts a change (`sessionIdRef.current = detail.id` in `applyDetail`; `sessionModelRef` and the context-window refs in `changeModel`/`applyContextWindow`), so guards read fresh values before the next render. The app uses no concurrent features, so no render is ever discarded.
- `npm run build` writes the bundle to `internal/server/web/dist` (`web/vite.config.ts`), which the server embeds; rebuild it whenever `web/` changes (`make dist-check`).

## Conventions a lint cannot check

- `internal/server` is transport only: no business logic, no session state.
- `internal/runtime` owns orchestration, model resolution (`catalog.go`), and the session registry (per-session `running` flag and `cancel` func).
- `internal/agent` never persists; it reports through callbacks.
- Disk-first ordering: write through `internal/store` before mutating in-memory state, and surface write failures as errors that fail the run or request.
- `api_key` is persisted only in `internal/store` and handed to `internal/llm`; it never appears in runtime/server DTOs or HTTP responses. `security/no-apikey-json-leak` guards the DTO shape, and e2e tests run `assertNoSecretLeak` (`e2e/sse_client.go`) on `/api` responses and the startup log.
- Tools execute automatically, without approval prompts or path sandboxing (`resolvePath` in `internal/tool/tool.go` accepts absolute paths); `rg` is registered only when `exec.LookPath("rg")` succeeds (`main.go`).
- Latest-value refs are refreshed during render and at the start of a change; timeline changes go through `state/` reducers.

## Security posture

By deliberate owner decision the HTTP layer performs no security-related validation: no CORS, `Origin`, `Host`, or fetch-site checks and no security headers of goru's own (`TestAPIServesAnyHostOriginAndFetchSite` and `TestResponsesCarryNoSecurityHeaders` in `internal/server/server_test.go`). The default bind is loopback, `server.New` warns on a non-loopback `server.addr`, and goru must run on a trusted network.

What is validated exists for correctness and robustness, not for HTTP security:

- `base_url` (`validateBaseURL` in `internal/store/config.go`): `http`/`https` only, a host, no credentials, no query or fragment, because `/chat/completions` and `/models` are appended to the path and credentials belong in `api_key`.
- Request bodies (`decodeJSON`): JSON syntax, no trailing data, 1 MiB cap.
- API keys (`internal/llm/openai.go`): keys of 8 or more characters are replaced by `***` in upstream error text; `OpenAIProviderFactory` warns when a key travels over plain `http` to a non-loopback host.
- Tool limits bound resource use only: `2000 lines / 50 KiB` output caps, a 32 MiB cap for `read` and `edit`, `rg` limits, and `bash` timeouts.

## Quality gates

| Concern | Gate |
|---|---|
| Layer DAG, `net/http` isolation, no `init`/`log.Fatal`/`os.Exit` outside `main.go`, no `require`, Go files ≤ 600 lines | gorulint `arch/layer-imports`, `arch/no-http-in-core`, `arch/no-fatal-outside-main`, `arch/no-init-func`, `arch/zero-external-deps`, `arch/max-file-lines` |
| No comments (Go allows only `//go:build`, `//go:debug`, `//go:embed`, `//go:generate`), no inline suppressions | gorulint `style/no-comments`; ESLint `goru/no-comments`; Stylelint `goru/no-comments` |
| `api_key` never in server/runtime DTOs | gorulint `security/no-apikey-json-leak` |
| Go static analysis, formatting, module tidiness | one `golangci-lint run --build-tags=e2e` over every package incl. `e2e/` (govet, errcheck, staticcheck, ineffassign, unused, bodyclose, errorlint, exhaustive, gosec, nilerr, noctx, gocritic), whose govet linter provides `go vet`; `gofmt` and `go mod tidy` are separate `make lint` steps |
| Web layer boundaries, hook rules, effect deps, TS/TSX ≤ 400 lines, components ≤ 12 props | ESLint `goru/layer-boundaries`, `goru/no-callback-in-effect-deps`, `react-hooks/rules-of-hooks`, `react-hooks/exhaustive-deps`, `goru/max-file-lines`, `goru/max-component-props` |
| Global `fetch`/`localStorage`/`sessionStorage`/`location`/`history` outside their owner modules, React concurrent features (`startTransition`, `useTransition`, `useDeferredValue`, `Suspense`), raw colors in TSX | ESLint `no-restricted-globals`, `no-restricted-properties`, `no-restricted-syntax`, `goru/no-raw-colors` |
| Colors only as tokens, kebab-case classes, no comments, CSS ≤ 400 lines | Stylelint `goru/no-raw-colors`, `color-named`, `color-no-hex`, `selector-class-pattern`, `goru/no-comments`, `goru/max-lines` |
| Imports outside registered layers, direct persistence, swallowed errors, this file's length | gorulint `arch/no-internal-import-outside-layers`, `arch/no-direct-persistence`, `arch/no-swallowed-error`, `docs/architecture-max-lines` |

Non-lint gates: `make dist-check` (fails when the embedded bundle is stale or has untracked output), `make test` (web unit tests + `go test -race`), and `go test -tags=e2e ./e2e/...`, the opaque-box suite against the compiled binary that also probes each custom lint rule with passing and failing fixtures and removes its binary build directories in `TestMain`.

Lint messages state the violation and the fix; this file stays under 100 lines (`docs/architecture-max-lines`).

## How to extend

- **Tool**: implement `tool.Tool` (`Spec`, `Execute`) in `internal/tool` and register it in `buildRegistry` (`main.go`); `tool` may import only `internal/llm`.
- **API endpoint**: add a handler and route in `routes()` (`internal/server/server.go`), a `Runtime` method, and its signature on the `Service` interface.
- **SSE event field**: add it to `agent.Event` (`internal/agent/agent.go`), then to `AgentEvent` in `web/src/state/types.ts` and the matching reducer case in `web/src/state/timeline.ts`.
- **Config field**: add it to the config structs in `internal/store/config.go` and to `normalizeAndValidate`; the default `config.json` block in `README.md` is pinned to `DefaultConfig()` by `TestStoreOpenAndEnsureConfig`.
- **Lint rule**: add the check to `tools/gorulint` with fixtures in `tools/gorulint/main_test.go`, then add passing and failing probes in `e2e/`.
- **`web/src` layer**: create `web/src/<dir>/` and register it in `LAYERS` and `ALLOWED_LAYER_IMPORTS` (`web/eslint.config.js`) with the layers it may import.
- **`internal/<package>`**: register it in `allowedLayerImports` (`tools/gorulint/rules_arch.go`).
