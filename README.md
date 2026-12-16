# Pi Ultra plugin for CLIProxyAPI

Standalone native cross-platform CLIProxyAPI Management Center plugin for managing Pi's official Google AI Ultra accounts, reading live monthly allowance quota, and indexing local Pi session usage.

## Compliance model

All model generation stays inside Pi itself through `@earendil-works/pi-ai` calling `generativelanguage.googleapis.com`. This plugin never proxies model inference through CLIProxyAPI:

- It registers `ModelProvider: false`, `AuthProvider: false`, `Executor: false`, and `QuotaProvider: false` at the CLIProxyAPI plugin ABI level.
- It advertises zero models on `/v1/models` and refuses `executor.*` requests with HTTP 403.
- It extracts no Google OAuth `client_id` or `client_secret` into Go code.
- It drives Pi's installed CLI commands `pi auth login google-ai-ultra --no-browser` and `pi auth print-bearer-token --provider google-ai-ultra` inside isolated temporary `PI_CODING_AGENT_DIR` directories so DPoP ECDSA P-256 keys stay machine-bound to the host where Pi created them.
- It keeps credentials in Pi's own `auth.json` and local profile directory with `0600` file permissions rather than copying them into CLIProxyAPI's proxy auth pool.

## What it does

- Stores multiple named Google AI Ultra profiles on the host and records non-secret metadata: profile label, note, RFC 7638 DPoP P-256 public key thumbprint, sign-in time, 7-day re-authentication deadline, 1-hour Bearer token expiry, and cooldown state.
- Runs `pi auth login google-ai-ultra --no-browser` over a pseudo-terminal from the Management Center dialog, displays Google's official authorization URL and required Unpaid Services notice, completes automatically when the browser runs on the same host, and accepts a pasted `127.0.0.1` callback URL when the browser runs on another device.
- Switches the active `google-ai-ultra` entry in Pi's `auth.json` with one click while preserving symlinks, `proper-lockfile` `.lock` directories, other providers in `auth.json`, and `signed-in.json` timestamps. Before switching away, it harvests any newer access token or `dpopNonce` that a running Pi process wrote to `auth.json`.
- Optionally rotates `auth.json` to the healthiest standby profile when the active account hits its 7-day sign-in limit, reaches `0%` monthly allowance, or records a `429` or auth failure.
- Queries Google's quota endpoint `GET https://generativelanguage.googleapis.com/v1alpha:getUsagePerUserQuota` per stored account for `remainingPercentage`, `resetTime`, and per-model usage shares `modelUsages`, cached in memory for 60 seconds with a 10-second manual reload floor.
- Incrementally indexes local Pi `.jsonl` session files across five windows: last 1 minute, 5 hours, 24 hours, 7 days, and current monthly cycle, plus the Google AI Ultra third-party pilot end date `2027-01-09` and observed `429` or auth errors.
- Renders inside the CLIProxyAPI Management Center in English, Vietnamese, and Simplified Chinese across the panel's light, white, and dark themes.

## Requirements

- CLIProxyAPI 7.2.151 or later, including 8.x releases
- Pi CLI installed on the host where accounts sign in
- Go 1.26 and a C compiler available to CGO when building from source
- Linux amd64, Linux arm64, macOS amd64, macOS arm64, or Windows amd64

## Build

```bash
go test ./...
go vet ./...
CGO_ENABLED=1 go build -trimpath -buildmode=c-shared \
  -ldflags "-X main.pluginVersion=0.1.0" \
  -o package/pi-ultra-cpa.so ./cmd/pi-ultra-plugin
sha256sum package/pi-ultra-cpa.so > package/pi-ultra-cpa.so.sha256
```

Use `-o package/pi-ultra-cpa.dylib` on macOS and `-o package/pi-ultra-cpa.dll` on Windows.

The GitHub Actions workflow runs `go test ./...`, `go vet ./...`, formatting checks, and secret scans across Ubuntu, macOS, and Windows, then builds release archives with SHA-256 checksums for `linux_amd64`, `linux_arm64`, `darwin_amd64`, `darwin_arm64`, and `windows_amd64` on `v*` tags.

## Install and configure

CLIProxyAPI loads plugins from `<plugins.dir>/<os>/<arch>` or `<plugins.dir>` and derives the plugin ID `pi-ultra-cpa` from the shared library filename.

