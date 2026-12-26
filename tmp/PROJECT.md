# Project: goru — 3-Layer Go DAG, Frontend Modularization & Agent-Friendly Lint Guardrails

## Architecture

### 1. Go Backend Unidirectional 3-Layer DAG (`internal/*`)
```text
main.go
  ├──▶ internal/server   ──▶ internal/runtime
  └──▶ internal/runtime  ──▶ { internal/agent, internal/store, internal/llm, internal/tool }
                                  ├── internal/agent ──▶ { internal/llm, internal/tool }
                                  ├── internal/store ──▶ { internal/llm }
                                  ├── internal/tool  ──▶ { internal/llm }
                                  └── internal/llm   ──▶ (stdlib only; HTTP client only in prod)
```
- Zero external Go dependencies in `go.mod` (`go 1.26`).
- External REST/SSE HTTP contracts, `$GORU_HOME/config.json`, and JSONL session disk formats remain 100% compatible.
- `api_key` is persisted only in `internal/store` (`config.json`) and MUST NEVER appear in `internal/server` or `internal/runtime` JSON tags or map literals.
- Strict fail-fast semantics in `internal/agent` and `internal/runtime`; config defaults live exclusively in `internal/store`.

### 2. Web Frontend 4-Layer Architecture (`web/src/`)
```text
web/src/main.tsx ──▶ web/src/App.tsx (pure layout assembly)
                       ├──▶ web/src/hooks/       (useTheme, useWorkspace, useChatStream)
                       │       ├──▶ web/src/api/client.ts   (sole fetch() caller)
                       │       └──▶ web/src/state/          (pure TS: types, timeline, storage)
                       └──▶ web/src/components/  (<=12 props, <=400 lines, zero api/ imports)
                               └──▶ web/src/state/types.ts (+ formatters)
web/src/styles/index.css ──▶ tokens, base, layout, sidebar, chat, markdown, cards, composer, popovers, responsive (all <=400 lines)
```
- `web/src/state/` has zero imports from `react`, `react-dom`, `api/`, `hooks/`, or `components/`.
- `web/src/state/timeline.ts` uses explicit `.ts` relative imports and `import type` so Node v22 `node --test src/state/timeline.test.ts` runs natively without a bundler.
- `web/src/state/storage.ts` is the sole module accessing `localStorage`, `sessionStorage`, or `#session=` URL hash.
- `web/vite.config.ts` builds into `internal/server/web/dist` (embedded via `//go:embed all:web/dist`).

### 3. Agent-Friendly Lint Guardrails (`make lint`)
- **Zero comments** across ALL `.go`, `.ts`, `.tsx`, `.css` files (including test files); the SOLE exception is Go compiler directives with `//go:` prefix (e.g., `//go:embed`, `//go:build`). Inline lint suppressions (`//nolint`, `//gorulint:ignore`, `eslint-disable`, `stylelint-disable`) are blocked.
- **Physical line caps** (production files only; `*_test.go` and `*.test.ts` excluded): Go ≤ 600, TS/TSX ≤ 400, CSS ≤ 400.
- **Actionable diagnostics**: Every custom lint error message explains the violation AND exact remediation (where to move code / how to fix). `AGENTS.md` stays concise, referencing `make lint`.

---

## Feature Inventory

Every requirement from `ORIGINAL_REQUEST.md` and Step 0 Survey reports is assigned a milestone (zero unassigned features):

