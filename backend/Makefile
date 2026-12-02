.PHONY: all build build-server build-sim sim-setup jwt-keys test lint clean run-server run-sim docker-build help

CGO_ENABLED    ?= 0
GO_BUILD_FLAGS ?= -trimpath -ldflags="-s -w -buildid="

all: build

help:
	@echo "Available commands in zentrix-broker backend:"
	@echo "  make build         - Build all Go binaries (broker-svc, broker-sim)"
	@echo "  make build-server  - Build Ingestion Microservice (bin/broker-svc)"
	@echo "  make build-sim     - Build Broker Simulator API & IdP (bin/broker-sim)"
	@echo "  make sim-setup     - Generate .sim.env and .sim-seed.sql for local dev"
	@echo "  make jwt-keys      - Generate local dev RSA JWT keys in configs/"
	@echo "  make run-sim       - Run Broker Simulator API & IdP on http://localhost:9100"
	@echo "  make run-server    - Run Standalone Ingestion Service on http://localhost:8082"
	@echo "  make test          - Run Go unit tests"
	@echo "  make lint          - Run go vet"
	@echo "  make docker-build  - Build backend Docker image"
	@echo "  make clean         - Clean bin/ artifacts"

bin:
	@mkdir -p bin

build-server: | bin
	@echo "==> Compiling broker-svc..."
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/broker-svc ./cmd/server

build-sim: | bin
	@echo "==> Compiling broker-sim..."
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/broker-sim ./cmd/broker-sim

build: build-server build-sim
	@echo "==> Backend components successfully built!"
	@echo "    - bin/broker-svc (Ingestion Microservice)"
	@echo "    - bin/broker-sim (Broker Simulator API & OIDC IdP)"

sim-setup:
	@go run ./cmd/broker-sim setup

.sim.env:
	@$(MAKE) sim-setup

jwt-keys:
	@if [ ! -f configs/jwt-public.pem ]; then \
		echo "==> Generating dev RSA 2048 JWT keys in configs/..."; \
		openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out configs/jwt-private.pem && \
		openssl rsa -pubout -in configs/jwt-private.pem -out configs/jwt-public.pem 2>/dev/null; \
	fi

test:
	@echo "==> Running Go unit tests..."
	@go test -race ./...

lint:
	@go vet ./...

run-server: .sim.env jwt-keys
	@echo "==> Starting Broker Ingestion Service at http://localhost:8082..."
	@bash -c 'set -a && source .sim.env && set +a && export AUTH_JWT_PUBLIC_KEY_FILE=$${AUTH_JWT_PUBLIC_KEY_FILE:-configs/jwt-public.pem} && exec go run ./cmd/server'

run-sim: .sim.env
	@echo "==> Starting Broker Simulator API at http://localhost:9100..."
	@bash -c 'set -a && source .sim.env && set +a && exec go run ./cmd/broker-sim'

docker-build:
	@echo "==> Building Docker image zentrix-broker-backend:latest..."
	@docker build -t zentrix-broker-backend:latest .

clean:
	@echo "==> Cleaning backend build artifacts..."
	@rm -rf bin/