1. Copy `pi-ultra-cpa.so`, `pi-ultra-cpa.dylib`, or `pi-ultra-cpa.dll` into the CLIProxyAPI plugin directory.
2. Enable `pi-ultra-cpa` in `config.yaml`:

```yaml
plugins:
  enabled: true
  dir: plugins
  configs:
    pi-ultra-cpa:
      enabled: true
      priority: 1
```

When omitted, paths resolve automatically:

- If `~/.room-seats/pi-accounts` or `$ROOM_SEATS/pi-accounts` exists, the plugin manages `<seats_root>/pi-accounts/auth.json`, `<seats_root>/pi-accounts/signed-in.json`, `<seats_root>/pi-accounts/models-store.json`, and `<seats_root>/pi-accounts/ultra-profiles`, and indexes `<seats_root>/pi_*/sessions/**/*.jsonl`.
- Otherwise it manages `~/.pi/agent/auth.json` or `$PI_CODING_AGENT_DIR/auth.json`, `~/.pi/agent/ultra-profiles`, and `~/.pi/agent/sessions/**/*.jsonl`.

All settings under `plugins.configs.pi-ultra-cpa` are optional:

```yaml
plugins:
  configs:
    pi-ultra-cpa:
      enabled: true
      priority: 1
      active_auth_path: ~/.pi/agent/auth.json
      profiles_dir: ~/.pi/agent/ultra-profiles
      signed_in_path: ~/.pi/agent/signed-in.json
      models_store_path: ~/.pi/agent/models-store.json
      session_globs:
        - ~/.pi/agent/sessions/**/*.jsonl
      pi_binary: pi
      proxy_url: ""
      auto_rotate: false
      rate_limit_cooldown: 5m
      allowance_cooldown: 1h
      pilot_end_date: "2027-01-09"
```

If CLIProxyAPI runs inside a container while Pi runs on the host, bind-mount the host's Pi account and session directories into the container and point `active_auth_path`, `profiles_dir`, `signed_in_path`, and `session_globs` at the mounted paths.

## Routes

CLIProxyAPI serves plugin resource routes without authentication, so `/usage` returns a static HTML and script shell with a strict SHA-256 script-hash Content-Security-Policy and zero account data. Account state, quota, telemetry, switching, and sign-in run over authenticated Management API routes. Both `/v0/management` and `/v8/management` prefixes are accepted.

| Route | Auth | Purpose |
| --- | --- | --- |
| `GET /v0/resource/plugins/pi-ultra-cpa/usage` | none | Static CSP-locked Management Center shell for the `Pi Ultra` menu item. |
| `GET /v0/management/plugins/pi-ultra/status` | management key | JSON snapshot of compliance flags, upstream allowance quota, accounts, and local session counters. |
| `GET /v0/management/plugins/pi-ultra/usage/view?lang=&refresh=` | management key | Localized HTML dashboard fragment for `en`, `vi`, and `zh-CN`. |
| `POST /v0/management/plugins/pi-ultra/accounts/activate` | management key | Switches Pi's active `auth.json` and `signed-in.json` to a stored profile. |
| `POST /v0/management/plugins/pi-ultra/accounts/update` | management key | Updates label, note, disabled state, or clears cooldown on a stored profile. |
| `POST /v0/management/plugins/pi-ultra/accounts/delete` | management key | Removes a stored profile, optionally removing an active entry from `auth.json`. |
| `POST /v0/management/plugins/pi-ultra/settings` | management key | Toggles runtime `auto_rotate`. |
| `POST /v0/management/plugins/pi-ultra/login/start` | management key | Starts `pi auth login google-ai-ultra --no-browser` in a staging directory and returns Google's OAuth URL. |
| `GET /v0/management/plugins/pi-ultra/login/status?session_id=` | management key | Polls login progress and same-host callback completion. |
| `POST /v0/management/plugins/pi-ultra/login/callback` | management key | Submits a pasted `127.0.0.1` callback URL to the waiting Pi login process. |
| `DELETE /v0/management/plugins/pi-ultra/login/session?session_id=` | management key | Cancels an unfinished login subprocess and deletes its staging directory. |

## License

MIT License. See [LICENSE](LICENSE).
