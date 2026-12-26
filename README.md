<h1 align="left"><img src="docs/logo.svg" alt="routeLLM logo" width="32" height="32" align="absmiddle" />&nbsp;routeLLM</h1>

A lightweight, self-hosted, single-binary LLM gateway for local GPU inference backends. Built in Go with an embedded TypeScript dashboard and pure-Go SQLite (`modernc.org/sqlite`) — no Postgres, Redis, or Docker socket required.

Are you trying to keep up with all these new open models but are extremely annoyed to update every one of your services to the new model name and new parameters? routeLLM hopes to make that a thing of the past! Just setup virtual models in routeLLM, point your service to that, and never have to update the model name again! When a fresh, sexy model comes out, here's all you have to do:
- Set it up in your inference engine (Strata, Basalt, llamacpp, etc)
- Add that endpoint to routeLLM, if it isn't already added
- Add the new model
- Create a profile with current aliases for backup (optional), multi-select the aliases you want to change to the new model, and select the new model.
- Save as new profile and you are done! Your services will still request the virtual model and routeLLM will automatically route to the new alias and models. Optionally, update the parameters (temp, top p, etc) for each alias based on model recommendations.

Other services were too heavy (LiteLLM used about 800mb of system memory with the exact same setup), were too oriented towards enterprise, and didn't include all the data and stats I wanted. routeLLM uses around 20-50mb of system memory (10mb for helpers) and its fast!

## Key Features

- **OpenAI & Anthropic Compatible Proxy** — Serves `/v1/chat/completions`, `/v1/models`, `/v1/messages`, `/v1/embeddings`, `/v1/rerank`, `/rerank`, `/v1/decisions`, and `/v1/systemone`. Includes native llama.cpp (`/props`, `/embeddings`) and TEI (`/info`) shims.
- **Smart GPU Routing & Failover** — Virtual models route across primary and overflow backends with automatic failover, bounded FIFO/weighted queues, and per-group circuit breakers so one failing backend never blocks another.
- **Tiered Rule Engine & Simulator** — `When / And if / Then do` automations (app, model, time, days of week, group load) with priority ordering and an interactive route simulator.
- **Per-Alias Parameters & ESP Support** — Configure temperature, `top_p`, `top_k`, `min_p`, `presence_penalty`, `repetition_penalty`, reasoning effort/budget, and arbitrary nested JSON overrides (including Strata Experimental Speed Projection) with a live editable JSON preview.
- **Apps, Keys & Rate Limits** — Scoped API keys hashed with a keyed digest and encrypted at rest (`AES-256-GCM`) for admin reveal, with per-app allowed models, optional expiry, RPM/TPM/daily token limits, and live search.
- **System & Multi-Host GPU Telemetry** — Live host CPU, memory, load average, uptime, and NVIDIA/Intel/AMD GPU metrics (load, temp, power, clocks, VRAM, PCIe link speed). Deploy the same image with `HELPER=true` on remote machines to merge their CPU, RAM, and GPUs into the main dashboard. Tested with Nvidia, metrics from AMD and Intel remain untested.
- **Electricity Cost & Time-of-Use (TOU) Tracking** — Track kWh and estimated electricity costs across flat or TOU utility schedules with per-GPU selection and cost breakdowns compared against per-model API savings.
- **Dashboard & Analytics** — Overview, System, Statistics (tokens, requests, latency percentiles, cost savings), Requests (filtering, pagination, column picker, CSV export), Endpoints, Aliases & Virtual Models, Rule Engine, Settings, and Audit Log.
- **Built-in MCP Server** — Exposes a Streamable HTTP MCP endpoint (`/mcp`) so AI agents can query usage/health, manage helper nodes, inspect/update config safely, and test notifications.
- **Health Checks, Alerts & Auth** — Scheduled per-endpoint health checks, alert notifications (Discord, ntfy, Gotify, Apprise, Matrix), Prometheus `/metrics`, and local login or OIDC/Authelia SSO.
- **Simple Deployment & Backups** — Multi-stage `linux/amd64` Docker image (~20 MB), atomic config snapshots with optimistic locking, and online SQLite backups (`VACUUM INTO`).

