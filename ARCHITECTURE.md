# Architecture

The big-picture design of goru for contributors and coding agents. `README.md` is the source of truth for usage, configuration, limits with numbers, and the endpoint tables; `make lint` enforces every rule a linter can check with an actionable message, and this file documents once the design, data flow, conventions, security posture, and what a lint cannot check.

## What goru is

- One Go binary built from the standard library only (`go.mod` has no `require`; `arch/zero-external-deps`). `main.go` is the composition root: it opens the store, ensures `config.json`, builds the tool registry, wires agent → runtime → server into an `http.Server`, and shuts down gracefully on SIGINT/SIGTERM.
- `internal/server` embeds the built web bundle (`//go:embed all:web/dist` in `internal/server/server.go`) and serves the SPA plus a JSON API; chat streams over SSE.
- `internal/server` reaches `internal/runtime` through the `Service` interface and serializes its DTOs (`internal/runtime/types.go`) directly.
- `internal/llm` talks to OpenAI-compatible endpoints: streaming `POST {base_url}/chat/completions` and `GET {base_url}/models` discovery (`internal/llm/openai.go`).
- State lives on disk under the goru home (`$GORU_HOME`, else `$HOME/.goru`; `internal/store/store.go`): `config.json` (written atomically via temp file + rename, hot-reloaded when its mtime or size changes), `sessions/<id>.jsonl` (0600, append-only records of type `meta`, `message` (legacy single), `messages` (one step, so a torn write drops or keeps the whole step), or `compaction`), and `tmp/bash/goru-bash-*.log` spill files pruned at startup.

## Backend layers and the enforced import DAG

`allowedLayerImports` in `tools/gorulint/rules_arch.go` enforces exactly: `server → runtime`; `runtime → {agent, store, llm, tool}`; `agent → {llm, tool}`; `store → llm`; `tool → llm`; `llm →` no internal package. Never import upward or sideways; `arch/layer-imports` also rejects an `internal/<package>` missing from that map, a Go file directly under `internal/`, and any import of the bare `goru/internal` package.

- `main.go` sits outside `internal/` and is exempt because it wires every layer; it also holds the only `log.Fatal` (`arch/no-fatal-outside-main`).
- `arch/no-http-in-core`: `runtime`, `agent`, `store`, and `tool` never import `net/http`; `llm` uses `net/http` only as a client (allow-listed client symbols only — no server symbols, `httptest`, or dot-import in production files).
- Tests follow the same DAG; core tests may additionally import `net/http/httptest`, llm tests skip the `net/http` check, and `TestMain` may exit like `main.go`. The remaining exemptions are listed under "Conventions a lint cannot check".

## One chat turn, end to end

1. `POST /api/sessions/{id}/chat` reaches `handleChat` (`internal/server/server.go`); `decodeJSON` enforces JSON syntax, no trailing data, and the body limits (README), then calls `Service.Chat` with the stream's `start` and `send` callbacks; `send` frames each `agent.Event` as an SSE event (format in README).
2. `Runtime.Chat` (`internal/runtime/session_run.go`) looks up the session, loads its transcript on first use, and `beginRun` reserves it, so a second concurrent run is rejected (`ErrSessionRunning`). `modelCatalog` (`internal/runtime/catalog.go`) resolves the model and builds one `llm` provider per configured provider; `OpenAIProviderFactory` (same file, the only `llm.NewOpenAIProvider` caller outside `internal/llm`) is the single place a resolved `api_key` passes from `store` to `llm`.
3. A turn opens with one durable write: `openTurnLocked` persists the user message, plus the derived title while the session is untitled, as a single `store.AppendTurn` batch (a `meta` record when the title is set, plus one `messages` record) and updates `sess.entries` and `sess.meta` only after it succeeds. Only then does `start` open the SSE stream, so a failed write fails the request before anything is streamed instead of ending in a mid-stream `error` event (status mapping in README).
4. `Agent.Run` (`internal/agent/agent.go`) loops per step: emit `step_start`; run pre-step auto compaction when the context estimate crosses the reserve threshold (README); stream `Provider.Chat` as `reasoning_delta`/`assistant_delta`; then either `tool_call` → `Registry.Execute` (live `tool_output_delta` for `bash`) → `tool_result`, or the final answer and `done`.
5. The agent never persists. It reports each step's messages through `OnStepMessages` and compactions through `OnCompaction`; the runtime turns those into `store.AppendMessages` (one `messages` record per step) and `store.AppendCompaction` before touching memory. A failed write fails the run with a terminal `error` event instead of `done`, which is what keeps the one-terminal-event contract in README true.
6. Transcripts are append-only JSONL (`internal/store/session.go`). Before every append `repairTornTail` scans back for the last record boundary in bounded chunks: a record cut short by a crash is truncated away, and an append to a file without any boundary fails. Loading treats an unterminated last line as torn and stops at the first line that does not parse (both logged). A step that ends before every tool call is answered (`closeStep`) records an error tool result for each unanswered call, so the transcript never keeps a dangling `tool_call`.
7. `POST .../cancel` cancels the run context, which also kills child process groups; `Agent.Run` then takes step 6's unanswered-call path and aborts (README documents the event the client sees). `DELETE` removes the transcript first (`fs.ErrNotExist` tolerated) and only then drops the registry entry and cancels the run; if the file cannot be removed the session stays registered, its run keeps going, and the request fails.