| # | Feature | Description | Milestone | Source |
|---|---------|-------------|-----------|--------|
| F1 | `internal/llm` 3-file split | Split 635-line `internal/llm/openai.go` into `openai.go`, `openai_stream.go`, `errors.go` (each ≤ 600 lines) preserving API | M1 | ORIGINAL_REQUEST §1, survey_1 |
| F2 | `internal/store` pure persistence | Remove `FormatCompactionCheckpoint`/`BuildActiveHistory`, unify duplicate JSONL append helpers into `appendRecords`, clean up `sessionLocks[id]` in `DeleteSession`, keep config defaults only in `store` | M1 | ORIGINAL_REQUEST §1, survey_1 |
| F3 | `internal/tool` compliance | Strip all comments across `internal/tool/*.go` (incl. `tool_test.go`) while preserving all tool behavior | M1 | ORIGINAL_REQUEST §3, survey_1 |
| F4 | `internal/agent` decoupling & fail-fast | Remove `internal/store` import; move `FormatCompactionCheckpoint` & `BuildActiveHistory` to `agent`; slim `Agent` to immutable `{Registry, Workdir, HomeDir}`; unify `Run`/`RunWithOptions` → `Run(ctx, RunRequest, onEvent)`; strict fail-fast on nil `Provider`, empty `Model`, `MaxSteps < 0`, missing/invalid compaction config; unify 3x duplicated step termination logic in `agent.go` | M1 | ORIGINAL_REQUEST §1, survey_1 |
| F5 | `internal/runtime` ModelCatalog | Provider cache keyed by config generation, 30s TTL auto-discovery cache, model/context-window resolution & save, testable `ProviderFactory` injection, fail-fast on invalid compaction model | M2 | ORIGINAL_REQUEST §1, survey_1 |
| F6 | `internal/runtime` SessionManager | Session cache, lazy loading from `Store`, per-session `running`/`cancel` concurrency control, `Chat` (with pre-stream `onStart`), `Compact`, `Cancel`, CRUD | M2 | ORIGINAL_REQUEST §1, survey_1 |
| F7 | `internal/runtime` errors & DTOs | Sentinel errors (`ErrSessionNotFound`, `ErrSessionRunning`, `ErrInvalidModel`, `ErrInvalidInput`, `ErrNothingToCompact`) & API DTOs (`Event`, `SessionDetail`, `SessionSummary`, `ModelOption`, `ConfigSnapshot`, etc.) with zero `api_key` exposure | M2 | ORIGINAL_REQUEST §1, survey_1 |
| F8 | `internal/server` & `main.go` rewiring | Thin `server.go` importing ONLY `internal/runtime` + stdlib; remove legacy `Model`/`BaseURL`/`MaxSteps` & `!managed`/`Store == nil` branches; preserve all 11 REST/SSE routes & disk compatibility; rewrite `server_test.go` using `server.Service` fake (zero `{agent,llm,store,tool}` imports); wire `main.go` with `ReadHeaderTimeout` | M2 | ORIGINAL_REQUEST §1, survey_1, survey_3 |
| F9 | Web `api/client.ts` | Move `web/src/api.ts` → `web/src/api/client.ts` as sole `fetch()` module | M3 | ORIGINAL_REQUEST §2, survey_2 |
| F10 | Web `state/` & Node 22 unit tests | Pure TS `state/types.ts`, `state/timeline.ts` (`reduceAgentEvent`, `finalizeStream`, `messagesToTimeline` replacing `handleEvent` + 3 mutable refs), `state/storage.ts` (sole `localStorage`/`#session=` module), `state/timeline.test.ts` running via `node --test`, `@types/node` in `package.json` | M3 | ORIGINAL_REQUEST §2, survey_2, survey_3 |
| F11 | Web `hooks/` | Extract `useTheme.ts`, `useWorkspace.ts`, `useChatStream.ts` (acyclic, compliant with `no-callback-in-effect-deps`) | M3 | ORIGINAL_REQUEST §2, survey_2 |
| F12 | Web `components/` & slim `App.tsx` | Extract `ChatTimeline.tsx`, `CopyButton.tsx`, `ModelPickerPopover.tsx`, `ContextMeterPopover.tsx`; domain-grouped props + `EmptyState` `children` slot (every component ≤ 12 props, ≤ 400 lines); slim `App.tsx` to pure layout assembly | M3 | ORIGINAL_REQUEST §2, survey_2 |
| F13 | Web `styles/` modularization & dist | Split 1,991-line `styles.css` into 10 CSS modules + `index.css` (each ≤ 400 lines); replace all raw colors outside `tokens.css` with `--fg-on-accent`/`--mask-opaque`; rebuild `internal/server/web/dist` | M3 | ORIGINAL_REQUEST §2, survey_2 |
| F14 | `tools/gorulint` custom Go linter | Go stdlib-only linter (`tools/gorulint/main.go` + helpers + `main_test.go`) enforcing all 8 rules (`arch/layer-imports`, `arch/no-http-in-core`, `arch/no-fatal-outside-main`, `arch/no-init-func`, `arch/zero-external-deps`, `security/no-apikey-json-leak`, `arch/max-file-lines`, `style/no-comments`) with actionable messages | M4 | ORIGINAL_REQUEST §3, survey_3 |
| F15 | `.golangci.yml` & `golangci-lint` v2 | Install Go 1.26-compatible `golangci-lint` v2 (`v2.16.0`) to `/go/bin/golangci-lint`; create `.golangci.yml` (`version: "2"`) with `govet`, `errcheck`, `staticcheck` (no doc-comment rules), `ineffassign`, `unused`, `bodyclose`, `errorlint`, `exhaustive`, `gosec`, `nilerr`, `noctx`, `gocritic` | M4 | ORIGINAL_REQUEST §3, survey_3 |
| F16 | Web ESLint custom guardrails | Upgrade `web/eslint.config.js`: `linterOptions: { noInlineConfig: true }`, preserve `goru/no-callback-in-effect-deps`, add `goru/layer-boundaries`, `goru/no-direct-fetch`, `goru/no-raw-storage`, `goru/max-component-props` (≤ 12), `goru/no-comments` (all TS/TSX incl. tests), `goru/max-file-lines` (≤ 400 non-test) | M5 | ORIGINAL_REQUEST §3, survey_2, survey_3 |
| F17 | Web Stylelint custom guardrails | Add `web/stylelint.config.mjs` (`extends: ['stylelint-config-standard']`, `ignoreDisables: true`) + `goru/max-lines` (≤ 400), `goru/no-comments`, `goru/no-raw-colors` (`tokens.css` exempt) | M5 | ORIGINAL_REQUEST §3, survey_2, survey_3 |
| F18 | `Makefile`, `AGENTS.md` & full repo pass | Update `Makefile` (`lint`, `test`, `build`) & concise `AGENTS.md`; resolve every remaining `golangci-lint`/`gorulint`/`eslint`/`stylelint` issue; verify `make lint`, `make test`, `make build` all pass cleanly | M5 | ORIGINAL_REQUEST §3, survey_3 |
| F19 | E2E Test Suite (Tiers 1-4) | Opaque-box requirement-driven E2E suite in `e2e/` (`//go:build e2e`) covering all features, boundaries, pairwise combinations, and real-world scenarios + `TEST_INFRA.md` & `TEST_READY.md` | E2E Track | Project Pattern, survey_3 |
| F20 | Final E2E Pass & Tier 5 Hardening | Pass 100% of E2E Tiers 1-4 sequentially, then run Tier 5 white-box adversarial coverage hardening until zero gaps remain | M6 | Project Pattern |

