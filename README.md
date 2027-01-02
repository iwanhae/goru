# goru

A modular Go AI agent harness monorepo built around a zero-dependency standard-library core (`goru/core`) and specialized applications (`apps/*`).

## Quick Start

```bash
make build
./goru
```

Or run directly:

```bash
make run
```

Open `http://127.0.0.1:8080` in your browser.

## Repository Layout

- `core/` — Zero-dependency standard-library agent harness (`llm`, `record`, `tool`, `session`).
- `providers/` — Reusable stdlib provider adapters (`opencode`).
- `tools/` — Reusable stdlib tool implementations (`fs`, `shell`).
- `store/` — Reusable stdlib persistence adapters (`jsonl`).
- `apps/coding/` — Web-based coding harness application (own `go.mod`, backend + React SPA in `apps/coding/web/`).
- `lint/gorulint/` — Custom architecture and style linter.
- `e2e/` — Opaque-box end-to-end test suite.

## Commands

- `make build` — Build `apps/coding/web/` and compile `./goru`.
- `make run` — Build the web bundle and run `apps/coding`.
- `make test` — Run web unit tests and `go test -race` across the workspace.
- `make lint` — Run `gofmt`, `gorulint`, `go mod tidy -diff`, `golangci-lint`, and web typecheck/ESLint/Stylelint.
- `make e2e` — Run the opaque-box end-to-end suite against the compiled binary.

See [ARCHITECTURE.md](ARCHITECTURE.md) for module boundaries, package dependencies, and data flows.