## Frontend layers (`web/src`)

- `ALLOWED_LAYER_IMPORTS` in `web/eslint.config.js` enforces `state ← api/client.ts ← hooks ← App.tsx` and `state ← components ← App.tsx` (`goru/layer-boundaries`): `state` imports only itself and `node:` builtins, `api` may import `state`, `hooks` may import `state` and `api`, and `components` may import only `state` and other components. Hooks and components are siblings, so hooks used only by components (`usePopoverDismiss`, `useTicker`, `useCopyFeedback`) live under `components/`; `App.tsx` and `main.tsx` sit at the root and may import every layer.
- Only `api/client.ts` calls `fetch`; only `state/storage.ts` touches `localStorage`, `sessionStorage`, `location`, and `history`. The owners' unit tests (`src/api/*.test.ts`, `state/storage.test.ts`) may stub those globals; every other file, tests included, is rejected. The single exception is the pre-paint theme script in `web/index.html`, which reads `goru.theme` directly; `TestEmbeddedIndexHTMLThemeKeyMatchesStorageThemeKey` keeps it in sync with `THEME_KEY`.
- Timeline logic lives in pure reducers in `state/timeline.ts` (`reduceAgentEvent`, `finalizeStream`, …), unit-tested with `node --test`; `AgentEvent` (`state/types.ts`) is a discriminated union on `type` that `reduceAgentEvent` switches over exhaustively. Hooks apply reducers through `timelineRef.current` and `commit` (`hooks/useChatStream.ts`): `setTimeline` never receives an updater function (enforced by a `no-restricted-syntax` selector), and the value it receives must still come from `state/` reducers (not enforced).
- `state/errors.ts` holds `errorMessage`; `state/workspace.ts` holds the request sequence (`createRequestSequence`) whose tickets let hooks drop superseded requests, the activation guard (`runActivation` and friends), and the model-pick queue. `hooks/useWorkspace.ts` composes them; `useSessionList` and `useSessionModel` live in their own files under `hooks/`.
- Latest-value refs are refreshed in two ways: during render (`ref.current = value` right after `useRef`, e.g. `callbacksRef` in `hooks/useWorkspace.ts`, `keyCancelRef` in `App.tsx`) and synchronously in the code that starts a change (`sessionIdRef.current = detail.id` in `applyDetail`; `sessionModelRef` in `showModel` of `hooks/useSessionModel.ts`; the context-window refs in `applyContextWindow`), so guards read fresh values before the next render. The app uses no concurrent features, so no render is ever discarded.
- `npm run build` writes the bundle to `internal/server/web/dist` (`web/vite.config.ts`), which the server embeds; rebuild it whenever `web/` changes (`make dist-check`).

## Conventions a lint cannot check