---

## Milestones

| # | Name | Scope & Exclusive Write Ownership | Dependencies | Status | Sub-Orch Conv ID |
|---|------|-----------------------------------|--------------|--------|------------------|
| M1 | Go Core Packages | `internal/llm/**`, `internal/store/**`, `internal/tool/**`, `internal/agent/**` (F1–F4, zero comments) | none | DONE | `99efbd4829bbdbf2c742f9c824942df7` |
| M3 | Web Frontend Architecture & CSS | `web/src/**`, `web/package.json`, `web/package-lock.json`, `internal/server/web/dist/**` (F9–F13, zero comments) | none | IN_PROGRESS | `09c58d7eb74fca80de83ade5caed793c` |
| M4 | Go Lint Tooling Bootstrap | `tools/gorulint/**`, `.golangci.yml`, `/go/bin/golangci-lint` (F14–F15, zero comments) | none | IN_PROGRESS | `e70f6162c5bbff711d2b083d4413b7fc` |
| M2 | Go Runtime, Server & Wiring | `internal/runtime/**`, `internal/server/server.go`, `internal/server/server_test.go`, `main.go` (F5–F8, zero comments) | M1, M3 | PLANNED | — |
| M5 | Full Lint Guardrails & Integration | `web/eslint.config.js`, `web/stylelint.config.mjs`, `Makefile`, `AGENTS.md`, plus repo-wide lint fixes & dist rebuild (F16–F18) | M2, M3, M4 | PLANNED | — |
| E2E | E2E Testing Track (Parallel) | `TEST_INFRA.md`, `e2e/**` (`//go:build e2e`, zero comments), `TEST_READY.md` (F19) | none | IN_PROGRESS | `7fc5e48f9b4c1b9cd5591bef3acfd285` |
| M6 | Final Milestone (E2E Tiers 1-4 + Tier 5) | Pass 100% E2E Tiers 1-4 sequentially, then Tier 5 adversarial hardening & final `make lint && make test && make build` (F20) | M5, E2E (`TEST_READY.md`) | PLANNED | — |

---

## Code Layout

