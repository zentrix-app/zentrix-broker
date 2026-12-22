# Zentrix Broker Service & Simulator

Zentrix Broker Ingestion Service & Partner Simulator for the Zentrix Ecosystem.

- **Repository**: https://github.com/zentrix-app/zentrix-broker
- **Live Frontend**: https://broker.zentrix.cash

---

## Architecture & Operational Flows

### 1. Component & Edge Proxy Architecture

```mermaid
flowchart TB
    User["Trader / Developer\n(Browser)"] -->|"HTTPS"| CF["Cloudflare Worker\n(frontend/worker.ts)"]
    CF -->|"Static SPA assets"| SPA["Exness WebTrader SPA\n(frontend/)"]
    CF -->|"/sim/*, /statements, /health,\n/oauth/*, /authorize, /token,\n/jwks, /.well-known/*"| Sim["broker-sim (:9100)\nOIDC IdP + Broker Simulator"]
    Sim -->|"Optional BSC Testnet payout\n(SIM_PAYOUT_* env)"| Vault["ZentrixRebateVault\n(BSC Testnet)"]
    Sim -->|"HMAC SHA-256 Webhook Push"| BrokerSvc["broker-svc (:8082)\nIngestion Service"]
    BrokerSvc -->|"Admin/JWT Ingest"| GoBE["zentrix-backend-go\n/api/v1/wallet/trades/*"]
```

*(Note: `frontend/worker.ts` forwards API/OIDC prefixes to `SIM_BACKEND_URL` — defaulting to `https://broker-origin.zentrix.cash` — and attaches `CF-Access-Client-Id` / `CF-Access-Client-Secret` headers when configured.)*

### 2. Broker Data Contract v1 Flows

```mermaid
sequenceDiagram
    autonumber
    actor User as Trader
    participant FE as zentrix-frontend
    participant Sim as broker-sim (IdP / Broker)
    participant Svc as broker-svc (Ingestion)
    participant BE as zentrix-backend-go

    rect rgb(240, 248, 255)
        Note over User,BE: Flow A — OIDC Broker SSO (Auth Code + PKCE)
        User->>FE: Sign in with Broker
        FE->>Sim: GET /authorize (PKCE challenge)
        Sim-->>FE: Redirect callback with code
        FE->>BE: /api/v1/auth/sso/callback
        BE->>Sim: POST /token & verify via /jwks
        BE-->>FE: Issue Zentrix RS256 session tokens
    end

    rect rgb(245, 255, 245)
        Note over Sim,BE: Flow B — Signed Webhook Push (Clients / Accounts / Trades)
        Sim->>Svc: POST /api/v1/brokers/webhooks/:broker (HMAC SHA-256)
        Svc->>Svc: VerifyWebhookSignature & normalize payload
        Svc->>BE: Forward normalized rebate events
    end

    rect rgb(255, 250, 240)
        Note over Svc,BE: Flow C — Daily Statement Pull & Clawback Reconciliation
        Svc->>Sim: GET /statements?date=YYYY-MM-DD (Bearer token)
        Sim-->>Svc: Daily CSV statement (trades + clawbacks)
        Svc->>BE: Reconcile trades & clawbacks
    end
```

---

## Structure

- `frontend/`: React + Vite + TypeScript + Tailwind Exness WebTrader Studio SPA + Cloudflare Worker proxy (`worker.ts`, `wrangler.jsonc`, `Makefile`, `Dockerfile`, `nginx.conf`).
- `backend/`: Go services (`cmd/server`, `cmd/broker-sim`), internal domain packages (`internal/http`, `parser`, `repository`, `service`), shared `pkg/`, configs, and Swagger docs (`Makefile`, `Dockerfile`).

---

## Overview

- **Backend (`backend/`)**:
  - **Broker Ingestion Service (`backend/cmd/server`)**: Webhook push endpoint (`POST /api/v1/brokers/webhooks/:broker` with HMAC SHA-256 verification), CSV report upload (`POST /api/v1/brokers/reports/csv`), statement upload/pull (`POST /api/v1/brokers/:broker/statements`, `/pull`), partner listing (`GET /api/v1/brokers/:broker/partners`), and normalization for MT4 / MT5 / cTrader trades & clawbacks. All non-webhook routes require an admin JWT (`RequireAdminToken`).
  - **Broker Simulator API & OIDC IdP (`backend/cmd/broker-sim`)**: Loopback-only simulator for broker accounts, trades, clawbacks, webhooks, daily statements (`GET /statements` with Bearer token for `broker-svc`, `GET /sim/statements` unauthenticated preview for the Chaos UI), and OpenID Connect SSO (`/authorize`, `/token`, `/jwks`; signing key persisted at `SIM_OIDC_KEY_FILE` or `.sim-oidc-key.pem` next to `SIM_STATE_FILE`). Subcommands: `setup`, `serve` (default), `login <client>`.
    - **Security note**: `/sim/*` has no built-in auth and `broker-sim` only binds to loopback; when proxied through `broker-origin.zentrix.cash` (`network_mode: host`), keep Cloudflare Access / Tunnel enabled to restrict access.
