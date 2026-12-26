# Test Infrastructure — `goru` Opaque-Box E2E Suite (F19)

This document defines the requirement-driven, opaque-box End-to-End (E2E) test architecture for `goru`, built independently from the implementation track against `/home/antigravity/iwanhae/goru/.agents/teamwork/ORIGINAL_REQUEST.md` and `/home/antigravity/iwanhae/goru/PROJECT.md`.

---

## 1. Feature Inventory (N = 8 Major User-Facing Feature Areas)

Every user-facing requirement in `ORIGINAL_REQUEST.md` and `PROJECT.md` maps to one of **N = 8** major feature areas:

| ID | Feature Area | User-Facing Contracts & External Entry Points |
|---|---|---|
| **F1** | Server Bootstrap, Embedded Web UI, Shutdown & `config.json` Hot-Reload | Compiled `./goru` binary, `$GORU_HOME` isolation, auto-created `config.json` (`0600`), `GET /` & SPA fallback, `/api/*` 404, graceful `SIGTERM` shutdown, stat-polled hot-reload + invalid-config resilience, startup pruning of `<GORU_HOME>/tmp/bash/goru-bash-*.log` |
| **F2** | Model Catalog, Multi-Provider Routing, Auto-Discovery & API Key Security | `GET /api/config` (`?refresh=1` / `?refresh=true`), `PATCH /api/config/models`, 30s TTL `/models` discovery cache, `$VAR` / `${VAR}` `api_key` expansion into `Authorization: Bearer`, strict zero-`api_key`-exposure invariant across all HTTP/SSE responses, multi-provider routing |
| **F3** | Session CRUD, Ordering & JSONL Disk Persistence | `POST`/`GET`/`PATCH`/`DELETE /api/sessions`, 16-char lowercase hex IDs, `updated_at` desc ordering, auto-derived title (collapsed whitespace, 60-rune truncation + `...`), lazy loading & full persistence across server restarts via `<GORU_HOME>/sessions/<id>.jsonl` (`0600`) |
| **F4** | Chat SSE Streaming, ReAct Loop, Concurrency Control & Cancellation | `POST /api/sessions/{id}/chat` (`200 text/event-stream`, `data: <JSON>\n\n`), SSE lifecycle (`step_start`, `reasoning_delta`, `assistant_delta`, `tool_call`, `tool_output_delta`, `tool_result`, `usage`, `done`, `error`), `409 Conflict` when running, `POST /api/sessions/{id}/cancel`, `max_steps` enforcement, multi-session concurrency |
| **F5** | Built-in Agent Tools & System Prompt Assembly | `read` (file/dir/offset/limit), `write` (parent dir creation), `edit` (exact & `replace_all`), `bash` (live `tool_output_delta`, timeout, tail-truncation + spill log, process-group kill on cancel/timeout), `rg` (`PATH`-gated), `AGENTS.md`/`SYSTEM.md`/`APPEND_SYSTEM.md` & `agent.append_system_prompt` assembly |
| **F6** | Context Compaction (Manual, Auto-Threshold, Overflow Recovery & Persistence) | `POST /api/sessions/{id}/compact` (optional `instructions`), auto threshold (`context_window - reserve_tokens`, `trigger: "auto"`), overflow recovery (`400 context_length_exceeded` / `413`, `trigger: "overflow"`), dedicated `agent.compaction.model` + strict fail-fast (no silent fallback), `read_files`/`modified_files` tracking, non-destructive JSONL + restart persistence |
| **F7** | Go Lint Guardrails & Static Analysis (`gorulint`, `golangci-lint`, `go vet`) | `go run ./tools/gorulint ./...` (all 8 rules: `arch/layer-imports`, `arch/no-http-in-core`, `arch/no-fatal-outside-main`, `arch/no-init-func`, `arch/zero-external-deps`, `security/no-apikey-json-leak`, `arch/max-file-lines`, `style/no-comments` with `//go:` directive allowance), `golangci-lint run ./...` (v2 `.golangci.yml`), `go vet ./...`, zero external deps in `go.mod` |
| **F8** | Web Frontend Guardrails (`eslint`, `stylelint`, `typecheck`), Node 22 Tests & `make` Pipeline | `cd web && npm run typecheck`, `npm run lint` (`noInlineConfig: true` + all 7 `goru/*` ESLint rules), `npm run lint:css` (`ignoreDisables: true` + all 3 `goru/*` Stylelint rules + `tokens.css` exemption), `npm test` (Node 22 native `node --test`), `make lint`, `make test`, `make build` |

---

## 2. Test Architecture

