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

- Go packages form a unidirectional DAG: `main.go` → `internal/server` → `internal/runtime` → `{internal/agent, internal/store, internal/llm, internal/tool}` → `internal/llm`. Never import upward or sideways: `internal/server` is HTTP transport only, `internal/runtime` owns orchestration, model resolution, and session state, `internal/agent` never touches persistence, and core packages never import `net/http`.
- `web/src` layers point downward: `state` ← `api/client.ts` ← `hooks` ← `components` ← `App.tsx`. Only `api/client.ts` calls `fetch`, and only `state/storage.ts` touches `localStorage`, `sessionStorage`, or the URL hash.

## Technical Constraints & Conventions

- The Go backend uses only the standard library (zero external Go dependencies in `go.mod`).
- Tools execute automatically without approval prompts or path sandboxing. `rg` is registered only when present on `PATH`.
- Rebuild `internal/server/web/dist` whenever `web/` changes so `go build .` and `go test ./...` work standalone.
- `api_key` values are persisted only in `internal/store` and handed to `internal/llm`. Never add them to runtime or server DTOs, and never expose them in HTTP API responses.

## Lint Guardrails

`make lint` enforces every rule below through `tools/gorulint`, `golangci-lint`, ESLint, and Stylelint.

- No comments in `.go`, `.ts`, `.tsx`, or `.css` files, tests included; the only exception is Go `//go:` directives. Express intent through naming, structure, and commit messages.
- No inline lint suppressions (`//nolint`, `eslint-disable`, `stylelint-disable`). Fix the finding instead.
- Production file size caps: Go ≤ 600 lines, TS/TSX ≤ 400 lines, CSS ≤ 400 lines (test files are exempt).
- React components take at most 12 props; group related props into domain objects.
- Declare colors only in `web/src/styles/tokens.css` and reference them with `var(--token)`.
- Every custom lint message states the violation and the concrete fix; keep new rules equally actionable.

## Commands

Prefer the `make` targets below over invoking `go` or `npm` commands directly.

- `make build` — Build `web/` and compile `./goru`.
- `make run` — Build `web/` and run `go run .`.
- `make test` — Build `web/`, run the web unit tests (`node --test`), and run `go test -race`.
- `make lint` — Run `go vet`, `golangci-lint`, `gorulint`, and the web `tsc`/`eslint`/`stylelint` checks. Requires `golangci-lint` v2 on `PATH`.
- `make dev-web` — Start the Vite dev server with HMR.
- `go test -tags=e2e ./e2e/...` — Run the opaque-box end-to-end suite against the compiled binary (needs `rg`, `golangci-lint`, and `web/node_modules`).
