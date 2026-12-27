GO_PACKAGES := ./...
DIST_DIR := internal/server/web/dist
REPO_ROOT := $(patsubst %/,%,$(dir $(abspath $(lastword $(MAKEFILE_LIST)))))

define GOFMT_CHECK
	@command -v gofmt >/dev/null 2>&1 || { echo "gofmt is not on PATH: it ships with the Go toolchain next to the go binary (add $$(go env GOROOT)/bin to PATH)"; exit 1; }
	@sources="$$(find . -name '*.go' -not -path './web/node_modules/*' -not -path './.git/*')" || { echo "find failed to list the Go files; fix the filesystem error reported above"; exit 1; }; \
	test -n "$$sources" || { echo "no Go files found to format"; exit 1; }; \
	unformatted="$$(gofmt -l $$sources)" || { echo "gofmt failed on the sources reported above; fix those parse errors before continuing"; exit 1; }; \
	test -z "$$unformatted" || { echo "gofmt required for (fix: run gofmt -w <file>):"; echo "$$unformatted"; exit 1; }
endef

.PHONY: build run test lint e2e _web-build _dist-check _dev-web

_web-build:
	cd web && npm run build

build: _web-build
	$(GOFMT_CHECK)
	go build -o goru .

run: _web-build
	go run . $(ARGS)

test: _web-build
	cd web && npm test
	go test -race $(GO_PACKAGES)

lint:
	@test "$(CURDIR)" = "$(REPO_ROOT)" || { echo "make lint must run from the repository root: it was started from $(CURDIR), so ./... would check only that subtree; run 'make -C $(REPO_ROOT) lint' or cd to $(REPO_ROOT) and rerun 'make lint'"; exit 1; }
	$(GOFMT_CHECK)
	@command -v golangci-lint >/dev/null 2>&1 || { echo "golangci-lint v2 is not on PATH: install it with 'go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest' and add $$(go env GOPATH)/bin to PATH"; exit 1; }
	@go mod tidy -diff || { echo "go.mod/go.sum are not tidy: run go mod tidy and commit the result"; exit 1; }
	golangci-lint run --build-tags=e2e $(GO_PACKAGES)
	go run ./tools/gorulint ./...
	cd web && npm run typecheck && npm run lint && npm run lint:css

e2e: _web-build
	go test -tags=e2e ./e2e/...

_dist-check: _web-build
	@git diff --exit-code --stat -- $(DIST_DIR) || { echo "$(DIST_DIR) is stale: run make _web-build and commit the rebuilt bundle"; exit 1; }
	@untracked="$$(git ls-files --others -- $(DIST_DIR))"; test -z "$$untracked" || { echo "$$untracked"; echo "$(DIST_DIR) has build output that is not tracked (untracked or ignored): commit the rebuilt bundle and remove any .gitignore rule that matches $(DIST_DIR)"; exit 1; }
	@stray="$$(git ls-files --others --exclude-standard -- . ':(exclude)$(DIST_DIR)')"; test -z "$$stray" || { echo "$$stray"; echo "untracked files outside $(DIST_DIR): _web-build must write only into $(DIST_DIR) (outDir in web/vite.config.ts); commit or remove them before committing the bundle"; exit 1; }

_dev-web:
	cd web && npm run dev
