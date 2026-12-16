package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

func testCred(seed string, exp time.Time) ultravault.PiCredential {
	return ultravault.PiCredential{
		Type:    "oauth",
		Access:  "tok-" + seed,
		Refresh: "ref-" + seed,
		Expires: exp.UnixMilli(),
		DpopKey: ultravault.DpopJWK{
			Kty: "EC",
			Crv: "P-256",
			X:   "WKn-ZIGevcwGIyyrzFoZNBdaq9_TsqzGl96oc0CWuis",
			Y:   "y77t-RvAHRKTsSGdIYUfweuOvwrvDD-Q3Hv5J0fSKbE",
			D:   "Hndv7Zi5_ke_l948661f7631f7631f7631f7631f763",
		},
	}
}

func decodeOK[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal envelope: %v", err)
	}
	if !env.OK {
		t.Fatalf("expected OK envelope, got error: %+v", env.Error)
	}
	var out T
	if err := json.Unmarshal(env.Result, &out); err != nil {
		t.Fatalf("unmarshal result: %v (%s)", err, string(env.Result))
	}
	return out
}

func TestModeTransitionsProjectionsExecutionQuotaUIAndPanicContainment(t *testing.T) {
	ctrl = newPluginController()
	defer ctrl.QuiesceAndStop()

	now := time.Now().UTC().Truncate(time.Second)
	clockNow = func() time.Time { return now }
	defer func() { clockNow = func() time.Time { return time.Now().UTC() } }()

	// Local mock Google AI Ultra Quota + Interactions server (zero external network traffic).
	mockGoogle := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/quota":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"remainingPercentage":87,"resetTime":"2027-01-01T08:00:00Z","modelUsages":[{"modelId":"gemini-4-carbon","usedPercentage":99.9},{"modelId":"gemini-4-hydrogen","usedPercentage":0.1}]}`))
		case strings.Contains(r.URL.Path, "interactions:createPerUserQuota"):
			w.Header().Set("Content-Type", "text/event-stream")
			for _, ev := range []string{
				`{"event_type":"step.start","index":0,"step":{"type":"thought"}}`,
				`{"event_type":"step.delta","index":0,"delta":{"type":"thought_summary","content":{"type":"text","text":"Think first."}}}`,
				`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"SIG_LIVE_1"}}`,
				`{"event_type":"step.stop","index":0}`,
				`{"event_type":"step.start","index":1,"step":{"type":"model_output"}}`,
				`{"event_type":"step.delta","index":1,"delta":{"type":"text","text":"Hello from Google AI Ultra via official Pi runtime!"}}`,
				`{"event_type":"step.stop","index":1}`,
				`{"event_type":"interaction.completed","interaction":{"id":"int_ok_1","status":"completed","usage":{"total_input_tokens":15,"total_cached_tokens":3,"total_output_tokens":9,"total_thought_tokens":4,"total_tokens":31}}}`,
			} {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", ev)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockGoogle.Close()

	// Track simulated CPA host auth files across Mode A -> Mode B -> Mode A -> Mode B!
	var hostMu sync.Mutex
	hostFiles := make(map[string][]byte)
	activeCPAAuths := make(map[string]pluginapi.AuthData)

	setHostCallOverride(func(method string, req []byte) ([]byte, error) {
		switch method {
		case pluginabi.MethodHostAuthList:
			hostMu.Lock()
			entries := make([]pluginapi.HostAuthFileEntry, 0, len(hostFiles))
			for name := range hostFiles {
				entries = append(entries, pluginapi.HostAuthFileEntry{
					AuthIndex: name,
					Name:      name,
					Provider:  providerName,
					Type:      providerName,
				})
			}
			hostMu.Unlock()
			return okEnvelope(map[string]any{"files": entries})

		case pluginabi.MethodHostAuthGet:
			var g pluginapi.HostAuthGetRequest
			_ = json.Unmarshal(req, &g)
			hostMu.Lock()
			raw := hostFiles[g.AuthIndex]
			hostMu.Unlock()
			return okEnvelope(pluginapi.HostAuthGetResponse{AuthIndex: g.AuthIndex, Name: g.AuthIndex, JSON: raw})

		case pluginabi.MethodHostAuthSave:
			var s pluginapi.HostAuthSaveRequest
			_ = json.Unmarshal(req, &s)
			hostMu.Lock()
			hostFiles[s.Name] = append([]byte(nil), s.JSON...)
			hostMu.Unlock()

			// Mirror CPA's synchronous auth.parse callback on host.auth.save!
			parseReq, _ := json.Marshal(pluginapi.AuthParseRequest{
				FileName: s.Name,
				RawJSON:  s.JSON,
			})
			parseRaw, err := handleMethod(pluginabi.MethodAuthParse, parseReq)
			if err == nil {
				parsed := decodeOK[pluginapi.AuthParseResponse](t, parseRaw)
				hostMu.Lock()
				if parsed.Handled {
					if parsed.Auth.ID == "" {
						delete(activeCPAAuths, s.Name)
					} else {
						activeCPAAuths[s.Name] = parsed.Auth
					}
				}
				hostMu.Unlock()
			}
			return okEnvelope(pluginapi.HostAuthSaveResponse{Name: s.Name})
		}
		return okEnvelope(struct{}{})
	})
	defer func() { setHostCallOverride(nil) }()

	root := t.TempDir()
	vaultDir := filepath.Join(root, "vault")
	piAuthPath := filepath.Join(root, "pi", "auth.json")

	// 1. Register in Mode A (endpoint_bridge: false): Executor must be false, 0 CPA files created!
	cfgModeA := fmt.Sprintf(`
plugins:
  configs:
    google-ultra-cpa:
      endpoint_bridge: false
      vault_dir: %q
      pi_auth_path: %q
      sync_native_pi: true
      quota_endpoint_override: %q
      interactions_base_url_override: %q
`, vaultDir, piAuthPath, mockGoogle.URL+"/quota", mockGoogle.URL+"/v1beta")

	regBodyA, _ := json.Marshal(lifecycleRequest{ConfigYAML: []byte(cfgModeA)})
	rawRegA, err := callHandler(pluginabi.MethodPluginRegister, regBodyA)
	if err != nil {
		t.Fatalf("register Mode A: %v", err)
	}
	regA := decodeOK[registration](t, rawRegA)
	if !regA.Capabilities.Executor || !regA.Capabilities.ModelProvider {
		t.Fatalf("expected permanent Interactions Executor=true and ModelProvider=true (with Mode A gating auth/models/exec), got %+v", regA.Capabilities)
	}

	// Import an account via Management API in Mode A -> ZERO CPA AuthFiles created!
	credJSON, _ := json.Marshal(testCred("alpha", now.Add(time.Hour)))
	impBody, _ := json.Marshal(map[string]any{
		"action":          "import_credential",
		"label":           "Alpha Seat",
		"activate_in_pi":  true,
		"credential_json": string(credJSON),
	})
	rawImp, err := callHandler(pluginabi.MethodManagementHandle, mustJSON(pluginapi.ManagementRequest{
		Method: http.MethodPost,
		Path:   managementBasePath + actionRoutePath,
		Body:   impBody,
	}))
	if err != nil {
		t.Fatal(err)
	}
	impResp := decodeOK[pluginapi.ManagementResponse](t, rawImp)
	if impResp.StatusCode != http.StatusOK {
		t.Fatalf("import failed (%d): %s", impResp.StatusCode, string(impResp.Body))
	}
	var savedSummary ultravault.AccountSummary
	_ = json.Unmarshal(impResp.Body, &savedSummary)

	_ = ctrl.ReconcileCPAProjectionsNow()
	hostMu.Lock()
	cpaCountModeA := len(activeCPAAuths)
	fileCountModeA := len(hostFiles)
	hostMu.Unlock()
	if cpaCountModeA != 0 || fileCountModeA != 0 {
		t.Fatalf("Mode A created CPA scheduling files unexpectedly: active=%d files=%d", cpaCountModeA, fileCountModeA)
	}

	// Mode A must reject executor.execute with HTTP 403!
	if _, execErr := callHandler(pluginabi.MethodExecutorExecute, []byte(`{}`)); execErr == nil {
		t.Fatalf("expected Mode A executor.execute to fail with 403")
	} else if toEnvelopeError(execErr).HTTPStatus != http.StatusForbidden {
		t.Fatalf("expected HTTP 403 in Mode A, got %+v", toEnvelopeError(execErr))
	}

	// Invalid reconfigure (negative interval or non-loopback endpoint override) must be rejected!
	badCfg, _ := json.Marshal(lifecycleRequest{ConfigYAML: []byte(`min_token_interval: "-5s"`)})
	if _, badErr := callHandler(pluginabi.MethodPluginReconfigure, badCfg); badErr == nil {
		t.Fatalf("expected negative min_token_interval reconfigure to be rejected")
	}
	badURLCfg, _ := json.Marshal(lifecycleRequest{ConfigYAML: []byte(`quota_endpoint_override: "https://evil.example.com/quota"`)})
	if _, badErr := callHandler(pluginabi.MethodPluginReconfigure, badURLCfg); badErr == nil {
		t.Fatalf("expected non-loopback quota_endpoint_override to be rejected")
	}

	// 2. Reconfigure to Mode B (endpoint_bridge: true) -> Executor=true, 5 models published, secret-free projection created!
	cfgModeB := strings.Replace(cfgModeA, "endpoint_bridge: false", "endpoint_bridge: true", 1)
	rawRegB, err := callHandler(pluginabi.MethodPluginReconfigure, mustJSON(lifecycleRequest{ConfigYAML: []byte(cfgModeB)}))
	if err != nil {
		t.Fatalf("reconfigure Mode B: %v", err)
	}
	regB := decodeOK[registration](t, rawRegB)
	if !regB.Capabilities.Executor || len(regB.Capabilities.ExecutorInputFormats) != 1 || regB.Capabilities.ExecutorInputFormats[0] != "interactions" {
		t.Fatalf("unexpected Mode B capabilities: %+v", regB.Capabilities)
	}

	_ = ctrl.ReconcileCPAProjectionsNow()
	hostMu.Lock()
	cpaCountModeB := len(activeCPAAuths)
	var projAuth pluginapi.AuthData
	for _, a := range activeCPAAuths {
		projAuth = a
	}
	hostMu.Unlock()
	if cpaCountModeB != 1 {
		t.Fatalf("expected 1 active CPA projection in Mode B, got %d", cpaCountModeB)
	}
	if strings.Contains(string(projAuth.StorageJSON), "Hndv7Zi5") || strings.Contains(string(projAuth.StorageJSON), "ref-alpha") {
		t.Fatalf("projection StorageJSON leaked DPoP private key or refresh token: %s", string(projAuth.StorageJSON))
	}

	// model.for_auth in Mode B publishes all 5 models!
	rawModels, err := callHandler(pluginabi.MethodModelForAuth, mustJSON(pluginapi.AuthModelRequest{
		AuthID:      projAuth.ID,
		StorageJSON: projAuth.StorageJSON,
	}))
	if err != nil {
		t.Fatal(err)
	}
	modelsResp := decodeOK[pluginapi.ModelResponse](t, rawModels)
	if len(modelsResp.Models) != 5 {
		t.Fatalf("expected 5 Google AI Ultra models in Mode B, got %d", len(modelsResp.Models))
	}

	// Execute real warm Pi runtime inference on alias gemini-flash-lite-latest!
	if st := ctrl.rtMgr.Detect(t.Context()); st.Ready {
		execPayload := []byte(`{"model":"gemini-flash-lite-latest","input":[{"type":"user_input","content":[{"type":"text","text":"Say hello"}]}]}`)
		rawExec, err := callHandler(pluginabi.MethodExecutorExecute, mustJSON(pluginapi.ExecutorRequest{
			AuthID:      projAuth.ID,
			StorageJSON: projAuth.StorageJSON,
			Model:       "gemini-flash-lite-latest",
			Payload:     execPayload,
		}))
		if err != nil {
			t.Fatalf("Mode B executor.execute failed: %v", err)
		}
		execResp := decodeOK[pluginapi.ExecutorResponse](t, rawExec)
		if !strings.Contains(string(execResp.Payload), "Hello from Google AI Ultra via official Pi runtime!") ||
			!strings.Contains(string(execResp.Payload), `"model":"gemini-flash-lite-latest"`) {
			t.Fatalf("unexpected Mode B execution payload: %s", string(execResp.Payload))
		}

		// Verify quota.fetch through warm Pi runtime!
		rawQuota, err := callHandler(methodQuotaFetch, mustJSON(quotaFetchRequest{AuthIndex: projAuth.ID}))
		if err != nil {
			t.Fatalf("quota.fetch: %v", err)
		}
		qResp := decodeOK[quotaFetchResponse](t, rawQuota)
		if len(qResp.Groups) != 1 || qResp.Groups[0].Buckets[0].RemainingFraction != 0.87 {
			t.Fatalf("unexpected quota.fetch response: %+v", qResp)
		}
	}

	// Verify CSP hash & Vietnamese dashboard rendering!
	rawShell, err := callHandler(pluginabi.MethodManagementHandle, mustJSON(pluginapi.ManagementRequest{
		Method: http.MethodGet,
		Path:   resourceBasePath + usageResourcePath,
	}))
	if err != nil {
		t.Fatal(err)
	}
	shellResp := decodeOK[pluginapi.ManagementResponse](t, rawShell)
	sum := sha256.Sum256([]byte(shellClientScript))
	expectedHash := "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
	if !strings.Contains(shellResp.Headers.Get("Content-Security-Policy"), expectedHash) {
		t.Fatalf("CSP header missing exact inline script hash: %s", shellResp.Headers.Get("Content-Security-Policy"))
	}

	rawVi, err := callHandler(pluginabi.MethodManagementHandle, mustJSON(pluginapi.ManagementRequest{
		Method: http.MethodGet,
		Path:   managementBasePath + usageViewRoutePath,
		Query:  url.Values{"lang": []string{"vi"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	viResp := decodeOK[pluginapi.ManagementResponse](t, rawVi)
	if !strings.Contains(string(viResp.Body), "Hạn mức tháng") || !strings.Contains(string(viResp.Body), "Alpha Seat") {
		t.Fatalf("unexpected Vietnamese usage view: %s", string(viResp.Body))
	}

	rawStats, err := callHandler(pluginabi.MethodManagementHandle, mustJSON(pluginapi.ManagementRequest{
		Method: http.MethodGet,
		Path:   managementBasePath + usageViewRoutePath,
		Query:  url.Values{"format": {"json"}},
	}))
	if err != nil {
		t.Fatal(err)
	}
	stats := decodeOK[pluginapi.ManagementResponse](t, rawStats)
	var data struct {
		Series map[string][]json.RawMessage `json:"series"`
	}
	if err := json.Unmarshal(stats.Body, &data); err != nil || len(data.Series["24h"]) != 12 || len(data.Series["7d"]) != 7 || strings.Contains(string(stats.Body), "Alpha Seat") {
		t.Fatalf("unexpected activity response: %s", stats.Body)
	}

	// 3. Switch Mode B -> Mode A via UI action: activeCPAAuths MUST drop to 0 while vault preserves account identity!
	rawToggleA, err := callHandler(pluginabi.MethodManagementHandle, mustJSON(pluginapi.ManagementRequest{
		Method: http.MethodPost,
		Path:   managementBasePath + actionRoutePath,
		Body:   []byte(`{"action":"set_toggles","endpoint_bridge":false}`),
	}))
	if err != nil || decodeOK[pluginapi.ManagementResponse](t, rawToggleA).StatusCode != http.StatusOK {
		t.Fatalf("toggle B -> A failed: %v", err)
	}
	hostMu.Lock()
	afterBtoA := len(activeCPAAuths)
	hostMu.Unlock()
	if afterBtoA != 0 {
		t.Fatalf("expected 0 active CPA auths after switching B -> A, got %d", afterBtoA)
	}

	// 4. Switch Mode A -> Mode B again: identical AccountID rematerializes!
	_, _ = callHandler(pluginabi.MethodManagementHandle, mustJSON(pluginapi.ManagementRequest{
		Method: http.MethodPost,
		Path:   managementBasePath + actionRoutePath,
		Body:   []byte(`{"action":"set_toggles","endpoint_bridge":true}`),
	}))
	hostMu.Lock()
	afterAtoB := len(activeCPAAuths)
	rematerialized := activeCPAAuths[ultravault.ProjectionFileName(savedSummary.ID)]
	hostMu.Unlock()
	if afterAtoB != 1 || rematerialized.Attributes["account_id"] != savedSummary.ID {
		t.Fatalf("expected identical account %s rematerialized on A -> B, got count=%d auth=%+v", savedSummary.ID, afterAtoB, rematerialized)
	}

	// 5. Panic containment: a panic inside handleMethodFunc must return a 500 error rather than crashing the host process!
	origHandler := handleMethodFunc
	handleMethodFunc = func(string, []byte) ([]byte, error) { panic("simulated handler panic") }
	_, panicErr := callHandler("any.method", nil)
	handleMethodFunc = origHandler
	if panicErr == nil || toEnvelopeError(panicErr).HTTPStatus != http.StatusInternalServerError {
		t.Fatalf("expected recovered 500 error from panic, got %v", panicErr)
	}
}

func TestControllerProxyReloadFailedReconcileStaleEpochOverlapAndGlobs(t *testing.T) {
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("ROOM_SEATS", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")

	ctrl = newPluginController()
	defer func() {
		ctrl.QuiesceAndStop()
		setHostCallOverride(nil)
	}()

	// 1. Dynamic host proxy changes and removal take effect cleanly.
	for _, wantProxy := range []string{"http://127.0.0.1:3011", "http://127.0.0.1:3012", ""} {
		if err := ctrl.ApplyConfig([]byte("enabled: true\n")); err != nil {
			t.Fatal(err)
		}
		ctrl.NoteHostConfig(pluginapi.HostConfigSummary{AuthDir: filepath.Join(h, "auths"), ProxyURL: wantProxy})
		if got := ctrl.EffectiveProxyURL(""); got != wantProxy {
			t.Fatalf("expected EffectiveProxyURL=%q, got %q", wantProxy, got)
		}
	}

	// 2. Overlapping vault_dir (direct or symlinked) inside CPA auth-dir is rejected, and nested YAML auth-dir hints never spoof HostAuthDir!
	authsDir := filepath.Join(h, "auths")
	_ = os.MkdirAll(authsDir, 0o700)
	nestedSpoofYAML := fmt.Sprintf("auth-dir: %q\nplugins:\n  configs:\n    google-ultra-cpa:\n      vault_dir: %q\n", filepath.Join(h, "fake-hint"), filepath.Join(authsDir, "private"))
	if err := ctrl.ApplyConfig([]byte(nestedSpoofYAML)); err != nil {
		t.Fatal(err)
	}
	if gotHost := ctrl.ConfigSnapshot().HostAuthDir; gotHost != "" {
		t.Fatalf("expected YAML auth-dir ignored until live host callback, got %q", gotHost)
	}
	ctrl.NoteHostConfig(pluginapi.HostConfigSummary{AuthDir: authsDir})
	if err := ctrl.ValidateStorageSafety(); err == nil {
		t.Fatal("expected vault_dir inside auth-dir to fail ValidateStorageSafety")
	}
	if runtime.GOOS != "windows" {
		slink := filepath.Join(h, "slink-auths")
		if os.Symlink(authsDir, slink) == nil {
			_ = ctrl.ApplyConfig([]byte(fmt.Sprintf("vault_dir: %q\n", filepath.Join(slink, "private"))))
			// Historical knownHostDirs remembers authsDir even before next NoteHostConfig!
			if err := ctrl.ValidateStorageSafety(); err == nil {
				t.Fatal("expected symlinked vault_dir inside knownHostDirs to fail ValidateStorageSafety")
			}
		}
	}

	// 3. UI B -> A toggle preserves default Pi session globs for autonomous rotation telemetry!
	cfgClean := fmt.Sprintf("vault_dir: %q\npi_auth_path: %q\nendpoint_bridge: true\n", filepath.Join(h, "vault"), filepath.Join(h, "pi", "auth.json"))
	if err := ctrl.ApplyConfig([]byte(cfgClean)); err != nil {
		t.Fatal(err)
	}
	_, _ = callHandler(pluginabi.MethodManagementHandle, mustJSON(pluginapi.ManagementRequest{
		Method: http.MethodPost,
		Path:   managementBasePath + actionRoutePath,
		Body:   []byte(`{"action":"set_toggles","endpoint_bridge":false}`),
	}))
	snapA, _ := ctrl.vault.Snapshot(time.Now().UTC())
	if !snapA.SyncNativePi || len(ctrl.vault.Config().PiSessionGlobs) == 0 {
		t.Fatalf("expected SyncNativePi=true with non-empty PiSessionGlobs after UI B->A, got sync=%v globs=%v", snapA.SyncNativePi, ctrl.vault.Config().PiSessionGlobs)
	}

	// 4. Stale/legacy projection without projection_epoch cannot resurrect a disabled account.
	_, _ = callHandler(pluginabi.MethodManagementHandle, mustJSON(pluginapi.ManagementRequest{
		Method: http.MethodPost,
		Path:   managementBasePath + actionRoutePath,
		Body:   []byte(`{"action":"set_toggles","endpoint_bridge":true}`),
	}))
	acc, err := ctrl.ImportCredential("", "Alpha", "", string(mustJSON(testCred("alpha", time.Now().Add(time.Hour)))), false)
	if err != nil {
		t.Fatal(err)
	}
	plan, _ := ctrl.vault.PlanProjections(time.Now().UTC())
	var legacyDoc map[string]any
	_ = json.Unmarshal(mustJSON(plan.ActiveDocs[0]), &legacyDoc)
	delete(legacyDoc, "projection_epoch")
	legacyDoc["disabled"] = false

	_, _ = callHandler(pluginabi.MethodManagementHandle, mustJSON(pluginapi.ManagementRequest{
		Method: http.MethodPost,
		Path:   managementBasePath + actionRoutePath,
		Body:   mustJSON(map[string]any{"action": "update_meta", "account_id": acc.ID, "disabled": true}),
	}))
	_, _ = handleParseAuth(mustJSON(pluginapi.AuthParseRequest{FileName: acc.ProjectionFile, RawJSON: mustJSON(legacyDoc)}))
	afterLegacy, _ := ctrl.vault.GetAccount(acc.ID, time.Now().UTC())
	if !afterLegacy.Disabled {
		t.Fatal("legacy projection without projection_epoch resurrected disabled account")
	}

	// 5. Failed reconciliation passes never advance reconcileDoneGen so concurrent callers observe the failure.
	var saveAttempts atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	setHostCallOverride(func(method string, _ []byte) ([]byte, error) {
		if method == pluginabi.MethodHostAuthSave {
			if saveAttempts.Add(1) == 1 {
				close(entered)
				<-release
			}
			return nil, errors.New("simulated save failure")
		}
		return okEnvelope(struct{}{})
	})
	errCh1 := make(chan error, 1)
	errCh2 := make(chan error, 1)
	go func() { errCh1 <- ctrl.ReconcileCPAProjectionsNow() }()
	<-entered
	beforeGen := ctrl.reconcileReqGen.Load()
	go func() { errCh2 <- ctrl.ReconcileCPAProjectionsNow() }()
	for ctrl.reconcileReqGen.Load() == beforeGen {
		time.Sleep(time.Millisecond)
	}
	close(release)
	if e1, e2 := <-errCh1, <-errCh2; e1 == nil || e2 == nil {
		t.Fatalf("expected both concurrent failed reconciliations to report error, got e1=%v e2=%v", e1, e2)
	}
}

func mustJSON(v any) []byte {
	raw, _ := json.Marshal(v)
	return raw
}
