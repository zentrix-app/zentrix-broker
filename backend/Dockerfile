# Stage 1: Build Go Services (broker-svc, broker-sim)
FROM golang:1.24-alpine AS go-builder

WORKDIR /app
RUN apk add --no-cache git ca-certificates

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /app/bin/broker-svc ./cmd/server
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /app/bin/broker-sim ./cmd/broker-sim

# Stage 2: Minimal Runtime Container
FROM alpine:3.20

WORKDIR /app
RUN apk add --no-cache ca-certificates tzdata curl

COPY --from=go-builder /app/bin/broker-svc /app/broker-svc
COPY --from=go-builder /app/bin/broker-sim /app/broker-sim
COPY configs/ /app/configs/

EXPOSE 8082 9100

CMD ["/app/broker-svc"]
