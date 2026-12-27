# AGENTS.md

Guidelines and principles for working in this repository. For an overview and quick start see `README.md`; for layers, package dependencies, and data flow see `ARCHITECTURE.md`. Behavior contracts live in code and tests, and every enforceable rule is in the lint messages (`make lint`).

## Core Principles

1. **Simplicity and Structural Elegance**
   Strive for simple, clean, structurally sound code. Avoid unnecessary abstractions, boilerplate, and over-engineering.

2. **Embrace Breaking Changes**
   Actively allow breaking changes without worrying about backward compatibility whenever doing so improves simplicity and structural clarity. Remove or refactor legacy code, APIs, and schemas cleanly rather than keeping compatibility layers.

3. **No Implicit Fallbacks**
   Do not introduce fallback behavior unless explicitly required. Prefer explicit errors and fail-fast semantics over silent degradation or hidden defaults.

4. **English by Default**
   Keep all repository-internal content in English — source code, comments, identifiers, documentation, tests, and commit messages.

5. **Test Admission**
   Every test owns one realistic failure scenario: before adding a test, name the observable bug it prevents, confirm no existing test, type, or lint already catches it, and assert the contract rather than the implementation. Extend an existing test over creating a new file; fix a bug with the smallest focused regression test at the cheapest layer; use unit tests over e2e duplicates; and delete or merge tests that only mirror branches, pin internal details, or chase coverage or mutation scores. If none of those answers names a real failure, do not add the test.

   Keep e2e minimal: e2e verifies only what unit tests, lint, and types cannot observe (the real binary, process signals and child cleanup, filesystem permissions, CLI/Makefile exit behavior, and embedded-asset serving). Every other behavior contract belongs in the cheapest unit test, never duplicated in e2e.

## Technical Constraints & Conventions

- The Go backend uses only the standard library (zero external Go dependencies in `go.mod`).

## Documentation

Code and tests are the documentation. Keep behavior contracts in code, tests, and lint messages rather than prose. `README.md` is a short entry point covering the overview, quick start, repository layout, and links; it must not gain a configuration reference, API tables, or detailed behavior specs. `ARCHITECTURE.md` is limited to package dependencies and data flow and stays under the existing line cap. Do not add reference docs under `docs/`; when behavior changes, update the code, test, or lint message that defines it instead of prose.

## Commands

Prefer the `make` targets below over invoking `go` or `npm` commands directly.

- `make build` — Install web dependencies, build `web/`, check Go formatting, and compile `./goru`; up-to-date web installs and builds are skipped.
- `make run` — Ensure the web bundle is current and run `go run .`.
- `make test` — Ensure the web bundle is current, run the web unit tests (`node --test`), and run `go test -race ./...`.
- `make lint` — Ensure the web bundle is current, check formatting and module tidiness, then run `golangci-lint` (including `go vet`) over every package, `gorulint`, and the web typecheck, ESLint, and Stylelint; run it from the repository root (`make -C <repo-root> lint` from elsewhere; a subdirectory is refused because `./...` would narrow the checks); fails closed when `golangci-lint` or `gofmt` is missing.
- `make e2e` — Ensure the web bundle is current and run the opaque-box end-to-end suite against the compiled binary.
- `make clean` — Remove the compiled binaries, the generated web bundle, TypeScript build info, and `web/node_modules`.
