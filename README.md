# goru

A lightweight local AI agent harness written solely with the Go standard library.

- Multi-provider interface (`internal/llm.Provider`) with a built-in OpenAI-compatible implementation (`/chat/completions`, token usage tracking, and `/models` auto-discovery)
- Auto-executing ReAct agent loop (`internal/agent`) with no approval prompts, structured system prompt assembly (`AGENTS.md` / `CLAUDE.md` / `SYSTEM.md` / `APPEND_SYSTEM.md`), and non-destructive context compaction (auto, overflow recovery, and manual `/compact`)
- Persistent state management under `$HOME/.goru` (auto-created and hot-reloaded `config.json`, append-only per-session JSONL storage with compaction checkpoints, `bash` spill log cleanup)
- Single-binary web server built on `net/http` + `go:embed` with a Vite/React SSE streaming UI (`internal/server`, `internal/runtime`, `web/`)

## Repository Layout

```text
main.go                  # Entrypoint: wires store -> tool -> agent -> runtime -> server
internal/
  server/                # HTTP/SSE transport + embedded web UI (imports only internal/runtime)
  runtime/               # Orchestration: model catalog, session cache, chat/compact, API DTOs
  agent/                 # ReAct loop, system prompt assembly, context compaction
  store/                 # $GORU_HOME persistence: config.json and per-session JSONL
  llm/                   # Provider interface + OpenAI-compatible client (stdlib only)
  tool/                  # read / write / edit / bash / rg tools
tools/gorulint/          # Custom Go linter enforcing the layer DAG and repository guardrails
e2e/                     # Opaque-box end-to-end suite (go test -tags=e2e ./e2e/...)
web/src/
  api/client.ts          # The only module that calls fetch
  state/                 # Pure TypeScript: types, timeline reducer (node --test), storage access
  hooks/                 # useTheme, useWorkspace, useChatStream
  components/            # React components (at most 12 props each)
  styles/                # Design tokens plus per-surface CSS modules
```

Dependencies point strictly downward: `server -> runtime -> agent/store/llm/tool -> llm` on the backend and `state <- api <- hooks <- components <- App` on the frontend. `tools/gorulint` fails `make lint` on any violation; see `AGENTS.md` for the full guardrail list.

## Built-in Tools

- `read` — Read text files (with line numbers and `offset`/`limit` pagination) and list directory contents
- `write` — Create or overwrite files (creating parent directories automatically)
- `edit` — Exact string replacement (unique single match by default, with `replace_all` support)
- `bash` — Execute commands via `sh -c` (process group isolation, tree termination on timeout/cancel, real-time output streaming, tail truncation, spill logs in `$HOME/.goru/tmp/bash`)
- `rg` — Automatically exposed if `rg` (ripgrep) is present on `PATH` at server startup

All tools enforce a `2000 lines / 50KB` output cap and impose no path access restrictions.

## Build and Run

### Build (React UI + Go binary)

```bash
cd web && npm install && cd ..
make build
./goru
```

The current working directory (`cwd`) is used as `workdir`, and all persistent state is stored under `$HOME/.goru` (overridable via the `GORU_HOME` environment variable). There are no CLI flags; all configuration lives in `$HOME/.goru/config.json`.

### Frontend Dev Mode (HMR)

With the backend running on `:8080` (`go run .`), start the dev server in a separate terminal. Requests to `/api` are automatically proxied to `http://127.0.0.1:8080`.

```bash
cd web && npm run dev
```

Open `http://localhost:8080` in your browser.

### Quality Checks

```bash
make lint                        # go vet, golangci-lint, gorulint, tsc, eslint, stylelint
make test                        # web unit tests + go test -race
go test -tags=e2e ./e2e/...      # end-to-end suite against the compiled binary
```

`make lint` requires `golangci-lint` v2 on `PATH` (`go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest`); the end-to-end suite additionally needs `rg` and `web/node_modules`.

## `$HOME/.goru` Directory Layout

```text
$HOME/.goru/                     # Overridable via GORU_HOME (0700)
├── config.json                  # Auto-created on first run (0600), hot-reloaded on change
├── AGENTS.md                    # Optional global instructions injected into system prompt
├── SYSTEM.md                    # Optional base system prompt override
├── APPEND_SYSTEM.md             # Optional addendum appended to the system prompt
├── sessions/
│   └── <session-id>.jsonl       # Append-only per-session JSONL (meta, messages, compactions)
└── tmp/
    └── bash/
        └── goru-bash-*.log      # Large bash output spill files (pruned on startup)
```

