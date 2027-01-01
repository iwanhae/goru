# Architecture

goru is a single Go standard-library binary: `main.go` wires store/config, tools, agent, runtime, and server. The server serves a JSON/SSE API and embeds the built web SPA; the store owns all persistence.

## Packages and dependencies

Dependencies point downward. Backend:

`main.go → internal/server → internal/runtime → {internal/agent, internal/store, internal/llm, internal/tool, internal/runner, internal/version, internal/textutil, internal/record}`

`internal/agent → {internal/llm, internal/tool, internal/runner, internal/textutil, internal/record}`, `internal/tool → {internal/llm, internal/runner, internal/textutil, internal/record}`, `internal/store → {internal/llm, internal/runner, internal/record}`, `internal/runner → stdlib`, `internal/textutil → stdlib`, `internal/record → stdlib`

- `main.go` — composition root.
- `internal/server` — HTTP/SSE transport and embedded web assets.
- `internal/runtime` — run engine, session registry, subagent delivery, model catalog, and settings.
- `internal/agent` — ReAct loop, system prompt assembly, record history projection, and context compaction.
- `internal/store` — config and per-session record-log persistence.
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

### Session log and runs

Each session is an append-only schema 4 record log (`meta`, `user`, `model`, `tool`, `compaction`, `system`) whose 0-based physical line index is the implicit `seq`. Records store full redacted content and no execution, delivery, or queue state. The store validates strictly, drops an incomplete torn final line with a warning when reading, truncates it before the next append, and fsyncs each appended record. The log is the source of truth; the runtime keeps the records alongside volatile state: the active run, its mailbox, and live cancel/step/activity/trace metadata.

Every unit of work is a run: `chat`, `compact`, `child`, or `wake`. A session has at most one active run. Root chat and compact submissions append the input record and start a run when idle, or enter the volatile mailbox while busy; queued inputs are best-effort in-process state and lost on crash, while committed records remain. Run contexts derive from the runtime lifetime, never from an HTTP request.

All writes go through one synchronous record path: redact, append to the store, update memory, publish. The owning run persists the assistant model record before executing tools and each tool record when it completes. A model record with empty `tool_calls` is the agent terminal and a compaction record after `compact_request` is the compact terminal; the first terminal wins. Failures, interruptions, and cancellations append `system{error|interrupted|canceled}` and close unanswered tool calls.

### Subagents and delivery

`task_create` creates a child session and starts its run; `task_send` appends and starts on an idle child or queues in the volatile mailbox while running. Child results are derived from the child's log per run, keyed by the terminal record `(child, result_seq)` with status and content from that terminal. A parent records delivery as a `system{subagent_result}` fact carrying the full result body; duplicate delivery is suppressed by the key. An idle parent appends the fact and auto-wakes with a `wake` run unless the last log record is a `system{canceled}` barrier; a running parent receives it through the mailbox so result delivery never interrupts a tool batch. Settled child results are durable facts and remain after a crash.

`task_inspect` is read-only over records and the active run: it returns status, live progress, output size, and trace metadata, and does not return output text, paginate, or mutate state. Cancel walks the subtree, clears queued chat and compact inputs, requests cancellation of active runs, and appends `system{canceled}` barriers to affected idle nodes so canceled results do not auto-wake; new inputs after cancel run after the barrier.

### Transport and UI

`POST /api/sessions/{id}/chat` and `/compact` return 202 with `AcceptedInput` (`id`, `kind`, `text`, arrival `seq`, and `state` running or queued); a busy session queues the input. Queued inputs (`state:"queued"`, `queued_inputs`, and `task_send` while a child runs) live only in the volatile mailbox: they are best-effort in-process work and are lost on crash, independent of committed records and settled child results. `GET /api/sessions/{id}/events` sends a session snapshot first, then live `record`, `run` (omitted run clears the active run), `mailbox`, and `agent` events; closing the stream only unsubscribes. `SessionDetail` exposes `records`, `status` running or idle, an optional `active_run`, and volatile `queued_inputs`; `meta.title` is an explicit rename override, otherwise the title derives from the first user record. `POST /api/sessions/{id}/cancel` is the explicit cancellation path. Slow subscribers are disconnected and recover by reloading a snapshot.

The web stream controller subscribes to the active session, waits for the snapshot, submits while running, reconciles queued inputs from snapshots and mailbox events, projects the timeline from records, and derives running and stop state from server status and active run.

### Recovery

Startup strictly loads every session log: schema mismatch, unknown fields, kinds, or variants, and malformed complete lines fail explicitly, while the store drops an incomplete torn final line with a warning and truncates it before the next append. Recovery closes unanswered tool calls with `[not run: interrupted by restart]`, appends `system{interrupted}` for each session with an open agent or compact run (including a trailing wake-triggering `subagent_result`), and re-derives undelivered child results from logs, delivering facts and starting runs only under the auto-wake rule. Volatile queued inputs are lost. Recovery is journal replay, not scheduler or mailbox reconstruction.

### Persistence

`config.json` is loaded, validated, defaulted, and reloaded by the store; runtime reads it for server and model settings. Runtime appends session records through the store to `sessions/<id>.jsonl`. The web bundle is built into `internal/server/web/dist`, then embedded and served by `internal/server`.
