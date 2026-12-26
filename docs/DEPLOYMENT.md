# Deployment & Operations Guide

> **Safety reminder:** Never put real API keys in git commits, screenshots, or documentation. Supply upstream API keys via environment variables or Docker secrets.

---

## 1. Local Development (Docker Desktop Linux Containers)

Run from the repository root.

### Start the dev stack (with mock Strata & Basalt on port `18030`)

```bash
docker compose -f docker-compose.dev.yml up --build -d
```

- Dashboard UI: `http://localhost:18030` (dev bootstrap login: `admin` / `dev-change-me-123`)
- OpenAI API base: `http://localhost:18030/v1` (dev seed key: `rlm-dev-local-test-key-0001`)
- Health check: `http://localhost:18030/health/ready`

### Run automated Go tests inside Docker (no local Go install required)

```bash
docker build --target go-builder -t routellm:builder .
docker run --rm routellm:builder go test -v ./...
```

### Quick PowerShell API test against the dev stack (mock upstreams)

```powershell
$headers = @{ Authorization = "Bearer rlm-dev-local-test-key-0001" }
Invoke-RestMethod -Uri "http://localhost:18030/v1/models" -Headers $headers | ConvertTo-Json -Depth 4

$body = @{
  model = "LLM:thinking-tools"
  messages = @(@{ role = "user"; content = "Hello from PowerShell!" })
  max_completion_tokens = 600
} | ConvertTo-Json -Depth 5
Invoke-RestMethod -Method Post -Uri "http://localhost:18030/v1/chat/completions" -Headers $headers -ContentType "application/json" -Body $body | ConvertTo-Json -Depth 6
```

### Stop the dev stack

```bash
docker compose -f docker-compose.dev.yml down
# Add -v only if you want to wipe the named SQLite dev volume:
# docker compose -f docker-compose.dev.yml down -v
```

### Build & export a `linux/amd64` Docker image archive

```bash
docker build --platform linux/amd64 --target runtime -t routellm:latest .
docker save -o routellm-amd64.tar routellm:latest
```

---

## 2. Production Deployment (Docker Compose)

### Create a local SSD data directory (avoid SMB/NFS for active SQLite)

```bash
mkdir -p ./data/backups
chown -R 1000:1000 ./data
```

### Option A: Load a pre-built tarball

```bash
docker load -i /path/to/routellm-amd64.tar
docker images routellm
```

### Option B: Build and start with Docker Compose

Use the example [docker-compose.yml](../docker-compose.yml) from this repository:

```bash
docker compose up -d
```

1. Open `http://<server-ip>:18030`, complete first-run admin setup, configure upstream endpoints/API keys in the dashboard UI, and create apps/keys.
2. (Optional) If you prefer `env:VAR_NAME` secret references instead of storing upstream API keys encrypted in the database, pass those variables via a `.env` file or your orchestrator's secrets panel.

### Smoke test

```bash
curl -fsS http://127.0.0.1:18030/health/ready
curl -fsS -H "Authorization: Bearer <YOUR_APP_KEY>" http://127.0.0.1:18030/v1/models
```

### Online SQLite Backup

```bash
docker exec routellm /usr/local/bin/routellm backup --data-dir /data
ls -lh ./data/backups/
```

---

## 3. Cutover & Rollback Checklist

1. Confirm all clients (`Open WebUI`, `Home Assistant`, `n8n`, etc.) pass tests against `http://<server-ip>:18030/v1`.
2. Switch one client at a time to `:18030/v1` (or update your reverse proxy after verifying streaming SSE).
3. Keep your previous gateway stopped (not deleted) during the observation window.
4. **Rollback:** point clients / reverse proxy back to the previous gateway port. routeLLM keeps all state isolated inside `/data`.

## 4. Optional GPU Telemetry

`ROUTELLM_TELEMETRY_MODE` defaults to `disabled`. Supported modes:

- `disabled` — no host GPU polling.
- `local` — polls local GPUs directly inside the container (requires GPU passthrough, e.g. `gpus: all` or `/dev/dri`).
- `http` — points `telemetry.agent_url` to an authenticated read-only telemetry endpoint returning JSON:
  ```json
  { "uuid": "GPU-...", "free_vram_mib": 15800, "total_vram_mib": 16384, "model_loaded": false, "observed_at": "2026-12-18T18:00:00Z" }
  ```
- `mock` — synthetic data for automated tests and the route simulator.

You can also deploy the same image with `HELPER=true` on remote GPU hosts and register them under **Settings → Helper Nodes**.
