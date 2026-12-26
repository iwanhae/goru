.PHONY: build run test web-build dev-web

web-build:
	cd web && npm run build

build: web-build
	go build -o goru .

run: web-build
	go run . $(ARGS)

test: web-build
	go test -race ./...

dev-web:
	cd web && npm run dev
