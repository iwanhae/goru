# Architecture
`README.md` owns usage, configuration, limits with numbers, and the endpoint tables; `make lint` enforces every rule a linter can check, and this file documents once the design, data flow, conventions, security posture, and what a lint cannot check.

## What goru is

- One Go binary, standard library only (`go.mod` has no `require`; `arch/zero-external-deps`); `main.go` is the composition root: store, `config.json`, tool registry, agent → runtime → server in an `http.Server`, graceful shutdown.
- `internal/server` embeds the built web bundle (`//go:embed all:web/dist`, written to `internal/server/web/dist` by `npm run build` and kept fresh by `make dist-check`) and serves the SPA plus a JSON API; chat streams over SSE.
- `internal/server` reaches `internal/runtime` through the `Service` interface and serializes its DTOs (`internal/runtime/types.go`) directly.
- `internal/llm` talks to OpenAI-compatible endpoints: streaming `POST {base_url}/chat/completions` and `GET {base_url}/models` discovery (`internal/llm/openai.go`).
- State lives on disk under the goru home (layout in README), owned by `internal/store`: `config.json` (written atomically via temp file + rename, hot-reloaded when its mtime or size changes), `sessions/<id>.jsonl` (0600, append-only records of type
  `meta`, `message` (legacy single), `messages` (one step, so a torn write drops or keeps the whole step), or `compaction`), and `bash` spill logs pruned at startup.

## Backend layers and the enforced import DAG

- `allowedLayerImports` in `tools/gorulint/rules_arch.go` enforces `server → runtime`; `runtime → {agent, store, llm, tool}`; `agent → {llm, tool}`; `store → llm`; `tool → llm`; `llm →` no internal package; never import upward or sideways.
  `arch/layer-imports` also rejects an unregistered `internal/<package>`, a loose `internal/*.go` file, and a bare `goru/internal` import; `arch/no-internal-import-outside-layers` reserves `goru/internal/...` for `main.go` and the layers.
- `main.go` sits outside `internal/` and is exempt because it wires every layer; it also holds the only `log.Fatal` (`arch/no-fatal-outside-main`).
- `arch/no-http-in-core`: the four core layers never import `net/http`; `llm` uses it as a client — its production files may use just the allow-listed client symbols, no server symbol, `net/http/` subpackage, `httptest`, or dot-import.
- Tests follow the same DAG; core tests may additionally import `net/http/httptest`, llm tests skip the `net/http` check, and `TestMain` may exit like `main.go`. The remaining exemptions are listed under "Conventions a lint cannot check".

## One chat turn, end to end

1. `POST /api/sessions/{id}/chat` reaches `handleChat` (`internal/server/server.go`), which checks the body (`decodeJSON`) then calls `Service.Chat` with the stream's `start` and `send` callbacks; `send` frames each `agent.Event` as an SSE event.
2. `Runtime.Chat` (`internal/runtime/session_run.go`) looks up the session, loads its transcript on first use, and `beginRun` reserves it, so a second concurrent run is rejected (`ErrSessionRunning`). `modelCatalog` (`internal/runtime/catalog.go`)
   resolves the model and builds one `llm` provider per configured provider; `OpenAIProviderFactory` (same file, the only `llm.NewOpenAIProvider` caller outside `internal/llm`) is the single place a resolved `api_key` passes from `store` to `llm`.
3. A turn opens with one durable write: `openTurnLocked` persists the user message, plus the derived title while the session is untitled, as one `store.AppendTurn` batch and updates `sess.entries` and `sess.meta` only after it succeeds. Only then
   does `start` open the SSE stream: a failed opening write answers the request with a plain error status (`500`; mapping in README); once the stream is open, a failed write ends it with a terminal `error` event (step 5).
4. `Agent.Run` (`internal/agent/agent.go`) loops per step: emit `step_start`; run pre-step auto compaction when the context estimate crosses the reserve threshold (README); stream `Provider.Chat` as `reasoning_delta`/`assistant_delta`; then either
   `tool_call` → `Registry.Execute` (live `tool_output_delta` for `bash`) → `tool_result`, or the final answer and `done`.
5. The agent never persists. It reports each step's messages through `OnStepMessages` and compactions through `OnCompaction`; the runtime turns those into `store.AppendMessages` (one `messages` record per step) and `store.AppendCompaction` before
   touching memory. A failed write fails the run with a terminal `error` event instead of `done`, which is what keeps the one-terminal-event contract in README true.
6. Transcripts are append-only JSONL (`internal/store/session.go`). Before every append `repairTornTail` scans back for the last boundary: a crash-cut record is truncated away, and an append to a non-empty file without any boundary fails (a 0-byte
   file passes); loading treats an unterminated last line as torn and stops at the first unparseable line. A step that ends with unanswered tool calls (`closeStep`) records an error tool result for each, so no `tool_call` is left dangling; on the
   request side (`appendCompletedToolResults`) they get a synthetic `[not run: …]` result and a call recorded without an id takes the id of the result at its position, so every call pairs with exactly one result under a non-empty id.
