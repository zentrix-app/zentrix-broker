# Zentrix Broker Service & Simulator

Zentrix Broker Ingestion Service & Partner Simulator for the Zentrix Ecosystem.

- **Repository**: https://github.com/zentrix-app/zentrix-broker
- **Live Frontend**: https://broker.zentrix.cash

## 📁 Structure

- `frontend/`: React + Vite + TypeScript + Tailwind Exness WebTrader Studio SPA (with its own `Makefile`, `Dockerfile`, and `nginx.conf`).
- `backend/`: Go services (`cmd/server`, `cmd/broker-sim`), internal domain packages, shared `pkg/`, configs, and API docs (with its own `Makefile` and `Dockerfile`).

## 🚀 Overview

- **Backend (`backend/`)**:
  - **Broker Ingestion Service (`backend/cmd/server`)**: Webhook push endpoint (HMAC SHA-256 verification), daily CSV statement puller (SFTP / S3 / HTTP), normalization for MT4 / MT5 / cTrader trades & clawbacks, and `contracts.TopicRebateEvents` publisher.
  - **Broker Simulator API & OIDC IdP (`backend/cmd/broker-sim`)**: Simulates broker accounts, trades, clawbacks, webhooks, daily statements (`/statements`), and OpenID Connect SSO (`/authorize`, `/token`, `/jwks`).
- **Frontend (`frontend/`)**:
  - Exness WebTrader SPA (`https://broker.zentrix.cash` in production via Cloudflare Workers; `:9101` in dev mode proxying API calls to `http://127.0.0.1:9100`), Personal Area, and Chaos Engineering Console.

## 🛠️ Quick Start

### Backend

```bash
cd backend

# Build binaries (bin/broker-svc, bin/broker-sim)
make build

# Run unit tests
make test

# Run Broker Simulator API & IdP (port 9100)
make run-sim

# Run Standalone Broker Ingestion Service (port 8082)
make run-server

# Build backend Docker image
make docker-build
```

### Frontend

```bash
cd frontend

# Install dependencies
make install

# Run Vite dev server (http://localhost:9101)
make dev

# Type-check & build production SPA into dist/
make build

# Build frontend Docker image (Nginx)
make docker-build
```

## 📜 Documentation

- [Broker Data Contract v1](backend/docs/broker-data-contract.md)
- Swagger API documentation at `/swagger/index.html`