- **Frontend (`frontend/`)**:
  - Exness WebTrader SPA (`https://broker.zentrix.cash` via Cloudflare Workers; `:9101` in dev mode proxying API calls to `http://127.0.0.1:9100`), Personal Area, and Chaos Engineering Console.

---

## Quick Start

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

### Rebate Payout on BSC Testnet (Local & Staging Testnet Only)

The terminal can pay a client's unpaid rebate (trades minus clawbacks, in USD) to the client's BSC wallet through the testnet `ZentrixRebateVault`. The user receives the amount minus the vault's `0.2 USDT` fee. The feature is off unless all three required variables are set in `backend/.sim.env` (local) or GitHub Actions secrets synced to the staging VPS `.env` by `.github/workflows/backend-cicd.yml`. **Use BSC testnet keys only** — `broker-sim` refuses BSC mainnet (`chainId == 56`) at startup. Never configure mainnet keys here.

| Variable | Meaning |
|---|---|
| `SIM_PAYOUT_RPC_URL` | Testnet RPC, e.g. `https://data-seed-prebsc-1-s1.binance.org:8545` (BSC mainnet is refused) |
| `SIM_PAYOUT_VAULT` | Vault address from `zentrix-contract/deployments/bsc-testnet.json` |
| `SIM_PAYOUT_PRIVATE_KEY` | Testnet-only key of a wallet with **only** `RELAYER_ROLE` on that vault and some tBNB for gas; never the admin/deployer key |
| `SIM_PAYOUT_EXPLORER` | Optional, default `https://testnet.bscscan.com` |
| `SIM_OIDC_KEY_FILE` | Optional path to persist the OIDC RSA signing key (default: `.sim-oidc-key.pem` next to `SIM_STATE_FILE`) |

### Vault watchdog

`cmd/vault-watchdog` (container `zentrix-vault-watchdog`) reads every vault event and pauses the vault with a `PAUSER_ROLE`-only key when:

- a `PaidOut` has a payout id, recipient or amount that is not in any ledger (`WATCHDOG_LEDGER_URLS`, default broker-sim `GET /sim/payouts`), or
- payouts in the last hour exceed `WATCHDOG_HOURLY_LIMIT` USD (default 300).

Role grants, limit changes, admin transfers and treasury withdrawals only alert. Alerts go to the log and, when set, to Telegram.

| Variable | Meaning |
|---|---|
| `WATCHDOG_PAUSER_PRIVATE_KEY` | Key with only `PAUSER_ROLE` and some tBNB; without it the watchdog only alerts |
| `WATCHDOG_RPC_URL` | RPC that serves `eth_getLogs` (default `https://bsc-testnet-rpc.publicnode.com`); `SIM_PAYOUT_RPC_URL` is the fallback |
| `WATCHDOG_VAULT` | Default `SIM_PAYOUT_VAULT` |
| `WATCHDOG_LEDGER_URLS` | Comma-separated URLs returning `{"payouts":[{"payout_id","wallet","gross"}]}`; add payout-svc here once it pays from the vault |
| `WATCHDOG_HOURLY_LIMIT` | Rolling one-hour payout cap in USD |
| `WATCHDOG_TELEGRAM_BOT_TOKEN`, `WATCHDOG_TELEGRAM_CHAT_ID`, `WATCHDOG_TELEGRAM_THREAD_ID` | Optional Telegram alerts |

Only the vault admin can `unpause()`.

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

---

## CI/CD Workflows

- `.github/workflows/backend-cicd.yml`: Backend build, test, and deployment pipeline.
- `.github/workflows/frontend-cicd.yml`: Frontend build and Cloudflare Workers deployment pipeline.

---

## Documentation

- [Broker Data Contract v1](backend/docs/broker-data-contract.md)
- Swagger API documentation at `/swagger/index.html` (or `/swagger/broker/index.html`)
