# goru

A lightweight local AI agent harness written solely with the Go standard library.

- Multi-provider interface (`internal/llm.Provider`) with a built-in OpenAI-compatible implementation (`/chat/completions`, token usage tracking, and `/models` auto-discovery)
- Auto-executing ReAct agent loop (`internal/agent`) with no approval prompts, structured system prompt assembly (`AGENTS.md` / `CLAUDE.md` / `SYSTEM.md` / `APPEND_SYSTEM.md`), and non-destructive context compaction (auto, overflow recovery, and manual `/compact`)
- Persistent state under `$HOME/.goru`: an auto-created `config.json`, one session file per session, and expiring `bash` spill logs (layout below; the storage design is in `ARCHITECTURE.md`)
- Single-binary web server with an embedded Vite/React UI that streams chat over SSE (`internal/server`, `internal/runtime`, `web/`); the UI loads its fonts from `fonts.googleapis.com` and falls back to system fonts when they cannot be fetched
- Guardrails for agents and contributors: a custom Go linter (`tools/gorulint`) enforcing the layer DAG and repository rules, golangci-lint, ESLint/Stylelint rule packs, and an opaque-box end-to-end suite (`e2e/`) driven by a programmable OpenAI-compatible mock

## Repository Layout

```text
main.go                  # Entrypoint (composition root)
internal/
  server/                # HTTP/SSE transport + embedded web UI
  runtime/               # Orchestration: model catalog, session cache, chat/compact, API DTOs
  agent/                 # ReAct loop, system prompt assembly, context compaction
  store/                 # $GORU_HOME persistence: config.json and per-session JSONL
  llm/                   # Provider interface + OpenAI-compatible client (stdlib only)
  tool/                  # read / write / edit / bash / rg tools
tools/gorulint/          # Custom Go linter enforcing the layer DAG and repository guardrails
e2e/                     # Opaque-box end-to-end suite (make e2e)
web/src/
  api/client.ts          # API client for the endpoints below
  state/                 # Pure TypeScript: types, timeline reducer and stream controller (node --test), workspace helpers, browser storage access
  hooks/                 # useTheme, useWorkspace, useChatStream, useSessionList, useSessionModel
  components/            # React components plus the hooks only they use (usePopoverDismiss, useTicker, useCopyFeedback)
  styles/                # Design tokens plus one stylesheet per UI surface
```

Every layer depends only on the layers below it, on both the backend and the frontend, and `make lint` fails on any violation; the layer rules, the data flow, and the conventions they enforce live in `ARCHITECTURE.md`.

## Built-in Tools

- `read` — Read text files (with line numbers and `offset`/`limit` pagination) and list directory contents
- `write` — Create or overwrite files (creating parent directories automatically)
- `edit` — Exact string replacement (unique single match by default, with `replace_all` support)
- `bash` — Execute commands via `sh -c` (process group isolation, process-tree termination on timeout/cancel, real-time output streaming, tail truncation, spill logs in `$HOME/.goru/tmp/bash`). If background children keep the output pipes open after the command exits, goru waits two seconds, returns the output with a note, and leaves those processes running; they are only killed on a timeout or cancel
- `rg` — Automatically exposed if `rg` (ripgrep) is present on `PATH` at server startup; returns at most `limit` lines (default 100, max 1000) and stops capturing after 8 MiB or 30 seconds

Tool output is capped at `2000 lines / 50 KiB`; `read` and `edit` refuse files above 32 MiB, `edit` rewrites only regular files, `read` loads only regular files or lists a directory, and none of the tools restricts which paths may be touched. The `bash` tool inherits the server's environment, including every `$ENV_VAR` referenced from `config.json`.

## Build and Run

### Build (React UI + Go binary)

```bash
make build
./goru
```

`make build` installs the web dependencies, builds the frontend bundle, and compiles `./goru`; repeated runs skip the npm install and web build when they are already up to date. Run `make clean` to remove the generated artifacts and `web/node_modules`.

The current working directory (`cwd`) is used as `workdir`, and all persistent state is stored under `$HOME/.goru` (overridable via the `GORU_HOME` environment variable). There are no CLI flags (arguments are ignored); all configuration lives in `$HOME/.goru/config.json`. Building needs Go 1.26 or newer.

goru has no authentication and runs shell commands through the agent, so by default it listens on loopback only (`127.0.0.1:8080`). To reach it from another device set `server.addr` to a specific interface (for example `192.168.1.10:8080`) or `"0.0.0.0:8080"`, and only on a network you trust; goru logs a startup warning whenever `server.addr` is not loopback.

### Frontend Dev Mode (HMR)

With the backend running on `:8080` (`go run .`), start the dev server in a separate terminal. Requests to `/api` are automatically proxied to `http://127.0.0.1:8080`.

