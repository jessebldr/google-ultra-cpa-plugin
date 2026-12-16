package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/piruntime"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultraadapter"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultratelemetry"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

const (
	usageResourcePath  = "/usage"
	loginResourcePath  = "/login"
	statusRoutePath    = "/plugins/" + pluginID + "/status"
	usageViewRoutePath = "/plugins/" + pluginID + "/usage/view"
	actionRoutePath    = "/plugins/" + pluginID + "/action"
)

func handleUsageShell() ([]byte, error) {
	body := strings.ReplaceAll(shellBodyHTML, logoPlaceholderToken, pluginLogoDataURI())
	page := newShellPage("Google Ultra Usage", panelBaseCSS, shellClientScript, body)
	return shellResponse(page)
}

func handleLoginShell() ([]byte, error) {
	body := strings.ReplaceAll(shellBodyHTML, logoPlaceholderToken, pluginLogoDataURI())
	page := newShellPage("Sign in to Google AI Ultra", panelBaseCSS, shellClientScript, body)
	return shellResponse(page)
}

func handleStatusRoute() ([]byte, error) {
	now := clockNow()
	rtStatus := ctrl.rtMgr.Detect(context.Background())
	snap, _ := ctrl.vault.Snapshot(now)

	modeName := "Mode A: Native Pi Control Plane"
	if snap.EndpointBridge {
		modeName = "Mode B: Official Pi Runtime Endpoint Bridge"
	}
	payload, _ := json.Marshal(map[string]any{
		"plugin_id":       pluginID,
		"provider":        providerName,
		"display_name":    pluginDisplayName,
		"version":         pluginVersion,
		"endpoint_bridge": snap.EndpointBridge,
		"mode":            modeName,
		"sync_native_pi":  snap.SyncNativePi,
		"auto_rotate":     snap.AutoRotate,
		"accounts_total":  len(snap.Accounts),
		"selected_pi_id":  snap.SelectedPiAccountID,
		"pilot_end_date":  snap.PilotEndDate,
		"pi_runtime":      rtStatus,
	})
	return jsonManagementResponse(http.StatusOK, payload)
}

func handleUsageViewRoute(req pluginapi.ManagementRequest) ([]byte, error) {
	now := clockNow()
	lang := normalizeLang(req.Query.Get("lang"))
	refreshTarget := strings.TrimSpace(req.Query.Get("refresh"))

	rtStatus := ctrl.rtMgr.Detect(context.Background())
	snap, err := ctrl.vault.Snapshot(now)
	if err != nil {
		return jsonErrorResponse(http.StatusInternalServerError, err.Error())
	}

	// Fetch live quota in parallel across accounts (with panic containment per goroutine).
	quotas := make(map[string]ultratelemetry.AccountQuota, len(snap.Accounts))
	if rtStatus.Ready && len(snap.Accounts) > 0 {
		var mu sync.Mutex
		var wg sync.WaitGroup
		for _, acc := range snap.Accounts {
			if acc.Disabled {
				continue
			}
			wg.Add(1)
			force := refreshTarget == "all" || refreshTarget == acc.ID
			go func(accountID string, forceRefresh bool) {
				defer wg.Done()
				defer recoverGoroutine("quota_fanout_" + accountID)
				q := ctrl.FetchAccountQuota(context.Background(), accountID, forceRefresh)
				mu.Lock()
				quotas[accountID] = q
				mu.Unlock()
			}(acc.ID, force)
		}
		wg.Wait()
	}

	telem := ctrl.telemetry.Collect(snap, now)

	// Run auto-rotation check when enabled so 0% quota / 429 / 7-day expiry fails over automatically!
	if snap.AutoRotate && snap.SyncNativePi && len(snap.Accounts) >= 2 {
		signals := make(map[string]ultravault.RotationSignal, len(snap.Accounts))
		for _, acc := range snap.Accounts {
			q := quotas[acc.ID]
			at := telem.ByAccount[acc.ID]
			signals[acc.ID] = ultravault.RotationSignal{
				HasUpstreamQuota:    q.Available,
				RemainingPercentage: q.RemainingPercentage,
				QuotaResetAt:        q.ResetTime,
				AuthRejected:        q.AuthRejected,
				ObservedAllowanceAt: at.LastAllowance429At,
				AllowanceResetAt:    at.AllowanceResetUntil,
				ObservedBurst429At:  at.LastBurst429At,
				ObservedAuthErrAt:   at.LastAuthErrorAt,
			}
		}
		if rotatedTo, _, rotErr := ctrl.vault.EvaluateAutoRotate(
			signals,
			ultraadapter.PiModelsStoreCatalogJSON(rtStatus.Models),
			now,
		); rotErr == nil && rotatedTo != "" {
			snap, _ = ctrl.vault.Snapshot(clockNow())
		}
	}

	html := renderUsageDashboardHTML(dashboardViewData{
		Now:       now,
		Lang:      lang,
		Runtime:   rtStatus,
		Snapshot:  snap,
		Quotas:    quotas,
		Telemetry: telem,
	})
	return okEnvelope(pluginapi.ManagementResponse{
		StatusCode: http.StatusOK,
		Headers: http.Header{
			"Content-Type":           []string{"text/html; charset=utf-8"},
			"Cache-Control":          []string{"no-store"},
			"X-Content-Type-Options": []string{"nosniff"},
		},
		Body: []byte(html),
	})
}

