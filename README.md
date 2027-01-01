# goru

A lightweight local AI agent harness written solely with the Go standard library.

## Features

- Multi-provider model access through an OpenAI-compatible client with model auto-discovery
- Auto-executing ReAct agent loop with tool calling, system prompt assembly, and context compaction
- Single-binary web server serving an embedded React UI with streaming chat over SSE
- Persistent config and per-session transcript storage under the goru home directory
- Guardrails: a custom Go linter, golangci-lint, ESLint/Stylelint, and an opaque-box end-to-end suite

## Quick Start

Requirements: Go 1.26+ and Node.js 22.18+ for the web build.

```bash
make build
./goru
```

Open `http://127.0.0.1:8080`. Persistent state lives under `$HOME/.goru` (override with `GORU_HOME`); the config schema and defaults are defined in `internal/store/config.go` (`DefaultConfig()`). By default goru listens on loopback only and has no authentication: do not expose it to untrusted networks.

## Development

- `make build` — build the web bundle and compile `./goru`.
- `make run` — ensure the web bundle is current and run from source.
- `make test` — run web unit tests and Go tests with the race detector.
- `make lint` — run all Go and web formatters, linters, and type checks.
- `make e2e` — run the end-to-end suite against the compiled binary.
- `make clean` — remove generated binaries, web bundle, and `node_modules`.

For frontend development, run the backend on `:8080` and start `cd web && npm run dev` in another terminal; `/api` requests proxy to `http://127.0.0.1:8080`. See `AGENTS.md` for workflow details and repository rules.

## Repository Layout

```text
main.go              # Entrypoint (composition root)
internal/
  server/            # HTTP/SSE transport and embedded web UI
  runtime/           # Session registry, model catalog, orchestration
  agent/             # ReAct loop, system prompt, context compaction
  store/             # Config and per-session JSONL persistence
  record/            # Canonical persisted record types
  llm/               # Provider interface and OpenAI-compatible client
  tool/              # Built-in tools
  runner/            # Shell detection and command runners
  version/           # Product version and User-Agent metadata
  textutil/          # Bounded UTF-8 string helpers
tools/gorulint/      # Custom Go linter for layers and repository rules
e2e/                 # Opaque-box end-to-end suite
web/src/
  api/               # API client
  state/             # Pure TypeScript state, reducers, stream controller
  hooks/             # React bindings for state
  components/        # React UI components
  styles/            # Design tokens and stylesheets
```

## Documentation

- `ARCHITECTURE.md` — packages, dependency direction, and data flow.
- `AGENTS.md` — workflow, commands, and repository rules.

Behavior contracts live in code and tests; enforceable rules live in lint messages.

## Using the Web UI

- Enter sends; Shift+Enter inserts a newline; Esc stops the running turn.
- Ctrl+O expands or collapses tool cards; Ctrl+B toggles the sidebar.
- `/compact` (with optional instructions) compacts the session context.
- Sessions are titled from their first message and can be renamed or deleted from the sidebar.