## System Prompt & Instruction Discovery

Each turn builds a KV-cache-friendly system prompt (static to dynamic, omitting current date/time):

1. Base override (`agent.system_prompt` in `config.json`, then `$HOME/.goru/SYSTEM.md`), or the built-in default prompt with active `<tools>` and dynamic `<guidelines>`.
2. Optional `<addendum>` combining `$HOME/.goru/APPEND_SYSTEM.md` and `agent.append_system_prompt`.
3. `<project_context>` discovering `$HOME/.goru/AGENTS.md` followed by ancestor `AGENTS.md` / `CLAUDE.md` files (first match per directory, root-most to `workdir`, deduplicated by canonical path, capped at 256 KiB per file). The upward walk stops at the enclosing `.git` root (or `$HOME` when outside a git repo).
4. `<environment>` containing `Working directory`, `Platform`, `Git repository`, and `Model`.

## `config.json` Configuration

On first run, `config.json` is generated with the following defaults:

```json
{
  "version": 1,
  "server": {
    "addr": ":8080"
  },
  "agent": {
    "default_model": "",
    "max_steps": 0,
    "compaction": {
      "enabled": true,
      "reserve_tokens": 16384,
      "keep_recent_tokens": 20000
    }
  },
  "providers": {
    "ollama": {
      "type": "openai",
      "base_url": "http://localhost:11434/v1",
      "api_key": "",
      "auto_discover": true
    }
  },
  "models": {},
  "tools": {
    "bash": {
      "default_timeout_sec": 120,
      "max_timeout_sec": 600,
      "spill_retention_days": 7
    }
  }
}
```

### Multi-Provider / Model Alias Example

```json
{
  "version": 1,
  "server": { "addr": ":8080" },
  "agent": { "default_model": "fast", "max_steps": 0 },
  "providers": {
    "ollama": {
      "type": "openai",
      "base_url": "http://localhost:11434/v1",
      "api_key": "",
      "auto_discover": true
    },
    "openai": {
      "type": "openai",
      "base_url": "https://api.openai.com/v1",
      "api_key": "$OPENAI_API_KEY",
      "auto_discover": false
    }
  },
  "models": {
    "fast": { "provider": "ollama", "model": "gemma4:cloud", "name": "Gemma 4", "context_window": 131072 },
    "smart": { "provider": "openai", "model": "gpt-4o-mini", "name": "GPT-4o mini", "context_window": 128000 }
  },
  "tools": {
    "bash": {
      "default_timeout_sec": 120,
      "max_timeout_sec": 600,
      "spill_retention_days": 7
    }
  }
}
```

- `api_key` supports literal strings or `"$ENV_VAR"` / `"${ENV_VAR}"` environment variable references and is never exposed in API responses.
- Providers with `auto_discover: true` query OpenAI-standard `GET {base_url}/models` and merge discovered models under `<provider>/<model_id>` keys.
- Models without an explicit `context_window` default to `128000` tokens with a warning badge in the web UI; users can set `context_window` directly from the header context meter popover.
- `agent.compaction.model` optionally overrides the model used for summarization (defaults to the active session model).
- Edits to `config.json` are hot-reloaded without restarting the server (only `server.addr` requires a restart). If parsing or validation fails, a warning is logged and the previous valid configuration is retained.

## HTTP / SSE Endpoints

- `GET /` — Embedded web UI
- `GET /api/config` (`?refresh=1`) — Data directory, working directory, active tools, and model list (including auto-discovery and `context_window`)
- `PATCH /api/config/models` — Persist `context_window` for a model in `config.json`
- `GET /api/sessions` — List saved sessions (`updated_at` descending)
- `POST /api/sessions` — Create a new session (optional `{"model": "..."}`)
- `GET /api/sessions/{id}` — Retrieve session metadata, message history, compaction checkpoints, and active `context_window`
- `PATCH /api/sessions/{id}` — Update session `title` or `model`
- `DELETE /api/sessions/{id}` — Cancel and delete a session from disk
- `POST /api/sessions/{id}/chat` — SSE (`text/event-stream`) chat streaming (emits `usage`, `compaction_start`, and `compaction_end` events)
- `POST /api/sessions/{id}/compact` — Manually compact a session (optional `{"instructions": "..."}`)
- `POST /api/sessions/{id}/cancel` — Cancel the running agent loop and child commands
