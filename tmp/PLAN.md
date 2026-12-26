# Architectural Refactor and Lint Guardrails Plan

Status: partially implemented (see PR #15). Scratch planning docs live in `tmp/`.

## Target Backend DAG
main.go -> internal/server -> internal/runtime -> {agent, store, llm, tool}

- server imports only runtime (no agent/llm/store/tool). Remove legacy Model/BaseURL/MaxSteps and `!managed` / `Store == nil` branches.
- runtime (new): ModelCatalog (provider cache, discovery TTL cache, context window resolution, ProviderFactory injection), SessionManager (session cache, lazy load, running/cancel, Chat/Compact/CRUD), sentinel errors, API DTOs.
- agent: no store import; owns FormatCompactionCheckpoint/BuildActiveHistory; single `Run(ctx, RunRequest, onEvent)`; strict fail-fast, no internal defaults; dedupe step-finish logic.
- store: pure JSONL/config persistence; shared append helper; clean sessionLocks on delete.
- llm: split openai.go into openai.go / openai_stream.go / errors.go.

## Target Web Layout
- api/client.ts (only fetch caller)
- state/ (types, pure timeline reducer + node --test tests, storage.ts as only localStorage/hash access)
- hooks/ (useTheme, useWorkspace, useChatStream)
- components/ (ChatTimeline, CopyButton, ModelPickerPopover, ContextMeterPopover; props grouped, <= 12 props; EmptyState uses children)
- styles/ split into tokens/base/layout/sidebar/chat/markdown/cards/composer/popovers/responsive + index.css
- App.tsx reduced to layout composition

## Lint Guardrails (make lint)
Every custom error message must state the reason and the concrete fix direction. AGENTS.md only says to run `make lint`.

- Comments forbidden in all Go/TS/TSX/CSS (tests included); only `//go:` directives allowed; all suppression comments blocked.
- Physical line limits for production files: Go 600, TS/TSX 400, CSS 400 (tests exempt).
- tools/gorulint (stdlib only): arch/layer-imports, arch/no-http-in-core, arch/no-fatal-outside-main, arch/no-init-func, arch/zero-external-deps, security/no-apikey-json-leak, arch/max-file-lines, style/no-comments.
- .golangci.yml: govet, errcheck, staticcheck, ineffassign, unused, bodyclose, errorlint, exhaustive, gosec, nilerr, noctx, gocritic; doc-comment rules off.
- ESLint: goru/no-callback-in-effect-deps, layer-boundaries, no-direct-fetch, no-raw-storage, max-component-props (12), no-comments, 400-line cap.
- Stylelint: stylelint-config-standard, goru/max-lines, no-comments, no-raw-colors (outside tokens.css).
- Makefile: lint = go vet, golangci-lint, gorulint, npm typecheck/lint/lint:css; test = web-build, npm test (node --test), go test -race.

## Remaining Work
1. internal/runtime + server slimming (Wave 2)
2. Integrate full lint into Makefile and fix violations (Wave 3)
3. Verify: make lint, make test, make build
4. Update AGENTS.md; remove tmp/ before merge