### 2.1 Opaque-Box & Compliance Constraints
- **Build Isolation:** Every `.go` file in `e2e/` starts with `//go:build e2e` followed by a blank line and `package e2e`, so default `go test -race ./...` excludes E2E tests while `go test -tags=e2e -v ./e2e/...` runs the suite.
- **Zero Internal Imports & Zero External Dependencies:** `e2e/` uses **Go 1.26 standard library only** and NEVER imports `goru/internal/*`.
- **Self-Compliance with Repo Guardrails:**
  - **Zero non-directive comments** in every `e2e/*.go` file (only line 1 `//go:build e2e` is permitted).
  - **Every non-test Go file ≤ 600 physical lines** (target ≤ 450 lines).
  - **Zero `func init()`**, **zero `os.Exit` / `log.Fatal*`** (no `TestMain` calling `os.Exit`; binary compilation uses `sync.Once` into `os.MkdirTemp("", "goru-e2e-bin-*")`).
  - **Clean under `go vet -tags=e2e` and `golangci-lint` v2:** `http.NewRequestWithContext`, `(&net.ListenConfig{}).Listen`, `exec.CommandContext`, explicit `resp.Body.Close()`, checked error returns, `errors.As`/`errors.Is`, `0o750`/`0o600` temp permissions, and race-safe goroutine communication (no `t.Fatalf` inside child goroutines).

### 2.2 Modular Directory & File Layout (`e2e/`)

| File | Role | Line Budget |
|---|---|---|
| `e2e/harness.go` | `sync.Once` builders for `./goru` and `./tools/gorulint`, repo root discovery, ephemeral TCP port allocator, `TestServer` lifecycle (`startServer`, `Stop`, `Restart` reusing `GORU_HOME`/`Workdir`, `WriteConfigRaw` with atomic rename + `+15ms` `os.Chtimes` mtime bump), typed REST client helpers | ≤ 450 (cap 600) |
| `e2e/mock_openai.go` | Programmable `httptest.NewServer` OpenAI-compatible mock supporting `GET /models` (call counter, dynamic list, error injection), `POST /chat/completions` (SSE streaming with `reasoning_content`, `content`, fragmented `tool_calls`, `usage`, `[DONE]`; non-streaming `application/json`; HTTP error injection; `StartedCh`/`ReleaseCh`/`BlockUntilCanceled` deterministic synchronization; Authorization header & request history recording) | ≤ 450 (cap 600) |
| `e2e/sse_client.go` | Opaque-box JSON wire DTOs (`ConfigSpec`, `ConfigResponse`, `SessionDetailResponse`, `AgentEventDTO`, etc.), synchronous `ChatStream` SSE parser (2 MiB scanner buffer), goroutine-safe `StartChatStreamAsync`, event/response assertion helpers | ≤ 350 (cap 600) |
| `e2e/lint_helpers.go` | Subprocess runner (`runCmd`), isolated temp Go module fixture runner for `gorulint` (`cmd.Dir = fixtureDir`, `./...`) and `golangci-lint` (`--config <repo>/.golangci.yml`), zero-mutation `eslint --stdin --stdin-filename` JSON runner (asserting `exitCode == 1` & `fatalErrorCount == 0`), zero-mutation `stylelint --stdin --stdin-filename` runner (asserting `exitCode == 2` on `CombinedOutput()`), exact N-line generator | ≤ 350 (cap 600) |
| `e2e/tier1_server_config_test.go` | Tier 1 happy paths for F1 + F2 (12 tests) | `*_test.go` |
| `e2e/tier1_sessions_chat_test.go` | Tier 1 happy paths for F3 + F4 (12 tests) | `*_test.go` |
| `e2e/tier1_tools_compaction_test.go` | Tier 1 happy paths for F5 + F6 (12 tests) | `*_test.go` |
| `e2e/tier1_lint_guardrails_test.go` | Tier 1 happy paths & negative rule checks for F7 + F8 (12 tests) | `*_test.go` |
| `e2e/tier2_server_sessions_boundary_test.go` | Tier 2 boundary & negative cases for F1 + F2 + F3 (18 tests) | `*_test.go` |
| `e2e/tier2_chat_tools_compaction_boundary_test.go` | Tier 2 boundary & negative cases for F4 + F5 + F6 (18 tests) | `*_test.go` |
| `e2e/tier2_lint_boundary_test.go` | Tier 2 boundary & exemption cases for F7 + F8 (12 tests) | `*_test.go` |
| `e2e/tier3_pairwise_test.go` | Tier 3 cross-feature pairwise combinations (12 tests) | `*_test.go` |
| `e2e/tier4_scenarios_test.go` | Tier 4 multi-step real-world application scenarios (6 tests) | `*_test.go` |

