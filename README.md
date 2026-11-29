# Zentrix Broker Service & Simulator

Standalone Broker Ingestion Microservice & Partner Simulator for the Zentrix Ecosystem.

## 🚀 Overview

- **Broker Ingestion Service (`cmd/server`)**:
  - Webhook Push Endpoint (HMAC SHA-256 signature verification).
  - Daily Broker CSV Statement Puller (SFTP / S3 / HTTP).
  - Normalizes MT4 / MT5 / cTrader closed trade & clawback statements.
  - Publishes `contracts.TopicRebateEvents` for the Affiliate & Wallet ledger engines.
- **Broker Simulator (`cmd/broker-sim`)**:
  - CLI & HTTP mock server (:9100) simulating broker partner webhooks and daily statements.
  - Interactive test CLI for simulating trader volumes and statement pushes.

## 🛠️ Quick Start

```bash
# Build all binaries
make build

# Run unit tests
make test

# Run standalone broker service
make run-server

# Run broker simulator
make run-sim
```

## 📜 Documentation

- [Broker Data Contract v1](docs/broker-data-contract.md)
- Swagger API documentation at `/swagger/index.html`
