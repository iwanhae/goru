GO_PACKAGES := ./...
VERSION ?= 1.0
GO_LDFLAGS := -ldflags "-X goru/internal/version.Version=$(VERSION)"
DIST_DIR := internal/server/web/dist
WEB_DIR := web
WEB_INSTALL_STAMP := $(WEB_DIR)/node_modules/.package-lock.json
WEB_DIST_INDEX := $(DIST_DIR)/index.html
WEB_SOURCES := $(shell find $(WEB_DIR)/src -print 2>/dev/null) $(wildcard $(WEB_DIR)/index.html $(WEB_DIR)/package.json $(WEB_DIR)/package-lock.json $(WEB_DIR)/vite.config.ts $(WEB_DIR)/tsconfig.json $(WEB_DIR)/tsconfig.node.json)
REPO_ROOT := $(patsubst %/,%,$(dir $(abspath $(lastword $(MAKEFILE_LIST)))))
ROOT_TARGET := $(if $(MAKECMDGOALS),$(firstword $(MAKECMDGOALS)),build)

ifneq ($(CURDIR),$(REPO_ROOT))
$(info make $(ROOT_TARGET) must run from the repository root: it was started from $(CURDIR), so relative paths and ./... patterns would resolve below it; run 'make -C $(REPO_ROOT) $(ROOT_TARGET)' or cd to $(REPO_ROOT) and rerun 'make $(ROOT_TARGET)')
$(error stopped from a subdirectory)
endif

define GOFMT_CHECK
	@command -v gofmt >/dev/null 2>&1 || { echo "gofmt is not on PATH: it ships with the Go toolchain next to the go binary (add $$(go env GOROOT)/bin to PATH)"; exit 1; }
	@sources="$$(find . -path ./web/node_modules -prune -o -path ./.git -prune -o -name '*.go' -print)" || { echo "find failed to list the Go files; fix the filesystem error reported above"; exit 1; }; \
	test -n "$$sources" || { echo "no Go files found to format"; exit 1; }; \
	unformatted="$$(gofmt -l $$sources)" || { echo "gofmt failed on the sources reported above; fix those parse errors before continuing"; exit 1; }; \
	test -z "$$unformatted" || { echo "gofmt required for (fix: run gofmt -w <file>):"; echo "$$unformatted"; exit 1; }
endef

.PHONY: build run test lint e2e clean _web-build _gofmt-check _web-test _go-test _lint-mod _lint-golangci _lint-gorulint _lint-web-typecheck _lint-web-eslint _lint-web-stylelint _dev-web

$(WEB_INSTALL_STAMP): $(WEB_DIR)/package.json $(WEB_DIR)/package-lock.json
	cd $(WEB_DIR) && npm install
	@touch $@

$(WEB_DIST_INDEX): $(WEB_INSTALL_STAMP) $(WEB_SOURCES)
	cd $(WEB_DIR) && npm run build
	@test -f $@ || { echo "web build did not produce $@"; exit 1; }

_web-build: $(WEB_DIST_INDEX)
	@:

_gofmt-check:
	$(GOFMT_CHECK)

_web-test: $(WEB_INSTALL_STAMP)
	cd $(WEB_DIR) && npm test

_go-test: _web-build
	@packages="$$(go list ./...)" || { echo "go list ./... failed: fix the module error reported above"; exit 1; }; \
	packages="$$(printf '%s\n' "$$packages" | awk 'index($$0, "/web/node_modules/") == 0')" || { echo "failed to filter go list output"; exit 1; }; \
	test -n "$$packages" || { echo "no Go packages remain outside web/node_modules"; exit 1; }; \
	go test -race $$packages

_lint-mod: _web-build
	@go mod tidy -diff || { echo "go.mod/go.sum are not tidy: run go mod tidy and commit the result"; exit 1; }

_lint-golangci: _web-build
	@command -v golangci-lint >/dev/null 2>&1 || { echo "golangci-lint v2 is not on PATH: install it with 'go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest' and add $$(go env GOPATH)/bin to PATH"; exit 1; }
	golangci-lint run --build-tags=e2e $(GO_PACKAGES)

_lint-gorulint:
	go run ./tools/gorulint ./...

_lint-web-typecheck: _web-build
	cd $(WEB_DIR) && npm run typecheck

_lint-web-eslint: $(WEB_INSTALL_STAMP)
	cd $(WEB_DIR) && npm run lint

_lint-web-stylelint: $(WEB_INSTALL_STAMP)
	cd $(WEB_DIR) && npm run lint:css

build: _web-build _gofmt-check
	go build $(GO_LDFLAGS) -o goru .

run: _web-build
	go run $(GO_LDFLAGS) . $(ARGS)

test: _web-test _go-test
	@:

lint: _gofmt-check _lint-gorulint _lint-mod _lint-golangci _lint-web-typecheck _lint-web-eslint _lint-web-stylelint
	@:

e2e: _web-build
	MAKELEVEL= GOFLAGS="-ldflags=-X=goru/internal/version.Version=$(VERSION)" go test -tags=e2e ./e2e/...

clean:
	rm -rf goru gorulint $(DIST_DIR) $(WEB_DIR)/node_modules $(WEB_DIR)/*.tsbuildinfo

_dev-web:
	cd $(WEB_DIR) && npm run dev