func handleActionRoute(req pluginapi.ManagementRequest) ([]byte, error) {
	if req.Method != http.MethodPost {
		return jsonErrorResponse(http.StatusMethodNotAllowed, "POST is required")
	}
	var payload struct {
		Action             string `json:"action"`
		EndpointBridge     *bool  `json:"endpoint_bridge"`
		AutoRotate         *bool  `json:"auto_rotate"`
		Version            string `json:"version"`
		SessionID          string `json:"session_id"`
		CPAState           string `json:"cpa_state"`
		CallbackURL        string `json:"callback_url"`
		TargetAccountID    string `json:"target_account_id"`
		AccountID          string `json:"account_id"`
		Label              string `json:"label"`
		Note               string `json:"note"`
		ActivateInPi       bool   `json:"activate_in_pi"`
		CredentialJSON     string `json:"credential_json"`
		Disabled           *bool  `json:"disabled"`
		ClearCooldown      bool   `json:"clear_cooldown"`
		RemoveActiveFromPi bool   `json:"remove_active_from_pi"`
	}
	if err := json.Unmarshal(req.Body, &payload); err != nil {
		return jsonErrorResponse(http.StatusBadRequest, "invalid JSON request body")
	}

	now := clockNow()
	switch strings.TrimSpace(payload.Action) {
	case "install_runtime":
		st, err := ctrl.rtMgr.Install(context.Background(), payload.Version)
		if err != nil {
			return jsonErrorResponse(http.StatusBadGateway, err.Error())
		}
		return marshalJSONResp(st)

	case "set_toggles":
		if err := ctrl.ValidateStorageSafety(); err != nil {
			return jsonErrorResponse(http.StatusBadRequest, err.Error())
		}
		snap, err := ctrl.vault.SetRuntimeToggles(payload.EndpointBridge, payload.AutoRotate, now)
		if err != nil {
			return jsonErrorResponse(http.StatusBadRequest, err.Error())
		}
		ctrl.telemetry.SetSessionGlobs(ctrl.vault.Config().PiSessionGlobs)
		if payload.EndpointBridge != nil {
			ctrl.rotateBridgeEpoch(*payload.EndpointBridge, false)
			if err := ctrl.ReconcileCPAProjectionsNow(); err != nil {
				return jsonErrorResponse(http.StatusBadGateway, "reconcile CPA projections: "+err.Error())
			}
		}
		return marshalJSONResp(snap)

	case "start_login":
		sess, err := ctrl.StartLogin(payload.CPAState, payload.TargetAccountID, payload.Label, payload.Note, payload.ActivateInPi)
		if err != nil {
			return jsonErrorResponse(http.StatusBadRequest, err.Error())
		}
		return marshalJSONResp(sess)

	case "login_status":
		sess, ok := ctrl.GetLoginSession(payload.SessionID)
		if !ok {
			return jsonErrorResponse(http.StatusNotFound, "sign-in session expired or not found")
		}
		return marshalJSONResp(sess)

	case "submit_callback":
		sess, err := ctrl.SubmitLoginCallback(payload.SessionID, payload.CallbackURL)
		if err != nil {
			return jsonErrorResponse(http.StatusBadRequest, err.Error())
		}
		return marshalJSONResp(sess)

	case "cancel_login":
		_ = ctrl.CancelLogin(payload.SessionID)
		return marshalJSONResp(map[string]any{"cancelled": true})

	case "import_credential":
		acc, err := ctrl.ImportCredential(payload.TargetAccountID, payload.Label, payload.Note, payload.CredentialJSON, payload.ActivateInPi)
		if err != nil {
			return jsonErrorResponse(http.StatusBadRequest, err.Error())
		}
		return marshalJSONResp(acc)

	case "activate_pi":
		if err := ctrl.ValidateStorageSafety(); err != nil {
			return jsonErrorResponse(http.StatusBadRequest, err.Error())
		}
		var models []piruntime.CatalogModel
		if st := ctrl.rtMgr.Detect(context.Background()); st.Ready {
			models = st.Models
		}
		acc, err := ctrl.vault.ActivateInPi(payload.AccountID, ultraadapter.PiModelsStoreCatalogJSON(models), "manual_ui", now)
		if err != nil {
			return jsonErrorResponse(http.StatusBadRequest, err.Error())
		}
		return marshalJSONResp(acc)

	case "update_meta":
		in := ultravault.UpdateMetaInput{
			AccountID:     payload.AccountID,
			Disabled:      payload.Disabled,
			ClearCooldown: payload.ClearCooldown,
		}
		if strings.TrimSpace(payload.Label) != "" {
			lbl := payload.Label
			in.Label = &lbl
		}
		if payload.Disabled == nil && !payload.ClearCooldown {
			note := payload.Note
			in.Note = &note
		}
		acc, err := ctrl.vault.UpdateMeta(in, now)
		if err != nil {
			return jsonErrorResponse(http.StatusBadRequest, err.Error())
		}
		if payload.Disabled != nil && *payload.Disabled {
			ctrl.CancelAccountInvocations(payload.AccountID)
		}
		_ = ctrl.ReconcileCPAProjectionsNow()
		return marshalJSONResp(acc)

	case "delete_account":
		if err := ctrl.vault.Delete(payload.AccountID, payload.RemoveActiveFromPi, now); err != nil {
			return jsonErrorResponse(http.StatusBadRequest, err.Error())
		}
		ctrl.CancelAccountInvocations(payload.AccountID)
		ctrl.thoughtCache.InvalidateAccount(payload.AccountID)
		ctrl.ClearQuotaCache(payload.AccountID)
		_ = ctrl.ReconcileCPAProjectionsNow()
		return marshalJSONResp(map[string]any{"deleted": true})

	default:
		return jsonErrorResponse(http.StatusBadRequest, "unknown action: "+payload.Action)
	}
}

func marshalJSONResp(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return jsonErrorResponse(http.StatusInternalServerError, err.Error())
	}
	return jsonManagementResponse(http.StatusOK, raw)
}

func jsonErrorResponse(status int, msg string) ([]byte, error) {
	raw, _ := json.Marshal(map[string]string{"error": msg})
	return jsonManagementResponse(status, raw)
}

func jsonManagementResponse(status int, body []byte) ([]byte, error) {
	return okEnvelope(pluginapi.ManagementResponse{
		StatusCode: status,
		Headers: http.Header{
			"Content-Type":           []string{"application/json"},
			"Cache-Control":          []string{"no-store"},
			"X-Content-Type-Options": []string{"nosniff"},
		},
		Body: body,
	})
}

func normalizeLang(raw string) string {
	lower := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.HasPrefix(lower, "vi"):
		return "vi"
	case strings.HasPrefix(lower, "zh"):
		return "zh-CN"
	default:
		return "en"
	}
}