```text
/home/antigravity/iwanhae/goru/
├── main.go                          # Entrypoint wiring store -> tool -> agent -> runtime -> server
├── go.mod                           # module goru, go 1.26, ZERO external require directives
├── Makefile                         # web-build, build, run, test, lint, dev-web
├── AGENTS.md                        # Concise agent guide referencing make lint
├── .golangci.yml                    # golangci-lint v2 config (version: "2")
├── PROJECT.md                       # Living architectural SSoT
├── TEST_INFRA.md                    # E2E test architecture & feature matrix (owned by E2E Track)
├── TEST_READY.md                    # E2E completion signal (owned by E2E Track)
├── internal/
│   ├── llm/                         # provider.go, openai.go, openai_stream.go, errors.go, openai_test.go
│   ├── store/                       # store.go, config.go, session.go, store_test.go
│   ├── tool/                        # tool.go, read.go, write.go, edit.go, bash.go, rg.go, tool_test.go
│   ├── agent/                       # agent.go, compaction.go, prompt.go, *_test.go
│   ├── runtime/                     # errors.go, types.go, catalog.go, session.go, runtime.go, *_test.go
│   └── server/                      # server.go, server_test.go, web/dist/
├── tools/
│   └── gorulint/                    # main.go (+ rule helpers <=600 lines each), main_test.go
├── e2e/                             # Opaque-box E2E tests (//go:build e2e, Go stdlib only, zero comments)
└── web/
    ├── package.json                 # scripts: dev, typecheck, build, lint, lint:css, test, preview
    ├── eslint.config.js             # ESLint v10 flat config (noInlineConfig: true, goru/* rules)
    ├── stylelint.config.mjs         # Stylelint v18 config (ignoreDisables: true, goru/* rules)
    └── src/
        ├── main.tsx, App.tsx
        ├── api/client.ts            # Sole fetch() caller
        ├── state/                   # types.ts, timeline.ts, timeline.test.ts, storage.ts
        ├── hooks/                   # useTheme.ts, useWorkspace.ts, useChatStream.ts
        ├── components/              # ChatTimeline, CopyButton, ModelPickerPopover, ContextMeterPopover,
        │                            # Composer, EmptyState, SessionSidebar, ToolCard, MarkdownView,
        │                            # CompactionCard, ThinkingCard, StatusBar
        └── styles/                  # index.css + tokens, base, layout, sidebar, chat, markdown,
                                     # cards, composer, popovers, responsive (.css)
```

---

## Interface Contracts

### 1. `internal/llm` ↔ `{internal/agent, internal/store, internal/tool, internal/runtime}`
- Preserve all existing exported types/functions unchanged: `Provider`, `ModelLister`, `Role`, `Message`, `ToolCall`, `StreamDelta`, `ToolSpec`, `ChatRequest`, `ChatResponse`, `Usage` (`EffectiveTotal()`), `OpenAIConfig`, `OpenAIProvider`, `NewOpenAIProvider`, `IsContextOverflowError`.
- Split `internal/llm/openai.go` into `openai.go` (client/types/Chat/JSON/ListModels), `openai_stream.go` (`openAIStreamChunk`, `idleTimeoutReader`, `decodeSSEResponse`), `errors.go` (`IsContextOverflowError`).

### 2. `internal/store` ↔ `internal/runtime`
- Remove `FormatCompactionCheckpoint` and `BuildActiveHistory` from `internal/store/session.go`.
- Unify `UpdateSessionMeta`, `AppendMessages`, `AppendCompaction` onto a shared `(*Store).appendRecords(id string, records ...jsonlRecord) error`.
- `DeleteSession(id string) error` deletes `id` from `s.sessionLocks` safely under `s.locksMu` while holding `mu`.
- Retain all config defaults (`DefaultContextWindow`, `DefaultCompactionReserveTokens`, `DefaultCompactionKeepRecentToks`, `DefaultConfig`, `NormalizeAndValidate`) exclusively in `internal/store/config.go`.

### 3. `internal/agent` ↔ `internal/runtime`
- Zero `internal/store` imports.
- Immutable constructor:
  ```go
  type Config struct {
      Registry *tool.Registry
      Workdir  string
      HomeDir  string
  }
  func New(cfg Config) (*Agent, error)
  ```
  Fail-fast: returns error if `cfg.Registry == nil`.
