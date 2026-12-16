package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/piquota"
	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pistore"
	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pitelemetry"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

func decodeEnvelopeResult[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if !env.OK {
		t.Fatalf("expected ok envelope, got error: %+v", env.Error)
	}
	var out T
	if err := json.Unmarshal(env.Result, &out); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	return out
}

func TestZeroInferenceProxyingComplianceAndPanicContainment(t *testing.T) {
	root := t.TempDir()
	initCfg := "active_auth_path: " + filepath.Join(root, "auth.json") + "\n" +
		"profiles_dir: " + filepath.Join(root, "profiles") + "\n" +
		"session_globs:\n  - " + filepath.Join(root, "*.jsonl") + "\n"
	initReq, _ := json.Marshal(lifecycleRequest{ConfigYAML: []byte(initCfg)})
	defer pluginPlane.shutdown()

	raw, err := callHandler(pluginabi.MethodPluginRegister, initReq)
	if err != nil {
		t.Fatalf("MethodPluginRegister: %v", err)
	}
	reg := decodeEnvelopeResult[registration](t, raw)
	if reg.Capabilities.ModelProvider || reg.Capabilities.AuthProvider || reg.Capabilities.Executor || reg.Capabilities.QuotaProvider {
		t.Fatalf("compliance violation: inference/auth/model/quota capabilities must be false, got %+v", reg.Capabilities)
	}
	if !reg.Capabilities.ManagementAPI {
		t.Fatalf("expected ManagementAPI capability true")
	}

	modelsRaw, err := callHandler(pluginabi.MethodModelStatic, []byte(`{}`))
	if err != nil {
		t.Fatalf("MethodModelStatic: %v", err)
	}
	models := decodeEnvelopeResult[pluginapi.ModelResponse](t, modelsRaw)
	if len(models.Models) != 0 {
		t.Fatalf("expected 0 static models advertised, got %d", len(models.Models))
	}

	for _, execMethod := range []string{
		pluginabi.MethodExecutorExecute,
		pluginabi.MethodExecutorExecuteStream,
		pluginabi.MethodExecutorCountTokens,
		pluginabi.MethodExecutorHTTPRequest,
	} {
		_, execErr := callHandler(execMethod, []byte(`{}`))
		if execErr == nil {
			t.Fatalf("expected %s to be refused", execMethod)
		}
		if statusErr, ok := execErr.(interface{ StatusCode() int }); !ok || statusErr.StatusCode() != http.StatusForbidden {
			t.Fatalf("expected HTTP 403 for %s, got %v", execMethod, execErr)
		}
	}

	// Verify panic containment inside callHandler.
	orig := dispatchFunc
	dispatchFunc = func(string, []byte) ([]byte, error) {
		panic("simulated handler panic")
	}
	_, panicErr := callHandler("management.handle", nil)
	dispatchFunc = orig
	if panicErr == nil || !strings.Contains(panicErr.Error(), "internal error") {
		t.Fatalf("expected recovered internal error, got %v", panicErr)
	}
}

