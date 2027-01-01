# Zentrix Broker Service & Simulator

Zentrix Broker Ingestion Service & Partner Simulator for the Zentrix Ecosystem.

- **Repository**: https://github.com/zentrix-app/zentrix-broker
- **Live Frontend**: https://broker.zentrix.cash (staging: https://staging-broker.zentrix.cash)

---

## Architecture & Operational Flows

### 1. Component & Edge Proxy Architecture

```mermaid
flowchart TB
    User["Trader / Developer\n(Browser)"] -->|"HTTPS"| CF["Cloudflare Worker\n(frontend/worker.ts)"]
    CF -->|"Static SPA assets"| SPA["Exness WebTrader SPA\n(frontend/)"]
    CF -->|"/sim/*, /my/*, /login, /logout, /statements, /health,\n/oauth/*, /authorize, /token,\n/jwks, /.well-known/*"| Sim["broker-sim (:9100)\nOIDC IdP + Broker Simulator"]
    Sim -->|"Optional BSC Testnet payout\n(SIM_PAYOUT_* env)"| Vault["ZentrixRebateVault\n(BSC Testnet)"]
    Sim -->|"HMAC SHA-256 Webhook Push"| BrokerSvc["broker-svc (:8082)\nIngestion Service"]
    BrokerSvc -->|"Admin/JWT Ingest"| GoBE["zentrix-backend-go\n/api/v1/wallet/trades/*"]
```

*(Note: `frontend/worker.ts` forwards API/OIDC prefixes to `SIM_BACKEND_URL` (set per environment in `wrangler.jsonc`) and attaches `CF-Access-Client-Id` / `CF-Access-Client-Secret` headers when configured.)*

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
  - **Broker Ingestion Service (`backend/cmd/server`)**: Webhook push endpoint (`POST /api/v1/brokers/webhooks/:broker` with HMAC SHA-256 verification), CSV report upload (`POST /api/v1/brokers/reports/csv`), statement upload/pull (`POST /api/v1/brokers/:broker/statements`, `/pull`), and normalization for MT4 / MT5 / cTrader trades & clawbacks. All non-webhook routes require an admin JWT (`RequireAdminToken`).
  - **Broker Simulator API & OIDC IdP (`backend/cmd/broker-sim`)**: Loopback-only simulator for broker accounts, trades, clawbacks, webhooks, daily statements (`GET /statements` with Bearer token for `broker-svc`, `GET /sim/statements` preview for the Chaos UI), and OpenID Connect SSO (`/authorize`, `/token`, `/jwks`; signing key persisted at `SIM_OIDC_KEY_FILE` or `.sim-oidc-key.pem` next to `SIM_STATE_FILE`). Subcommands: `setup`, `serve` (default), `login <client>`.
    - **Customer accounts**: anyone opens an account at `/login`, or during SSO at `/authorize`, with an email address, the 6-digit code sent to it and a name. A new customer gets an MT5 USD account with 10,000,000 virtual USD and may open up to 5. The sign-in lasts 7 days in an HttpOnly cookie, and Zentrix SSO reuses it with one click. Limits per hour: 5 codes per email, 20 per IP, 40 for known and 40 for new emails.
    - **Customer API**: `/my/*` takes that cookie and only reaches the customer's own accounts; another account answers `404`. It never shows rebates or clawbacks, since those reveal what the F0 above him gets. A customer's bot opens an order at most every 10 seconds.
    - **Demo accounts**: `POST /sim/seed` creates four clients with `@example.com` emails, placed as F0, F1 and two F2. Set `SIM_SEED_EMAILS=sim-minh=<email>,sim-lan=<email>` to send their sign-in codes to real inboxes; seeding again only changes the emails listed there and places those of the four who have no tier yet.
    - **Security note**: every `/sim/*` route needs somebody who signed in with an email of `SIM_OPERATOR_EMAILS`, or `Authorization: Bearer $SIM_ADMIN_TOKEN` for scripts; `/ops` offers both. A signed-in customer gets `403`, and with neither variable set the routes answer `503`. Only `SIM_INSECURE_LOGIN=true` with no token leaves them open, for a local machine. `broker-sim` binds to loopback only.
