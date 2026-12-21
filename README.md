<h1 align="left"><img src="docs/logo.svg" alt="routeLLM logo" width="32" height="32" align="absmiddle" />&nbsp;routeLLM</h1>

A lightweight, self-hosted, single-binary LLM gateway for local GPU inference backends. Built in Go with an embedded TypeScript dashboard and pure-Go SQLite (`modernc.org/sqlite`) — no Postgres, Redis, or Docker socket required.

## Key Features

- **OpenAI & Anthropic Compatible Proxy** — Serves `/v1/chat/completions`, `/v1/models`, `/v1/messages`, `/v1/embeddings`, `/v1/rerank`, `/rerank`, `/v1/decisions`, and `/v1/systemone`. Includes native llama.cpp (`/props`, `/embeddings`) and TEI (`/info`) shims for Frigate and Hindsight.
- **Smart GPU Routing & Failover** — Virtual models route across primary and overflow backends with automatic failover, bounded FIFO/weighted queues, and per-group circuit breakers so one failing backend never blocks another.
- **Tiered Rule Engine & Simulator** — `When / And if / Then do` automations (app, model, time, days of week, group load) with priority ordering and an interactive route simulator.
- **Per-Alias Parameters & ESP Support** — Configure temperature, `top_p`, `top_k`, `min_p`, `presence_penalty`, `repetition_penalty`, reasoning effort/budget, and arbitrary nested JSON overrides (including Strata Experimental Speed Projection) with a live editable JSON preview.
- **Apps, Keys & Rate Limits** — Scoped API keys hashed with a keyed digest and encrypted at rest (`AES-256-GCM`) for admin reveal, with per-app allowed models, optional expiry, RPM/TPM/daily token limits, and live search.
- **System & Multi-Host GPU Telemetry** — Live host CPU, memory, load average, uptime, and NVIDIA GPU metrics (load, temp, power, clocks, VRAM, PCIe link speed). Deploy the same image with `HELPER=true` on remote machines to merge their CPU, RAM, and GPUs into the main dashboard.
- **Electricity Cost & Time-of-Use (TOU) Tracking** — Track kWh and estimated electricity costs across flat or TOU utility schedules with per-GPU selection and cost breakdowns compared against per-model API savings.
- **Dashboard & Analytics** — Overview, System, Statistics (tokens, requests, latency percentiles, cost savings), Requests (filtering, pagination, column picker, CSV export), Endpoints, Aliases & Virtual Models, Rule Engine, Settings, and Audit Log.
- **Built-in MCP Server** — Exposes a Streamable HTTP MCP endpoint (`/mcp`) so AI agents can query usage/health, manage helper nodes, inspect/update config safely, and test notifications.
- **Health Checks, Alerts & Auth** — Scheduled per-endpoint health checks, alert notifications (Discord, ntfy, Gotify, Apprise, Matrix), Prometheus `/metrics`, and local login or OIDC/Authelia SSO.
- **Simple Deployment & Backups** — Multi-stage `linux/amd64` Docker image (~20 MB), atomic config snapshots with optimistic locking, and online SQLite backups (`VACUUM INTO`).

## Quick Start

```bash
docker build --platform linux/amd64 --target runtime -t routellm:1.7.4 .
```

See [docs/DEPLOYMENT.md](./docs/DEPLOYMENT.md) for Windows PowerShell dev commands and Linux/Unraid Dockhand deployment instructions.

### Helper Mode (Remote GPU Hosts)

Run the same container image on any remote Linux GPU server with `HELPER=true` and GPU passthrough (`--gpus all`). It exposes only a minimal setup page (URL, port, API key generator) and authenticated telemetry at `/helper/telemetry`, which you add under **Settings → Helper Nodes** on your main instance.

## Documentation

- [docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md) — architecture, schema, and concurrency design
- [docs/DEPLOYMENT.md](./docs/DEPLOYMENT.md) — Docker deployment, backups, and rollback
- [docs/REVERSE_PROXY.md](./docs/REVERSE_PROXY.md) — Nginx and Caddy examples
- [docs/MIGRATION_MAP.md](./docs/MIGRATION_MAP.md) — LiteLLM alias and parameter mapping

## Screenshots

<img width="1262" height="1271" alt="image" src="https://github.com/user-attachments/assets/23fb0529-a029-492b-91ab-25a75a796930" />

<img width="1262" height="1104" alt="image" src="https://github.com/user-attachments/assets/0b5bddc4-a130-4e3f-90ac-55379bec46c8" />

<img width="1262" height="1217" alt="image" src="https://github.com/user-attachments/assets/b3da1c5e-ab01-4c6e-9cb9-86b7ff6492b4" />

<img width="1260" height="433" alt="image" src="https://github.com/user-attachments/assets/020adebb-d403-4490-9d41-ba4fe815d088" />

<img width="1262" height="1197" alt="image" src="https://github.com/user-attachments/assets/9592007a-119d-4394-8488-6357f2499d2b" />

<img width="1266" height="950" alt="image" src="https://github.com/user-attachments/assets/b9f3e400-ecdb-439d-9724-39b2a5292be7" />

<img width="1259" height="1038" alt="image" src="https://github.com/user-attachments/assets/8aa53f33-bff7-49de-ae52-0e5a633c5a9d" />








## License

MIT