```bash
cd web && npm run dev
```

Open the URL Vite prints (by default `http://localhost:5173`); opening `http://localhost:8080` instead serves the embedded production bundle without HMR.

### Quality Checks

```bash
make lint                        # every formatter and linter, Go and web (AGENTS.md lists what each target runs)
make test                        # the web unit tests and the Go tests with the race detector
make e2e                         # end-to-end suite against the compiled binary
make clean                       # remove generated binaries, bundle, build info, and node_modules
```

`make lint` and `make test` cover every package (`./...`); `golangci-lint` skips `web/node_modules/` (`.golangci.yml`), where dependencies such as `flatted` ship Go files that `go list ./...` picks up once `web/node_modules` is a real directory. `golangci-lint` v2 is installed with `go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest`. The embedded bundle under `internal/server/web/dist` is generated by the web build and is not committed; the make targets install `web/node_modules` and rebuild it when inputs change. `make test` must run as an unprivileged user: root bypasses file permissions, so the tests that force a write failure through them skip with an explicit message, and the end-to-end suite skips its first-run default-address test when port 8080 is busy; in CI set `GORU_REQUIRE_PERMISSION_COVERAGE=1` to turn both kinds of skip into failures (any other value fails `internal/runtime` and `e2e` before any test runs: their `TestMain` prints the reason and exits 2). The end-to-end suite additionally needs `rg`, `gofmt`, and `golangci-lint`. The web toolchain needs Node.js 22.18 or newer because unit tests and TypeScript stripping run directly on Node.

## `$HOME/.goru` Directory Layout

```text
$HOME/.goru/                     # Overridable via GORU_HOME (0700)
├── config.json                  # Auto-created on first run (0600), hot-reloaded on change
├── AGENTS.md                    # Optional global instructions injected into system prompt
├── SYSTEM.md                    # Optional base system prompt override
├── APPEND_SYSTEM.md             # Optional addendum appended to the system prompt
├── sessions/
│   └── <session-id>.jsonl       # Append-only per-session JSONL; record types are described in ARCHITECTURE.md
└── tmp/
    └── bash/
        └── goru-bash-*.log      # Large bash output spill files (pruned after tools.bash.spill_retention_days)
```

How a record torn by a crash is repaired on append and on load is described in `ARCHITECTURE.md`. The web UI stores the last session id, theme, and sidebar width under the `goru.lastSessionId`, `goru.theme`, and `goru.sidebarWidth` localStorage keys and mirrors the active session in the `#session=<id>` URL fragment.

## System Prompt & Instruction Discovery

Each turn builds a KV-cache-friendly system prompt (static to dynamic, omitting current date/time):

1. Base override (`agent.system_prompt` in `config.json`, then `$HOME/.goru/SYSTEM.md`), or the built-in default prompt with active `<tools>` and dynamic `<guidelines>`.
2. Optional `<addendum>` combining `$HOME/.goru/APPEND_SYSTEM.md` and `agent.append_system_prompt`.
3. `<project_context>` discovering `$HOME/.goru/AGENTS.md` followed by ancestor `AGENTS.md` / `CLAUDE.md` files (first match per directory, root-most to `workdir`, deduplicated by canonical path). Non-regular files, files over 256 KiB, or empty files are skipped, and the same rules apply to `SYSTEM.md` and `APPEND_SYSTEM.md`. The upward walk stops at the enclosing `.git` root, or at `$HOME` when the workdir is inside it; otherwise only the workdir directory is searched.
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