- **Frontend (`frontend/`)**:
  - Exness WebTrader SPA (`https://broker.zentrix.cash` via Cloudflare Workers; `:9101` in dev mode proxying API calls to `http://127.0.0.1:9100`): `/` is the signed-in customer's terminal and Personal Area, `/ops` is the operator console for every client, with rebate payouts and the Chaos Engineering Console.

---

## Quick Start

### Backend

```bash
cd backend

# Build binaries (bin/broker-svc, bin/broker-sim)
make build

# Run unit tests
make test

# Write .sim.env and .sim-seed.sql for local development, with who may open /ops
SIM_OPERATOR_EMAILS=you@example.com make sim-setup

# Run Broker Simulator API & IdP (port 9100)
make run-sim

# Run Standalone Broker Ingestion Service (port 8082)
make run-server

# Build backend Docker image
make docker-build
```

### Operator access and testing the F0/F1/F2 flow

`make sim-setup` (or `go run ./cmd/broker-sim setup -operators a@x.com,b@x.com`) can be run again at any time. It keeps the secrets, the lines it does not manage (`SIM_SEED_EMAILS`, `SIM_PAYOUT_*`...) and a webhook URL you changed; only the old generated default on port `8000` moves to broker-svc on port `8082`. New operator emails replace the ones in the file; without any, those stay. Restart `make run-sim` afterwards. A webhook URL set in the operator console wins over `SIM_WEBHOOK_URL`.

Open `/ops` in one of two ways:

- **Operator email:** sign in with an email of `SIM_OPERATOR_EMAILS`. The code needs `RESEND_API_KEY`; with `SIM_INSECURE_LOGIN=true` and no key it is written to the log instead (local machine only, off by default).
- **Token:** `SIM_ADMIN_TOKEN` from `.sim.env`, which setup generates.

To test the whole flow:

1. Run broker-svc (`make run-server`, port `8082`) and the simulator, then create an F0, an F1 under it and an F2 under that F1 in `/ops`, each with an account.
2. Close trades on their accounts. Zentrix receives them by webhook, or from the daily statement when the webhook was dropped, and books the shares of F0, F1 and F2 as "Chờ đối soát".
3. In the Zentrix admin, a `SUPER_ADMIN` records the payment that came in from the broker on the settlement, then approves it ("Duyệt và giải ngân"). Only then do the shares become "Khả dụng" for F0, F1 and F2.

> **Warning:** do not use the simulator's own "Trả rebate" for this test. It bypasses Zentrix's settlement and pays the whole rebate of a client straight to that client's wallet, without the F0/F1/F2 split.

Webhook delivery of the simulator:

- Clients and accounts that Zentrix has not taken go ahead of the next webhook, in the order clients, accounts, trades.
- A trade whose webhook fails by network error, timeout or `5xx` stays `PENDING` and is sent again after 5 seconds, doubling up to 5 minutes, also after a restart. `4xx` and refused lines become `FAILED` and are sent again only on request.
- A webhook dropped on purpose stays `DROPPED`; the daily statement makes up for it.

### Broker connections (broker-svc)

Deleting test data from `/ops` (also `DELETE /sim/clients/{id}` and `POST /sim/accounts/{number}/reset`):
- Deleting a client removes its accounts, trades and sessions, and in Zentrix its profile, wallet, trades and every commission paid on them. A reset keeps the client and the account number, drops its trades and positions, and restores the opening balance.
- The simulator first calls `POST /api/v1/brokers/webhooks/:broker/purge`, signed like a webhook. If Zentrix refuses or is down, nothing is deleted on either side.
- Only brokers in `BROKER_TEST_CODES` can purge. It is empty by default; the compose files and `broker-sim setup` set it to `sim`. Never add a real broker.
- Refused with a code: `HAS_DOWNLINE`, `EARNED_FROM_OTHERS`, `ALREADY_RELEASED`, `HAS_WITHDRAWAL`, `HAS_PAYOUT`, `STILL_PROCESSING` (retry shortly).

broker-svc serves the brokers listed in env (`BROKER_WEBHOOK_SECRETS`, `BROKER_STATEMENT_SOURCES`) plus those an admin adds in the UI, stored in the shared `broker_connections` table (monolith migration `000006`). Changes apply within `BROKER_CONNECTIONS_REFRESH`, without a restart.

