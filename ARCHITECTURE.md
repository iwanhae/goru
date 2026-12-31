# Architecture

goru is a single Go standard-library binary: `main.go` wires store/config, tools, agent, runtime, and server. The server serves a JSON/SSE API and embeds the built web SPA; the store owns all persistence.

## Packages and dependencies

Dependencies point downward. Backend:

`main.go → internal/server → internal/runtime → {internal/agent, internal/store, internal/llm, internal/tool, internal/runner, internal/version}`

`internal/agent → {internal/llm, internal/tool, internal/runner}`, `internal/tool → {internal/llm, internal/runner}`, `internal/store → internal/llm`, `internal/runner → stdlib`

- `main.go` — composition root.
- `internal/server` — HTTP/SSE transport and embedded web assets.
- `internal/runtime` — orchestration, session registry, subagent scheduler, session shell selection, and model catalog.
- `internal/agent` — ReAct loop, system prompt assembly, and context compaction.
- `internal/store` — config and per-session JSONL persistence.
- `internal/llm` — provider interface and OpenAI-compatible client, the only provider HTTP client.
- `internal/tool` — built-in tools and subagent management tools.
- `internal/version` — product version and User-Agent (overridden via ldflags).
- `internal/runner` — shell detection and command execution runners (leaf).

The backend layer graph is registered in `allowedLayerImports` (`tools/gorulint/rules_arch.go`) and enforced by `arch/layer-imports`.

Frontend:

`state ← api/client.ts ← hooks ← App.tsx` and `state ← components ← App.tsx`

- `state/` — pure TypeScript: types, timeline reducers, stream controller, and workspace helpers.
- `api/client.ts` — the only `fetch` location.
- `state/storage.ts` — the only browser storage, location, and history access.
- `hooks/` — bind state to React.
- `components/` — render the UI.

The frontend layer graph is registered in `LAYERS`/`ALLOWED_LAYER_IMPORTS` (`web/eslint.config.js`) and enforced by `goru/layer-boundaries`.

## Data flows

### Chat turn

1. The HTTP request reaches the server, which validates it and calls `runtime.Service.Chat`.
2. Runtime resolves the session's shell runner, reserves the session, persists the user turn through the store, and opens the SSE stream.
3. The agent loops over provider streams (`internal/llm`) and tool execution (`internal/tool`), reporting events through callbacks. The agent puts the run's shell runner in the prompt and injects it into tool context; the shell tool executes commands through it.
4. Runtime persists step and compaction results through the store before updating in-memory state.
5. Events flow back through the server as SSE and end with one terminal event.
6. Cancellation propagates through the request context to the agent and tools.

### Background subagents

1. The parent agent calls `task_create`; runtime creates a child session (`parent_id`, `agent`) and enqueues a child turn on a process-global FIFO scheduler bounded by `agent.subagents.concurrency`. Child tool registries include management tools only while the child remains below `agent.subagents.max_depth`.
2. Child turns run the same agent loop with fresh history, a filtered registry, a subagent prompt role, and configured model and step limits; runtime tracks bounded live activity and execution trace and persists child steps to the child session.
3. A mailbox message queues the next child turn. When a child settles, runtime appends a `subagent_result` notification to the parent inbox and enqueues one `parent_resume` job; `task_wait` or a user chat turn consumes pending notifications atomically and retires that job when empty.
4. Interactive chat turns run immediately outside the queue. Cancel and delete cascade to descendant sessions; child lifecycle events (`queued`, `started`, `finished`, `delivered`) are persisted in child JSONL and recovered on startup.

### Persistence

`config.json` is loaded, validated, defaulted, and reloaded by the store; runtime reads it for server and model settings. Runtime owns the in-memory session and appends transcript records through the store to `sessions/<id>.jsonl`. The web bundle is built into `internal/server/web/dist`, then embedded and served by `internal/server`.

### Frontend

`api/client.ts` fetches API responses and streams; the stream controller and timeline reducers turn them into state, which flows through hooks into components.
