.PHONY: all install dev build preview lint clean docker-build help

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
	@bun install

dev:
	@echo "==> Starting Exness WebTrader UI dev server (:9101)..."
	@bun run dev

build:
	@echo "==> Building Exness WebTrader UI..."
	@bun run build

preview: build
	@bun run preview

lint:
	@bunx tsc -b

docker-build:
	@echo "==> Building Docker image zentrix-broker-frontend:latest..."
	@docker build -t zentrix-broker-frontend:latest .

clean:
	@echo "==> Cleaning frontend build artifacts..."
	@rm -rf dist/ tsconfig.tsbuildinfo
