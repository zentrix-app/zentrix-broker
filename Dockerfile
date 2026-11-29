FROM golang:1.24-alpine AS builder

WORKDIR /app

RUN apk add --no-cache git ca-certificates

COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /app/bin/broker-svc ./cmd/server
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /app/bin/broker-sim ./cmd/broker-sim

FROM alpine:3.20

WORKDIR /app

RUN apk add --no-cache ca-certificates tzdata

COPY --from=builder /app/bin/broker-svc /app/broker-svc
COPY --from=builder /app/bin/broker-sim /app/broker-sim
COPY configs/ /app/configs/

EXPOSE 8080 9100

CMD ["/app/broker-svc"]
