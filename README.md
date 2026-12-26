# Zentrix Broker

Broker ingestion service and broker simulator for the Zentrix ecosystem. The Go backend accepts broker webhooks and statements, normalizes trade and clawback data, and forwards it to `zentrix-backend-go`. The simulator provides local broker data and the OIDC provider used by the integration flow. `frontend/` contains the trader-facing SPA and Cloudflare Worker proxy.

## Core flows

- **SSO:** the frontend uses the simulator's OIDC endpoints; the main backend exchanges the authorization code and verifies the simulator's keys.
- **Trade ingestion:** broker webhook or daily statement → `broker-svc` validation/normalization → backend wallet trade or clawback API.
- **Local UI:** the frontend dev server runs on `:9101` and proxies API traffic to the simulator on `:9100`.

See the [broker data contract](backend/docs/broker-data-contract.md) for payloads, authentication, idempotency, and statement behavior.

### Components

```mermaid
flowchart TB
    User["Trader / Developer\n(Browser)"] -->|"HTTPS"| CF["Cloudflare Worker\n(frontend/worker.ts)"]
    CF -->|"Static SPA assets"| SPA["Exness WebTrader SPA\n(frontend/)"]
    CF -->|"/sim/*, /statements, /health,\n/oauth/*, /authorize, /token,\n/jwks, /.well-known/*"| Sim["broker-sim (:9100)\nOIDC IdP + Broker Simulator"]
    Sim -->|"Optional BSC Testnet payout\n(SIM_PAYOUT_* env)"| Vault["ZentrixRebateVault\n(BSC Testnet)"]
    Sim -->|"HMAC SHA-256 Webhook Push"| BrokerSvc["broker-svc (:8082)\nIngestion Service"]
    BrokerSvc -->|"Admin/JWT Ingest"| GoBE["zentrix-backend-go\n/api/v1/wallet/trades/*"]
```

### Broker data contract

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

## Local development

Backend commands (run from `backend/`):

```bash
make sim-setup    # Generate local simulator environment and seed files
make run-sim      # Run simulator and OIDC provider on :9100
make run-server   # Run ingestion service on :8082
make build        # Build broker-svc and broker-sim
make test         # Run Go tests with race detection
make lint         # Run go vet
```

`run-server` and `run-sim` load `backend/.sim.env`; `run-server` also ensures local JWT keys exist. The simulator's `/sim/*` routes require `SIM_ADMIN_TOKEN` unless explicitly configured for insecure local login. Use testnet-only credentials for the optional simulator payout integration.

Frontend commands (run from `frontend/`):

```bash
make install
make dev       # Vite on :9101
make build     # Type-check and build the SPA
make lint      # Type-check
```

## Operations

Read [Broker operations](backend/docs/operations.md) before deploying or changing configuration. It covers broker connections, access rights, testnet payouts and the vault watchdog.

- **Deploy order:** run all of the monolith's `cmd/migrate` migrations before `broker-svc`.
- **Watchdog:** `WATCHDOG_LEDGER_URLS` must include payout-svc once it pays from the vault; a payout in no ledger pauses the vault.

## Integration tests

The ingestion integration tests require test databases migrated by `zentrix-backend-go`'s `cmd/migrate`:

```bash
BROKER_PG_TEST_DSN=postgres://... BROKER_PG_OLD_TEST_DSN=postgres://... \
  go test -tags pgintegration -race ./...
```

Run from `backend/`. Follow the [backend contract and migration guidance](backend/docs/broker-data-contract.md) when changing ingestion behavior.

## References

- [Broker operations](backend/docs/operations.md)
- [Broker data contract v1](backend/docs/broker-data-contract.md)
- [Backend CI/CD workflow](.github/workflows/backend-cicd.yml)
- [Frontend CI/CD workflow](.github/workflows/frontend-cicd.yml)
- [Deployed broker frontend](https://broker.zentrix.cash)
