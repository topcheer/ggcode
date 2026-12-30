# A2A authentication

How the A2A (Agent-to-Agent) server that every ggcode instance starts authenticates its callers, and how to configure it. Protocol usage (discovery, addressing, introspection) is in [guide/a2a.md](guide/a2a.md); the served agent card is described in [AGENT_CARD.md](../AGENT_CARD.md).

## What is authenticated

- The agent card (`GET /.well-known/agent.json`, also `/.well-known/a2a.json` and `/.well-known/agent-card.json`) is served without authentication.
- Every other request to the A2A server goes through `authenticateRequest` in `internal/a2a/server.go`.
- The server is built in `cmd/ggcode/root.go` (`startA2AServer`) from the `a2a` block of `ggcode.yaml`; it always binds to `0.0.0.0` (a loopback `a2a.host` is rewritten) so that mDNS discovery and LAN chat reach it.

## Configuration

```yaml
a2a:
  disabled: false
  host: 0.0.0.0          # loopback values are overridden to 0.0.0.0
  port: 0                # 0 = pick a free port
  require_auth: false    # true = refuse callers that present no credential
  auth:
    api_key: "${A2A_API_KEY}"       # shared secret sent as X-API-Key
    api_keys: ["${A2A_EXTRA_KEY}"]  # additional accepted keys
    oauth2:                         # bearer tokens (JWT or opaque) from an issuer
      provider: "github"            # preset: github | google | auth0 | azure, or omit and set issuer_url
      client_id: "..."              # defaults from the preset when omitted
      issuer_url: "https://..."     # defaults from the preset when omitted
      scopes: "read:user user:email"
    oidc:                            # same fields as oauth2; validated identically
      provider: "google"
      client_id: "..."
    hmac_secret: "..."              # allows HS256/384/512 JWTs signed with this secret
    valid_issuers: ["https://other-issuer"]   # extra accepted `iss` values
    mtls:
      cert_file: ".ggcode/certs/server.pem"
      key_file: ".ggcode/certs/server.key"
      ca_file: ".ggcode/certs/ca.pem"
```

- `api_key`, `api_keys` and `host` support `${ENV_VAR}` expansion.
- The legacy top-level `a2a.api_key` is migrated to `a2a.auth.api_key` at load time.
- A workspace can override the global block with `<workspace>/.ggcode/a2a.yaml`; `config.MergeA2AConfig` merges `disabled`, `port`, `host`, `max_tasks`, `task_timeout`, `auth.api_key`, `auth.api_keys`, `auth.oauth2`, `auth.oidc` and `auth.mtls`.

## Default: the shared LAN key

When no auth scheme is configured, the server accepts the built-in key `ggcode-lan-a2a-v1` (the same key every default-configured instance sends and the LAN chat hub uses). Callers that present no credential get `401 api_key_missing`; callers with a wrong key get `401 api_key_invalid`. This key is public, so the default trusts whoever is on the network segment the server listens on. As soon as any of `api_key` / `api_keys` / `oauth2` / `oidc` / `mtls` is set, the built-in key stops working (`A2AConfig.EffectiveAPIKey`).

`a2a.require_auth: true` additionally refuses the "nothing configured" arm outright (`unauthenticated_denied`). That arm is only reachable when a server is built without any API key at all, which the CLI avoids by always passing the effective key.

## How a request is classified

Credentials are evaluated in this order; a presented-but-invalid credential is rejected immediately and never falls through to another scheme.

| Presented | Accepted when | Rejection reason |
|-----------|---------------|------------------|
| `X-API-Key: <key>` | constant-time match against `api_key` + `api_keys` | `api_key_invalid` |
| `Authorization: Bearer <token>` | `oauth2` or `oidc` configured and the token validates | `bearer_validator_absent` (no validator configured), `bearer_invalid` |
| TLS client certificate | `mtls` configured (TLS 1.2+, certificate must chain to `ca_file`) | `mtls_client_cert_missing` |
| nothing | only the nothing-configured arm, unless `require_auth` | `api_key_missing` / `bearer_missing` / `mtls_client_cert_missing` / `unauthenticated_denied` |

Every `401` carries `WWW-Authenticate` challenges for the configured schemes (`X-API-Key realm="ggcode-a2a"`, `Bearer realm="ggcode-a2a"`) and an `X-Auth-Reason` header with the reason above; `ggcode a2a introspect` surfaces both as a remediation hint. A default-configured peer that sends only the shared key against a server configured with OAuth2/OIDC/mTLS gets `api_key_invalid`, so such a peer must be given a credential the server accepts.

