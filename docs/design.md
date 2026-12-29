# goru Design Overview

> **goru** is a minimal, open-source AI Bot harness designed to run continuously in containers and Kubernetes.  
> Built around a **1 Process = 1 Container = 1 Pod = 1 AI Bot** model, each single-binary server maintains its own state, executes background work autonomously, and exposes an independent Web UI for human interaction.

---

## 1. Problem Statement

The AI agent ecosystem is shifting from one-off chatbots to **always-on AI Bots**. However, the current landscape leaves a clear structural gap:

1. **Vendor lock-in and opacity in hosted cloud bots (Grok Bot, Meta Muse, OpenAI Dots, Claude Duet, etc.)**
   - While several hosted products have advanced delegation UX, they lock users into proprietary clouds with limited control over model selection, quota/cost boundaries, and memory inspection.
   - Background execution frequently causes unpredictable quota burn, and sharing a single memory pool across domains degrades response quality.

2. **Local-desktop assumptions (Orca, etc.)**
   - Local-first developer tools work well for interactive coding workflows, but they assume the user's personal machine stays awake and online.
   - They tend to bundle an entire IDE/editor and unrelated features rather than offering a minimal runtime dedicated solely to AI Bots, and carry long-term licensing or commercialization uncertainty.

3. **Reliability gaps in existing open-source always-on bots (OpenClaw, Hermes, etc.)**
   - Early open-source bots popularized useful concepts (markdown memory, heartbeats, self-authored skills), but in practice often suffer from idle token burn, context/skill bloat, high notification noise, and fragile execution.
   - They are built primarily as local daemons rather than container- and Kubernetes-native server workloads.

4. **Harness, context, and product shape matter more than raw model IQ**
   - Real-world usage repeatedly shows that a stronger base model alone does not produce a better AI Bot.
   - What actually determines day-to-day usefulness is:
     1. Clean domain-level isolation of context and memory,
     2. An asynchronous survival loop that controls cost and noise, and
     3. An interface centered on live state and artifacts rather than a single cluttered chat log.

---

## 2. Goals & Core Philosophy

### Core Model: `1 Process = 1 Container = 1 Pod = 1 Bot`
- **One `goru` process maps to exactly one AI Bot.**
- Lifecycle management (restarts, health probes, graceful shutdown), resource limits (CPU/RAM), configuration/secrets, persistent storage (PVC), and network isolation are delegated to **containers and Kubernetes** rather than reinvented in application code.
- When multiple specialized bots are needed, you deploy additional Pods—each with its own isolated memory and workspace—and connect them via Pod-to-Pod messaging in later phases.

### Goals
1. **A minimal server runtime built strictly for AI Bots**
   - Include only the primitives required to run a reliable always-on AI Bot—no IDE, no general-purpose workflow builder bloat.
   - Ship as a single static Go binary with a small container footprint and low idle memory usage.
2. **Memory and context engineering first**
   - Treat context assembly, prompt-cache stability, tool-output pruning, pre-compaction flushing, and offline memory consolidation as first-class engineering concerns so the bot remains sharp over long horizons.
   - Keep memory, context composition, and token/cache metrics transparent and inspectable rather than hidden behind a black box.
3. **Independent embedded Web UI per bot**
   - Every bot serves its own Web UI embedded directly in the binary (`go:embed`), requiring no separate frontend deployment.
   - Separate live conversation/status, items requiring human input (`Needs You`), generated artifacts, and memory/context inspection instead of burying everything in a chat stream.
4. **Server-native always-on operation with cost discipline**
   - Run 24/7 independently of the user's laptop: sleep at zero token cost, wake on events or schedules, complete bounded work, persist state, and return to sleep.
   - Gate recurring jobs with deterministic non-LLM prechecks and suppress no-op noise by default.

### Non-Goals (Especially for Phase 1 MVP)
- **Replacing local IDEs or desktop editors**: Local code editors and GUI browser automation are out of scope for the MVP.
- **Multi-tenant SaaS inside one process**: `goru` will not pack hundreds of users or bots into a single monolith; isolation and scaling belong to Kubernetes.
- **Broad third-party integrations in MVP**: MCP, messaging platform adapters (Slack, Telegram, Discord), browser control, and Pod-to-Pod bot communication are intentionally excluded from Phase 1.
- **Complex custom security/policy frameworks**: Initial isolation relies on container and Kubernetes boundaries rather than building an elaborate in-app security architecture.

---

## 3. High-Level Architecture

```text
                        Human (Browser)
                              │
                              ▼
┌──────────────────── goru Pod (1 Bot = 1 Binary) ────────────────────┐
│                                                                     │
│  ┌──────────────────────┐        ┌───────────────────────────────┐  │
│  │   Embedded Web UI    │◀──────▶│  HTTP / SSE Server            │  │
│  │ (Chat / Status /     │        │  (UI, API, Health Probes)     │  │
│  │  Artifacts / Memory) │        └──────────────┬────────────────┘  │
│  └──────────────────────┘                       │                   │
│                                                 ▼                   │
│  ┌──────────────────────┐        ┌───────────────────────────────┐  │
│  │ Scheduler & Precheck │───────▶│  Durable Event Inbox & Loop   │  │
│  │ (Cron / Follow-up /  │        │  (Serialized Execution,       │  │
│  │  Non-LLM Gate)       │        │   Coalescing, Outbox)         │  │
│  └──────────────────────┘        └──────────────┬────────────────┘  │
│                                                 │                   │
│                                                 ▼                   │
│  ┌──────────────────────┐        ┌───────────────────────────────┐  │
│  │  Memory & Context    │◀──────▶│  Native Go LLM Agent Loop     │  │
│  │  Engine              │        │  (Provider Adapter +          │  │
│  │  (Snapshot, Pruning, │        │   Shell & Code Tools)         │  │
│  │   Compaction, Search)│        └──────────────┬────────────────┘  │
│  └──────────────────────┘                       │                   │
└─────────────────────────────────────────────────┼───────────────────┘
                                                  ▼
                                  Mounted Volume / PVC (/data)
                            (SQLite DB, Memory, Workspace, Artifacts)
```

