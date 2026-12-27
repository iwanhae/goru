# AGENTS.md

Guidelines and principles for working in this repository. For project overview, configuration, layout, and usage, treat `README.md` as the single source of truth (SSoT); for the layers, data flow, and conventions a lint cannot check, see `ARCHITECTURE.md`, and for every enforceable rule, the lint messages (`make lint`).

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

## Commands

Prefer the `make` targets below over invoking `go` or `npm` commands directly.

- `make build` — Build `web/` and compile `./goru`.
- `make run` — Build `web/` and run `go run .`.
- `make test` — Build `web/`, run the web unit tests (`node --test`), and run `go test -race` over `.`, `./internal/...`, and `./tools/...`. Run it as an unprivileged user: root bypasses file permissions, so the tests that force a write failure skip with an explicit message as root.
- `make lint` — Check formatting and module tidiness, then run `golangci-lint` (which includes `go vet`) over every package including `e2e/`, `gorulint` over `./...`, the web typecheck, ESLint over `web/src` plus the root config files, and Stylelint over every stylesheet under `web/`. Requires `golangci-lint` v2 and `gofmt` on `PATH`; the target fails closed when either is missing.
- `make dist-check` — Build `web/` and fail if the embedded bundle is stale or has untracked output (which it lists); run it before committing changes under `web/`.
- `make dev-web` — Start the Vite dev server with HMR.
- `go test -tags=e2e ./e2e/...` — Run the opaque-box end-to-end suite against the compiled binary (needs `rg`, `gofmt`, `golangci-lint`, and `web/node_modules`; the first-run default-address test is skipped when port 8080 is busy).