- `internal/server` is transport only (no business logic, no session state); `internal/runtime` owns orchestration, model resolution (`catalog.go`), and the session registry (per-session `running` flag and `cancel` func); `internal/agent` never persists and reports through callbacks.
- Disk-first ordering: write through `internal/store` before mutating in-memory state, and surface write failures as errors that fail the run or request.
- `api_key` is persisted only in `internal/store` and handed to `internal/llm`; it never appears in runtime/server DTOs or HTTP responses. `security/no-apikey-json-leak` guards the DTO shape, and e2e tests run `assertNoSecretLeak` (`e2e/sse_client.go`) on `/api` responses and the startup log.
- Tools execute automatically, without approval prompts or path sandboxing (`resolvePath` in `internal/tool/tool.go` accepts absolute paths); README lists the built-in tools and when `rg` is exposed.
- Exemptions are deliberate and few: test files are exempt from the size caps, `arch/no-swallowed-error`, and `arch/no-direct-persistence`, and the owner tests from the fetch/storage bans (see "Frontend layers"). Everything else a rule cannot see is reviewed by hand: the rules' negative fixtures live in `tools/gorulint/main_test.go` and the e2e lint probes in `e2e/`, but only some of the accepted shapes below have a passing fixture there.
- Package-level `var` initialisers run unlinted exactly as the banned `init()` would; `//go:generate <prose>` is the only prose `style/no-comments` accepts (it checks the directive verb only).
- `arch/no-swallowed-error` sees only a `log.Print*` call inside an `if err != nil` block that then falls through; closures, `log.New` loggers, `slog`, and `else` branches are reviewed by hand.
- `arch/no-direct-persistence` tracks `os` handles by name, not handles passed through methods, slices, or maps, nor `os.Stdout`/`os.Stderr` writes.
- The web global bans cannot see an alias of `window` (`const w = window; w.fetch()`), member chains like `window.top.fetch`, dynamic access (`window[name]`), or a locally shadowed name.
- `goru/no-raw-colors` cannot see a named colour inside another function or a template with expressions; root `web/*.js|mjs|cjs|jsx` get only `no-comments` + `js.recommended`; `web/index.html` is unlinted (its `goru.theme` key is pinned to `THEME_KEY` by `TestEmbeddedIndexHTMLThemeKeyMatchesStorageThemeKey` in `internal/server/server_test.go`).

## Security posture

By deliberate owner decision the HTTP layer performs no security-related validation — no CORS, `Origin`, `Host`, or fetch-site checks — and sends no security headers of its own; `TestAPIServesAnyHostOriginAndFetchSite`, `TestResponsesCarryNoSecurityHeaders`, and `TestErrorResponsesCarryNoSecurityHeaders` (`internal/server/server_test.go`) pin this. Every error response is therefore written by `writePlainText` in `internal/server/server.go`, never by `http.Error`/`http.NotFound`, which would add `X-Content-Type-Options: nosniff`. The deployment consequence (loopback default, trusted network) is README's.

What is validated exists for correctness and robustness, not for HTTP security:

- `base_url` (`validateBaseURL` in `internal/store/config.go`): `http`/`https` only, a host, no credentials, no query or fragment, because `/chat/completions` and `/models` are appended to the path and credentials belong in `api_key`.
- Request bodies (`decodeJSON`): JSON syntax, no trailing data, a size cap, and a read deadline (number in README) that stays in force while net/http drains a rejected body, so a stalled body cannot hold the connection open.
- API keys (`internal/llm/openai.go`): a key of at least `minRedactableKeyLength` characters is replaced by `***` in upstream error text, and `OpenAIProviderFactory` emits the cleartext-key warning README documents.
- Tool limits bound resource use only (output, file-size, `rg`, and `bash` timeout caps; numbers in README).

## Quality gates

