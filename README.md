# Zentrix Broker Service & Simulator

Standalone Broker Ingestion Microservice & Partner Simulator for the Zentrix Ecosystem.

## 🚀 Overview

- **Broker Ingestion Service (`cmd/server`)**:
  - Webhook Push Endpoint (HMAC SHA-256 signature verification).
  - Daily Broker CSV Statement Puller (SFTP / S3 / HTTP).
  - Normalizes MT4 / MT5 / cTrader closed trade & clawback statements.
  - Publishes `contracts.TopicRebateEvents` for the Affiliate & Wallet ledger engines.
- **Broker Simulator & Exness WebTrader Studio (`cmd/broker-sim` + `ui/`)**:
  - Embedded Exness WebTrader SPA (:9100) with interactive candlestick charts, Buy/Sell market orders, floating PnL, and live position closing with instant `TRADE_CLOSED` HMAC webhooks.
  - Personal Area simulating MT4/MT5 accounts (Standard USD, Cent USC), leverage, balance, and IB Partner settings.
  - Chaos Engineering Console: drop webhooks test, clawback penalty injector (SCALPING, FRAUD), daily statement preview, and seed presets.
  - OpenID Connect SSO provider (:9100/authorize).

## 🛠️ Quick Start

```bash
# Build both Frontend UI and Go binaries (embedded SPA)
make build

# Run unit tests
make test

# Run broker simulator with WebTrader UI (open http://localhost:9100)
make run-sim

# Run standalone broker ingestion service (port 8082)
make run-server

# Frontend UI hot-reload dev mode (port 9101)
make dev-ui

# Build production multi-stage Docker image
make docker-build
```

## 📜 Documentation

- [Broker Data Contract v1](docs/broker-data-contract.md)
- Swagger API documentation at `/swagger/index.html`