7. `POST .../cancel` cancels the run context, which also kills child process groups; `Agent.Run` then takes step 6's unanswered-call path and aborts (README documents the event the client sees). `DELETE` removes the transcript first (`fs.ErrNotExist`
   tolerated) and only then drops the registry entry and cancels the run; if the file cannot be removed the session stays registered, its run keeps going, and the request fails.

## Frontend layers (`web/src`)

- `ALLOWED_LAYER_IMPORTS` (`web/eslint.config.js`) enforces `state ← api/client.ts ← hooks ← App.tsx` and `state ← components ← App.tsx` (`goru/layer-boundaries`): `state` takes no external package, component-only hooks live under sibling
  `components/`, and the root may import anything. The layer is the first directory below `src/`; any other directory, even a nested `src/`, is unregistered; static imports, re-exports, `import()`, and literal-path `import.meta.glob()` are resolved.
- Only `api/client.ts` calls `fetch`; only `state/storage.ts` touches `localStorage`, `sessionStorage`, `location`, and `history` (`no-restricted-globals`, `no-restricted-properties`). The owners' unit tests (`src/api/*.test.ts`,
  `state/storage.test.ts`) may stub those globals; every other file, tests included, is rejected. The single exception is the pre-paint theme script in `web/index.html` (see the residuals below).
- Timeline logic lives in pure reducers in `state/timeline.ts` (`reduceAgentEvent`, `finalizeStream`, `runStatusFor`, …), unit-tested with `node --test`; `reduceAgentEvent` switches exhaustively over the `AgentEvent` union (`state/types.ts`). Hooks
  apply reducers through `timelineRef.current` and `commit` (`hooks/useChatStream.ts`); `setTimeline` never receives an updater function and is never aliased (`no-restricted-syntax`), and the value it receives must still come from `state/` reducers
  (not enforced). `state/workspace.ts` holds the pure workspace helpers (request tickets that drop superseded requests, the activation guard, the initial-session pick, the model-pick queue) that `hooks/useWorkspace.ts` composes.
- Latest-value refs refresh during render (`ref.current = value` right after `useRef`, e.g. `callbacksRef`) or synchronously where a change starts (`timelineRef.current = next` in `commit`), so guards read fresh values before the next render; the
  context window is a `useState` set only via `applyContextWindow`. No render is ever discarded (no concurrent features), so `startTransition`, `useTransition`, `useDeferredValue`, and `Suspense` are rejected (`no-restricted-imports`,
  `no-restricted-syntax`) under any alias of a `react` import — aliased, value namespace, default, dynamic, or re-exported — and call/JSX selectors catch the names through `window.React`, third-party re-exports, or type-only `Suspense` in JSX.
- The remaining ESLint rules are mechanical: `goru/no-callback-in-effect-deps`, the `react-hooks` `rules-of-hooks` and `exhaustive-deps`, `goru/max-file-lines` (TS/TSX ≤ 400 lines), `goru/no-comments`, and `goru/max-component-props`, which caps a
  component at 12 props and fails closed — it counts a plain function or a single `memo(function ...)` with locally declared props and reports every other component shape as uncountable (a name bound to an existing component is a reference).
- Colours are declared only in `styles/tokens.css` and referenced with `var(--token)`: `goru/no-raw-colors` treats every colour-function string in TS/TSX (`color-mix()`, `light-dark()`, …) as raw, while in CSS only a colour function such as a
  relative `rgb(from …)` is raw outside `tokens.css`; Stylelint adds `color-no-hex`, `color-named`, the kebab-case `selector-class-pattern`, `goru/no-comments`, and `goru/max-lines` (400 lines per stylesheet).

## Conventions a lint cannot check

- `internal/server` is transport only (no business logic or session state); `internal/runtime` owns orchestration, model resolution, and the session registry (running flag, cancel func); `internal/agent` never persists (callbacks only).
- Disk-first ordering: write through `internal/store` before mutating in-memory state, and surface write failures as errors that fail the run or request.
- `api_key` is persisted only in `internal/store` and handed to `internal/llm`; it never appears in runtime/server DTOs or HTTP responses. `security/no-apikey-json-leak` guards `internal/server` and `internal/runtime` (`apikey` as a substring of
  field, tag, and map-key names; local aliases followed across the package and through generic instantiations; malformed struct tags reported), and the e2e suite runs `assertNoSecretLeak` (`e2e/sse_client.go`) on `/api` responses and the startup log.
- Tools execute automatically, without approval prompts or path sandboxing (`resolvePath` in `internal/tool/tool.go` accepts absolute paths); README lists the built-in tools and when `rg` is exposed.
- `arch/no-swallowed-error` reports `log.Print*` inside an `if err != nil` block that falls through (closures and `else if` chains included); `return nil`, `goto`, `fallthrough`, and a switch/select-bound `break` never count as leaving.
- `arch/no-direct-persistence` allow-lists read-only `os` members for `internal/agent` and bans dot-imported `os`, `syscall`, and `os/exec`, so no `os` function that opens or writes a file is reachable (handed-in handles are untracked).
- `arch/no-fatal-outside-main` reports `Fatal`/`Fatalf`/`Fatalln` on any receiver (logger instances, embedded loggers, `log.Default()`), `os.Exit`, and `syscall.Exit` (testing handles and `TestMain` exempt); `arch/no-init-func` bans `init()`.
- `style/no-comments` allows only the `//go:build`, `//go:debug`, `//go:embed`, and `//go:generate` directives (`//go:generate <prose>` passes, the verb is all it checks) and rejects inline suppressions; `arch/max-file-lines` caps a Go file at 600
  lines; `docs/architecture-max-lines` keeps this file under 100 lines and non-empty, once per module whose `go.mod` is found (Go files or not).