- Unified single entry point:
  ```go
  type RunRequest struct {
      Provider             llm.Provider
      Model                string
      History              []llm.Message
      MaxSteps             int
      SystemPrompt         string
      AppendSystemPrompt   string
      ContextWindow        int
      ContextWindowDefault bool
      BaseMessageOffset    int
      PreviousCompaction   *CompactionState
      Compaction           *CompactionRunConfig
      OnStepMessages       func([]MessageRecord)
      OnCompaction         func(CompactionResult)
  }
  func (a *Agent) Run(ctx context.Context, req RunRequest, onEvent func(Event)) ([]llm.Message, error)
  ```
  Strict fail-fast before step 1 (zero fallbacks):
  - `req.Provider == nil` → error
  - `strings.TrimSpace(req.Model) == ""` → error
  - `req.MaxSteps < 0` → error
  - `req.ContextWindow < 0` or `req.BaseMessageOffset < 0` → error
  - When `req.Compaction != nil`:
    - `req.Compaction.Provider == nil` or `strings.TrimSpace(req.Compaction.Model) == ""` → error
    - `req.Compaction.KeepRecentTokens <= 0` → error
    - If `req.Compaction.Enabled`: `req.Compaction.ReserveTokens <= 0` → error
- Moved from `store`:
  ```go
  func FormatCompactionCheckpoint(summary string) string
  func BuildActiveHistory(messages []llm.Message, compactions []CompactionResult) ([]llm.Message, *CompactionResult, int)
  ```
- `Compact(ctx context.Context, req CompactRequest) (CompactionResult, error)` strict fail-fast:
  - `req.Provider == nil`, `strings.TrimSpace(req.Model) == ""`, `req.KeepRecentTokens <= 0`, `req.BaseMessageIndex < 0`, or `req.Trigger` not in `{"auto", "manual", "overflow"}` → error.
  - `len(req.Messages) == 0` → `ErrNothingToCompact`.
- Unify the 3x duplicated step termination/assistant-recording logic in `agent.go`.

### 4. `internal/runtime` ↔ `internal/server`
- Sentinel errors (`internal/runtime/errors.go`):
  `ErrSessionNotFound`, `ErrSessionRunning`, `ErrInvalidModel`, `ErrInvalidInput`, `ErrNothingToCompact`.
- API DTOs (`internal/runtime/types.go`):
  `ToolCall`, `Usage`, `Message`, `Compaction`, `Event`, `ModelOption`, `ModelContextUpdate`, `ConfigSnapshot`, `SessionSummary`, `SessionDetail`, `PatchSessionInput` — exact JSON wire parity with `web/src/state/types.ts`, zero `api_key` tags/fields.
- `ModelCatalog` (`internal/runtime/catalog.go`):
  - `type ProviderFactory func(name string, cfg store.ProviderConfig) (llm.Provider, error)`
  - Provider cache keyed by config generation; 30s TTL discovery cache (`3s` timeout); fail-fast `ErrInvalidModel` on invalid configured compaction model (no silent fallback).
- `SessionManager` / `Runtime` (`internal/runtime/session.go`, `runtime.go`):
  - Implements `server.Service`:
    - `Config(ctx context.Context, forceRefresh bool) ConfigSnapshot`
    - `UpdateModelContextWindow(modelKey string, contextWindow int) (ModelContextUpdate, error)`
    - `ListSessions() []SessionSummary`
    - `CreateSession(ctx context.Context, model string) (SessionDetail, error)`
    - `GetSession(id string) (SessionDetail, error)`
    - `PatchSession(ctx context.Context, id string, patch PatchSessionInput) (SessionSummary, error)`
    - `DeleteSession(id string) error`
    - `Chat(ctx context.Context, id string, message string, onStart func(), onEvent func(Event)) error`
    - `CompactSession(ctx context.Context, id string, instructions string) (Compaction, error)`
    - `CancelSession(id string) (bool, error)`
  - `Chat` performs validation, lazy load, model/compaction-model resolution, `running=true` acquisition, and user message persistence BEFORE invoking `onStart()` (so `server` returns HTTP 404/400/409/500 cleanly before flushing SSE headers).
- `internal/server/server.go`:
  - Imports ONLY stdlib + `goru/internal/runtime`.
  - `func New(svc Service) (*Server, error)` (fail-fast if `svc == nil` or `fs.Sub` fails).
  - Maps `ErrSessionNotFound` → 404, `ErrSessionRunning` → 409, `ErrInvalidModel`/`ErrInvalidInput`/`ErrNothingToCompact` → 400, others → 500.
  - Preserves all 11 HTTP/SSE routes verbatim (`GET /`, `GET /api/config`, `PATCH /api/config/models`, `GET /api/sessions`, `POST /api/sessions`, `GET /api/sessions/{id}`, `PATCH /api/sessions/{id}`, `DELETE /api/sessions/{id}`, `POST /api/sessions/{id}/chat`, `POST /api/sessions/{id}/compact`, `POST /api/sessions/{id}/cancel`).

