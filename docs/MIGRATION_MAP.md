# Sanitized Migration Map

Derived from `./references/config.yaml` and `./references/router.py` (all credentials redacted).

## Upstream Backends

| Backend Group | Endpoint ID | Direct Base URL | Auth Secret Ref | Upstream Model ID | Configured Context | Capacity (Slots) | Notes |
|---|---|---|---|---|---:|---:|---|
| `strata` (primary / RTX 3090) | `ep-strata` | `http://192.168.29.235:18020/v1` | `env:STRATA_API_KEY` | `qwen3.8-flash-next` | 262144 | 1 | Always pinned for `3090:*`. Preferred primary for `LLM:*`. |
| `basalt` (secondary / RTX 5060 Ti) | `ep-basalt` | `http://192.168.29.235:18028/v1` | none (optional `env:BASALT_API_KEY`) | `qwen4-35b-a3b` | 262144 (config `model_info.max_tokens`), 131072 safe default in brief | 2 | Always pinned for `5060ti:*`. Secondary overflow for `LLM:*`. Supports vendor `POST /v1/unload`. May unload while Tdarr uses GPU. |

> **Migration note**: In `references/config.yaml`, all aliases pointed to the intermediate Python router at `http://192.168.29.235:18024/{auto,primary,secondary}/v1` using `STRATA_API_KEY`. routeLLM absorbs that router directly and connects to `:18020/v1` and `:18028/v1`.

## Complete Alias Inventory (24 Aliases)

### Pinned Strata (`3090:*` -> `ep-strata`, no cross-card fallback)

| Alias | Max Tokens | Temp | Top P | Presence Pen | Reasoning Effort | Thinking Budget | Extra Params |
|---|---:|---:|---:|---:|---|---:|---|
| `3090:instruct` | 16384 | 0.7 | 0.8 | 1.5 | `none` | off (`enable_thinking: false`) | `top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |
| `3090:instruct-reasoning` | 16384 | 0.7 | 0.8 | 1.5 | `none` | off (`enable_thinking: false`) | `top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |
| `3090:thinking` | 32768 | 1.0 | 0.95 | 0.0 | `medium` | 8192 | `top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |
| `3090:thinking-quick` | 32768 | 1.0 | 0.95 | 0.0 | `low` | 2048 | `top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |
| `3090:thinking-coding` | 32768 | 0.4 | 0.95 | 0.0 | `xhigh` | 24576 | `top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |
| `3090:instruct-tools` | 16384 | 0.6 | 0.95 | 0.0 | `none` | off (`enable_thinking: false`) | `top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |
| `3090:thinking-tools` | 32768 | 0.6 | 0.95 | 0.0 | `low` | 2048 | `top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |
| `3090:vision` | 32768 (info) | 0.2 | 0.8 | 0.0 | `none` | off (`enable_thinking: false`) | `frequency_penalty: 0.0, top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |

### Pinned Basalt (`5060ti:*` -> `ep-basalt`, no cross-card fallback)