## Quick Start

```bash
docker build --platform linux/amd64 --target runtime -t routellm:latest .
docker compose up -d
```

See [docker-compose.yml](./docker-compose.yml) for the example Compose stack and [docs/DEPLOYMENT.md](./docs/DEPLOYMENT.md) for development, production deployment, backups, and rollback instructions.

### Helper Mode (Remote GPU Hosts)

Run the same container image on any remote Linux GPU server with `HELPER=true` and GPU passthrough (`--gpus all`). It exposes only a minimal setup page (URL, port, API key generator) and authenticated telemetry at `/helper/telemetry`, which you add under **Settings → Helper Nodes** on your main instance.

## Documentation

- [docs/ARCHITECTURE.md](./docs/ARCHITECTURE.md) — architecture, schema, and concurrency design
- [docs/DEPLOYMENT.md](./docs/DEPLOYMENT.md) — Docker deployment, backups, and rollback
- [docs/REVERSE_PROXY.md](./docs/REVERSE_PROXY.md) — Nginx and Caddy examples
- [docs/MIGRATION_MAP.md](./docs/MIGRATION_MAP.md) — LiteLLM alias and parameter mapping

## Core Concepts

routeLLM uses five building blocks to route requests cleanly across your local GPUs:

| Concept | What It Does | Example |
|---|---|---|
| **Concurrency Groups** | Defines shared slot capacity, queue limits, queue policy (`fifo` or `weighted`), and an isolated circuit breaker per GPU or backend. Prevents overloading a single GPU while keeping unrelated backends unaffected if one goes down. | `rtx3090` (capacity `1`, queue `32`, fail threshold `3`), `rtx5060ti` (capacity `2`), `embed` (capacity `1`), `rerank` (capacity `1`) |
| **Endpoints** | A running inference server URL and type (`OpenAI Compatible`, `Embedding`, `Rerank`, or `Passthrough`), linked to a concurrency group. Stores optional API keys encrypted in SQLite and supports scheduled health checks. | `Strata (RTX 3090)` → `http://192.168.1.10:18020/v1` (group `rtx3090`), `Basalt (RTX 5060 Ti)` → `http://192.168.1.10:18028/v1` (group `rtx5060ti`) |
| **Models** | The actual upstream model served by an endpoint, along with its context window, max output tokens, capabilities (`text`, `vision`, `tools`, `reasoning`, `structured`), and optional `$/1M` pricing for API savings tracking. | `strata` → `nemochonk-ultra` (`262,144` ctx, vision + tools), `basalt` → `qwen4-35b-a3b` (`262,144` ctx), `embedding` → `embeddinggemma2` (`8,192` ctx) |
| **Aliases** | A named, pinned configuration that binds a public name to a specific Model plus default sampling and reasoning parameters (`temperature`, `top_p`, `top_k`, `min_p`, `reasoning_effort`, `reasoning_budget_tokens`, and custom JSON overrides). | `3090:thinking-tools` → model `strata` (`t=0.6`, `effort=low`, `budget=2048`), `5060ti:vision` → model `basalt` (`t=0.2`, `effort=none`) |
| **Virtual Models** | A single public model name that routes across an ordered list of candidate Aliases (primary → overflow) with automatic failover on busy slots, circuit open, `404`, `429`, or `5xx`. | `LLM:thinking-tools` → `3090:thinking-tools → 5060ti:thinking-tools`, `LLM:vision` → `3090:vision → 5060ti:vision` |

**How a request flows:**
`Client requests LLM:vision` → **Virtual Model** tries **Alias** `3090:vision` → **Model** `strata` → **Endpoint** `http://...:18020/v1` (guarded by **Concurrency Group** `rtx3090`). If `rtx3090` is busy, circuit-open, or returns `404`/`5xx`, it automatically fails over to `5060ti:vision`.

## Screenshots

### Overview
Live gateway snapshot featuring a copyable `/v1` endpoint bar, 24h median decode/prefill sparklines, active slot grid, per-GPU load/temp/power/VRAM bars (including remote helper nodes), host & helper CPU/RAM cards, concurrency group status, and a customizable recent requests table.