| Concern | Gate |
|---|---|
| Layer DAG, `internal` imports from outside `main.go` and the registered layers, bare or stray `internal` imports, `net/http` isolation, no `init`, no `log.Fatal`/`os.Exit`/`syscall.Exit` (dot imports included) outside `main.go` and `TestMain`, no `require`, Go files ≤ 600 lines | gorulint `arch/layer-imports`, `arch/no-internal-import-outside-layers`, `arch/no-http-in-core`, `arch/no-fatal-outside-main`, `arch/no-init-func`, `arch/zero-external-deps`, `arch/max-file-lines` |
| No comments (Go allows only `//go:build`, `//go:debug`, `//go:embed`, `//go:generate`), no inline suppressions | gorulint `style/no-comments`; ESLint `goru/no-comments`; Stylelint `goru/no-comments` |
| `api_key` never in server/runtime DTOs, local type aliases included | gorulint `security/no-apikey-json-leak` |
| Go static analysis, formatting, module tidiness | one `golangci-lint run --build-tags=e2e` over every package incl. `e2e/` (govet, errcheck, staticcheck, ineffassign, unused, bodyclose, errorlint, exhaustive, gosec, nilerr, noctx, gocritic), whose govet linter provides `go vet`; gosec exemptions live in `.golangci.yml` (G705 only for `internal/server/server.go`, see "Security posture"); `gofmt` and `go mod tidy` are separate `make lint` steps, and a missing `golangci-lint` or `gofmt` fails it closed |
| Web layer boundaries, hook rules, effect deps, TS/TSX ≤ 400 lines, components ≤ 12 props | ESLint `goru/layer-boundaries`, `goru/no-callback-in-effect-deps`, `react-hooks/rules-of-hooks`, `react-hooks/exhaustive-deps`, `goru/max-file-lines`, `goru/max-component-props` |
| Global `fetch`/`localStorage`/`sessionStorage`/`location`/`history` outside their owner modules, React concurrent features (`startTransition`, `useTransition`, `useDeferredValue`, `Suspense`) under any alias — aliased, namespace, default, or dynamic `react` imports — `setTimeline` updater functions, raw colors in any TS/TSX string literal | ESLint `no-restricted-globals`, `no-restricted-properties`, `no-restricted-syntax`, `no-restricted-imports`, `goru/no-raw-colors` |
| Colors only as tokens, kebab-case classes, no comments, every `**/*.css` under `web/` ≤ 400 lines | Stylelint `goru/no-raw-colors`, `color-named`, `color-no-hex`, `selector-class-pattern`, `goru/no-comments`, `goru/max-lines` |
| Direct persistence in `internal/agent` (anything outside the read-only `os` allow list in `tools/gorulint/rules_persistence.go`, or a dot-imported `os`), an `if err != nil` branch that only calls `log.Print*` and falls through, this file's length | gorulint `arch/no-direct-persistence`, `arch/no-swallowed-error`, `docs/architecture-max-lines` (≤ 99 lines, non-empty, checked once per module that owns a linted file) |

gorulint skips `node_modules`, `vendor`, and `.git` only outside `internal/` and `tools/`. Non-lint gates: `make dist-check` (fails when the embedded bundle is stale or has untracked output), `make test` (web unit tests + `go test -race`), and `go test -tags=e2e ./e2e/...`, the opaque-box suite against the compiled binary that also probes each custom lint rule with passing and failing fixtures and removes its binary build directories in `TestMain`. Lint messages state the violation and the fix.

## How to extend

- **Tool**: implement `tool.Tool` (`Spec`, `Execute`) in `internal/tool` and register it in `buildRegistry` (`main.go`); `tool` may import only `internal/llm`, and live output reaches the agent through the package-private `emitOutput`.
- **API endpoint**: add a handler and route in `routes()` (`internal/server/server.go`), a `Runtime` method, and its signature on the `Service` interface.
- **SSE event field**: add it to `agent.Event` (`internal/agent/agent.go`), then to `AgentEvent` in `web/src/state/types.ts` and the matching reducer case in `web/src/state/timeline.ts`.
- **Config field**: add it to the config structs in `internal/store/config.go` and to `normalizeAndValidate`, which fills every default number (`DefaultConfig()` sets only the version and the built-in provider); the default `config.json` block in `README.md` is pinned to the normalized `DefaultConfig()` written by `EnsureConfig` through `TestStoreOpenAndEnsureConfig`.
- **Lint rule**: add the check to `tools/gorulint` with fixtures in `tools/gorulint/main_test.go`, then add passing and failing probes in `e2e/`.
- **`web/src` layer**: create `web/src/<dir>/` and register it in `LAYERS` and `ALLOWED_LAYER_IMPORTS` (`web/eslint.config.js`) with the layers it may import.
- **`internal/<package>`**: register it in `allowedLayerImports` (`tools/gorulint/rules_arch.go`).
