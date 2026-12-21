# routeLLM API Reference

## Public OpenAI-Compatible Proxy (Bearer App Key)

| Method | Path | Description |
|---|---|---|
| `GET` | `/v1/models` | Lists public aliases & virtual models allowed for the calling app key (no inference slot consumed). |
| `POST` | `/v1/chat/completions` | Streaming SSE & non-streaming chat proxy. Preserves tools, vision, reasoning, usage, and arbitrary fields. |
| `POST` | `/v1/responses`, `/v1/messages`, `/v1/embeddings` | Returns explicit `501 Not Implemented` JSON error. |

## Health & Metrics

| Method | Path | Auth | Description |
|---|---|---|---|
| `GET` | `/health/live` | none | Process liveness & version. |
| `GET` | `/health/ready` | none | Storage/config readiness (never wakes models). |
| `GET` | `/metrics` | Bearer app key or session (configurable) | Prometheus text format. |

## Auth API

| Method | Path | Description |
|---|---|---|
| `GET` | `/api/v1/auth/status` | Returns `needs_bootstrap`, `logged_in`, `oidc_enabled`, current user & CSRF token. |
| `POST` | `/api/v1/auth/bootstrap` | Creates initial admin account when DB has 0 users. |
| `POST` | `/api/v1/auth/login` | Local Argon2id login (sets HttpOnly SameSite cookie + returns `csrf_token`). |
| `POST` | `/api/v1/auth/logout` | Revokes active session & clears cookie. |
| `GET` | `/api/v1/auth/oidc/login` | Redirects to OIDC/Authelia Authorization Endpoint with PKCE S256. |
| `GET` | `/api/v1/auth/oidc/callback` | Validates state/nonce/issuer/aud/exp/groups and creates session. |

## Dashboard & Admin API (Cookie Session + `X-CSRF-Token` on mutations)

| Method | Path | Role | Description |
|---|---|---|---|
| `GET` | `/api/v1/overview` | viewer | Live slots, active requests, telemetry, 24h stats, recent requests, current GPU/CPU/RAM/power. |
| `GET` | `/api/v1/system?range=` | viewer | Current `nvidia-smi`/host metrics, history samples, and flat/TOU electricity cost summary (`24h\|7d\|30d\|365d\|all`). |
| `GET` | `/api/v1/requests` | viewer | Paginated, sortable, filterable request rows. |
| `GET` | `/api/v1/requests/export` | viewer | CSV export. |
| `GET` | `/api/v1/stats?range=` | viewer | Aggregates, percentiles, breakdowns by app/model/endpoint. |
| `GET/POST/PUT/PATCH` | `/api/v1/apps` (`/{id}`) | admin for write | List, create (`enabled` defaults `true`), or update apps. |
| `DELETE` | `/api/v1/apps/{id}` | admin | Delete app and cascade-revoke its credentials. |
| `GET/POST` | `/api/v1/apps/{id}/credentials` | admin for write | List or generate/import app keys (plaintext returned once). |
| `POST` | `/api/v1/credentials/{id}/revoke` | admin | Immediate revocation. |
| `GET/PUT` | `/api/v1/config` | admin for write | Read or atomically replace snapshot with `expected_version`. |
| `GET` | `/api/v1/config/export` | admin | Download sanitized JSON config snapshot. |
| `POST` | `/api/v1/simulate` | viewer | Dry-run route decision + effective parameter preview for every candidate. |
| `GET` | `/api/v1/endpoints/{id}/models` | admin | Read-only `/v1/models` discovery preview. |
| `POST` | `/api/v1/endpoints/{id}/unload` | admin | Invoke vendor unload (refused when group has active requests). |
| `GET` | `/api/v1/audit` | viewer | Security/config audit log. |
| `POST` | `/api/v1/backup` | admin | Online consistent SQLite backup (`VACUUM INTO`). |
| `POST` | `/api/v1/telemetry/mock` | admin | Update mock GPU VRAM/loaded/stale values for dev testing. |