<img width="1262" height="1271" alt="image" src="https://github.com/user-attachments/assets/8ddb5179-342b-498d-8c94-09799821e9b4" />

### System & GPU Telemetry
Historical CPU, memory, and total GPU power charts with date-range selectors, detailed per-GPU cards (load, power, clocks, VRAM, PCIe link speed, UUID/bus), remote helper CPU/RAM & GPU monitoring, and a 24h electricity cost breakdown sorted by GPU and Time-of-Use (TOU) tariff tier.

<img width="1264" height="1183" alt="image" src="https://github.com/user-attachments/assets/719331c0-b26b-4b00-bb66-e23c1c99d2bb" />


### Statistics & Cost Savings
Token and request time-series graphs, estimated net savings (per-model API savings minus measured electricity cost), usage breakdowns by virtual model, endpoint, application, and real alias/model, plus p50/p95/p99 duration and TTFT latency percentiles.

<img width="1264" height="1267" alt="image" src="https://github.com/user-attachments/assets/5f9efd62-2327-42ce-a289-894c099ff03e" />


### Apps & Keys
Create apps with scoped model allowlists, optional existing API keys, RPM/TPM/daily token limits, and expiry dates. Includes instant search and per-key admin reveal, copy, revoke, and delete controls — all keys are hashed for auth and encrypted at rest.

<p align="center">
  <img width="1100" alt="routeLLM Apps and Keys" src="https://github.com/user-attachments/assets/020adebb-d403-4490-9d41-ba4fe815d088" />
</p>

### Endpoints & Concurrency Groups
Manage isolated concurrency groups (capacity, queue limits, FIFO/weighted policy, circuit breakers), backend endpoints with encrypted keys, live health pills (`Check All Health`), and real models with context windows, token pricing (`$/1M In / Out`), and capability flags.

<p align="center">
  <img width="1100" alt="routeLLM Endpoints and Concurrency Groups" src="https://github.com/user-attachments/assets/9592007a-119d-4394-8488-6357f2499d2b" />
</p>

### Visual of the Request Path
Know exactly why routeLLM routed a request a certain way in a simple visual flow chart (or complicated, full decision JSON)

<img width="701" height="445" alt="image" src="https://github.com/user-attachments/assets/d55a00af-8b90-4dac-9324-b6bf01051530" />

### Aliases & Virtual Models
Define virtual models with ordered primary → overflow failover chains and pinned aliases mapped directly to `Model: ID (Upstream Model)`, with per-alias sampling defaults, Swift profiles, reasoning budgets, and Strata Experimental Speed Projection (`ESP`) badges. Save Alias profiles so you can quickly go back and forth on different models without having to edit every alias again

<img width="1258" height="1179" alt="image" src="https://github.com/user-attachments/assets/db904b46-86b7-41c7-9852-655520107399" />


### routeLLM AI Chat
Use one of your added models to ask routeLLM questions like "How much money have I saved in the past 20 days?" or "Update all aliases beginning in "Qwen4" with a Max Output Tokens of 32768 tokens" or "Create a rule when there is a vision app request between 5pm and 8pm on Sundays, use the 5060ti group".

<img width="403" height="566" alt="image" src="https://github.com/user-attachments/assets/3a5d5244-e7a7-48fe-83ea-ea3585a23474" />

### Rule Engine & Route Simulator
Test routing behavior before sending traffic with an interactive simulator showing the step-by-step decision flow (`Request → Rules Matched → Routed To → Upstream`). Build priority-tiered `When / And if / Then do` automations inline with day-of-week chips and custom routing actions.

<img width="1261" height="1228" alt="image" src="https://github.com/user-attachments/assets/52236fdb-d47b-4a6d-8534-9e1a89c3a715" />

### Backups!
Semi-robust backup system to fully backup routeLLM database and config on your schedule. Any config updates that routeLLM AI creates will create a backup point prior to making changes.

<img width="1230" height="244" alt="image" src="https://github.com/user-attachments/assets/19c3e4c7-39a4-4dec-b6e2-f6f71987089e" />

## License

MIT
