# Architecture

goru is a single Go standard-library binary: `main.go` wires store/config, tools, agent, runtime, and server. The server serves a JSON/SSE API and embeds the built web SPA; the store owns all persistence.

## Packages and dependencies

Dependencies point downward. Backend:

`main.go → internal/server → internal/runtime → {internal/agent, internal/store, internal/llm, internal/tool, internal/runner, internal/version, internal/textutil, internal/record}`

`internal/agent → {internal/llm, internal/tool, internal/runner, internal/textutil, internal/record}`, `internal/tool → {internal/llm, internal/runner, internal/textutil, internal/record}`, `internal/store → {internal/llm, internal/runner, internal/record}`, `internal/runner → stdlib`, `internal/textutil → stdlib`, `internal/record → stdlib`

- `main.go` — composition root.
- `internal/server` — HTTP/SSE transport and embedded web assets.
- `internal/runtime` — turn engine, session registry, subagent delivery, model catalog, and settings.
- `internal/agent` — ReAct loop, system prompt assembly, and context compaction.
- `internal/store` — config and per-session commit-log persistence.
- `internal/llm` — provider interface and OpenAI-compatible client, the only provider HTTP client.
- `internal/tool` — built-in tools and subagent management tools.
- `internal/version` — product version and User-Agent (overridden via ldflags).
- `internal/runner` — shell detection and command execution runners (leaf).
- `internal/textutil` — bounded UTF-8 string helpers (leaf).
- `internal/record` — canonical persisted record types and shared tool-closing content (leaf).

The backend layer graph is registered in `allowedLayerImports` (`tools/gorulint/rules_arch.go`) and enforced by `arch/layer-imports`.

Frontend:

`state ← api/client.ts ← hooks ← App.tsx` and `state ← components ← App.tsx`

- `state/` — pure TypeScript: types, timeline reducers, session stream controller, and workspace helpers.
- `api/client.ts` — the only `fetch` location.
- `state/storage.ts` — the only browser storage, location, and history access.
- `hooks/` — bind state to React.
- `components/` — render the UI.

The frontend layer graph is registered in `LAYERS`/`ALLOWED_LAYER_IMPORTS` (`web/eslint.config.js`) and enforced by `goru/layer-boundaries`.

## Data flows

### Session log and turns

Each session is an append-only commit log: meta, messages, compactions, turn states, and consumed child-result refs are written in atomic commits normalized by the store. The session log is the source of truth; the runtime keeps materialized projections (meta, entries, compactions, turns, consumed refs) synchronized from the store-normalized commits returned by `AppendCommit`, plus live execution state (cancel funcs, step/activity/trace).

Every unit of work is a turn: `chat`, `compact`, `child`, or `continue`. A session has at most one active turn. Root chat and compact submissions require an idle session and return immediately with the accepted turn; child turns are queued per child and dispatched under the global subagent concurrency limit. Turn contexts derive from the runtime lifetime, never from an HTTP request.

The owning turn goroutine persists the assistant tool call before executing tools and each tool result as soon as it completes. Agent step closure persists synthetic results for unanswered tool calls as it aborts; runtime terminal commits bundle remaining closures with the terminal turn record, and recovery commits bundle them with the interrupted turn record.

### Subagents and delivery

`task_create` creates a child session with a queued turn; `task_send` queues another child turn. When a child settles, its terminal turns are the result: failed or interrupted turns plus its final completed turn. A parent consumes results by persisting the result content to its chat turn or tool result in the same commit that records the consumed refs.

`task_inspect` and `task_wait` render the latest result content and return consumption refs for the child's full result set when output is returned; timeout snapshots are metadata-only projections (status, byte counts, trace) that omit result/error text and do not consume results. The agent persists those refs with the tool result message. When a parent is idle with unconsumed child results, the engine starts a visible `continue` turn that persists the result inputs and consumed refs atomically. Cancel cascades through descendants, cancels active and queued turns, and dismisses pending results so no continuation starts after cancellation.

### Transport and UI

`POST /api/sessions/{id}/chat` and `/compact` return 202 with the accepted turn. `GET /api/sessions/{id}/events` sends a session snapshot first, then live turn, agent, and record events; closing the stream only unsubscribes. `POST /api/sessions/{id}/cancel` is the explicit cancellation path. Slow subscribers are disconnected and recover by reloading a snapshot.

The web stream controller subscribes to the active session, waits for the snapshot before submitting a turn, applies turn inputs and agent events, and derives running, locked, and stop state from server turn state rather than local stream flags.

### Recovery

Startup strictly loads every session log (schema mismatch or unknown records fail explicitly). Running turns are closed as `interrupted` with synthetic tool results for unanswered calls; queued child turns remain queued; and unconsumed child results restart idle parent continuations. Recovery is journal replay, not scheduler-state reconstruction.

### Persistence

`config.json` is loaded, validated, defaulted, and reloaded by the store; runtime reads it for server and model settings. Runtime appends session commits through the store to `sessions/<id>.jsonl`. The web bundle is built into `internal/server/web/dist`, then embedded and served by `internal/server`.
