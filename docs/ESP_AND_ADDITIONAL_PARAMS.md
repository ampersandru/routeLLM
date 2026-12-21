# Per-Alias Additional Parameters & Strata ESP Guide

Every alias in routeLLM supports two optional fields for arbitrary backend request parameters (including nested JSON objects):

- `additional_params`: JSON object merged into the upstream `/v1/chat/completions` payload.
- `additional_params_mode`:
  - `"defaults"` (default when omitted): alias values are defaults; **client values win**.
  - `"override"`: alias values are enforced overrides; **alias values win**.

Nested objects are **deep-merged**, and explicit `false`, `0`, and `null` values are always preserved.

## Strata Experimental Speed Projection (ESP)

Per Strata (`v0.2.4` `data/experimental-speed-projection/README.md`), ESP is controlled per request with the boolean parameter:

```json
{"experimental_speed_projection": true}
```

or explicitly disabled (even when Strata's server default is enabled):

```json
{"experimental_speed_projection": false}
```

### Routing Behavior

- **`3090:*` (pinned to Strata):** keeps its configured `experimental_speed_projection` value (`true` or explicit `false`).
- **`5060ti:*` (pinned to Basalt):** strips `experimental_speed_projection` before forwarding upstream; other additional parameters are preserved.
- **`LLM:*` (auto-routing):** keeps `experimental_speed_projection` when routed to Strata, and **automatically strips it** when overflowing to Basalt.
- `local_router_profile` is **always** stripped on every backend.

## Configuration Examples

### 1. Force ESP ON for `3090:thinking-quick` (UI or JSON)

```json
{
  "additional_params_mode": "override",
  "additional_params": {
    "experimental_speed_projection": true
  }
}
```

### 2. Force ESP OFF for `3090:thinking-coding` (even if Strata default is ON)

```json
{
  "additional_params_mode": "override",
  "additional_params": {
    "experimental_speed_projection": false
  }
}
```

### 3. Nested default options where clients can override individual keys

```json
{
  "additional_params_mode": "defaults",
  "additional_params": {
    "experimental_speed_projection": true,
    "chat_template_kwargs": {
      "preserve_thinking": true,
      "custom_flag": false
    }
  }
}
```

## Editing in the UI

Open **Aliases & Virtual** → click **Edit** on any alias → set **Additional Params Mode** and paste a valid JSON object into **Additional Parameters** → click **Save Alias**. Invalid JSON is rejected inline before sending.