## Bearer tokens (`oauth2` / `oidc`)

Both blocks produce the same thing: a `TokenValidator` built from the resolved `client_id` and issuer (`internal/auth/a2a_oauth.go`). The server does not run a login flow itself; callers obtain their tokens from the identity provider.

Startup fails fast (`a2a oauth2: ...` / `a2a oidc: ...`) when the provider name is unknown, no `client_id` can be resolved, no issuer is known, or the issuer still contains the `AUTH0_TENANT` / `AZURE_TENANT` placeholder.

### Presets (`internal/auth/a2a_presets.go`)

| `provider` | Default `client_id` | Issuer used for discovery | Device flow (`SupportsDevice`) |
|------------|--------------------|---------------------------|-------------------------------|
| `github` | `Ov23liq0EQyT4VDz3ayn` (built-in public client) | none: set `issuer_url` explicitly | yes |
| `google` | none | `https://accounts.google.com/.well-known/openid-configuration` | no |
| `auth0` | none | `https://AUTH0_TENANT.auth0.com/.well-known/openid-configuration` (replace via `issuer_url`) | yes |
| `azure` | none | `https://login.microsoftonline.com/AZURE_TENANT/v2.0/.well-known/openid-configuration` (replace via `issuer_url`) | yes |

Default scopes: GitHub `read:user user:email`; the others `openid profile email`. A preset only supplies the default client id, issuer and scopes for token validation; the `client_secret` and `flow` fields are stored (and settable through the configuration API) but the server does not use them.

### Token validation

- A token with three dot-separated parts is treated as a JWT: RS256/384/512 and ES256/384/512 signatures are verified against the issuer's JWKS (keys are re-fetched on rotation), HS256/384/512 only when `hmac_secret` is set. `aud` must equal the resolved `client_id`, `iss` must equal the issuer URL or an entry in `valid_issuers`, and `exp` must be present and in the future.
- Any other token is treated as opaque and sent to the issuer's introspection endpoint: `introspection_endpoint` from the discovery document when available, otherwise `<issuer>/introspect`. The token is accepted when the response has `active: true`.
- The discovery URL is `issuer_url` itself when it already contains `/.well-known/`, otherwise `<issuer_url>/.well-known/openid-configuration`.

## Mutual TLS (`mtls`)

`cert_file` / `key_file` are the server certificate; `ca_file` is the CA that client certificates must chain to. With `mtls` configured the A2A listener requires and verifies a client certificate on every connection (`auth.MTLSConfig.BuildTLSConfig`, TLS 1.2 minimum). Connections without a certificate fail the TLS handshake, so the `mtls_client_cert_missing` reason only appears when the scheme is configured but the request arrived without one.

## Combining schemes

Several schemes can be configured at once; the agent card lists each enabled one and the server accepts any valid credential, in the classification order above. Example: API key for scripts on a trusted network, bearer tokens for people, mTLS for machine-to-machine.

```yaml
a2a:
  auth:
    api_keys: ["${A2A_SCRIPT_KEY}"]
    oauth2:
      provider: "github"
      issuer_url: "https://github.com/login/oauth"
    mtls:
      cert_file: "/etc/ggcode/a2a/server.crt"
      key_file: "/etc/ggcode/a2a/server.key"
      ca_file: "/etc/ggcode/a2a/ca.crt"
```

## Client side

ggcode's own A2A client (`internal/a2a/client.go`, used by the MCP bridge and the `a2a_remote` / `a2a_introspect` tools) reads the peer's card, negotiates the first scheme in `security` it has a credential for, and sends `X-API-Key` with the instance's effective key, or a bearer token when one was supplied through a `TokenProvider`. There is no OAuth login flow or token cache in the client.

## Source of truth

- Server and middleware: `internal/a2a/server.go`
- Token validation and presets: `internal/auth/a2a_oauth.go`, `internal/auth/a2a_presets.go`
- Config schema and default key: `internal/config/config.go` (`A2AConfig`, `A2AAuthConfig`, `EffectiveAPIKey`), `internal/config/a2a_override.go`
- Wiring: `cmd/ggcode/root.go` (`startA2AServer`)
