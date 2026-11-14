# syntax=docker/dockerfile:1
# Multi-stage build: web panel (Node) -> broker binary with the panel embedded
# (Go, static, no CGO) -> minimal distroless runtime running as non-root.

FROM node:22-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

FROM golang:1.24-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY web/embed.go ./web/embed.go
COPY --from=web /web/dist ./web/dist
ARG VERSION=1.0.0
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X github.com/InKLaR1TY/mqttmon/internal/broker.Version=${VERSION}" -o /out/mqttmon ./cmd/mqttmon \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/mqttbench ./cmd/mqttbench \
 && mkdir -p /out/data

# Benchmark tool image (docker build --target bench).
FROM alpine:3.20 AS bench
COPY --from=build /out/mqttbench /usr/local/bin/mqttbench
ENTRYPOINT ["/usr/local/bin/mqttbench"]

FROM gcr.io/distroless/static-debian12:nonroot AS runtime
LABEL org.opencontainers.image.title="mqttmon" \
      org.opencontainers.image.description="Lightweight MQTT 3.1.1 broker with built-in sensor monitoring panel" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /out/mqttmon /usr/local/bin/mqttmon
COPY --from=build --chown=65532:65532 /out/data /data
ENV MQTTMON_DATA_DIR=/data
VOLUME ["/data"]
EXPOSE 1883 8883 8080
USER 65532:65532
HEALTHCHECK --interval=15s --timeout=5s --start-period=10s --retries=3 CMD ["/usr/local/bin/mqttmon", "healthcheck"]
ENTRYPOINT ["/usr/local/bin/mqttmon"]
