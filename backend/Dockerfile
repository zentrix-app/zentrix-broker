# syntax=docker/dockerfile:1.7

# Stage 1: Build Go Services (broker-svc, broker-sim, vault-watchdog)
FROM golang:1.27.5-alpine AS go-builder

WORKDIR /app
RUN apk add --no-cache git ca-certificates

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download

COPY . .

RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -buildid=" -o /app/bin/broker-svc ./cmd/server && \
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -buildid=" -o /app/bin/broker-sim ./cmd/broker-sim && \
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -buildid=" -o /app/bin/vault-watchdog ./cmd/vault-watchdog

# Stage 2: Minimal Non-Root Runtime Container
FROM alpine:3.21

WORKDIR /app
RUN apk add --no-cache ca-certificates tzdata wget && \
    addgroup -g 1000 -S appgroup && adduser -u 1000 -D -S -G appgroup appuser && \
    mkdir -p /app/data && chown -R appuser:appgroup /app

COPY --from=go-builder /app/bin/broker-svc /app/broker-svc
COPY --from=go-builder /app/bin/broker-sim /app/broker-sim
COPY --from=go-builder /app/bin/vault-watchdog /app/vault-watchdog
COPY --chown=appuser:appgroup configs/ /app/configs/

USER appuser

EXPOSE 8082 9100

CMD ["/app/broker-svc"]