func TestStaticShellCSPAndAllLanguagePacks(t *testing.T) {
	reqBytes, _ := json.Marshal(pluginapi.ManagementRequest{
		Method: http.MethodGet,
		Path:   resourceBasePath + usageResourcePath,
	})
	raw1, err := handleManagement(reqBytes)
	if err != nil {
		t.Fatalf("handleUsageShell 1: %v", err)
	}
	raw2, err := handleManagement(reqBytes)
	if err != nil {
		t.Fatalf("handleUsageShell 2: %v", err)
	}
	resp1 := decodeEnvelopeResult[pluginapi.ManagementResponse](t, raw1)
	resp2 := decodeEnvelopeResult[pluginapi.ManagementResponse](t, raw2)

	if string(resp1.Body) != string(resp2.Body) {
		t.Fatalf("resource shell must return identical static bytes on every request")
	}
	csp := resp1.Headers.Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors 'self'") {
		t.Fatalf("unexpected CSP header: %s", csp)
	}

	scriptRe := regexp.MustCompile(`(?s)<script>(.*)</script>`)
	m := scriptRe.FindSubmatch(resp1.Body)
	if len(m) != 2 {
		t.Fatalf("expected exactly one inline script in shell")
	}
	sum := sha256.Sum256(m[1])
	expectedHash := "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
	if !strings.Contains(csp, expectedHash) {
		t.Fatalf("CSP %q does not match inline script hash %q", csp, expectedHash)
	}

	// Ensure every language pack has every key in English and renders cleanly without "!key" sentinels.
	enKeys := usagePageTextPacks[usageLangEN]
	for _, lang := range []string{usageLangEN, usageLangVI, usageLangZH} {
		pack := usagePageTextPacks[lang]
		for k := range enKeys {
			if got := pack.get(k); strings.HasPrefix(got, "!") {
				t.Fatalf("language pack %s is missing key %q", lang, k)
			}
		}
	}

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	fixture := dashboardData{
		PluginVersion:     "0.1.0",
		Provider:          pistore.ProviderID,
		InferenceProxying: false,
		GeneratedAt:       now,
		PilotEndDate:      "2027-01-09",
		PilotEndAt:        time.Date(2027, 1, 9, 23, 59, 59, 0, time.UTC),
		AutoRotate:        true,
		ActiveAccountID:   "ultra-11112222",
		IndexedFiles:      42,
		FleetQuota: fleetQuotaSummary{
			ReportingAccounts: 2,
			CapacityPercent:   200,
			RemainingPercent:  179,
			UsedPercent:       21,
			AverageRemaining:  89.5,
			AverageUsed:       10.5,
			SoonestReset:      "2027-01-01T08:00:00Z",
		},
		Accounts: []accountDashboardView{
			{
				Summary: pistore.ProfileSummary{
					ID:              "ultra-11112222",
					Label:           "Primary Ultra",
					Note:            "Main coordinator pool",
					Email:           "operator@example.com",
					DpopThumbprint:  "1111222233334444",
					Active:          true,
					SignedInAt:      now.Add(-36 * time.Hour),
					ReauthDueAt:     now.Add(132 * time.Hour),
					AccessExpiresAt: now.Add(42 * time.Minute),
					AccessTokenLive: true,
					HealthState:     "active",
				},
				Quota: piquota.Snapshot{
					Available:           true,
					RemainingPercentage: 87,
					UsedPercentage:      13,
					ResetTime:           "2027-01-01T08:00:00Z",
					FetchedAt:           now,
					ModelUsages: []piquota.ModelShare{
						{ModelID: "gemini-4-carbon", UsedPercentage: 99.9},
						{ModelID: "gemini-4-hydrogen", UsedPercentage: 0.1},
					},
				},
				Telemetry: pitelemetry.UsageRollup{
					Last1m:       pitelemetry.WindowCounters{Requests: 3, TotalTokens: 18400},
					Last5h:       pitelemetry.WindowCounters{Requests: 48, TotalTokens: 612000},
					Last24h:      pitelemetry.WindowCounters{Requests: 112, TotalTokens: 1490000},
					Last7d:       pitelemetry.WindowCounters{Requests: 410, TotalTokens: 5820000},
					CurrentMonth: pitelemetry.WindowCounters{Requests: 520, InputTokens: 6100000, OutputTokens: 480000, CachedTokens: 920000, ThinkingTokens: 310000, TotalTokens: 7500000},
					Models: []pitelemetry.ModelCounters{
						{ModelID: "gemini-4-carbon", Requests: 515, ThinkingTokens: 308000, TotalTokens: 7450000},
					},
				},
			},
			{
				Summary: pistore.ProfileSummary{
					ID:             "ultra-99998888",
					Label:          "Aleksandra Wiśniewska-Kowalczyk Long Standby Pool",
					Note:           "bartholomew.fitzgerald@northwind-industries-holdings.example.com",
					DpopThumbprint: "9999888877776666",
					Active:         false,
					SignedInAt:     now.Add(-6 * 24 * time.Hour),
					ReauthDueAt:    now.Add(18 * time.Hour),
					ReauthWarning:  true,
					HealthState:    "warning",
				},
				Quota: piquota.Snapshot{
					Available:           true,
					RemainingPercentage: 92,
					UsedPercentage:      8,
					ResetTime:           "2027-01-01T08:00:00Z",
					FetchedAt:           now,
				},
				Telemetry: pitelemetry.UsageRollup{
					Errors: pitelemetry.ErrorSummary{
						Burst429Count:    2,
						LastErrorAt:      now.Add(-25 * time.Minute),
						LastErrorMessage: "429 RESOURCE_EXHAUSTED per-minute rate limit",
					},
				},
			},
		},
		FleetTelemetry: pitelemetry.UsageRollup{
			Last1m:       pitelemetry.WindowCounters{Requests: 3, TotalTokens: 18400},
			Last5h:       pitelemetry.WindowCounters{Requests: 48, TotalTokens: 612000},
			Last24h:      pitelemetry.WindowCounters{Requests: 112, TotalTokens: 1490000},
			Last7d:       pitelemetry.WindowCounters{Requests: 410, TotalTokens: 5820000},
			CurrentMonth: pitelemetry.WindowCounters{Requests: 520, InputTokens: 6100000, OutputTokens: 480000, CachedTokens: 920000, ThinkingTokens: 310000, TotalTokens: 7500000},
		},
	}

	for _, lang := range []string{"en", "vi", "zh-CN"} {
		frag, err := renderUsageFragment(fixture, lang)
		if err != nil {
			t.Fatalf("renderUsageFragment(%s): %v", lang, err)
		}
		htmlStr := string(frag)
		if strings.Contains(htmlStr, "<!") && !strings.Contains(htmlStr, "<!--email_off-->") {
			t.Fatalf("expected email_off comment in %s fragment", lang)
		}
		if strings.Contains(strings.ToLower(htmlStr), "<script") {
			t.Fatalf("authenticated HTML fragment must never contain <script>")
		}
		if missing := regexp.MustCompile(`![a-z_]+`).FindString(htmlStr); missing != "" {
			t.Fatalf("untranslated key marker %q found in %s fragment", missing, lang)
		}
		if !strings.Contains(htmlStr, "87%") || !strings.Contains(htmlStr, "99.9%") {
			t.Fatalf("expected upstream quota figures in %s fragment", lang)
		}
		if dumpDir := strings.TrimSpace(os.Getenv("PI_ULTRA_DUMP_PREVIEW_DIR")); dumpDir != "" && lang == "en" {
			writeRenderedPreviews(t, dumpDir, htmlStr)
		}
	}
}

