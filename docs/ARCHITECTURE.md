# routeLLM Architecture

## Overview

routeLLM is a single-process Go HTTP gateway (`net/http`) with an embedded compiled TypeScript frontend and a pure-Go SQLite database (`modernc.org/sqlite`) stored at `/data/routellm.db`.

```
Clients (Hermes, Open WebUI, HA LLM Vision, n8n, OpenAI SDKs)
   │  Authorization: Bearer <app-key>
   ▼
routeLLM (0.0.0.0:8080, published as 18030 in dev/parallel)
   ├── /v1/models                 (app-scoped public alias discovery; no slot used)
   ├── /v1/chat/completions       (streaming & non-streaming proxy, vision, tools, reasoning)
   ├── /health/live, /health/ready
   ├── /metrics                   (Prometheus text format; auth required by default)
   ├── /api/v1/*                  (authenticated Admin/Viewer REST API + CSRF)
   └── /*                         (embedded Basalt-inspired TypeScript dashboard SPA)
   │
   ├──► Strata / RTX 3090  (http://192.168.29.235:18020/v1, capacity=1, env:STRATA_API_KEY)
   └──► Basalt / RTX 5060 Ti (http://192.168.29.235:18028/v1, capacity=2, optional key)
```

## Key Invariants

1. **Single replica only**: Concurrency reservations live in-process in `internal/admission`. Multi-replica operation is explicitly unsupported.
2. **Immutable config snapshots**: Every configuration update validates cycles, duplicate public names, missing targets, impossible context limits, and conflicting locks before atomically swapping the active `atomic.Pointer[config.Snapshot]`. In-flight requests retain their original snapshot.
3. **Atomic backend-wide admission**: Slots belong to the physical backend concurrency group (`strata=1`, `basalt=2`) across all aliases, apps, and API paths. Every acquired slot is released exactly once via a `sync.Once` guard on completion, cancel, timeout, upstream error, or shutdown.
4. **Honest telemetry & metrics**:
   - Missing usage tokens are stored as SQL `NULL` (unknown), never `0`.
   - Router-observed TTFT includes queue + connect + prefill; upstream TTFT is recorded separately when observable.
   - Draft acceptance and expert VRAM hit % are nullable per-request fields.
   - Byte-based context heuristics are explicitly labeled `bytes`, never `tokens`.
5. **Advisory GPU VRAM policy**: Optional telemetry source (`disabled`, `mock`, `http`). When Basalt is unloaded/asleep and VRAM is below threshold (`15360 MiB`), unavailable, or stale, auto-overflow skips Basalt and queues Strata.
6. **Durable local SQLite**: WAL mode, `foreign_keys=ON`, `busy_timeout=5000`, indexed queries, bounded async write batcher with drop counter & degraded-readiness signaling. Never run active SQLite over SMB/NFS; use a Docker named volume on Windows dev and local Unraid SSD appdata in production.

## SQLite Schema Summary

- `schema_migrations`: version, applied_at
- `config_snapshots`: version (PK), snapshot_json, created_by, note, created_at
- `apps`: id (PK), name (UNIQUE), description, enabled, labels_json, allowed_models_json, rpm_limit, max_queue, log_content, created_at, updated_at
- `api_credentials`: id (PK), app_id (FK), digest (UNIQUE), prefix, label, created_at, expires_at, revoked_at, last_used_at, weak_ack
- `users`: id (PK), username (UNIQUE), password_hash (Argon2id), role (`admin`|`viewer`), auth_source (`local`|`oidc`), oidc_sub, disabled, created_at, last_login_at
- `sessions`: id (PK), user_id (FK), token_digest (UNIQUE), csrf_token, expires_at, revoked_at, created_at, ip_addr, user_agent
- `requests`: id (PK), started_at, finished_at, app_id, app_name, credential_id, public_model, resolved_alias, virtual_model, upstream_model, endpoint_id, backend_group, policy_version, status_code, status_class, error_class, stream, finish_reason, queue_ms, connect_ms, prefill_ms, decode_ms, total_ms, ttft_router_ms, ttft_upstream_ms, input_tokens (NULLABLE), cached_tokens (NULLABLE), output_tokens (NULLABLE), usage_source, prefill_tps (NULLABLE), decode_tps (NULLABLE), draft_acceptance (NULLABLE), expert_vram_pct (NULLABLE), expert_pcie_pct (NULLABLE), route_reason_json, retry_count, state (`running`|`completed`|`error`|`canceled`|`interrupted`)
- `request_attempts`: id (PK), request_id (FK), attempt_num, endpoint_id, backend_group, upstream_model, alias_name, started_at, finished_at, status_code, error_class, queue_ms, connect_ms, total_ms, decision_reason
- `audit_events`: id (PK), created_at, actor, action, target_type, target_id, summary, metadata_json
- `settings`: key (PK), value_json, updated_at

## API Compatibility Matrix

| Route | Method | Status | Notes |
|---|---|---|---|
| `/v1/models` | GET | Implemented | Returns public aliases allowed to the calling app |
| `/v1/chat/completions` | POST | Implemented | Streaming & non-streaming, tools, vision, reasoning, usage, unknown fields preserved |
| `/v1/responses` | POST | 501 | Not implemented in MVP; explicit JSON error |
| `/v1/messages` | POST | 501 | Not implemented in MVP; explicit JSON error |
| `/v1/embeddings` | POST | 501 | Not implemented in MVP; explicit JSON error |
| `/health/live` | GET | Implemented | Process liveness |
| `/health/ready` | GET | Implemented | Storage/config readiness (never wakes models) |
| `/metrics` | GET | Implemented | Prometheus metrics (auth required by default) |
| `/api/v1/*` | GET/POST/PUT/DELETE | Implemented | Authenticated admin/viewer API |

## Example Route Decisions

1. **Request `LLM:thinking-tools`, Strata idle**:
   Chosen `3090:thinking-tools` (`ep-strata`, `slot=1/1`). Rejected none. Profile: Strata defaults.
2. **Request `LLM:thinking-tools`, Strata busy, Basalt loaded (1/2 slots used)**:
   Chosen `5060ti:thinking-tools` (`ep-basalt`, `slot=2/2`). Rejected `3090:thinking-tools` (capacity full). Profile: Swift (`xhigh`, budget `4096`, Swift sampling).
3. **Request `LLM:instruct`, Strata busy, Basalt unloaded, VRAM free = 11200 MiB (< 15360 MiB)**:
   Skipped `5060ti:instruct` (`vram_insufficient: 11200 < 15360 MiB`). Queued on `3090:instruct`.
4. **Request `LLM:instruct`, Strata busy, prompt size > `auto_max_bytes` (262144 bytes)**:
   Skipped `5060ti:instruct` (`bytes_exceeded`). Queued on `3090:instruct`.
5. **Request `3090:thinking`, Strata busy, Basalt idle**:
   Pinned alias — never overflows to Basalt. Queued on `3090:thinking`.
