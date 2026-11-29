.PHONY: all build build-server build-sim test lint clean run-server run-sim

CGO_ENABLED    ?= 0
GO_BUILD_FLAGS ?= -trimpath -ldflags="-s -w -buildid="

all: build

bin:
	@mkdir -p bin

build-server: | bin
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/broker-svc ./cmd/server

build-sim: | bin
	@CGO_ENABLED=$(CGO_ENABLED) go build $(GO_BUILD_FLAGS) -o bin/broker-sim ./cmd/broker-sim

build: build-server build-sim
	@echo "==> Binaries built in bin/ (broker-svc, broker-sim)"

test:
	@go test -race ./...

lint:
	@go vet ./...

run-server:
	@go run ./cmd/server

run-sim:
	@go run ./cmd/broker-sim

clean:
	@rm -rf bin/
