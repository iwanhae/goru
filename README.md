# goru

A lightweight local AI agent harness written solely with the Go standard library.

- Multi-provider interface (`internal/llm.Provider`) with a built-in OpenAI-compatible implementation (`/chat/completions` and `/models` auto-discovery)
- Auto-executing ReAct agent loop (`internal/agent`) with no approval prompts
- Persistent state management under `$HOME/.goru` (auto-created and hot-reloaded `config.json`, append-only per-session JSONL storage, `bash` spill log cleanup)
- Single-binary web server built on `net/http` + `go:embed` with a Vite/React SSE streaming UI (`internal/server`, `web/`)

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

## `$HOME/.goru` Directory Layout

```text
$HOME/.goru/                     # Overridable via GORU_HOME (0700)
├── config.json                  # Auto-created on first run (0600), hot-reloaded on change
├── sessions/
│   └── <session-id>.jsonl       # Append-only per-session JSONL (metadata + message history)
└── tmp/
    └── bash/
        └── goru-bash-*.log      # Large bash output spill files (pruned on startup)
```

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
    "max_steps": 0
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
    "fast": { "provider": "ollama", "model": "gemma4:cloud", "name": "Gemma 4" },
    "smart": { "provider": "openai", "model": "gpt-4o-mini", "name": "GPT-4o mini" }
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
- Edits to `config.json` are hot-reloaded without restarting the server (only `server.addr` requires a restart). If parsing or validation fails, a warning is logged and the previous valid configuration is retained.

## HTTP / SSE Endpoints

- `GET /` — Embedded web UI
- `GET /api/config` (`?refresh=1`) — Data directory, working directory, active tools, and model list (including auto-discovery)
- `GET /api/sessions` — List saved sessions (`updated_at` descending)
- `POST /api/sessions` — Create a new session (optional `{"model": "..."}`)
- `GET /api/sessions/{id}` — Retrieve session metadata and message history
- `PATCH /api/sessions/{id}` — Update session `title` or `model`
- `DELETE /api/sessions/{id}` — Cancel and delete a session from disk
- `POST /api/sessions/{id}/chat` — SSE (`text/event-stream`) chat streaming
- `POST /api/sessions/{id}/cancel` — Cancel the running agent loop and child commands