### 2.3 Wire & Isolation Design Decisions
- **HTTP Error Format:** `goru` emits plain-text HTTP errors via `http.Error` (`text/plain; charset=utf-8`), NOT JSON `{"error":...}`; all error assertions inspect status code + plain-text body.
- **Deterministic Compaction Sizing:** Auto-compaction tests use `context_window: 1000`, `reserve_tokens: 200`, `keep_recent_tokens: 50`, Turn 1 ~300-char messages with `total_tokens: 850`, so Turn 2 strictly exceeds `800` with a valid cut point (`CutIndex > 0`).
- **Zero Repo Mutation for Negative Lint Tests:**
  - `gorulint` & `golangci-lint`: isolated `t.TempDir()` Go modules (`module goru\n\ngo 1.26\n`) run with `cmd.Dir = fixtureDir`.
  - `eslint`: `./node_modules/.bin/eslint --stdin --stdin-filename src/<virtual> --format json` with `cmd.Dir = <repo>/web`.
  - `stylelint`: `./node_modules/.bin/stylelint --stdin --stdin-filename src/styles/<virtual>` with `cmd.Dir = <repo>/web`.
  - All disable-comment tests include pairwise bypass probes proving BOTH `no-comments` AND the underlying rule fire (`noInlineConfig: true` / `ignoreDisables: true`).
- **Sequential Repo-Wide `make` Checks:** Tests executing `make build` / `make test` / default `:8080` first-run run sequentially without `t.Parallel()` to prevent port or `dist/` write contention.

---

## 3. Real-World Application Scenarios (Tier 4 — 6 Scenarios)

1. **`TestTier4_Scenario_FullCodingAgentWorkflowWithRestart`**: End-to-end coding workflow in a temp git repository with `AGENTS.md`: `rg` + `read` discovery -> `write` new file + `edit` existing file -> `bash` verification with live `tool_output_delta` -> verify disk state, auto-title, and session JSONL -> full server restart on same `GORU_HOME` -> lazy reload & Turn 4 continuation.
2. **`TestTier4_Scenario_LongSessionMultiCompactionAndOverflowRecovery`**: Constrained `context_window` session with dedicated compaction model traversing all 3 compaction triggers in order (`auto` -> `overflow` recovery after `400 context_length_exceeded` -> `manual` with custom instructions) -> restart -> verify all 3 compaction entries + raw messages preserved and next turn injects latest checkpoint.
3. **`TestTier4_Scenario_MultiProviderWorkspaceWithDynamicDiscoveryAndHotReload`**: Two-provider setup (`local` with `auto_discover: true` + `cloud` with `$ENV_VAR` API key): assert zero `api_key` leakage -> dynamic model added & discovered via `?refresh=1` -> `PATCH /api/config/models` context window -> invalid `config.json` hot-reload resilience -> valid hot-reload -> concurrent chats across providers -> restart persistence.
4. **`TestTier4_Scenario_InterruptedLongBashJobRecoveryAndCleanup`**: Active long-running `bash` tool -> reject concurrent `/chat` (`409`) and `/compact` (`409`) -> `POST /cancel` terminates child process group -> recover with large-output `bash` creating spill log in `<GORU_HOME>/tmp/bash/` -> `DELETE` session (`204`) -> age spill log and restart -> verify deletion persistence and startup spill pruning.
5. **`TestTier4_Scenario_SessionLifecycleManagementAtScale`**: 5-session workspace across multiple models: interleaved chats -> verify `updated_at` desc ordering -> rename & switch model via `PATCH` -> delete 1 idle session + 1 actively streaming session -> restart -> verify exact 3 surviving sessions, titles, models, `message_count`, and JSONL parity.
6. **`TestTier4_Scenario_AgentFriendlyGuardrailEndToEndVerification`**: Full developer quality-gate workflow: `make build`, `make test`, `make lint` pass cleanly on repo, followed by isolated multi-language regression probes (`gorulint`, `golangci-lint`, `eslint`, `stylelint`) proving every guardrail catches violations with rule IDs and actionable guidance without mutating repository files.

---

## 4. Coverage Thresholds & Tier Execution

- **Feature count:** `N = 8`
- **Minimum Project Pattern threshold:** `11 * N + max(5, N/2) = 11 * 8 + max(5, 4) = 93` tests
- **Planned E2E test suite:** **114 top-level `TestTier*` functions** (+21 tests / +22.6% headroom):

| Tier | Selector Command | Minimum Required | Planned Count |
|---|---|---:|---:|
| **Tier 1 (Feature Coverage)** | `go test -tags=e2e -v -run TestTier1 ./e2e/...` | 40 (`5 * 8`) | **48** (`6 * 8`) |
| **Tier 2 (Boundary & Corner Cases)** | `go test -tags=e2e -v -run TestTier2 ./e2e/...` | 40 (`5 * 8`) | **48** (`6 * 8`) |
| **Tier 3 (Cross-Feature Pairwise)** | `go test -tags=e2e -v -run TestTier3 ./e2e/...` | 8 (`N`) | **12** |
| **Tier 4 (Real-World Scenarios)** | `go test -tags=e2e -v -run TestTier4 ./e2e/...` | 5 (`max(5, N/2)`) | **6** |
| **Full Suite** | `go test -tags=e2e -v ./e2e/...` | **93** | **114** |
