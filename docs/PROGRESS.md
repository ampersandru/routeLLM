# routeLLM Progress & Decision Log

## Phase Checklist

- [x] **Phase 1: Inventory and contract**
  - [x] Inspected `./references/config.yaml` and `./references/router.py` (read-only; secrets excluded)
  - [x] Produced sanitized [MIGRATION_MAP.md](./MIGRATION_MAP.md) covering all 24 aliases, Swift/Strata profiles, legacy router routes, and unsupported LiteLLM settings
  - [x] Documented [ARCHITECTURE.md](./ARCHITECTURE.md), SQLite schema, API compatibility matrix, concurrency invariants, and route decision examples
- [ ] **Phase 2: Proxy and admission**
  - [ ] OpenAI-compatible `/v1/models` and `/v1/chat/completions` streaming & non-streaming proxy
  - [ ] Deterministic parameter precedence & Swift/Strata reasoning adapters
  - [ ] Process-local backend-wide concurrency groups (`strata=1`, `basalt=2`) with atomic reservation, bounded queues, circuit breakers
  - [ ] CLI `validate`, `simulate`, and mock upstream server (`cmd/mockupstream`)
- [ ] **Phase 3: Persistence and keys**
  - [ ] Pure-Go SQLite (`modernc.org/sqlite`) with WAL, foreign keys, migrations, busy timeout, bounded writer queue
  - [ ] Apps, multiple HMAC-digested API keys per app, key rotation/overlap/revocation, permissions enforcement
  - [ ] Logical request + upstream attempt persistence, startup interrupted-request recovery, honest metrics & aggregates
  - [ ] Audit log, online backup (`VACUUM INTO`), retention cleanup
- [ ] **Phase 4: Dashboard and OIDC**
  - [ ] Basalt-inspired TypeScript SPA (dark/light/system) embedded in Go binary
  - [ ] Pages: Overview, Requests, Statistics, Apps/Keys, Endpoints/Models, Aliases/Virtual Models, Routing Rules/Simulator, Settings/Auth, Audit/Diagnostics
  - [ ] Local Argon2id login, CSRF, HttpOnly SameSite cookies, rate limiting, admin/viewer roles
  - [ ] Optional OIDC Authorization Code + PKCE flow (Authelia-compatible) and explicit trusted-header SSO
- [ ] **Phase 5: Migration and hardening**
  - [ ] Dry-run LiteLLM `config.yaml` importer (`routellm import-litellm`)
  - [ ] Compatibility alias parameter-profile tests
  - [ ] Optional authenticated GPU telemetry client + mocked VRAM wake-guard tests
  - [ ] Failure injection, disconnect/cancellation, and SSE fragmentation tests
- [ ] **Phase 6: Parallel evaluation and handoff**
  - [ ] Multi-stage `linux/amd64` Docker build (Go + Vite/TS, non-root)
  - [ ] Dev Compose (`18030:8080`, named SQLite volume, mock upstreams)
  - [ ] Linux/Docker Compose (`18030:8080`, `/data` appdata bind, read-only root, secret env)
  - [ ] PowerShell (Windows dev) & Bash (Linux) deployment/export/import/rollback docs

## Key Architecture Decisions

1. **Single Go binary + embedded TypeScript frontend + pure-Go SQLite (`modernc.org/sqlite`)**:
   No CGO required, reproducible `CGO_ENABLED=0` `linux/amd64` static builds, minimal container attack surface, zero Node runtime.
2. **Backend-direct upstream URLs**:
   Replaces both LiteLLM and `router.py` (`:18024`). Connects directly to Strata (`:18020/v1`, key from `STRATA_API_KEY`) and Basalt (`:18028/v1`, no key required unless `BASALT_API_KEY` is configured).
3. **Single-replica concurrency**:
   Active slot reservations live in process memory (`internal/admission`). Multi-replica deployment is explicitly unsupported and documented.
4. **Honest metrics**:
   Missing usage is stored as `NULL` (unknown), never `0`. Draft acceptance and expert VRAM % are nullable per-request fields populated only when an upstream adapter returns correlated values. Router-observed TTFT is tracked separately from upstream TTFT.
5. **Advisory optional GPU telemetry**:
   Docker Desktop does not expose host GPU VRAM. Telemetry is disabled by default (`mode: disabled`), supports `mock` for automated tests, `local` for direct GPU passthrough, and `http` for an optional authenticated read-only agent. When unloaded Basalt has unavailable/stale/insufficient VRAM, auto-overflow skips Basalt and queues Strata.
6. **Zero secret leakage**:
   Reference credentials are never written to code, configs, tests, docs, or logs. All secrets use `env:` or `file:` references or encrypted/hashed storage.
