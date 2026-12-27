GO_PACKAGES := ./...
DIST_DIR := internal/server/web/dist
WEB_DIR := web
WEB_INSTALL_STAMP := $(WEB_DIR)/node_modules/.package-lock.json
WEB_DIST_INDEX := $(DIST_DIR)/index.html
WEB_SOURCES := $(shell find $(WEB_DIR)/src -print 2>/dev/null) $(wildcard $(WEB_DIR)/index.html $(WEB_DIR)/package.json $(WEB_DIR)/package-lock.json $(WEB_DIR)/vite.config.ts $(WEB_DIR)/tsconfig.json $(WEB_DIR)/tsconfig.node.json)
REPO_ROOT := $(patsubst %/,%,$(dir $(abspath $(lastword $(MAKEFILE_LIST)))))

define GOFMT_CHECK
	@command -v gofmt >/dev/null 2>&1 || { echo "gofmt is not on PATH: it ships with the Go toolchain next to the go binary (add $$(go env GOROOT)/bin to PATH)"; exit 1; }
	@sources="$$(find . -name '*.go' -not -path './web/node_modules/*' -not -path './.git/*')" || { echo "find failed to list the Go files; fix the filesystem error reported above"; exit 1; }; \
	test -n "$$sources" || { echo "no Go files found to format"; exit 1; }; \
	unformatted="$$(gofmt -l $$sources)" || { echo "gofmt failed on the sources reported above; fix those parse errors before continuing"; exit 1; }; \
	test -z "$$unformatted" || { echo "gofmt required for (fix: run gofmt -w <file>):"; echo "$$unformatted"; exit 1; }
endef

.PHONY: build run test lint e2e clean _web-build _dev-web

$(WEB_INSTALL_STAMP): $(WEB_DIR)/package.json $(WEB_DIR)/package-lock.json
	cd $(WEB_DIR) && npm install
	@touch $@

$(WEB_DIST_INDEX): $(WEB_INSTALL_STAMP) $(WEB_SOURCES)
	cd $(WEB_DIR) && npm run build
	@test -f $@ || { echo "web build did not produce $@"; exit 1; }

_web-build: $(WEB_DIST_INDEX)
	@:

build: _web-build
	$(GOFMT_CHECK)
	go build -o goru .

run: _web-build
	go run . $(ARGS)

test: _web-build
	cd $(WEB_DIR) && npm test
	go test -race $(GO_PACKAGES)

lint:
	@test "$(CURDIR)" = "$(REPO_ROOT)" || { echo "make lint must run from the repository root: it was started from $(CURDIR), so ./... would check only that subtree; run 'make -C $(REPO_ROOT) lint' or cd to $(REPO_ROOT) and rerun 'make lint'"; exit 1; }
	@$(MAKE) --no-print-directory _web-build
	$(GOFMT_CHECK)
	@command -v golangci-lint >/dev/null 2>&1 || { echo "golangci-lint v2 is not on PATH: install it with 'go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest' and add $$(go env GOPATH)/bin to PATH"; exit 1; }
	@go mod tidy -diff || { echo "go.mod/go.sum are not tidy: run go mod tidy and commit the result"; exit 1; }
	golangci-lint run --build-tags=e2e $(GO_PACKAGES)
	go run ./tools/gorulint ./...
	cd $(WEB_DIR) && npm run typecheck && npm run lint && npm run lint:css

e2e: _web-build
	go test -tags=e2e ./e2e/...

clean:
	rm -rf goru gorulint $(DIST_DIR) $(WEB_DIR)/node_modules $(WEB_DIR)/*.tsbuildinfo

_dev-web:
	cd $(WEB_DIR) && npm run dev
