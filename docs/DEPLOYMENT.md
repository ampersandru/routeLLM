# Deployment & Operations Guide

> **Safety reminder:** Never put real API keys in git commits, screenshots, or documentation. Supply `STRATA_API_KEY` via environment variables / Dockhand secrets.

---

## 1. Windows Development (PowerShell + Docker Desktop Linux Containers)

Run all commands from `h:\vibing\llmrouter`.

### Start the dev stack (with mock Strata & Basalt on port `18030`)

```powershell
docker compose -f docker-compose.dev.yml up --build -d
```

- Dashboard UI: `http://localhost:18030` (dev bootstrap login: `admin` / `dev-change-me-123`)
- OpenAI API base: `http://localhost:18030/v1` (dev seed key: `rlm-dev-local-test-key-0001`)
- Health check: `http://localhost:18030/health/ready`

### Run automated Go tests inside Docker (no local Go install required)

```powershell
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

```powershell
docker compose -f docker-compose.dev.yml down
# Add -v only if you want to wipe the named SQLite dev volume:
# docker compose -f docker-compose.dev.yml down -v
```

### Build & export the `linux/amd64` Docker image for Unraid

```powershell
docker build --platform linux/amd64 --target runtime -t routellm:0.1.0 .
docker save -o routellm-0.1.0-amd64.tar routellm:0.1.0
Get-FileHash routellm-0.1.0-amd64.tar -Algorithm SHA256
```

Transfer `routellm-0.1.0-amd64.tar` to Unraid (e.g. via `scp` or SMB share) before importing.

---

## 2. Unraid / Dockhand Deployment (Bash)

Run on the Unraid host shell via SSH.

### Create local SSD appdata directory (never SMB/NFS for active SQLite!)

```bash
mkdir -p /mnt/user/appdata/routellm/backups
chown -R 1000:1000 /mnt/user/appdata/routellm
```

### Import the `linux/amd64` image

```bash
docker load -i /path/to/routellm-0.1.0-amd64.tar
docker images routellm
```

### Deploy via Dockhand Compose

1. Create a new stack in Dockhand using `docker-compose.yml` from this repository.
2. In Dockhand's Environment / Secrets panel, set:
   - `STRATA_API_KEY=<your-strata-key>`
   - `BASALT_API_KEY=` (leave empty if Basalt requires no key)
3. Deploy the stack. routeLLM listens on port **`18030`**, leaving existing LiteLLM and `router.py` completely untouched.
4. Open `http://<unraid-ip>:18030`, complete first-run admin setup, and create/import app keys.

### Smoke test (explicitly approved direct check only)

```bash
curl -fsS http://127.0.0.1:18030/health/ready
curl -fsS -H "Authorization: Bearer <YOUR_APP_KEY>" http://127.0.0.1:18030/v1/models
```

### Online SQLite Backup

```bash
docker exec routellm /usr/local/bin/routellm backup --data-dir /data
ls -lh /mnt/user/appdata/routellm/backups/
```

---

## 3. Cutover & Rollback Checklist

1. Confirm all apps (`Hermes`, `Open WebUI`, `Home Assistant`, `n8n`, etc.) pass tests against `http://192.168.29.235:18030/v1`.
2. Switch one client at a time from LiteLLM's URL to `:18030/v1` (or update your reverse proxy after verifying streaming SSE).
3. Keep the old LiteLLM container and `T:/litellm/` config stopped (not deleted) during the observation window.
4. **Rollback:** point the client / reverse proxy back to the original LiteLLM port and restart the old LiteLLM container. Zero data loss occurs because routeLLM stores its own DB under `/mnt/user/appdata/routellm`.

## 4. Optional GPU Telemetry (Unraid)

Docker Desktop does not expose the Unraid host GPU's VRAM readings. `ROUTELLM_TELEMETRY_MODE` defaults to `disabled`.

- For **dev testing**: use `ROUTELLM_TELEMETRY_MODE=mock` and adjust mock VRAM/loaded/stale values in the **Simulator** tab.
- For **Unraid production**: point `telemetry.agent_url` (mode `http`) to an authenticated read-only telemetry endpoint returning JSON:
  ```json
  { "uuid": "GPU-...", "free_vram_mib": 15800, "total_vram_mib": 16384, "model_loaded": false, "observed_at": "2026-12-18T18:00:00Z" }
  ```
  When telemetry is `disabled`, unavailable, stale, or below `15360 MiB`, auto-overflow skips unloaded Basalt and queues Strata safely.
