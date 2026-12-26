GO_PACKAGES := . ./internal/... ./tools/...
GO_SOURCE_DIRS := main.go internal tools e2e
DIST_DIR := internal/server/web/dist

.PHONY: build run test lint dist-check web-build dev-web

web-build:
	cd web && npm run build

build: web-build
	go build -o goru .

run: web-build
	go run . $(ARGS)

test: web-build
	cd web && npm test
	go test -race $(GO_PACKAGES)

lint:
	@command -v golangci-lint >/dev/null 2>&1 || { echo "golangci-lint v2 is not on PATH: install it with 'go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest' and add $$(go env GOPATH)/bin to PATH"; exit 1; }
	@unformatted="$$(gofmt -l $(GO_SOURCE_DIRS))"; test -z "$$unformatted" || { echo "gofmt required for (fix: run gofmt -w <file>):"; echo "$$unformatted"; exit 1; }
	go mod tidy -diff
	golangci-lint run --build-tags=e2e $(GO_PACKAGES) ./e2e/...
	go run ./tools/gorulint ./...
	cd web && npm run typecheck && npm run lint && npm run lint:css

dist-check: web-build
	@git diff --exit-code --stat -- $(DIST_DIR) || { echo "$(DIST_DIR) is stale: run make web-build and commit the rebuilt bundle"; exit 1; }
	@test -z "$$(git ls-files --others --exclude-standard -- $(DIST_DIR))" || { echo "$(DIST_DIR) has untracked build output: commit the rebuilt bundle"; exit 1; }

dev-web:
	cd web && npm run dev
