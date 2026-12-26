# Authelia OIDC Integration Guide

routeLLM supports standard **OpenID Connect Authorization Code + PKCE (S256)** login compatible with Authelia.

## 1. Authelia Client Configuration

Add a client under `identity_providers.oidc.clients` in Authelia's `configuration.yml`:

```yaml
- client_id: 'routellm'
  client_name: 'routeLLM'
  client_secret: '$pbkdf2-sha512$...' # Generate with: authelia crypto hash generate pbkdf2
  public: false
  authorization_policy: 'two_factor'
  redirect_uris:
    - 'https://llm.example.com/api/v1/auth/oidc/callback'
  scopes:
    - 'openid'
    - 'profile'
    - 'email'
    - 'groups'
  grant_types:
    - 'authorization_code'
  response_types:
    - 'code'
  require_pkce: true
  pkce_challenge_method: 'S256'
```

## 2. routeLLM Configuration

Provide `OIDC_CLIENT_SECRET` via environment variable / Docker secret (never hardcode it in JSON). Then open **Settings → OIDC / Authelia Single Sign-On** in the dashboard:

- **Enable OIDC / Authelia login:** checked
- **Issuer URL:** `https://auth.example.com`
- **Client ID:** `routellm`
- **Client Secret Ref:** `env:OIDC_CLIENT_SECRET`
- **Redirect URL:** `https://llm.example.com/api/v1/auth/oidc/callback`
- **Scopes:** `openid, profile, email, groups`
- **Group Claim:** `groups`
- **Admin Groups:** `admins, llm-admins`
- **Viewer Groups:** `users, llm-viewers`

Users outside both allowlists are rejected. If both allowlists are empty, authenticated users default to `viewer`.
