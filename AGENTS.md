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

## Technical Constraints & Conventions

- The Go backend uses only the standard library (zero external Go dependencies in `go.mod`).
- Tools execute automatically without approval prompts or path sandboxing. `rg` is registered only when present on `PATH`.
- Rebuild `internal/server/web/dist` whenever `web/` changes so `go build .` and `go test ./...` work standalone.
- Never expose `api_key` values in HTTP API responses.

## Commands

Prefer the `make` targets below over invoking `go` or `npm` commands directly.

- `make build` — Build `web/` and compile `./goru`.
- `make run` — Build `web/` and run `go run .`.
- `make test` — Build `web/` and run `go test -race ./...`.
- `make dev-web` — Start the Vite dev server with HMR.
- `make lint` — Run Go (`go vet`) and TypeScript/React (`tsc --noEmit`, `eslint`) static checks.