func writeRenderedPreviews(t *testing.T, dir, fragment string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	css := panelBaseCSS + usageShellCSS

	// 1. Dashboard view (with first account expanded so both summary table and 5-window detail pane are visible).
	expandedFrag := strings.Replace(fragment, `aria-expanded="false" aria-controls="ultra-detail-0"`, `aria-expanded="true" aria-controls="ultra-detail-0"`, 1)
	expandedFrag = strings.Replace(expandedFrag, `<tr class="meta" id="ultra-detail-0" hidden>`, `<tr class="meta" id="ultra-detail-0">`, 1)

	dashBody := fillShellSlots(`<main class="page">
  <header class="page-head">
    <div class="head-copy">
      <div class="title-row">
        <span class="brand-mark"><img src="{{logo}}" alt="" width="24" height="24"></span>
        <h1 class="page-title">Pi Ultra</h1>
      </div>
      <p class="intro">Multi-account control plane and usage observatory for Pi’s official Google AI Ultra sign-in. Model calls run directly from Pi.</p>
    </div>
    <div class="head-actions">
      <button type="button" class="pill primary">{{icon:plus}}<span>Add account</span></button>
      <button type="button" class="pill secondary toggle-on" aria-pressed="true">{{icon:repeat}}<span>Auto-rotate: On</span></button>
      <button type="button" class="pill secondary">{{icon:refresh}}<span>Reload all</span></button>
    </div>
  </header>
  ` + expandedFrag + `
</main>`)
	dashBody = strings.Replace(dashBody, `<div class="tools-slot"></div>`, fillShellSlots(`<div class="tools">
    <div class="filters" role="group" aria-label="Filter accounts">
      <button type="button" class="filter" aria-pressed="true"><span>All</span><span class="count">2</span></button>
      <button type="button" class="filter" aria-pressed="false"><span>Ready</span><span class="count">1</span></button>
      <button type="button" class="filter" aria-pressed="false"><span>Needs attention</span><span class="count">1</span></button>
      <button type="button" class="filter" aria-pressed="false"><span>Disabled</span><span class="count">0</span></button>
    </div>
    <div class="finders">
      <span class="search">{{icon:search}}<input type="search" placeholder="Label, note, email or DPoP ID"></span>
      <label class="sort"><span>Sort</span><span class="select"><select><option>Active first</option></select>{{icon:chevron}}</span></label>
    </div>
  </div>`), 1)

	formatScript := `<script>
(function(){
  var longFmt = new Intl.DateTimeFormat('en', { dateStyle: 'medium', timeStyle: 'short' });
  var shortFmt = new Intl.DateTimeFormat('en', { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
  var now = new Date('2026-12-16T12:00:00Z').getTime();
  function spell(ms){
    var total = Math.floor(ms / 1000), d = Math.floor(total / 86400), h = Math.floor((total % 86400) / 3600), m = Math.floor((total % 3600) / 60);
    return d > 0 ? (d + 'd ' + h + 'h') : (h > 0 ? (h + 'h ' + m + 'm') : Math.max(m, 1) + 'm');
  }
  document.querySelectorAll('time[datetime]').forEach(function(n){
    var p = new Date(n.getAttribute('datetime'));
    if (isNaN(p.getTime())) return;
    n.textContent = (n.hasAttribute('data-short') ? shortFmt : longFmt).format(p);
    var kind = n.getAttribute('data-countdown');
    if (kind && !n.classList.contains('sr')) {
      var left = p.getTime() - now;
      var b = document.createElement('span');
      b.className = left <= 0 ? 'countdown expired' : (left < (kind === 'left' ? 48*3600*1000 : 3600*1000) ? 'countdown soon' : 'countdown');
      b.textContent = left <= 0 ? 'due now' : (kind === 'left' ? spell(left) + ' left' : 'in ' + spell(left));
      n.parentNode.appendChild(b);
    }
  });
})();
</script>`

	dashHTML := "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><style>" + css + "</style></head><body>" + dashBody + formatScript + "</body></html>"
	if err := os.WriteFile(filepath.Join(dir, "dashboard.html"), []byte(dashHTML), 0o644); err != nil {
		t.Fatal(err)
	}
	dashDarkHTML := "<!doctype html><html lang=\"en\" data-panel-theme=\"dark\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><style>" + css + "</style></head><body>" + dashBody + formatScript + "</body></html>"
	if err := os.WriteFile(filepath.Join(dir, "dashboard-dark.html"), []byte(dashDarkHTML), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Sign-in Dialog Step 2 (showing official Google OAuth URL, Unpaid Services notice, and loopback callback paste input).
	dialogBody := fillShellSlots(`<div style="padding:28px 16px;display:flex;justify-content:center">
  <section class="dialog" role="dialog" aria-labelledby="dlg-t">
    <header class="head">
      <span class="glyph"><img src="{{logo}}" alt="" width="22" height="22"></span>
      <span class="head-text"><h2 id="dlg-t" class="dialog-title">Sign in to Google AI Ultra (Pi)</h2><span class="caption">pi auth login google-ai-ultra --no-browser</span></span>
      <button type="button" class="icon-btn close" aria-label="Close">{{icon:x}}</button>
    </header>
    <div class="body">
      <div class="stack">
        <ol class="steps">
          <li class="step"><span class="step-index" aria-hidden="true"></span><div class="step-body">
            <p class="step-title">Approve Pi in your browser with Google</p>
            <p class="step-hint">Open the official Google OAuth link below and allow access with the account that holds your Google AI Ultra plan.</p>
            <div class="url-field"><span class="url-text">https://accounts.google.com/o/oauth2/v2/auth?client_id=pi-desktop-app&amp;redirect_uri=http%3A%2F%2F127.0.0.1%3A43198%2Foauth2callback&amp;response_type=code&amp;scope=openid+email+profile+https%3A%2F%2Fwww.googleapis.com%2Fauth%2Fgenerative-language.peruserquota</span><button type="button" class="icon-btn" aria-label="Copy link">{{icon:copy}}</button></div>
            <div class="btn-row">
              <a class="pill primary" href="#open"><span>Open Google sign-in</span>{{icon:external}}</a>
              <button type="button" class="pill secondary">{{icon:copy}}<span>Copy link</span></button>
            </div>
            <div class="notice-box">{{icon:info}}<div><span>Requests on the Google AI Ultra plan follow Google's Unpaid Services terms: Google may log and review prompts and responses.</span> <a href="https://ai.google.dev/gemini-api/terms#unpaid-services">Unpaid Services terms</a></div></div>
          </div></li>
          <li class="step"><span class="step-index" aria-hidden="true"></span><div class="step-body">
            <p class="step-title">Paste the loopback callback URL (if signing in from another device)</p>
            <p class="step-hint">If your browser runs on this host, sign-in completes on its own. If your browser is on another machine and lands on a 127.0.0.1 error page, copy its full address bar URL and paste it here:</p>
            <div class="stack-tight">
              <input type="text" value="http://127.0.0.1:43198/oauth2callback?state=8f2a9c4b...&amp;code=4/0AVGzR1B..." readonly>
              <button class="pill primary wide" type="button"><span>Complete sign-in</span></button>
            </div>
          </div></li>
        </ol>
      </div>
    </div>
    <footer class="bar"><p class="status"><span class="tone" data-tone="wait"></span><span>Waiting for Google approval or pasted callback URL…</span></p></footer>
  </section>
</div>`)
	dialogHTML := "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><style>" + css + "</style></head><body>" + dialogBody + "</body></html>"
	if err := os.WriteFile(filepath.Join(dir, "login-dialog.html"), []byte(dialogHTML), 0o644); err != nil {
		t.Fatal(err)
	}
	dialogDarkHTML := "<!doctype html><html lang=\"en\" data-panel-theme=\"dark\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><style>" + css + "</style></head><body>" + dialogBody + "</body></html>"
	if err := os.WriteFile(filepath.Join(dir, "login-dialog-dark.html"), []byte(dialogDarkHTML), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestManagementRoutesEndToEndV0AndV8(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mock pi script runs on Unix")
	}
	root := t.TempDir()
	mockPi := filepath.Join(root, "mock-pi.sh")
	script := `#!/bin/sh
set -eu
if [ "$1" = "auth" ] && [ "$2" = "login" ]; then
  printf 'Open this URL to sign in:\n  https://accounts.google.com/o/oauth2/v2/auth?client_id=c&redirect_uri=http%%3A%%2F%%2F127.0.0.1%%3A49876%%2Foauth2callback&state=e2e-state-99&nonce=n\n'
  printf 'Paste URL: '
  IFS= read -r url
  cat > "$PI_CODING_AGENT_DIR/auth.json" <<'EOF'
{"google-ai-ultra":{"type":"oauth","access":"e2e-access-1","refresh":"e2e-refresh-1","expires":1999999999000,"dpopKey":{"kty":"EC","crv":"P-256","x":"e2ex","y":"e2ey","d":"e2ed"}}}
EOF
  exit 0
fi
exit 1
`
	if err := os.WriteFile(mockPi, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	quotaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"remainingPercentage":87,"resetTime":"2027-01-01T08:00:00Z","modelUsages":[{"modelId":"gemini-4-carbon","usedPercentage":100}]}`))
	}))
	defer quotaSrv.Close()

	cfgYAML := "plugins:\n  configs:\n    pi-ultra-cpa:\n" +
		"      active_auth_path: " + filepath.Join(root, "auth.json") + "\n" +
		"      profiles_dir: " + filepath.Join(root, "profiles") + "\n" +
		"      signed_in_path: " + filepath.Join(root, "signed-in.json") + "\n" +
		"      models_store_path: " + filepath.Join(root, "models-store.json") + "\n" +
		"      session_globs:\n        - " + filepath.Join(root, "sessions", "**", "*.jsonl") + "\n" +
		"      pi_binary: " + mockPi + "\n"

	regPayload, _ := json.Marshal(lifecycleRequest{ConfigYAML: []byte(cfgYAML)})
	if _, err := callHandler(pluginabi.MethodPluginReconfigure, regPayload); err != nil {
		t.Fatalf("reconfigure: %v", err)
	}
	pluginPlane.quota.Endpoint = quotaSrv.URL + "/v1alpha:getUsagePerUserQuota"

	// 1. Start login via /v8/management/...
	startReq, _ := json.Marshal(pluginapi.ManagementRequest{
		Method: http.MethodPost,
		Path:   "/v8/management/plugins/pi-ultra/login/start",
		Body:   []byte(`{"label":"Alpha Account","note":"First","activate":true}`),
	})
	startRaw, err := handleManagement(startReq)
	if err != nil {
		t.Fatalf("login/start: %v", err)
	}
	startResp := decodeEnvelopeResult[pluginapi.ManagementResponse](t, startRaw)
	if startResp.StatusCode != http.StatusOK {
		t.Fatalf("login/start HTTP %d: %s", startResp.StatusCode, string(startResp.Body))
	}
	var sessionView struct {
		SessionID string `json:"session_id"`
		AuthURL   string `json:"auth_url"`
	}
	_ = json.Unmarshal(startResp.Body, &sessionView)
	if sessionView.SessionID == "" || !strings.Contains(sessionView.AuthURL, "e2e-state-99") {
		t.Fatalf("unexpected login start view: %+v", sessionView)
	}

	// 2. Submit callback via /v0/management/...
	cbBody, _ := json.Marshal(map[string]string{
		"session_id":   sessionView.SessionID,
		"callback_url": "http://127.0.0.1:49876/oauth2callback?code=e2e-code&state=e2e-state-99",
	})
	cbReq, _ := json.Marshal(pluginapi.ManagementRequest{
		Method: http.MethodPost,
		Path:   "/v0/management/plugins/pi-ultra/login/callback",
		Body:   cbBody,
	})
	cbRaw, err := handleManagement(cbReq)
	if err != nil {
		t.Fatalf("login/callback: %v", err)
	}
	cbResp := decodeEnvelopeResult[pluginapi.ManagementResponse](t, cbRaw)
	if cbResp.StatusCode != http.StatusOK {
		t.Fatalf("login/callback HTTP %d: %s", cbResp.StatusCode, string(cbResp.Body))
	}

	// 3. Query status JSON via /v8/management/...
	statusReq, _ := json.Marshal(pluginapi.ManagementRequest{
		Method: http.MethodGet,
		Path:   "/v8/management/plugins/pi-ultra/status",
		Query:  url.Values{},
	})
	statusRaw, err := handleManagement(statusReq)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	statusResp := decodeEnvelopeResult[pluginapi.ManagementResponse](t, statusRaw)
	if !strings.Contains(string(statusResp.Body), `"remaining_percentage":87`) ||
		!strings.Contains(string(statusResp.Body), `"inference_proxying":false`) {
		t.Fatalf("unexpected status JSON: %s", string(statusResp.Body))
	}
}
