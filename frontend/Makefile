.PHONY: all install dev build preview lint clean docker-build help

PACKAGE_MANAGER ?= $(shell which bun 2>/dev/null || which pnpm 2>/dev/null || which npm 2>/dev/null)

all: build

help:
	@echo "Available commands in zentrix-broker frontend:"
	@echo "  make install       - Install frontend dependencies"
	@echo "  make dev           - Run Vite dev server (:9101)"
	@echo "  make build         - Type-check and build SPA into dist/"
	@echo "  make preview       - Preview production build locally"
	@echo "  make lint          - Run TypeScript type-check"
	@echo "  make docker-build  - Build frontend Docker image"
	@echo "  make clean         - Clean dist/ and tsbuildinfo"

install:
	@($(PACKAGE_MANAGER) install || bun install || npm install)

dev:
	@echo "==> Starting Exness WebTrader UI dev server (:9101)..."
	@($(PACKAGE_MANAGER) run dev || bun run dev || npm run dev)

build:
	@echo "==> Building Exness WebTrader UI..."
	@($(PACKAGE_MANAGER) run build || bun run build || npm run build)

preview: build
	@($(PACKAGE_MANAGER) run preview || bun run preview || npm run preview)

lint:
	@($(PACKAGE_MANAGER) x tsc -b || bunx tsc -b || npx tsc -b)

docker-build:
	@echo "==> Building Docker image zentrix-broker-frontend:latest..."
	@docker build -t zentrix-broker-frontend:latest .

clean:
	@echo "==> Cleaning frontend build artifacts..."
	@rm -rf dist/ tsconfig.tsbuildinfo