- `api_key` supports literal strings or `"$ENV_VAR"` / `"${ENV_VAR}"` environment variable references; a variable that is not set resolves to an empty key. goru keeps the key itself out of API responses and logs (the mechanism is in `ARCHITECTURE.md`), but model output, tool output, and the agent's environment are returned and stored verbatim, so a provider that echoes the key back, or a `bash` call such as `env`, exposes it in the session transcript.
- Providers with `auto_discover: true` query OpenAI-standard `GET {base_url}/models` and merge discovered models under `<provider>/<model_id>` keys. Discovery results are cached for 30 seconds (`GET /api/config?refresh=1` bypasses the cache); when a provider's `/models` call fails, its models are simply omitted, the failure is logged, and `GET /api/config` reports it under `discovery_errors` so the model picker can show the reason (both name the endpoint origin rather than the configured `base_url` path).
- Models without an explicit `context_window` default to `128000` tokens; the context meter in the composer toolbar shows a warning triangle while the default is active and lets users set `context_window` directly.
- `agent.max_steps` caps the steps per turn (`0` = unlimited). On the last allowed step tools are disabled and, with `max_steps` > 1, the model is asked to summarize, so the stream still ends with `done`.
- `agent.compaction.reserve_tokens` is the headroom kept free: auto compaction runs before a step once the estimated context exceeds `context_window - reserve_tokens`. `agent.compaction.keep_recent_tokens` is the minimum tail kept verbatim, and `agent.compaction.enabled` (`true` by default) gates both automatic triggers: `false` disables the pre-step check and overflow recovery, while manual `/compact` still works and an oversized context then fails the turn with an `error` event.
- `tools.bash.default_timeout_sec` / `max_timeout_sec` bound the `timeout` argument of the `bash` tool. A missing or `0` value receives the defaults shown above; a negative value in any `tools.bash` number is a config error, so goru refuses to start (or keeps the previous config on hot reload). `tools.bash.spill_retention_days` is how long large-output spill logs are kept.
- `provider.header_timeout_sec` and `provider.chunk_idle_timeout_sec` (both default to 300 seconds) bound how long goru waits for the provider's response headers and for the next streaming chunk. Model discovery calls time out after 3 seconds and are retried on the next request. When a provider rejects a call, goru reads at most 10 MiB of the error body for a chat request and 1 MiB for a model listing, and the text it reports (the `error` event, `discovery_errors`, and the log) is cut to its first 512 bytes. A successful chat completion or model listing is capped at 10 MiB as well: a larger body is cut and reported as a decode failure (an `error` event for a chat, a `discovery_errors` entry for a listing); an SSE stream has no total cap, only a 64 MiB cap per line.
- `agent.compaction.model` optionally overrides the model used for summarization (defaults to the active session model). An invalid value makes `config.json` invalid, so goru refuses to start (or keeps the previous config on hot reload) instead of silently falling back; a failed summarization call fails the turn with an `error` event instead of continuing with an oversized context.
- `provider.base_url` must be a bare `http` or `https` URL without `user:password@`, query string, or fragment; such values are rejected with an explicit config error (the rationale is in `ARCHITECTURE.md`, "Security posture"). goru logs a warning when an `api_key` is sent over plain `http` to a non-loopback host.
- Edits to `config.json` are hot-reloaded without restarting the server (only `server.addr` requires a restart). If parsing or validation fails, a warning is logged and the previous valid configuration is retained.

## HTTP / SSE Endpoints

All endpoints are JSON. Errors are `text/plain` with a human-readable reason.

- Request bodies are capped at 1 MiB (`413`), trailing data after the JSON value is rejected (`400`), and the `Content-Type` header is ignored.
- On every endpoint the request headers must arrive within 10 seconds (otherwise the connection is closed without a reply) and headers and body together within 30 seconds: a body that stalls past that deadline is answered then (`400`, or `413` above the cap, from the endpoints that parse it) and the connection is closed. An endpoint that never reads the body still handles the request at once, but net/http sends its response only once that body has been consumed or the same deadline has passed, and closes the connection in the latter case; an unread body of 256 KiB or more is the exception: net/http does not drain it but answers at once with `Connection: close`.
- An idle keep-alive connection is closed after 2 minutes. On `SIGINT` or `SIGTERM` goru cancels every running turn and waits at most 5 seconds for in-flight requests to end before it closes their connections and exits with an error.
- goru performs no HTTP-level security validation or header hardening (why: `ARCHITECTURE.md`, "Security posture"). In the table below every row marked net/http is written by net/http itself — the embedded file server and the request mux — and their `416` is the one reply that carries a security header, net/http's own `X-Content-Type-Options: nosniff`; requests net/http rejects before they reach a handler are not listed.

| Status | Meaning |
|---|---|
| `201` / `204` | Session created / session deleted |
| `206` / `412` / `416` | net/http's embedded file server on an existing static file: a satisfied `Range`, a failing `If-Match`, a malformed or unsatisfiable `Range` |
| `301` | net/http redirecting to a canonical URL (empty body): `/index.html` to `./`, or an existing static file addressed with a trailing slash to the path without it |
| `304` | net/http's file server on an existing static file requested with `If-None-Match: *`; embedded files have no ETag or modification time, so no other conditional request is honoured |
| `307` | net/http's mux redirecting a non-canonical request path such as `/api//sessions` to its cleaned form (an HTML body on `GET`) |
| `400` | Invalid input: unknown model, blank or whitespace-only message, malformed JSON, `context_window` missing or negative, title over 200 runes, or nothing to compact |
| `404` | Unknown session id, unknown API route, or an unsupported method on an API route |
| `405` | A method other than `GET`/`HEAD` on a static path |
| `409` | A chat or manual compaction is already running on the session |
| `413` | Request body too large |
| `499` | The client cancelled the request before the response started |
| `500` | Server-side failure, including a transcript or config write that could not be persisted |

