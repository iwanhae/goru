# Architecture

goru is a Go workspace (`go.work`) monorepo separating a zero-external-dependency stdlib core (`module goru`) from specialized applications (`apps/*`, each with its own `go.mod` to isolate heavier external dependencies).

## Modules and package dependencies

Dependencies point downward.

Root module (`goru`, Go standard library only):

- `core/llm` — `Provider`, `ModelLister`, `QuotaReporter`, and OpenAI-compatible HTTP client (leaf).
- `core/record` — domain-neutral append-only conversation journal (`user`, `model`, `tool`, `compaction`, `system`) and strict codec/sequence validator (leaf).
- `core/tool` — `Tool` interface, `Registry`, `Result`, streaming `OutputCallback`, and argument decoder (`core/tool → core/llm`).
- `core/session` — unified single-session lifecycle engine: `Store` (`Load`/`Commit`) port, ReAct loop, history projection, compaction, volatile mailbox, cancellation, live event subscriptions, and single-session idempotent crash recovery (`core/session → {core/llm, core/record, core/tool}`).
- `providers/opencode` — OpenCode Go provider, OAuth device-flow client, and quota client (`providers/opencode → core/llm`).
- `tools/fs` — `read`, `write`, `edit`, `rg`, and atomic file helpers (`tools/fs → {core/llm, core/tool}`).
- `tools/shell` — `shell` tool and OS-specific shell detection/process-group runners (`tools/shell → {core/llm, core/tool, tools/fs}`).
- `store/jsonl` — fsynced append-only JSONL `core/session.Store` with torn-tail recovery (`store/jsonl → core/record`).
- `lint/gorulint` — architecture and style linter enforcing `arch/zero-external-deps` on the root module and the package DAG in `allowedLayerImports` (`lint/gorulint/rules_arch.go`).

Coding application (`goru/apps/coding`, own `go.mod`, external dependencies allowed):

`main.go → server → workspace → {config, prompt, tasks} → goru/{core/*, providers/opencode, tools/*, store/jsonl}`

- `apps/coding/config` — `config.json` schema, validation, hot-reload `ConfigManager`, and secret redaction.
- `apps/coding/prompt` — coding system prompt, `AGENTS.md`/`CLAUDE.md` discovery, git-root detection, and tool/shell guidelines.
- `apps/coding/tasks` — persistent background `TaskManager` (`tasks/<id>.jsonl` + `tasks/<id>.meta.json`) running `core/session` instances and exposing `task_create`, `task_send`, `task_stop`, `task_list`, `task_inspect`.
- `apps/coding/workspace` — flat user session registry (`sessions/<id>.jsonl` + `sessions/<id>.meta.json`), model catalog, OAuth/quota lifecycle, and settings CRUD.
- `apps/coding/server` — HTTP/SSE transport and embedded `apps/coding/web` React SPA (`apps/coding/server/web/dist`).

Frontend (`apps/coding/web/`):

`state ← api/client.ts ← hooks ← App.tsx` and `state ← components ← App.tsx` (enforced by `goru/layer-boundaries` in `apps/coding/web/eslint.config.js`).

## Data flows

### Single-session lifecycle and recovery

Each session is owned by `core/session.Session` backed by a `Store` (`Load`/`Commit`). `Open` loads committed records, validates tool-call pairing, and runs idempotent single-session recovery (closing unanswered tool calls with `[not run: interrupted by restart]` and appending `system{interrupted}` for an open run). `Submit` and `Compact` commit immediately when idle or queue in the volatile mailbox while running. All writes go through one synchronous commit path: redact, validate sequence, commit to store, append in memory, publish to subscribers.

### Background delegation (`apps/coding/tasks`)

`task_create` creates a persistent `core/session` under `tasks/<id>.jsonl` + `tasks/<id>.meta.json` and returns a `task_id` immediately. When a task run settles, `TaskManager` delivers the formatted result to its owner via `Submit(InputSystemNote)`. Canceling a user session cancels all tasks owned by that session. Restart recovery is per-session on lazy open (no cross-session auto-wake).

### Transport and UI

`apps/coding/server` serves JSON/SSE routes (`POST /api/sessions/{id}/chat`, `/compact`, `/cancel`, `GET /api/sessions/{id}/events`) and embeds the built SPA from `apps/coding/server/web/dist`. Slow SSE subscribers are disconnected and recover via snapshot reload.
