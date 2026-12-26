GO_PACKAGES := . ./internal/... ./tools/...

.PHONY: build run test lint web-build dev-web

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
	go vet $(GO_PACKAGES)
	go vet -tags=e2e ./e2e/...
	golangci-lint run $(GO_PACKAGES)
	golangci-lint run --build-tags=e2e ./e2e/...
	go run ./tools/gorulint ./...
	cd web && npm run typecheck && npm run lint && npm run lint:css

dev-web:
	cd web && npm run dev