| Alias | Max Tokens | Temp | Top P | Presence Pen | Reasoning Effort | Thinking Budget | Extra Params |
|---|---:|---:|---:|---:|---|---:|---|
| `5060ti:instruct` | 32768 | 0.7 | 0.8 | 1.5 | `none` | off | `top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |
| `5060ti:instruct-reasoning` | 32768 | 0.7 | 0.8 | 1.5 | `none` | off | `top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |
| `5060ti:thinking` | 32768 | 1.0 | 0.95 | 0.0 | `xhigh` | 8192 | `top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |
| `5060ti:thinking-quick` | 32768 | 1.0 | 0.95 | 0.0 | `xhigh` | 2048 | `top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |
| `5060ti:thinking-coding` | 32768 | 1.0 | 0.95 | 0.0 | `xhigh` | 8192 | `top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |
| `5060ti:instruct-tools` | 8192 | 0.7 | 0.8 | 1.5 | `none` | off | `frequency_penalty: 0.0, top_k: 20` |
| `5060ti:thinking-tools` | 8192 | 1.0 | 0.95 | 0.0 | `xhigh` | 4096 | `frequency_penalty: 0.0, top_k: 20, min_p: 0.0, repetition_penalty: 1.0` |
| `5060ti:vision` | 4096 (info) | 0.2 | 0.8 | 0.0 | `none` | off | `frequency_penalty: 0.0, top_k: 20`, `supports_vision: true` |

### Virtual Auto-Routing Models (`LLM:*` -> prefers `3090:*`, overflows to `5060ti:*`)

| Virtual Model | Primary Candidate | Secondary Candidate | Swift Profile Applied on Basalt |
|---|---|---|---|
| `LLM:instruct` | `3090:instruct` | `5060ti:instruct` | none (thinking off) |
| `LLM:instruct-reasoning` | `3090:instruct-reasoning` | `5060ti:instruct-reasoning` | none (thinking off) |
| `LLM:thinking` | `3090:thinking` | `5060ti:thinking` | `thinking` (xhigh, budget 8192, Swift sampling) |
| `LLM:thinking-quick` | `3090:thinking-quick` | `5060ti:thinking-quick` | `thinking-quick` (xhigh, budget 2048, Swift sampling) |
| `LLM:thinking-coding` | `3090:thinking-coding` | `5060ti:thinking-coding` | `thinking-coding` (xhigh, budget 8192, Swift sampling) |
| `LLM:instruct-tools` | `3090:instruct-tools` | `5060ti:instruct-tools` | none (thinking off) |
| `LLM:thinking-tools` | `3090:thinking-tools` | `5060ti:thinking-tools` | `thinking-tools` (xhigh, budget 4096, Swift sampling) |
| `LLM:vision` | `3090:vision` | `5060ti:vision` | none (thinking off) |

## Parameter Adapter Rules Migrated from `router.py`

1. Private fields `local_router_profile` and `experimental_speed_projection` are **always stripped** before forwarding upstream.
2. When routed to **Basalt (Swift)**:
   - `chat_template_kwargs` is unwrapped/stripped after extracting `reasoning_effort` and `enable_thinking`.
   - `thinking_budget` (legacy) is mapped to `reasoning_budget_tokens` if not already set.
   - If explicit thinking-off (`reasoning_effort == "none"`, `enable_thinking == false`, or `reasoning_budget == 0`), force `reasoning_effort: "none"` and `reasoning_budget_tokens: 0`.
   - Otherwise, if a Swift profile (`thinking`, `thinking-quick`, `thinking-tools`, `thinking-coding`) is active: set `reasoning_effort: "xhigh"`, apply Swift profile budget (`8192`, `2048`, `4096`, `8192`), remove competing budget fields (`thinking_budget_tokens`, `reasoning_budget`, `thinking.budget_tokens`), and apply Swift defaults (`temperature: 1.0, top_p: 0.95, top_k: 20, min_p: 0.0, repetition_penalty: 1.0, presence_penalty: 0.0, frequency_penalty: 0.0`).
   - Explicit client `max_tokens` / `max_completion_tokens` overrides the alias default unless locked. Unequal client-supplied `max_tokens` AND `max_completion_tokens` return HTTP `400`.
3. When routed to **Strata**:
   - Preserve `chat_template_kwargs` and Strata's own alias defaults untouched. Never apply Swift overrides to Strata.

## Known Apps (from Grafana Screenshot)

Seed-ready optional app labels (no keys hardcoded — operator imports or generates keys in the UI/API):
- `Hermes`, `Frigate`, `Hindsight`, `Home Assistant`, `meetily-server`, `VectorDash`, `n8n`, `Sure`, `Degoog`

## Unsupported / Intentionally Omitted LiteLLM Settings

- `general_settings.store_model_in_db`: replaced by routeLLM's single SQLite configuration snapshot store.
- `litellm_settings.success_callback: ["prometheus"]`: routeLLM exposes `/metrics` natively (authenticated by default).
- `litellm_settings.require_auth_for_metrics_endpoint: false`: routeLLM requires authentication on `/metrics` by default (configurable for trusted scrape networks).
- `litellm_settings.drop_params: true`: replaced by explicit field-aware preservation and backend-specific adapters so unknown OpenAI extensions are never silently dropped.
- Multi-provider LiteLLM integrations (Bedrock, Vertex, Cohere, etc.), Responses API, Anthropic Messages, Embeddings: outside MVP scope; unimplemented endpoints return explicit JSON `501 Not Implemented` / `404`.
- Legacy `/ignis/v1/*` URLs from `router.py`: mapped as explicit Basalt compatibility note rather than silently duplicating routes.