- Exemptions are deliberate and few: test files are exempt from the size caps, `arch/no-swallowed-error` (production `internal/` files only), `arch/no-direct-persistence`, and `goru/no-raw-colors`, and the owner tests from the fetch/storage bans (see
  "Frontend layers"); gosec excludes live in `.golangci.yml` (G705 only for `internal/server/server.go`). What else a rule cannot see is reviewed by hand against the fixtures in `tools/gorulint/main_test.go` and the e2e lint probes:
  - `arch/no-swallowed-error`: `log.New`/`slog` loggers and `else` branches. `security/no-apikey-json-leak`: a credential renamed without `apikey`, or a DTO built in another package. Package-level `var` initialisers run unlinted like `init()`.
  - Web global bans: `window` aliases, member chains, computed or dynamic access. `goru/no-raw-colors`: a named colour inside another function or a template with expressions.
  - `arch/no-direct-persistence`: methods of allow-listed types such as `os.Root`. `setTimeline`: a destructured alias. `goru/max-component-props`: a wrapper applied to a component reference (`withRouter`-style).
  - Root `web/*.js|mjs|cjs|jsx` get only `no-comments` + `js.recommended`; `web/index.html` is unlinted but its theme key is pinned by `TestEmbeddedIndexHTMLThemeKeyMatchesStorageThemeKey`.

## Security posture

By deliberate owner decision the HTTP layer performs no security-related validation (no CORS, `Origin`, `Host`, or fetch-site checks) and sends no security headers of its own; the server tests pin this. Every error response of goru's own handlers is
therefore written by `writePlainText` in `internal/server/server.go`, never by `http.Error`/`http.NotFound`, which would add `X-Content-Type-Options: nosniff`. The exception is what net/http writes itself: the embedded file server's conditional and
range replies for an existing static file (README lists the statuses; its `416` carries `nosniff`) and the mux's canonical-path redirect. What is validated exists for correctness and robustness, not for HTTP security:

- `base_url` (`validateBaseURL` in `internal/store/config.go`): `http`/`https` only, a host, no credentials, no query or fragment, because `/chat/completions` and `/models` are appended to the path and credentials belong in `api_key`.
- Request bodies (`decodeJSON`): JSON syntax, no trailing data, and a size cap; `http.Server.ReadTimeout` (set in `main.go`; numbers in README) bounds every request, so neither a rejected nor an unread body can hold a connection open.
- API keys (`internal/llm/openai.go`): a key of at least `minRedactableKeyLength` characters is replaced by `***` in upstream error text, and `OpenAIProviderFactory` emits the cleartext-key warning README documents.
- Tool limits bound resource use only (output, file-size, `rg`, and `bash` timeout caps; numbers in README).

## Quality gates

`make lint` runs `gofmt` and `go mod tidy`, `golangci-lint` over all packages (govet is `go vet`), `gorulint` (skips `.git` everywhere, `node_modules`/`vendor` only under `web/`), and the web typecheck, ESLint, and Stylelint; every rule named here is
one of them, and every custom message states the violation and the fix. The non-lint gates, `make test`, `make dist-check`, and `go test -tags=e2e ./e2e/...` (its lint probes exercise each custom rule with pass/fail fixtures), are README's.

## How to extend

- **Tool**: implement `tool.Tool` (`Spec`, `Execute`) in `internal/tool` and register it in `buildRegistry` (`main.go`); `tool` may import only `internal/llm`, and live output reaches the agent through the package-private `emitOutput`.
- **API endpoint**: add a handler and route in `routes()` (`internal/server/server.go`), a `Runtime` method, and its signature on the `Service` interface.
- **SSE event field**: add it to `agent.Event` (`internal/agent/agent.go`), then to `AgentEvent` in `web/src/state/types.ts` and the matching reducer case in `web/src/state/timeline.ts`.
- **Config field**: add it to the config structs in `internal/store/config.go` and to `normalizeAndValidate`, which fills the defaults; the default `config.json` block in `README.md` is pinned to the normalized `DefaultConfig()` by a store test.
- **Lint rule**: add the check to `tools/gorulint` with fixtures in `tools/gorulint/main_test.go`, then add passing and failing probes in `e2e/`.
- **Layer**: create `web/src/<dir>/` and register it in `LAYERS` and `ALLOWED_LAYER_IMPORTS` (`web/eslint.config.js`), or add `internal/<package>` to `allowedLayerImports` (`tools/gorulint/rules_arch.go`), each with the layers it may import.
