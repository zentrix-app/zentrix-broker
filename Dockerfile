# Stage 1: Build Frontend UI (Exness Simulator SPA)
FROM oven/bun:1.2-alpine AS ui-builder

WORKDIR /app/ui
COPY ui/package.json ui/bun.lock* ./
RUN bun install --frozen-lockfile || bun install

COPY ui/ ./
RUN bun run build

# Stage 2: Build Go Services (broker-svc, broker-sim with embedded UI)
FROM golang:1.24-alpine AS go-builder

WORKDIR /app
RUN apk add --no-cache git ca-certificates

COPY go.mod go.sum ./
RUN go mod download

COPY . .
# Copy compiled UI from Stage 1 into web/dist
COPY --from=ui-builder /app/cmd/broker-sim/web/dist ./cmd/broker-sim/web/dist

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /app/bin/broker-svc ./cmd/server
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /app/bin/broker-sim ./cmd/broker-sim

# Stage 3: Minimal Runtime Container
FROM alpine:3.20

WORKDIR /app
RUN apk add --no-cache ca-certificates tzdata curl

COPY --from=go-builder /app/bin/broker-svc /app/broker-svc
COPY --from=go-builder /app/bin/broker-sim /app/broker-sim
COPY configs/ /app/configs/

EXPOSE 8082 9100

CMD ["/app/broker-svc"]