### Four Core Pillars

1. **Survival Loop (Inbox, Scheduler & Precheck)**
   - An always-on bot is not continuously streaming tokens; it cycles through **sleep → wake on event/timer → short bounded run → persist state → sleep**.
   - All triggers (user messages, recurring schedules, self-scheduled follow-ups) enter a durable **Event Inbox** and execute serially to prevent race conditions and survive Pod restarts.
   - Scheduled jobs pass through a deterministic **Precheck** command before invoking the LLM, skipping idle ticks at zero token cost.

2. **Memory & Context Engine**
   - The primary focus area of `goru`.
   - **Clear separation of concerns**: immutable bot identity/rules, a size-bounded curated memory snapshot frozen at session start (to preserve prompt cache), and on-demand searchable notes/logs.
   - **Two-stage context hygiene**: inexpensive tool-output pruning (offloading bulky outputs to disk and leaving compact pointers) before resorting to LLM compaction, paired with a pre-compaction flush to persist critical facts.
   - **Offline memory consolidation**: periodic background review of recent transcripts against existing memory, producing reviewable and reversible diffs.

3. **Minimal Tooling (Shell & Code Only)**
   - Phase 1 intentionally omits MCP and external app connectors, providing only **shell execution and file/code operations**.
   - A small, sharp tool surface keeps prompt overhead minimal and lets us evaluate memory and context strategies directly on the interface models handle best.

4. **Per-Bot Embedded Web UI**
   - Each bot exposes an independent Web UI at its own endpoint.
   - Organizes interaction into dedicated views—conversation & live status, pending human decisions (`Needs You`), generated artifacts, and a memory/context inspector—making long-running behavior legible and tunable.

---

## 4. Technology Choices

| Area | Choice | Rationale |
| --- | --- | --- |
| **Language & Packaging** | **Go single binary** | Low idle memory footprint, static compilation, idiomatic concurrency (`goroutines`, `context`), and natural fit for container/K8s operations. |
| **LLM Integration** | **Native Go LLM APIs** | Avoids fighting external harness SDKs (such as OpenCode) over prompt assembly, compaction, and session internals. A thin `Provider` interface over official Go SDKs gives byte-level control over cache boundaries, pruning, and token accounting. |
| **Local Storage** | **Embedded SQLite (WAL + FTS5)** | Self-contained per Pod + PVC with zero external database dependency. Handles the durable inbox, timers, session history, and BM25 full-text search in one file. |
| **Web UI** | **Embedded via `go:embed`** | Serves API and UI from the same binary with no extra frontend runtime or deployment overhead. |
| **Deployment Unit** | **Container / Kubernetes (`StatefulSet` + PVC)** | Leverages platform primitives for per-bot filesystem, resource, secret, and network isolation. |

---

## 5. Roadmap

### Phase 1: Single-Bot Survival MVP (Current Focus)
- Single Go binary + container/K8s manifests for one self-sustaining always-on bot.
- Native Go LLM agent loop with minimal Shell and File/Code tools.
- Durable Event Inbox, Scheduler + Precheck, tiered memory, pruning/compaction, and offline memory consolidation.
- Independent embedded Web UI (Chat, Live Status, Artifacts, Memory & Context Inspector).

### Phase 2: Multi-Bot Collaboration (Pod-to-Pod)
- Asynchronous Pod-to-Pod inbox delivery with idempotency keys and loop protection (`hop_count` / budget limits).
- Kubernetes Service/Label-based peer discovery for multi-bot teams (e.g., Coordinator + Specialist Pods).
- Optional unified overview UI aggregating multiple independent bot Pods.

### Phase 3: Extensibility
- Optional external channel adapters (Slack, Telegram, Webhooks) and isolated tool extensions (MCP, browser automation via sidecar or Job).

---

## 6. Planned Detailed Design Documents (`docs/`)

This document defines the high-level problem, goals, and boundaries. Detailed specifications will be split into focused documents under `docs/`:

- `docs/memory-and-context.md` — Memory tiers, prompt cache boundaries, pruning/compaction pipeline, and offline consolidation.
- `docs/runtime-and-loop.md` — Event Inbox, Scheduler/Precheck, SQLite schema, graceful shutdown, and crash recovery.
- `docs/llm-and-tools.md` — `Provider` interface, streaming/token accounting, and Shell/File tool contracts.
- `docs/web-ui.md` — Embedded Web UI information architecture, HTTP/SSE API, and Context Inspector.
- `docs/deployment-k8s.md` — Container packaging, Kubernetes `StatefulSet`/PVC/ConfigMap patterns, and future Pod-to-Pod protocol.