### 5. Web Frontend Contracts (`web/src/`)
- `web/src/state/types.ts`: all wire + UI types (`ThemeMode`, `GlobalExpandState`, `ContextWindowUpdate`, `TimelineState`, `TimelineItem`, `AgentEvent`, etc.).
- `web/src/state/timeline.ts`: pure functions (`createInitialTimelineState`, `createTimelineFromSession`, `appendUserMessage`, `appendCompactionEntry`, `appendErrorMessage`, `finalizeStream`, `reduceAgentEvent`, `compactionEntryToItem`, `extractLatestUsageTokens`, `messagesToTimeline`, `formatTokensCompact`) using explicit `.ts` relative imports and `import type`.
- `web/src/state/storage.ts`: sole accessor for `goru.lastSessionId`, `goru.theme`, `goru.sidebarWidth`, and `#session=` URL hash.
- `web/src/api/client.ts`: sole `fetch()` module.
- `web/src/hooks/`: `useTheme.ts`, `useChatStream.ts`, `useWorkspace.ts` (acyclic).
- `web/src/components/`: `CopyButton.tsx` (1 prop), `ChatTimeline.tsx` (4 props), `ModelPickerPopover.tsx` (5 props), `ContextMeterPopover.tsx` (5 props), `Composer.tsx` (7 props), `EmptyState.tsx` (1 prop: `children`), `SessionSidebar.tsx` (4 props), plus cleaned `ToolCard`, `MarkdownView`, `CompactionCard`, `ThinkingCard`, `StatusBar` — all ≤ 12 props and ≤ 400 lines.
- `web/src/styles/`: `index.css` importing `tokens`, `base`, `layout`, `sidebar`, `chat`, `markdown`, `cards`, `composer`, `popovers`, `responsive` (each ≤ 400 lines; `tokens.css` defines `--fg-on-accent: #fff` and `--mask-opaque: #000`; zero raw colors outside `tokens.css`).

### 6. Lint Tooling Contracts
- `tools/gorulint`: invoked as `go run ./tools/gorulint ./...` (also accepts arbitrary directory/package args for fixture testing). Exits `0` when clean, `1` with `<file>:<line>:<col>: [<rule-id>] <reason>. <how to fix>` on violations.
  - `arch/layer-imports`: enforces Go 3-layer DAG across `internal/*` (all `.go` files including tests).
  - `arch/no-http-in-core`: bans `net/http` in `agent`/`store`/`tool`/`runtime`; bans `http.Handler`/`http.HandlerFunc`/`http.ResponseWriter` in non-test `internal/llm/*.go`.
  - `arch/no-fatal-outside-main`: bans `log.Fatal*`/`os.Exit` outside `main.go` files in `package main`.
  - `arch/no-init-func`: bans top-level `func init()`.
  - `arch/zero-external-deps`: bans any `require` directive in `go.mod`.
  - `security/no-apikey-json-leak`: bans `json:"api_key..."` struct tags (allowing `json:"-"`) and `"api_key"` map literal keys in `internal/server` and `internal/runtime`.
  - `arch/max-file-lines`: non-test `.go` files ≤ 600 physical lines (matching `wc -l`).
  - `style/no-comments`: ALL `.go` files (including `*_test.go`, `tools/gorulint/*.go`, `e2e/*.go`) zero comments except `//go:` directives.
- `.golangci.yml` (`version: "2"`): Go 1.26 compatible `golangci-lint` v2 in `/go/bin/golangci-lint`.
- `web/eslint.config.js`: `linterOptions: { noInlineConfig: true }` + `goru/*` rules (`no-callback-in-effect-deps`, `layer-boundaries`, `no-direct-fetch`, `no-raw-storage`, `max-component-props` ≤ 12, `no-comments`, `max-file-lines` ≤ 400 non-test).
- `web/stylelint.config.mjs`: `extends: ['stylelint-config-standard']`, `ignoreDisables: true` + `goru/max-lines` (≤ 400), `goru/no-comments`, `goru/no-raw-colors` (`tokens.css` exempt).
