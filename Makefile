.PHONY: all build build-ui dev-ui build-server build-sim test test-ui lint clean run-server run-sim docker-build help

CGO_ENABLED    ?= 0
GO_BUILD_FLAGS ?= -trimpath -ldflags="-s -w -buildid="
PACKAGE_MANAGER ?= $(shell which bun 2>/dev/null || which pnpm 2>/dev/null || which npm 2>/dev/null)

all: build

help:
	@echo "Available commands in zentrix-broker:"
	@echo "  make build         - Build frontend UI and all Go binaries"
	@echo "  make build-ui      - Build Exness WebTrader SPA into web/dist"
	@echo "  make dev-ui        - Run Exness WebTrader Vite dev server (:9101)"
	@echo "  make run-sim       - Run Broker Simulator with Web UI on http://localhost:9100"
	@echo "  make run-server    - Run Standalone Ingestion Service on http://localhost:8082"
	@echo "  make test          - Run Go and UI tests"
	@echo "  make docker-build  - Build multi-stage production Docker image"
	@echo "  make clean         - Clean bin/ and UI build artifacts"

bin:
	@mkdir -p bin

build-ui:
	@echo "==> Building Exness WebTrader UI..."
	@cd ui && ($(PACKAGE_MANAGER) run build || bun run build || npm run build)

dev-ui:
	@echo "==> Starting Exness WebTrader UI dev server..."
	@cd ui && ($(PACKAGE_MANAGER) run dev || bun run dev || npm run dev)

build-server: | bin
	@echo "==> Compiling broker-svc..."
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/broker-svc ./cmd/server

build-sim: build-ui | bin
	@echo "==> Compiling broker-sim (with embedded UI)..."
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/broker-sim ./cmd/broker-sim

build: build-ui build-server build-sim
	@echo "==> All components successfully built!"
	@echo "    - bin/broker-svc (Ingestion Microservice)"
	@echo "    - bin/broker-sim (Simulator with Embedded Exness WebTrader UI)"

test-ui:
	@echo "==> Type-checking UI..."
	@cd ui && ($(PACKAGE_MANAGER) run build || bun run build || npm run build)

test:
	@echo "==> Running Go unit tests..."
	@go test -race ./...

lint:
	@go vet ./...

run-server:
	@go run ./cmd/server

run-sim: build-ui
	@echo "==> Starting Broker Simulator at http://localhost:9100..."
	@go run ./cmd/broker-sim

docker-build:
	@echo "==> Building Docker image zentrix-broker:latest..."
	@docker build -t zentrix-broker:latest .

clean:
	@echo "==> Cleaning build artifacts..."
	@rm -rf bin/
	@rm -rf cmd/broker-sim/web/dist/