- `GET /` — Embedded web UI (unknown paths fall back to the SPA shell; missing `/assets/*` files return `404`)
- `GET /api/config` (`?refresh=1` or `?refresh=true` bypasses the discovery cache) — Default model (empty when no model resolves; chat then answers `400`), data directory, working directory, active tools, `max_steps`, and model list (including auto-discovery and `context_window`); `discovery_errors` lists providers whose `/models` call failed
- `PATCH /api/config/models` — Persist `context_window` for a model in `config.json` (`{"model": "...", "context_window": 64000}`; `0` resets to the default)
- `GET /api/sessions` — List saved sessions (`updated_at` descending)
- `POST /api/sessions` — Create a new session (optional `{"model": "..."}`); returns the session detail, including `context_window` and `context_window_default`
- `GET /api/sessions/{id}` — Retrieve session metadata, message history, compaction checkpoints, and active `context_window`
- `PATCH /api/sessions/{id}` — Update session `title` or `model`; every request advances `updated_at`, an empty `{}` included, so the session moves to the top of the list
- `DELETE /api/sessions/{id}` — Delete a session from disk, then drop it from the list and cancel its run; a failed deletion returns `500` and leaves the session listed and its running turn untouched
- `POST /api/sessions/{id}/chat` — SSE (`text/event-stream`) chat streaming, with the headers and every event flushed to the client as they are produced; a persistence failure before the stream opens is a plain `500`, and a later one ends the stream with a terminal `error` event
- `POST /api/sessions/{id}/compact` — Manually compact a session (optional `{"instructions": "..."}`); a manual compaction never splits a turn: when the transcript exceeds `keep_recent_tokens` and an earlier complete turn exists, the most recent turn is kept verbatim and earlier turns are summarized; a short session or a single long turn is summarized in full
- `POST /api/sessions/{id}/cancel` — Cancel the running agent loop and child commands; `cancelled` is `false` when nothing was running. A cancelled turn ends with a terminal `error` event whose text contains `context canceled`; the web UI shows no error when the user stopped the turn in that same tab (Stop or Escape) and shows it when the cancellation came from elsewhere, such as another tab's `DELETE`; if the Stop request itself fails while the turn it stopped is still the one shown, a failure that arrived while it was pending is shown after all; once a newer message, a manual compaction, another session, or a reset has replaced that turn, the failure is dropped

### SSE events

Each event is one `data: <JSON>\n\n` frame with a `type`:

| Type | Payload | When |
|---|---|---|
| `step_start` | `step`, `max_steps` (omitted when unlimited) | Before every model call |
| `compaction_start` / `compaction_end` | `trigger` (`auto` or `overflow`; `manual` only appears on the entry returned by `POST .../compact`); `compaction_end` carries the `compaction` entry, or nothing when auto compaction found no cut point and was skipped | Context is summarized before a step or after a context-overflow error |
| `reasoning_delta` / `assistant_delta` | `text` | Streamed reasoning and answer chunks |
| `tool_call` | `tool_call_id`, `tool_name`, `arguments` (JSON text as a string) | The model requested a tool |
| `tool_output_delta` | `tool_call_id`, `tool_name`, `output` | Live `bash` output (paused after 1 MiB per call) |
| `tool_result` | `tool_call_id`, `tool_name`, `output`, `is_error`, `duration_ms` | The tool finished |
| `usage` | `usage`, `context_tokens`, `context_window`, `context_window_default` | After each model call |
| `done` | — | Terminal: the turn completed |
| `error` | `error` | Terminal: the provider, compaction, or persistence failed, the same tool call was repeated 5 times in a row, or the run was cancelled |

Optional fields (`is_error`, `duration_ms`, `usage`, `max_steps`, ...) are omitted when zero or false. Tool failures are not terminal: they arrive as `tool_result` with `is_error: true` and the loop continues. A tool call that never ran because the turn was cancelled or stopped first also arrives as `tool_result` with `is_error: true` (`[cancelled before it ran]`, or `[not run: …]` when the loop stopped for another reason). Every stream ends with exactly one terminal event (`done` or `error`), the web UI ends the turn at the first one and ignores whatever the connection delivers after it, a broken connection included, and every `compaction_start` is followed by `compaction_end` or a terminal `error`.

### Using the web UI

- Type a message and press Enter (Shift+Enter for a newline); Esc stops the running turn, including one whose session is still being created (then nothing is sent), Ctrl+O expands or collapses all tool cards, Ctrl+B toggles the session sidebar.
- `/compact` or `/compact <instructions>` in the composer triggers a manual compaction, as does the "Compact context" button in the context meter.
- A new session is titled from its first message (whitespace collapsed; when longer than 60 characters, the first 60 plus `...`); rename or delete it from the sidebar.