| Variable | Meaning |
|---|---|
| `DATA_ENCRYPTION_KEY` | Base64 32-byte key, **the same value as auth-svc**. Missing: brokers whose database row holds secrets are disabled, while tenant status and `enabled` still apply. Malformed: the service refuses to start |
| `AUTH_JWT_PUBLIC_KEY_FILE` | Public key of auth-svc, checks admin tokens. Both compose files mount it from `/opt/zentrix-backend-go/<production or staging>/.keys`, so each service trusts only its own environment. After a key change, recreate `broker-svc` |
| `BROKER_CONNECTIONS_REFRESH` | How often the table is re-read, `1s` to `10m` (default `30s`) |
| `APP_ENV` | Only an explicit `local` or `development` lets statement URLs from the database use `http` and loopback. The compose files pin `production` and `staging` |

- **The whole database row wins over env** for the same tenant code or tenant id; missing fields are not filled from env. If an env broker gets a row without a webhook secret, its webhooks are refused until a secret is generated in the UI.
- **Stopped brokers:** `enabled = false`, or a tenant that is not `ACTIVE`, refuses webhooks (`401`) and pulls (`409` for a manual pull) even when env lists the broker. Admin statement and CSV uploads still work. This works without `DATA_ENCRYPTION_KEY`.
- **Bad rows:** a secret or token that cannot be decrypted stops that broker only, with an error log. It never falls back to the env secret.
- **Secret rotation** is an immediate switch with no overlap: once an instance refreshes, requests signed with the old secret get `401`. A request already being verified finishes with the secret it started with. The broker must resend refused events; trades are also recovered by the daily statement.
- **Database outage:** the last good settings stay in use. If the table cannot be read at startup for any reason other than not existing yet, the service does not start.
- **Statement URLs from the database** must be `https` and reach public addresses only, checked on every connection and redirect, without a proxy, within 2 minutes and 64 MB. URLs from env may reach any address (`http` only for localhost).
- **All statement URLs** need an ASCII host (write international domains in punycode, `xn--...`) and no credentials or fragment; otherwise pulls of that broker are off and an error is logged. A redirect to another scheme, host or port is refused, so the token never leaves the configured origin.
- **Scheduled pulls** follow the `statement_auto_pull` flag (global off wins, then the tenant override). Manual pulls ignore it.
- **Admin endpoints** read the admin's live status, revoked sessions and tenant scope on every request (`403` outside the scope). Uploads (statement, CSV) and pulls write an `admin_audit_logs` row, including every account they bound to a client.
- **Who may do what** (role and scope come from the database, not the token; TENANT is the broker's own account):

  | Route | SUPER_ADMIN | OPERATOR with access to the tenant | TENANT, own tenants |
  |---|---|---|---|
  | `POST /brokers/reports/csv` | yes | no (`403`) | no (`403`) |
  | `POST /brokers/:broker/statements` (upload) | yes | no (`403`) | no (`403`) |
  | `POST /brokers/:broker/statements/pull` | yes | yes | no (`403`) |
  | `GET /brokers/statements/schedule` | yes | yes | yes |
  | `POST /brokers/ingest-failures/:id/retry` | yes | yes | no (`403`) |
  | `POST`, `GET /brokers/:broker/submissions` | yes | yes | yes |
  | `POST /brokers/submissions/:id/approve`, `/reject` | yes | no (`403`) | no (`403`) |

  Uploaded content credits member balances, so only a super admin may supply it. A pull accepts only a broker code and a date; its content comes from the source set in env or, by a super admin, in the broker connection.
- **Submissions:** a statement handed in through `/submissions` only waits. Approval processes it as an upload, once; rejection lets the broker submit that date again. A date has at most one pending submission, a tenant at most 10, and the date may be at most 90 days old.
- **Refused lines are kept** in `ingest_failures` with their full content, for statements and webhooks (CSV uploads only report them in the response). Sending the same line again closes the row once it is accepted; an admin can also retry it as stored. A row an admin ignored stays closed while the broker resends identical data.
- **A `PARTIAL` day is pulled again** once per UTC day while it is within the last 7 days; a day whose statement was `PROCESSED` after the day ended (UTC) never is. One received earlier may miss lines, so it is pulled again after the day.
- **`broker_statements.error`** holds validation messages or a fixed text; database and network causes are only logged, without the statement URL.
- **Statements and CSV files are all or nothing:** clients, accounts, events, the statement record and the audit row commit in one transaction. If it fails, only a `FAILED` statement row is kept. `statement_date` must be between 2000-01-01 and tomorrow (UTC).
- **Rebate tree (F0/F1/F2):** it comes only from `tier`, `parent_client_id` and `tier_since` of the client lines. broker-svc stores a real change in `broker_clients` as pending and sends one `broker.tree-events` message per webhook or statement; wallet-svc applies it. The client lines of a webhook commit before its trades. A line ranks by its report time or its explicit `tier_since`, whichever is later, and never overwrites a higher ranked one.
- **Lock order** for anything that writes several rows: `broker_clients` by `client_id`, then `trading_accounts` by `account_number`, then `broker_statement_lines`, then the tenant's `ingest_failures` lock.

**Deploy order: run the monolith's `cmd/migrate` to the end first (migrations `000006` to `000022`), then broker-svc.** Without them, webhooks and scheduled pulls of env brokers keep working, but every admin endpoint answers `503`. No restart is needed once they are applied. Without `000029`, data keeps flowing but refused lines and statement lines are not stored, and retry and submissions answer `503`. Without `000054`, a webhook or statement with a client line that carries `tier` or `name` fails with `503`; other data keeps flowing.

Integration tests need databases migrated by the monolith's `cmd/migrate`:

```bash
BROKER_PG_TEST_DSN=postgres://... BROKER_PG_OLD_TEST_DSN=postgres://... \
  go test -tags pgintegration -race ./...
```

### Rebate Payout on BSC Testnet (Local & Staging Testnet Only)

The operator console can pay a client's unpaid rebate (trades minus clawbacks, in USD) to the client's BSC wallet through the testnet `ZentrixRebateVault`. The user receives the amount minus the vault's `0.2 USDT` fee. The feature is off unless all three required variables are set in `backend/.sim.env` (local) or GitHub Actions secrets synced to the production `.env` on the VPS by `.github/workflows/backend-cicd.yml`. **Use BSC testnet keys only** — `broker-sim` refuses BSC mainnet (`chainId == 56`) at startup. Never configure mainnet keys here.

| Variable | Meaning |
|---|---|
| `SIM_PAYOUT_RPC_URL` | Testnet RPC, e.g. `https://data-seed-prebsc-1-s1.binance.org:8545` (BSC mainnet is refused) |
| `SIM_PAYOUT_VAULT` | Vault address from `zentrix-contract/deployments/bsc-testnet.json` |
| `SIM_PAYOUT_PRIVATE_KEY` | Testnet-only key of a wallet with **only** `RELAYER_ROLE` on that vault and some tBNB for gas; never the admin/deployer key |
| `SIM_PAYOUT_EXPLORER` | Optional, default `https://testnet.bscscan.com` |
| `RESEND_API_KEY` | Resend key that emails the 6-digit sign-in code; without it nobody can sign in or open an account |
| `RESEND_FROM` | Sender, e.g. `Zentrix <no-reply@zentrix.cash>`. The domain must be verified at Resend; the default `onboarding@resend.dev` only reaches the Resend account owner |
| `EMAIL_ADMIN_URL` | Backend address on the same VPS, `http://127.0.0.1:8000`. The public address answers `404` on this API. Sign-in emails then use the text and sender set on the admin Email page and appear in its history. Empty, or backend down: built-in text |
| `EMAIL_SERVICE_TOKEN` | Same value as on the backend, at least 32 characters. Set it together with `EMAIL_ADMIN_URL` or leave both empty |
| `SIM_OPERATOR_EMAILS` | Comma-separated emails that open `/ops` after the usual sign-in code. An operator creates any F0, F1 or F2 and trades for everybody. An operator without a customer account gets one on his first sign-in |
| `SIM_ADMIN_TOKEN` | Opens `/sim/*` and the operator console at `/ops`, at least 32 characters. vault-watchdog uses it too, to read the payout ledger. The VPS deploy stops without it |
| `SIM_INSECURE_LOGIN` | `true` accepts `login_hint` (used by `broker-sim login`) without a code, and writes sign-in codes to the log when `RESEND_API_KEY` is empty. Local machine only |
| `SIM_OIDC_KEY_FILE` | Optional path to persist the OIDC RSA signing key (default: `.sim-oidc-key.pem` next to `SIM_STATE_FILE`) |

### Vault watchdog

`cmd/vault-watchdog` (container `zentrix-vault-watchdog`) reads every vault event and pauses the vault with a `PAUSER_ROLE`-only key when:

- a `PaidOut` has a payout id, recipient or amount that is not in any ledger (`WATCHDOG_LEDGER_URLS`, default broker-sim `GET /sim/payouts`), or
- payouts in the last hour exceed `WATCHDOG_HOURLY_LIMIT` USD (default 300).

While any ledger is unreachable, payouts are not matched and wait for it to return; the hourly limit still pauses the vault.

Role grants, limit changes, admin transfers and treasury withdrawals only alert. Alerts go to the log and, when set, to Telegram.

| Variable | Meaning |
|---|---|
| `WATCHDOG_PAUSER_PRIVATE_KEY` | Key with only `PAUSER_ROLE` and some tBNB; without it the watchdog only alerts |
| `WATCHDOG_RPC_URL` | RPC that serves `eth_getLogs` (default `https://bsc-testnet-rpc.publicnode.com`); `SIM_PAYOUT_RPC_URL` is the fallback |
| `WATCHDOG_VAULT` | Default `SIM_PAYOUT_VAULT` |
| `WATCHDOG_LEDGER_URLS` | Comma-separated URLs returning `{"payouts":[{"payout_id","wallet","gross"}]}`. It **must** include payout-svc once that service pays from this vault: a payout in no ledger pauses the vault |
| `WATCHDOG_LEDGER_TOKENS` | Comma-separated bearer tokens, one per URL in the same order. An empty entry sends no token, except to broker-sim on this machine (`/sim/payouts`), which gets `SIM_ADMIN_TOKEN`; that token is never sent anywhere else. A different number of entries than URLs stops the watchdog at startup. Unset: every entry is empty |
| `WATCHDOG_HOURLY_LIMIT` | Rolling one-hour payout cap in USD |
| `WATCHDOG_TELEGRAM_BOT_TOKEN`, `WATCHDOG_TELEGRAM_CHAT_ID`, `WATCHDOG_TELEGRAM_THREAD_ID` | Optional Telegram alerts |

With payout-svc, set both in the VPS `.env` (CI does not manage them). The token is the backend's `PAYOUT_LEDGER_TOKEN`. The public address answers `404` on this route, so use the local one (staging: port `8001`):

```bash
WATCHDOG_LEDGER_URLS=http://127.0.0.1:9100/sim/payouts,http://127.0.0.1:8000/api/v1/payouts/service/ledger
WATCHDOG_LEDGER_TOKENS=,<PAYOUT_LEDGER_TOKEN>
```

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

| Branch | Environment | Site | VPS folder | Compose file | broker-sim / broker-svc |
|---|---|---|---|---|---|
| `dev` | staging | `staging-broker.zentrix.cash` | `/opt/zentrix-broker/staging` | `docker-compose.staging.yml` | `:9200` / `:8085` |
| `main` | production | `broker.zentrix.cash` | `/opt/zentrix-broker/backend` | `docker-compose.vps.yml` | `:9100` / `:8084` |

- Work goes to `dev` first, then a PR `dev` → `main`.
- **Migration gate:** the deploy stops before changing anything when the database is older than `backend/REQUIRED_MIGRATION`. Raise that number when the code needs a newer migration of `zentrix-backend-go`, and deploy the backend first.
- **Staging first:** the production deploy of `backend/` stops when the same content never ran on staging. In an emergency run the workflow by hand on `main` with `skip_staging_check`.
- **Secrets:** GitHub secrets only go to the production `.env`. The staging `.env` lives on the VPS with its own values.
- **Vaults:** each environment has its own vault, relayer, pauser and `vault-watchdog`. On staging only payout-svc pays, so rebate payouts of the simulator are off there.

---

## Documentation

- [Broker Data Contract v1](backend/docs/broker-data-contract.md)
- Swagger API documentation at `/swagger/index.html` (or `/swagger/broker/index.html`)
