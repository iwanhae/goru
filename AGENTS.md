# AGENTS.md

Guidelines and principles for working in this repository. For project overview, configuration, layout, and usage, treat `README.md` as the single source of truth (SSoT).

## Core Principles

1. **Simplicity and Structural Elegance**
   Strive for simple, clean, structurally sound code. Avoid unnecessary abstractions, boilerplate, and over-engineering.

2. **Embrace Breaking Changes**
   Actively allow breaking changes without worrying about backward compatibility whenever doing so improves simplicity and structural clarity. Remove or refactor legacy code, APIs, and schemas cleanly rather than keeping compatibility layers.

3. **No Implicit Fallbacks**
   Do not introduce fallback behavior unless explicitly required. Prefer explicit errors and fail-fast semantics over silent degradation or hidden defaults.

4. **English by Default**
   Keep all repository-internal content in English — source code, comments, identifiers, documentation, tests, and commit messages.

## Architecture Rules

- Go packages form a unidirectional DAG: `main.go` → `internal/server` → `internal/runtime` → `{internal/agent, internal/store, internal/llm, internal/tool}` → `internal/llm`. Never import upward or sideways: `internal/server` is HTTP transport only, `internal/runtime` owns orchestration, model resolution, and session state, and `internal/agent` never touches persistence (it reports messages and compactions through callbacks).
- `internal/{agent,store,tool,runtime}` never import `net/http`; `internal/llm` uses it only as an HTTP client (no handlers, muxes, or servers). Any new `internal/<package>` must be registered in `tools/gorulint/rules_arch.go`.
- Persistence is disk-first: write through `internal/store` before updating in-memory session state, and surface write failures as errors instead of logging them. Session JSONL is append-only: a torn trailing record is dropped when the next record is appended, and loading stops at the first line that still cannot be parsed (logged, later records ignored).
- `web/src` layers point downward: `state` ← `api/client.ts` ← `hooks` ← `App.tsx`, and `state` ← `components` ← `App.tsx` (hooks and components are siblings; components import only `state` and other components). Only `api/client.ts` calls `fetch`, and only `state/storage.ts` touches `localStorage`, `sessionStorage`, `location`, or `history` — the single exception is the pre-paint theme script in `web/index.html`, which reads the `goru.theme` key directly and must stay in sync with `THEME_KEY`.
- Latest-value refs may be assigned during render (`ref.current = value` right after `useState`/`useMemo`); the app uses no concurrent features, so no render is ever discarded. Keep pure timeline logic in `state/` reducers instead of updater functions passed to `setState`.

## Technical Constraints & Conventions

- The Go backend uses only the standard library (zero external Go dependencies in `go.mod`).
- Tools execute automatically without approval prompts or path sandboxing. `rg` is registered only when present on `PATH`.
- Rebuild `internal/server/web/dist` whenever `web/` changes so `go build .` and `go test ./...` work standalone.
- `api_key` values are persisted only in `internal/store` and handed to `internal/llm`. Never add them to runtime or server DTOs, and never expose them in HTTP API responses.

## Lint Guardrails

`make lint` enforces every rule below through `gofmt`, `go mod tidy`, `tools/gorulint`, `golangci-lint`, ESLint, and Stylelint.

- No comments in `.go`, `.ts`, `.tsx`, or `.css` files, tests included; the only exceptions are the Go directives `//go:build`, `//go:debug`, `//go:embed`, and `//go:generate`. Express intent through naming, structure, and commit messages.
- No inline lint suppressions (`//nolint`, `eslint-disable`, `stylelint-disable`). Fix the finding instead.
- Production file size caps: Go ≤ 600 lines, TS/TSX ≤ 400 lines, CSS ≤ 400 lines (test files are exempt).
- React components take at most 12 props; group related props into domain objects.
- Declare colors only in `web/src/styles/tokens.css` and reference them with `var(--token)`; named colors such as `white` are raw colors too.
- No `log.Fatal*` or `os.Exit` outside `main.go`, no `func init()`, and no `require` directive in `go.mod`.
- No `useCallback` identifier in a `useEffect`/`useLayoutEffect` dependency array; hook rules and exhaustive dependencies are enforced by `eslint-plugin-react-hooks`.
- `web/src/state/` imports only `node:` builtins and its own files; a new `web/src/<dir>` must be registered in `ALLOWED_LAYER_IMPORTS` in `web/eslint.config.js`, just like a new `internal/<package>` in gorulint.
- CSS class selectors are kebab-case; a trailing `_suffix` is reserved for highlight.js scopes.
- Keep `internal/server/web/dist` in sync with `web/` (`make dist-check` fails when the embedded bundle is stale); the Content-Security-Policy is derived from the inline bootstrap script in `web/index.html`, so keep that script the only inline `<script>`.
- Every custom lint message states the violation and the concrete fix; keep new rules equally actionable.

## Commands

Prefer the `make` targets below over invoking `go` or `npm` commands directly.

- `make build` — Build `web/` and compile `./goru`.
- `make run` — Build `web/` and run `go run .`.
- `make test` — Build `web/`, run the web unit tests (`node --test`), and run `go test -race`.
- `make lint` — Check formatting and module tidiness, then run `go vet`, `golangci-lint`, `gorulint`, and the web `tsc`/`eslint`/`stylelint` checks. Requires `golangci-lint` v2 on `PATH`.
- `make dist-check` — Build `web/` and fail if `internal/server/web/dist` changed (run it before committing changes under `web/`).
- `make dev-web` — Start the Vite dev server with HMR.
- `go test -tags=e2e ./e2e/...` — Run the opaque-box end-to-end suite against the compiled binary (needs `rg`, `gofmt`, `golangci-lint`, and `web/node_modules`; the first-run default-address test is skipped when port 8080 is busy).
