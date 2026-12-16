# Google Ultra Plugin for CLIProxyAPI

`google-ultra-cpa` is a cross-platform dynamic plugin for [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) (`v8.1+`) that connects Google AI Ultra accounts through an unmodified official [`@earendil-works/pi-coding-agent`](https://www.npmjs.com/package/@earendil-works/pi-coding-agent) runtime and adds a localized **Google Ultra Usage** dashboard to Management Center.

## Architecture & Security Principles

- **Zero extracted OAuth client credentials**: No Google OAuth `client_id` or `client_secret` constants exist anywhere in this repository's Go or JavaScript code. Every OAuth login, PKCE + DPoP ECDSA P-256 token refresh, monthly quota query, and model stream executes inside the user's installed `@earendil-works/pi-coding-agent` runtime on Node.js (`>= 22.19.0`), preserving Pi's native `undici` dispatcher, `User-Agent`, DPoP key binding, and attribution.
- **1-click Official Pi Runtime Bootstrap**: If `@earendil-works/pi-coding-agent` is not installed yet on the host, the **Google Ultra** page offers a 1-click **Install Official Pi Runtime** button (plus optional `auto_bootstrap_pi: true`) that stages `@earendil-works/pi-coding-agent` from npm into an isolated `0700` directory, probes its `ModelRuntime` and `google-ai-ultra` catalog, and promotes it atomically with automatic rollback on probe failure.
- **Private account vault & secret-free CPA projections**: Full Pi OAuth grants (including DPoP P-256 private keys and refresh tokens) live exclusively in the plugin's `0600` private vault (`vault_dir`) and optional native Pi `auth.json`. In Mode B, CLIProxyAPI receives only lightweight scheduling stubs (`account_id`, `grant_generation`, `label`, public RFC 7638 DPoP thumbprint) with zero private keys or refresh tokens.
- **Two operating modes (`endpoint_bridge`)**:
  - **Mode B — Official Pi Runtime Endpoint Bridge (`endpoint_bridge: true`, default)**: Exposes the Google AI Ultra catalog on CLIProxyAPI's standard `/v1/models`, `/v1/chat/completions`, `/v1/responses`, and `/v1/messages` endpoints through a persistent warm Node.js sidecar worker using length-prefixed binary framing (`GUP1`), transactional `(account_id, grant_generation)` compare-and-swap refresh persistence, caller-isolated multi-turn `thought` signature replay, per-account pacing, and multi-account failover.
  - **Mode A — Native Pi Control Plane (`endpoint_bridge: false`)**: Publishes zero models on `/v1/models`, exposes zero `google-ultra-cpa` credentials to CLIProxyAPI's credential pool, and rejects `executor.*` calls with HTTP 403 while providing multi-account browser sign-in, symlink- and `proper-lockfile`-safe native Pi `auth.json` + `signed-in.json` + `models-store.json` switching, optional `auto_rotate`, live monthly allowance bars, 7-day re-auth countdowns, and `.jsonl` session telemetry.

> **Google AI Ultra Developer Pilot Notice**: Google AI Ultra developer model access operates under Google's pilot Unpaid Services terms (currently scheduled through `2027-01-09`). Choose Mode B when routing client applications through local CLIProxyAPI endpoints via the official Pi runtime, or Mode A on hosts where Pi agents call Google directly.

## Models & Thinking Levels (Mode B)

| Model ID | Upstream Physical Model | Effective Thinking Levels (`minimal` / `low` / `medium` / `high` / `xhigh`) | Context / Max Output |
| :--- | :--- | :--- | :--- |
| `gemini-4-carbon` | `gemini-4-carbon` | `low`, `medium`, `high` (`minimal` → `low`, `xhigh` → `high`) | 1,048,576 / 65,536 |
| `gemini-4-neon` | `gemini-4-neon` | `low`, `medium`, `high`, `xhigh` (`minimal` → `low`) | 1,048,576 / 65,536 |
| `gemini-4-hydrogen` | `gemini-4-hydrogen` | `low`, `medium`, `high`, `xhigh` (`minimal` → `low`) | 1,048,576 / 65,536 |
| `gemini-3.5-flash-lite` | `gemini-3.5-flash-lite` | `minimal`, `low`, `medium`, `high` (`xhigh` → `high`) | 1,048,576 / 65,536 |
| `gemini-flash-lite-latest` | `gemini-3.5-flash-lite` (public alias) | `minimal`, `low`, `medium`, `high` (`xhigh` → `high`) | 1,048,576 / 65,536 |

## Requirements

- CLIProxyAPI `v8.1.0` or newer with `plugins.enabled: true`
- Node.js `22.19.0` or newer (with `npm` available if using 1-click runtime bootstrap)

## Installation

### Download a release binary

Download the archive for your platform (`linux_amd64`, `linux_arm64`, `darwin_arm64`, `darwin_amd64`, or `windows_amd64`) and place the shared library (`google-ultra-cpa.so`, `google-ultra-cpa.dylib`, or `google-ultra-cpa.dll`) inside CLIProxyAPI's `plugins` directory.

### Build from source

Requires Go `1.26+` and a C toolchain (`gcc`, `clang`, or MinGW-w64 on Windows) for `-buildmode=c-shared`:

```bash
# Linux
CGO_ENABLED=1 go build -trimpath -buildmode=c-shared -o plugins/google-ultra-cpa.so ./cmd/google-ultra-plugin

# macOS
CGO_ENABLED=1 go build -trimpath -buildmode=c-shared -o plugins/google-ultra-cpa.dylib ./cmd/google-ultra-plugin

# Windows (PowerShell)
$env:CGO_ENABLED = "1"
go build -trimpath -buildmode=c-shared -o plugins/google-ultra-cpa.dll ./cmd/google-ultra-plugin
```

## Configuration

Enable the plugin in CLIProxyAPI's `config.yaml`:

```yaml
plugins:
  enabled: true
  dir: "plugins"
  configs:
    google-ultra-cpa:
      enabled: true
      # true (default): Mode B Official Pi Runtime Endpoint Bridge (/v1/models, /v1/chat/completions, /v1/responses, /v1/messages)
      # false: Mode A Native Pi Control Plane only (0 CPA models, 0 CPA pool records, HTTP 403 on proxy execution)
      endpoint_bridge: true

      # Optional: automatically install @earendil-works/pi-coding-agent on startup if missing
      auto_bootstrap_pi: false
      pi_npm_version: "1.10.0"

      # Optional: synchronize the active account with local Pi CLI auth.json / signed-in.json / models-store.json
      sync_native_pi: false
      # pi_auth_path: "~/.pi/agent/auth.json"
      auto_rotate: false

      # Optional: per-account pacing in Mode B
      min_token_interval: "0s"
      max_token_interval: "0s"
```

### Configuration Fields

| Key | Default | Description |
| :--- | :--- | :--- |
| `enabled` | `false` | Required by CLIProxyAPI `v8.1+` to load `google-ultra-cpa`. |
| `endpoint_bridge` | `true` | Selects Mode B (`true`) or Mode A (`false`). Can also be toggled live in the **Google Ultra Usage** dashboard. |
| `auto_bootstrap_pi` | `false` | Automatically installs `@earendil-works/pi-coding-agent` into `<vault_dir>/pi-runtime` when missing. |
| `pi_npm_version` | `"1.10.0"` | Exact npm version spec used by 1-click or automatic bootstrap. |
| `pi_package_dir` | auto-detected | Explicit path to an existing `@earendil-works/pi-coding-agent` package directory. |
| `pi_binary` | auto-detected | Explicit path to an existing `pi` CLI shim or JS entrypoint. |
| `node_binary` | auto-detected | Explicit path to a `node` (`>= 22.19.0`) binary. |
| `npm_binary` | auto-detected | Explicit path to an `npm` binary for 1-click bootstrap. |
| `vault_dir` | `~/.local/share/google-ultra-cpa/vault` | Private `0700` vault directory storing account credentials, `.google-ultra-vault` ownership marker, and managed Pi runtime files. |
| `sync_native_pi` | `true` in Mode A, `false` in Mode B | Projects the active account into local Pi `auth.json`, `signed-in.json`, and `models-store.json`. |
| `pi_auth_path` | auto-detected (`~/.room-seats/pi-accounts/auth.json` or `~/.pi/agent/auth.json`) | Target Pi `auth.json` path (preserves symlinks and uses `proper-lockfile` `.lock` directories). |
| `pi_session_globs` | auto-detected | Glob patterns for local Pi `.jsonl` session logs indexed into the 5-window telemetry table. |
| `auto_rotate` | `false` | Automatically switches native Pi `auth.json` to the healthiest standby account on 0% quota, `429` cooldown, or 7-day sign-in expiry. |
| `min_token_interval` | `"0s"` | Minimum per-account delay between Mode B requests. |
| `max_token_interval` | `"0s"` | Maximum jittered per-account delay between Mode B requests. |
| `proxy_url` | inherits host `proxy-url` | Outbound HTTP/HTTPS/SOCKS5 proxy URL configured on the Pi runtime sidecar's `undici` dispatcher. |
| `pilot_end_date` | `"2027-01-09"` | Pilot end date (`YYYY-MM-DD`) displayed in the Usage header countdown. |

## Usage Dashboard & Sign-In

Open CLIProxyAPI Management Center and select **Google Ultra** from the sidebar (`/v0/resource/plugins/google-ultra-cpa/usage`):

1. **Runtime verification or 1-click install**: If Pi is not installed yet, click **Install Official Pi Runtime**.
2. **Add accounts**: Click **+ Add Account** → **Generate Google AI Ultra Sign-In Link** to authenticate through Pi's official OAuth flow. On desktop browsers, loopback callback completes automatically; on remote SSH/Docker servers where `127.0.0.1` is on the server, paste the browser's `http://127.0.0.1:...` redirect URL into step 2. You can also import an existing Pi `auth.json` under the **Import Pi auth.json** tab.
3. **Monitor monthly allowance & telemetry**: Inspect per-account `remainingPercentage` bars, `resetTime`, per-model share (`modelUsages`) from `GET https://generativelanguage.googleapis.com/v1alpha:getUsagePerUserQuota`, 7-day re-auth countdowns, and rolling `1m` / `5h` / `24h` / `7d` / `Current month` token and `429` metrics across English (`en`), Vietnamese (`vi`), and Simplified Chinese (`zh-CN`) in warm paper, white, and dark themes.

## Verification

```bash
go vet ./...
go test -race -count=1 ./...
```

## License

MIT
