# syntax=docker/dockerfile:1

# --- Stage 1: Build TypeScript frontend ---
FROM --platform=$BUILDPLATFORM node:22-alpine AS web-builder
WORKDIR /src/web
COPY web/package.json web/tsconfig.json web/vite.config.ts web/index.html ./
RUN npm install --no-audit --no-fund
COPY web/src ./src
RUN npm run build

# --- Stage 2: Build pure-Go static linux/amd64 binaries ---
FROM golang:1.23-alpine AS go-builder
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
COPY --from=web-builder /src/internal/ui/dist ./internal/ui/dist
RUN go mod tidy
ARG VERSION=1.13.2
ENV CGO_ENABLED=0 GOOS=linux GOARCH=amd64
RUN go build -trimpath -ldflags="-s -w -X main.Version=${VERSION}" -o /out/routellm ./cmd/routellm
RUN go build -trimpath -ldflags="-s -w" -o /out/mockupstream ./cmd/mockupstream
RUN go build -trimpath -ldflags="-s -w" -o /out/telemetryagent ./cmd/telemetryagent

# --- Stage 3: Minimal non-root runtime image ---
FROM alpine:3.21 AS runtime
RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -u 1000 -g 1000 routellm \
 && mkdir -p /data/backups \
 && chown -R routellm:routellm /data

COPY --from=go-builder /out/routellm /usr/local/bin/routellm

USER 1000:1000
WORKDIR /data
VOLUME ["/data"]
EXPOSE 8080

LABEL org.opencontainers.image.title="routeLLM" \
      org.opencontainers.image.description="Self-hosted OpenAI-compatible LLM gateway with GPU-aware routing and Basalt-inspired dashboard" \
      org.opencontainers.image.version="1.13.2"

HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/health/live || exit 1

ENTRYPOINT ["/usr/local/bin/routellm"]
CMD ["serve", "--data-dir", "/data", "--listen", "0.0.0.0:8080"]

# --- Optional Stage 4: Mock upstream runtime (for dev/tests) ---
FROM alpine:3.21 AS mock
RUN apk add --no-cache ca-certificates && adduser -D -u 1000 mockuser
COPY --from=go-builder /out/mockupstream /usr/local/bin/mockupstream
USER 1000:1000
ENTRYPOINT ["/usr/local/bin/mockupstream"]
