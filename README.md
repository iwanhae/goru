# goru

A lightweight local AI agent harness written solely with the Go standard library.

- Multi-provider interface (`internal/llm.Provider`) with a built-in OpenAI-compatible implementation (`/chat/completions`, token usage tracking, and `/models` auto-discovery)
- Auto-executing ReAct agent loop (`internal/agent`) with no approval prompts, structured system prompt assembly (`AGENTS.md` / `CLAUDE.md` / `SYSTEM.md` / `APPEND_SYSTEM.md`), and non-destructive context compaction (auto, overflow recovery, and manual `/compact`)
- Persistent state management under `$HOME/.goru` (auto-created and hot-reloaded `config.json`, append-only per-session JSONL storage with compaction checkpoints, `bash` spill log cleanup)
- Single-binary web server built on `net/http` + `go:embed` with a Vite/React SSE streaming UI (`internal/server`, `internal/runtime`, `web/`)
- Guardrails for agents and contributors: a custom Go linter (`tools/gorulint`) enforcing the layer DAG and repository rules, golangci-lint, ESLint/Stylelint rule packs, and an opaque-box end-to-end suite (`e2e/`) driven by a programmable OpenAI-compatible mock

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

goru has no authentication and runs shell commands through the agent, so by default it listens on loopback only (`127.0.0.1:8080`). To reach it from another device set `server.addr` to a specific interface (for example `192.168.1.10:8080`) or `"0.0.0.0:8080"`, and only on a network you trust; goru logs a startup warning for every non-loopback address.

### Frontend Dev Mode (HMR)

With the backend running on `:8080` (`go run .`), start the dev server in a separate terminal. Requests to `/api` are automatically proxied to `http://127.0.0.1:8080`.

```bash
cd web && npm run dev
```

Open `http://localhost:8080` in your browser.

### Quality Checks

```bash
make lint                        # gofmt, go mod tidy, go vet, golangci-lint, gorulint, tsc, eslint, stylelint
make test                        # web unit tests (node --test) + go test -race
make dist-check                  # fail when internal/server/web/dist is stale relative to web/
go test -tags=e2e ./e2e/...      # end-to-end suite against the compiled binary
```

`make lint` requires `golangci-lint` v2 on `PATH` (`go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest`); the end-to-end suite additionally needs `rg`, `gofmt`, and `web/node_modules`. The web toolchain needs Node.js 22.18 or newer because unit tests and TypeScript stripping run directly on Node.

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
    "addr": "127.0.0.1:8080"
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
  "server": { "addr": "127.0.0.1:8080" },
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
- Providers with `auto_discover: true` query OpenAI-standard `GET {base_url}/models` and merge discovered models under `<provider>/<model_id>` keys. Discovery results are cached for 30 seconds (`GET /api/config?refresh=1` bypasses the cache); when a provider's `/models` call fails, its models are simply omitted, the failure is logged, and `GET /api/config` reports it under `discovery_errors` so the model picker can show the reason.
- Models without an explicit `context_window` default to `128000` tokens with a warning badge in the web UI; users can set `context_window` directly from the header context meter popover.
- `agent.compaction.model` optionally overrides the model used for summarization (defaults to the active session model). An invalid value fails the request with `400` instead of silently falling back, and a failed summarization call fails the turn with an `error` event instead of continuing with an oversized context.
- `provider.base_url` credentials belong in `api_key`; any `user:password@`, query string, or fragment in `base_url` is used when calling the provider but stripped from `GET /api/config` output.
- Edits to `config.json` are hot-reloaded without restarting the server (only `server.addr` requires a restart). If parsing or validation fails, a warning is logged and the previous valid configuration is retained.

## HTTP / SSE Endpoints

All endpoints are JSON (`Content-Type: application/json` is required whenever a request has a body; other media types get `415`, bodies over 1 MiB get `413`, and trailing data after the JSON value gets `400`). Errors are `text/plain` with a human-readable reason. For `/api/*` requests the `Host` header must be loopback (or the configured listen address) and, when a browser sends `Origin`, it must match `Host`; anything else is rejected with `403` to block DNS rebinding and cross-site requests.

| Status | Meaning |
|---|---|
| `400` | Invalid input: unknown model, blank or whitespace-only message, malformed JSON, `context_window` missing or negative, title over 200 runes, nothing to compact, or the configured compaction model is invalid |
| `403` | Untrusted `Host` or `Origin` |
| `404` | Unknown session id or unknown API route |
| `409` | A chat or manual compaction is already running on the session |
| `413` / `415` | Request body too large / not `application/json` |
| `500` | Server-side failure, including a transcript or config write that could not be persisted |

- `GET /` — Embedded web UI (unknown client routes fall back to the SPA shell; missing `/assets/*` files return `404`)
- `GET /api/config` (`?refresh=1`) — Data directory, working directory, active tools, and model list (including auto-discovery and `context_window`); `discovery_errors` lists providers whose `/models` call failed
- `PATCH /api/config/models` — Persist `context_window` for a model in `config.json` (`{"model": "...", "context_window": 64000}`; `0` resets to the default)
- `GET /api/sessions` — List saved sessions (`updated_at` descending)
- `POST /api/sessions` — Create a new session (optional `{"model": "..."}`); returns the session detail, including `context_window` and `context_window_default`
- `GET /api/sessions/{id}` — Retrieve session metadata, message history, compaction checkpoints, and active `context_window`
- `PATCH /api/sessions/{id}` — Update session `title` or `model`
- `DELETE /api/sessions/{id}` — Cancel and delete a session from disk (the session stays listed with `500` if the file cannot be removed)
- `POST /api/sessions/{id}/chat` — SSE (`text/event-stream`) chat streaming; the user message is persisted before the stream opens, so persistence failures surface as a plain `500`
- `POST /api/sessions/{id}/compact` — Manually compact a session (optional `{"instructions": "..."}`); a manual compaction keeps the last completed turn intact
- `POST /api/sessions/{id}/cancel` — Cancel the running agent loop and child commands; `cancelled` is `false` when nothing was running

### SSE events

Each event is one `data: <JSON>\n\n` frame with a `type`:

| Type | Payload | When |
|---|---|---|
| `step_start` | `step`, `max_steps` (`0` = unlimited) | Before every model call |
| `compaction_start` / `compaction_end` | `trigger` (`auto`, `overflow`, `manual`); `compaction_end` carries the `compaction` entry | Context is summarized before a step or after a context-overflow error |
| `reasoning_delta` / `assistant_delta` | `text` | Streamed reasoning and answer chunks |
| `tool_call` | `tool_call_id`, `tool_name`, `arguments` (JSON) | The model requested a tool |
| `tool_output_delta` | `tool_call_id`, `output` | Live `bash` output (paused after 1 MiB per call) |
| `tool_result` | `tool_call_id`, `output`, `is_error`, `duration_ms` | The tool finished |
| `usage` | `usage`, `context_tokens`, `context_window`, `context_window_default` | After each model call |
| `done` | — | Terminal: the turn completed |
| `error` | `error` | Terminal: the provider, a tool, persistence, or compaction failed, or the run was cancelled |

Every stream ends with exactly one terminal event (`done` or `error`); `compaction_start` is always followed by `compaction_end` or a terminal `error`.
