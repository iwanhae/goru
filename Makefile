GO_PACKAGES := . ./internal/... ./tools/...
GO_SOURCE_DIRS := main.go internal tools e2e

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
	@test -z "$$(gofmt -l $(GO_SOURCE_DIRS))" || { echo "gofmt required for:"; gofmt -l $(GO_SOURCE_DIRS); exit 1; }
	go mod tidy -diff
	go vet $(GO_PACKAGES)
	go vet -tags=e2e ./e2e/...
	golangci-lint run $(GO_PACKAGES)
	golangci-lint run --build-tags=e2e ./e2e/...
	go run ./tools/gorulint ./...
	cd web && npm run typecheck && npm run lint && npm run lint:css

dist-check: web-build
	git diff --exit-code --stat -- internal/server/web/dist

dev-web:
	cd web && npm run dev
