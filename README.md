# Google AI Ultra for CLIProxyAPI

Use your personal **Google AI Ultra** plan with [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) and local coding agents. Run Gemini 4 Neon, Carbon, or Hydrogen with a 1M-token context window. Check your remaining quota, reset date, and busiest hours in Management Center.

[Install with your agent](#1-shot-install-prompt) · [Install manually](#manual-quickstart) · [Using Google AI Pro?](#does-this-work-with-google-ai-pro)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/dashboard-en-dark.png">
  <img src="docs/assets/dashboard-en-light.png" alt="Google AI Ultra dashboard with sample data: 26.2% remaining, requests by model over 24 hours, and three accounts.">
</picture>

**Got a 403 in Antigravity?** [Google's coding-agent pilot](https://aistudio.google.com/docs/google-ai-plan-in-other-apps) gives eligible Ultra accounts a separate monthly Gemini 4 allowance. [Antigravity](https://antigravity.google/docs/faq/) uses different credentials and limits. A 403 there does not tell you whether you can still use the monthly allowance. Sign in through Pi on this machine to check.

## 1-shot install prompt

Paste this into Claude Code, Codex, T3 Code, OpenCode, Cursor, or Pi on the machine that runs CLIProxyAPI. The prompt installs the latest published release, not a development build.

```text
Install google-ultra-cpa from
https://github.com/jessebldr/google-ultra-cpa-plugin/releases/latest.
Work only on my local CLIProxyAPI instance. Never print secrets, read my Pi
credentials, or perform Google sign-in.

1. Find the running binary, systemd unit, or Docker Compose service and its
   actual config.yaml and plugins directory. Check CLIProxyAPI v8.1+ with
   plugin support, management access, service user, OS, CPU, and libc inside
   the execution environment. Stop for ambiguity, missing management setup,
   unrelated disabled plugins that would become active, or an unsupported build.
2. Check node >=22.19.0 there. Check for Pi or npm. In a minimal Alpine or
   scratch image, first verify the Linux library can load with its glibc
   dependencies. Host Node does not count. Without Node, offer Direct Pi log
   monitoring only: endpoint_bridge: false, sync_native_pi: false, read-only
   mounted Pi sessions via pi_session_globs and a separate writable private
   vault_dir. Sign-in, live quota, and proxy calls require Node and Pi.
   Ask before changing the image or adding mounts.
3. Resolve the latest release once. Download checksums.txt and
   google-ultra-cpa_<version>_<os>_<arch>.zip from that release. Strip the
   leading v. Use linux or darwin with amd64 or arm64, or windows with amd64
   only. Match the exact filename in checksums.txt. Verify SHA-256 before
   extraction. Stop on any mismatch. Stage only google-ultra-cpa.so (Linux),
   .dylib (macOS), or .dll (Windows).
4. Compare the installed library and settings. Skip unchanged files. Before
   changes, back up config.yaml as config.yaml.bak-<timestamp>, the old library,
   and any affected Compose file. Keep permissions. Merge plugins.enabled: true
   and plugins.configs.google-ultra-cpa.enabled: true into YAML without replacing
   other keys or comments. Preserve plugins.dir and existing mode. For a new
   install, select Direct Pi with endpoint_bridge: false. Keep the vault outside
   the CLIProxyAPI auth directory. Mount the plugins directory read-only in
   Compose if missing. Validate YAML and any Compose changes without printing
   secrets.
5. Ask before interrupting the service. Stop only the identified instance
   before replacing its library. Install into the configured plugins directory.
   Recreate the Compose service if its mounts changed. Otherwise restart only
   that instance if needed. Verify HTTP 200 and the Google AI Ultra page at
   /v0/resource/plugins/google-ultra-cpa/usage on its actual local base URL.
   On failure restore the prior files and service state. Print the exact
   Management Center and dashboard URLs, installed version, mode, and backup
   paths. Leave browser sign-in to me.
```

## Manual quickstart

Use CLIProxyAPI v8.1 or later with plugin support and a management key. Install Node.js 22.19.0 or later alongside CLIProxyAPI. Include npm if you want the dashboard to install Pi.

1. Download `checksums.txt` from the [latest release](https://github.com/jessebldr/google-ultra-cpa-plugin/releases/latest).
2. Download the matching `google-ultra-cpa_<version>_<os>_<arch>.zip` from the same release.
3. Compare the ZIP's SHA-256 digest with its exact entry in `checksums.txt`.
4. Stop if the digests differ.
5. Back up `config.yaml` and any existing plugin library.
6. Stop CLIProxyAPI.
7. Extract the library into the configured plugin directory.
8. Merge these keys into `config.yaml` without replacing other plugin settings.

   ```yaml
   plugins:
     enabled: true
     dir: plugins
     configs:
       google-ultra-cpa:
         enabled: true
         endpoint_bridge: false
   ```

9. Start CLIProxyAPI.
10. Open **Google Ultra** in Management Center at `/management.html`.
11. Select **Install Official Pi Runtime** if the button appears.
12. Select **Add Account**.
13. Select **Create sign-in link**.
14. Select **Open Google sign-in**.
15. Sign in with the personal Google account that owns the Ultra subscription.
16. Paste the full redirect URL into the dashboard if your remote browser cannot reach `localhost`.
17. Select **Finish sign-in** after a manual redirect.

The dashboard is at `/v0/resource/plugins/google-ultra-cpa/usage`. **Monthly Quota** shows the named account. **Activity** counts requests across accounts, including local Pi sessions and proxy calls. **Cache Hit** divides cached input tokens by all input tokens. A dash means no measurement, not zero.

For the same counts as JSON, use the authenticated `GET /v0/management/plugins/google-ultra-cpa/usage/view?format=json` endpoint. The `series` field contains twelve two-hour intervals for `24h` and seven 24-hour intervals for `7d`. Both windows end at the time of the request.

## Does this work with Google AI Pro?

No. Google checks your plan at sign-in. The [pilot for Pi, OpenCode, OpenClaw, Hermes Agent, and other eligible apps](https://aistudio.google.com/docs/google-ai-plan-in-other-apps) requires a personal Ultra subscription. Shared family members do not qualify.

For Google AI Pro (about $20/month in the US), use the Antigravity provider in [T3 Code](https://t3.codes) or configure [the official `agy acp` server](https://antigravity.google/docs/cli/acp/) in Zed or JetBrains. [Paid Pro plans](https://antigravity.google/docs/plans/) include Gemini 4 Neon and Carbon. Avoid proxies that extract Antigravity OAuth tokens. Google can suspend Antigravity access.

## How Pi connects

```mermaid
flowchart LR
    D[Direct Pi] --> P[Pi CLI]
    P --> G[Google AI Ultra]
    A[Local agent] --> B[CLIProxyAPI /v1]
    B --> R[Pi runtime on Node.js]
    R --> G
    P -. Session logs .-> U[Usage dashboard]
    B -. Request counts .-> U
    G -. Monthly quota .-> U
```

**Direct Pi** keeps all model calls in the native Pi CLI. **Local /v1 Proxy** sends requests through the unmodified official [`@earendil-works/pi-coding-agent`](https://www.npmjs.com/package/@earendil-works/pi-coding-agent) runtime. The plugin's Node.js worker uses Pi for sign-in, token refresh, and model streams. It reads quota with Pi's authorization header. The plugin embeds no extracted Google OAuth client ID or secret and does not imitate Pi's TLS fingerprint in Go.

Pi uses PKCE and binds the session to an ECDSA P-256 key with [DPoP (RFC 9449)](https://www.rfc-editor.org/rfc/rfc9449). Sign in again every seven days. **Never copy `auth.json` between machines.** Use **Import auth.json** only for credentials that Pi created on this machine.

This MIT plugin is independent of Google and Pi. Google lists Pi, not this plugin or its proxy, as an eligible app. [Google warns that unofficial plugins and proxies can lose access](https://aistudio.google.com/docs/google-ai-plan-in-other-apps).

## Models

The proxy supports `/v1/models`, `/v1/chat/completions`, `/v1/responses`, and `/v1/messages`. Each model accepts a context of 1,048,576 tokens and up to 65,536 output tokens.

| Model ID | Thinking levels |
| --- | --- |
| `gemini-4-carbon` | `low`, `medium`, `high` |
| `gemini-4-neon` | `low`, `medium`, `high`, `xhigh` |
| `gemini-4-hydrogen` | `low`, `medium`, `high`, `xhigh` |
| `gemini-3.5-flash-lite` | `minimal`, `low`, `medium`, `high` |
| `gemini-flash-lite-latest` | Alias for `gemini-3.5-flash-lite` |

## Configuration

Set these keys under `plugins.configs.google-ultra-cpa`. The quickstart selects Direct Pi. Without `endpoint_bridge`, a fresh installation defaults to the local proxy.

| Key | Default | Purpose |
| --- | --- | --- |
| `enabled` | `false` | Load the plugin when `plugins.enabled` is also `true`. |
| `endpoint_bridge` | `true` | Publish Ultra models on `/v1`. Set `false` for Direct Pi. |
| `sync_native_pi` | `true` for Direct Pi, `false` for the proxy | Write the selected account to Pi's local credential files. |
| `auto_rotate` | `false` | Switch to a standby Pi account on expiry, cooldown, or exhausted quota. Requires native sync. |
| `pi_session_globs` | Local Pi session directories | Read matching `.jsonl` files for activity. Proxy counts cover the current process only. |
| `vault_dir` | `~/.local/share/google-ultra-cpa/vault` | Store private grants and managed Pi files outside the CLIProxyAPI auth directory. |
| `pi_auth_path` | Detected Pi `auth.json` | Select the file for native account changes. |
| `pi_signed_in_path`, `pi_models_store_path` | Beside `auth.json` | Override Pi's `signed-in.json` and `models-store.json` paths. |
| `auto_bootstrap_pi` | `false` | Install Pi from npm at startup if missing. |
| `pi_npm_version` | `1.10.0` | Pin the managed Pi version. |
| `pi_package_dir`, `pi_binary` | Auto-detected | Locate an existing Pi package or CLI. |
| `node_binary`, `npm_binary` | Auto-detected | Override the Node.js and npm paths. |
| `min_token_interval`, `max_token_interval` | `0s` | Set the delay range between proxy requests per account. |
| `proxy_url` | Host proxy | Set the outbound proxy for the Pi worker. |
| `pilot_end_date` | `2027-01-09` | Set the date in the plugin status response. This does not extend access. |

## Build from source

Use Go 1.26 or later and a C compiler. This example builds the Linux library. Use `.dylib` on macOS or `.dll` with MinGW-w64 on Windows.

```sh
go vet ./...
go test -race -count=1 ./...
CGO_ENABLED=1 go build -trimpath -buildmode=c-shared -o google-ultra-cpa.so ./cmd/google-ultra-plugin
```

[MIT license](LICENSE)
