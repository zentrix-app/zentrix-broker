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

### Rebate payout on BSC testnet (local only)

The terminal can pay a client's unpaid rebate (trades minus clawbacks, in USD) to the client's BSC wallet through the testnet `ZentrixRebateVault`. The user receives the amount minus the vault's 0.2 USDT fee. The feature is off unless all three variables are set in `backend/.sim.env`; never put them in the VPS `.env`.

| Variable | Meaning |
|---|---|
| `SIM_PAYOUT_RPC_URL` | Testnet RPC, e.g. `https://data-seed-prebsc-1-s1.binance.org:8545` (BSC mainnet is refused) |
| `SIM_PAYOUT_VAULT` | Vault address from `zentrix-contract/deployments/bsc-testnet.json` |
| `SIM_PAYOUT_PRIVATE_KEY` | Key of a wallet with `RELAYER_ROLE` on that vault and some tBNB for gas |
| `SIM_PAYOUT_EXPLORER` | Optional, default `https://testnet.bscscan.com` |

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
