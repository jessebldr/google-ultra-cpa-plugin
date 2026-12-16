package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pilogin"
	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/piquota"
	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pistore"
	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pitelemetry"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

const maxManagementRequestBody = 64 << 10

// controlPlane owns the single runtime instance of Store, Login Manager, Quota Client, and Telemetry Indexer.
type controlPlane struct {
	store     *pistore.Store
	logins    *pilogin.Manager
	quota     *piquota.Client
	telemetry *pitelemetry.Indexer
	now       func() time.Time

	settingsMu  sync.Mutex
	rawSettings pluginSettingsData
	globalProxy string

	workerMu     sync.Mutex
	workerCancel context.CancelFunc
	workerDone   chan struct{}
}

func newControlPlane(cfg pistore.Config) *controlPlane {
	store := pistore.NewStore(cfg)
	return &controlPlane{
		store:     store,
		logins:    pilogin.NewManager(store, nil),
		quota:     piquota.NewClient(),
		telemetry: pitelemetry.NewIndexer(),
		now:       func() time.Time { return time.Now().UTC() },
	}
}

func (cp *controlPlane) configure(configYAML []byte) {
	cp.settingsMu.Lock()
	cp.rawSettings, cp.globalProxy = parseConfigYAML(configYAML, cp.rawSettings, cp.globalProxy)
	resolved := pistore.ResolveConfig(cp.rawSettings.toStoreOptions(cp.globalProxy))
	cp.settingsMu.Unlock()

	cp.store.Reconfigure(resolved)
	cp.quota.ClearCache()
}

func (cp *controlPlane) startBackgroundRotation(interval time.Duration) {
	cp.workerMu.Lock()
	defer cp.workerMu.Unlock()
	if cp.workerCancel != nil {
		return
	}
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	cp.workerCancel = cancel
	cp.workerDone = done

	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cp.checkAutoRotation(ctx)
			}
		}
	}()
}

func (cp *controlPlane) shutdown() {
	cp.workerMu.Lock()
	cancel := cp.workerCancel
	done := cp.workerDone
	cp.workerCancel = nil
	cp.workerDone = nil
	cp.workerMu.Unlock()

	if cancel != nil {
		cancel()
		if done != nil {
			<-done
		}
	}
	cp.logins.Shutdown()
}

func (cp *controlPlane) checkAutoRotation(ctx context.Context) {
	now := cp.now()
	snap, err := cp.store.Snapshot(now)
	if err != nil || !snap.AutoRotate || len(snap.Accounts) < 2 {
		return
	}
	quotas := cp.quota.FetchAll(ctx, cp.store, snap.Accounts, "")
	hints := make(map[string]time.Time, len(quotas))
	for id, q := range quotas {
		if !q.ResetAt.IsZero() {
			hints[id] = q.ResetAt
		}
	}
	cfg := cp.store.Config()
	rep := cp.telemetry.Collect(cfg.SessionGlobs, snap.Activations, snap.Accounts, hints, now)
	signals := buildRotationSignals(snap.Accounts, quotas, rep)
	_, _, _ = cp.store.EvaluateAutoRotate(signals, now)
}

type accountDashboardView struct {
	Summary   pistore.ProfileSummary  `json:"summary"`
	Quota     piquota.Snapshot        `json:"quota"`
	Telemetry pitelemetry.UsageRollup `json:"telemetry"`
}

type fleetQuotaSummary struct {
	ReportingAccounts int     `json:"reporting_accounts"`
	CapacityPercent   float64 `json:"capacity_percent"`
	RemainingPercent  float64 `json:"remaining_percent"`
	UsedPercent       float64 `json:"used_percent"`
	AverageUsed       float64 `json:"average_used_percent"`
	AverageRemaining  float64 `json:"average_remaining_percent"`
	SoonestReset      string  `json:"soonest_reset,omitempty"`
}

type dashboardData struct {
	PluginVersion      string                  `json:"plugin_version"`
	Provider           string                  `json:"provider"`
	InferenceProxying  bool                    `json:"inference_proxying"`
	GeneratedAt        time.Time               `json:"generated_at"`
	PilotEndDate       string                  `json:"pilot_end_date"`
	PilotEndAt         time.Time               `json:"pilot_end_at"`
	ResolvedAuthPath   string                  `json:"resolved_auth_path"`
	PiBinaryConfigured bool                    `json:"pi_binary_configured"`
	AutoRotate         bool                    `json:"auto_rotate"`
	LastRotationAt     time.Time               `json:"last_rotation_at,omitzero"`
	LastRotationReason string                  `json:"last_rotation_reason,omitempty"`
	ActiveAccountID    string                  `json:"active_account_id,omitempty"`
	FleetQuota         fleetQuotaSummary       `json:"fleet_quota"`
	Accounts           []accountDashboardView  `json:"accounts"`
	IndexedFiles       int                     `json:"indexed_files"`
	TotalTurns         int64                   `json:"total_turns"`
	FleetTelemetry     pitelemetry.UsageRollup `json:"fleet_telemetry"`
	Unattributed       pitelemetry.UsageRollup `json:"unattributed_telemetry"`
}

func (cp *controlPlane) collectDashboard(ctx context.Context, refreshTarget string) (dashboardData, error) {
	now := cp.now()
	snap, err := cp.store.Snapshot(now)
	if err != nil {
		return dashboardData{}, err
	}
	quotas := cp.quota.FetchAll(ctx, cp.store, snap.Accounts, refreshTarget)
	hints := make(map[string]time.Time, len(quotas))
	for id, q := range quotas {
		if !q.ResetAt.IsZero() {
			hints[id] = q.ResetAt
		}
	}
	cfg := cp.store.Config()
	rep := cp.telemetry.Collect(cfg.SessionGlobs, snap.Activations, snap.Accounts, hints, now)

	if snap.AutoRotate && len(snap.Accounts) >= 2 {
		signals := buildRotationSignals(snap.Accounts, quotas, rep)
		if rotatedTo, _, rotErr := cp.store.EvaluateAutoRotate(signals, now); rotErr == nil && rotatedTo != "" {
			if updatedSnap, snapErr := cp.store.Snapshot(now); snapErr == nil {
				snap = updatedSnap
			}
		}
	}

	views := make([]accountDashboardView, 0, len(snap.Accounts))
	var fq fleetQuotaSummary
	for _, acc := range snap.Accounts {
		q := quotas[acc.ID]
		tel := rep.ByAccount[acc.ID]
		if q.Available {
			fq.ReportingAccounts++
			fq.CapacityPercent += 100.0
			fq.RemainingPercent += q.RemainingPercentage
			fq.UsedPercent += q.UsedPercentage
			if q.ResetTime != "" && (fq.SoonestReset == "" || q.ResetTime < fq.SoonestReset) {
				fq.SoonestReset = q.ResetTime
			}
		}
		views = append(views, accountDashboardView{
			Summary:   acc,
			Quota:     q,
			Telemetry: tel,
		})
	}
	if fq.ReportingAccounts > 0 {
		fq.AverageRemaining = math.Max(0, math.Min(100, fq.RemainingPercent/float64(fq.ReportingAccounts)))
		fq.AverageUsed = math.Max(0, math.Min(100, fq.UsedPercent/float64(fq.ReportingAccounts)))
	}

	return dashboardData{
		PluginVersion:      pluginVersion,
		Provider:           pistore.ProviderID,
		InferenceProxying:  false,
		GeneratedAt:        now,
		PilotEndDate:       snap.PilotEndDate,
		PilotEndAt:         snap.PilotEndAt,
		ResolvedAuthPath:   snap.ResolvedAuthPath,
		PiBinaryConfigured: strings.TrimSpace(cfg.PiBinary) != "",
		AutoRotate:         snap.AutoRotate,
		LastRotationAt:     snap.LastRotationAt,
		LastRotationReason: snap.LastRotationReason,
		ActiveAccountID:    snap.ActiveAccountID,
		FleetQuota:         fq,
		Accounts:           views,
		IndexedFiles:       rep.IndexedFiles,
		TotalTurns:         rep.TotalTurns,
		FleetTelemetry:     rep.Fleet,
		Unattributed:       rep.Unattributed,
	}, nil
}

func buildRotationSignals(
	accounts []pistore.ProfileSummary,
	quotas map[string]piquota.Snapshot,
	rep pitelemetry.Report,
) map[string]pistore.AccountRotationSignal {
	signals := make(map[string]pistore.AccountRotationSignal, len(accounts))
	for _, acc := range accounts {
		q := quotas[acc.ID]
		tel := rep.ByAccount[acc.ID]
		signals[acc.ID] = pistore.AccountRotationSignal{
			HasUpstreamQuota:    q.Available,
			RemainingPercentage: q.RemainingPercentage,
			QuotaResetAt:        q.ResetAt,
			AuthRejected:        q.AuthRejected,
			ObservedAllowanceAt: tel.Errors.LastAllowanceErrAt,
			AllowanceResetAt:    tel.Errors.ObservedResetAt,
			ObservedBurst429At:  tel.Errors.LastBurst429At,
			ObservedAuthErrAt:   tel.Errors.LastAuthErrorAt,
		}
	}
	return signals
}

// ---- Management HTTP JSON handlers ----

func (cp *controlPlane) handleStatusJSON(req pluginapi.ManagementRequest) ([]byte, error) {
	if !strings.EqualFold(req.Method, http.MethodGet) {
		return jsonErrorResponse(http.StatusMethodNotAllowed, "method not allowed")
	}
	data, err := cp.collectDashboard(context.Background(), strings.TrimSpace(req.Query.Get("refresh")))
	if err != nil {
		return jsonErrorResponse(http.StatusInternalServerError, err.Error())
	}
	// Omit local filesystem path from generic status JSON to keep status output environment-neutral.
	type publicStatus struct {
		Provider           string                  `json:"provider"`
		Version            string                  `json:"version"`
		InferenceProxying  bool                    `json:"inference_proxying"`
		GeneratedAt        time.Time               `json:"generated_at"`
		PilotEndDate       string                  `json:"pilot_end_date"`
		PilotEndAt         time.Time               `json:"pilot_end_at"`
		PiBinaryConfigured bool                    `json:"pi_binary_configured"`
		AutoRotate         bool                    `json:"auto_rotate"`
		LastRotationAt     time.Time               `json:"last_rotation_at,omitzero"`
		LastRotationReason string                  `json:"last_rotation_reason,omitempty"`
		ActiveAccountID    string                  `json:"active_account_id,omitempty"`
		FleetQuota         fleetQuotaSummary       `json:"fleet_quota"`
		Accounts           []accountDashboardView  `json:"accounts"`
		IndexedFiles       int                     `json:"indexed_files"`
		TotalTurns         int64                   `json:"total_turns"`
		FleetTelemetry     pitelemetry.UsageRollup `json:"fleet_telemetry"`
	}
	return jsonResponse(http.StatusOK, publicStatus{
		Provider:           data.Provider,
		Version:            data.PluginVersion,
		InferenceProxying:  false,
		GeneratedAt:        data.GeneratedAt,
		PilotEndDate:       data.PilotEndDate,
		PilotEndAt:         data.PilotEndAt,
		PiBinaryConfigured: data.PiBinaryConfigured,
		AutoRotate:         data.AutoRotate,
		LastRotationAt:     data.LastRotationAt,
		LastRotationReason: data.LastRotationReason,
		ActiveAccountID:    data.ActiveAccountID,
		FleetQuota:         data.FleetQuota,
		Accounts:           data.Accounts,
		IndexedFiles:       data.IndexedFiles,
		TotalTurns:         data.TotalTurns,
		FleetTelemetry:     data.FleetTelemetry,
	})
}

func (cp *controlPlane) handleActivateAccount(req pluginapi.ManagementRequest) ([]byte, error) {
	if !strings.EqualFold(req.Method, http.MethodPost) {
		return jsonErrorResponse(http.StatusMethodNotAllowed, "method not allowed")
	}
	var input struct {
		AccountID string `json:"account_id"`
	}
	if err := decodeStrictJSON(req.Body, &input); err != nil {
		return jsonErrorResponse(http.StatusBadRequest, err.Error())
	}
	summary, err := cp.store.Activate(input.AccountID, "manual", cp.now())
	if err != nil {
		return jsonErrorResponse(http.StatusBadRequest, err.Error())
	}
	return jsonResponse(http.StatusOK, map[string]any{"status": "activated", "account": summary})
}

func (cp *controlPlane) handleUpdateAccount(req pluginapi.ManagementRequest) ([]byte, error) {
	if !strings.EqualFold(req.Method, http.MethodPost) {
		return jsonErrorResponse(http.StatusMethodNotAllowed, "method not allowed")
	}
	var input struct {
		AccountID     string  `json:"account_id"`
		Label         *string `json:"label,omitempty"`
		Note          *string `json:"note,omitempty"`
		Disabled      *bool   `json:"disabled,omitempty"`
		ClearCooldown bool    `json:"clear_cooldown,omitempty"`
	}
	if err := decodeStrictJSON(req.Body, &input); err != nil {
		return jsonErrorResponse(http.StatusBadRequest, err.Error())
	}
	summary, err := cp.store.UpdateMeta(pistore.UpdateMetaInput{
		AccountID:     input.AccountID,
		Label:         input.Label,
		Note:          input.Note,
		Disabled:      input.Disabled,
		ClearCooldown: input.ClearCooldown,
	}, cp.now())
	if err != nil {
		return jsonErrorResponse(http.StatusBadRequest, err.Error())
	}
	return jsonResponse(http.StatusOK, map[string]any{"status": "updated", "account": summary})
}

func (cp *controlPlane) handleDeleteAccount(req pluginapi.ManagementRequest) ([]byte, error) {
	if !strings.EqualFold(req.Method, http.MethodPost) {
		return jsonErrorResponse(http.StatusMethodNotAllowed, "method not allowed")
	}
	var input struct {
		AccountID    string `json:"account_id"`
		RemoveFromPi bool   `json:"remove_from_pi,omitempty"`
	}
	if err := decodeStrictJSON(req.Body, &input); err != nil {
		return jsonErrorResponse(http.StatusBadRequest, err.Error())
	}
	if err := cp.store.Delete(input.AccountID, input.RemoveFromPi, cp.now()); err != nil {
		return jsonErrorResponse(http.StatusBadRequest, err.Error())
	}
	cp.quota.ClearCache()
	return jsonResponse(http.StatusOK, map[string]any{"status": "deleted"})
}

func (cp *controlPlane) handleUpdateSettings(req pluginapi.ManagementRequest) ([]byte, error) {
	if !strings.EqualFold(req.Method, http.MethodPost) {
		return jsonErrorResponse(http.StatusMethodNotAllowed, "method not allowed")
	}
	var input struct {
		AutoRotate *bool `json:"auto_rotate"`
	}
	if err := decodeStrictJSON(req.Body, &input); err != nil {
		return jsonErrorResponse(http.StatusBadRequest, err.Error())
	}
	if input.AutoRotate == nil {
		return jsonErrorResponse(http.StatusBadRequest, "auto_rotate boolean is required")
	}
	if err := cp.store.SetAutoRotate(*input.AutoRotate, cp.now()); err != nil {
		return jsonErrorResponse(http.StatusInternalServerError, err.Error())
	}
	return jsonResponse(http.StatusOK, map[string]any{"status": "ok", "auto_rotate": *input.AutoRotate})
}

func (cp *controlPlane) handleLoginStartAPI(req pluginapi.ManagementRequest) ([]byte, error) {
	if !strings.EqualFold(req.Method, http.MethodPost) {
		return jsonErrorResponse(http.StatusMethodNotAllowed, "method not allowed")
	}
	var input pilogin.StartInput
	if len(strings.TrimSpace(string(req.Body))) > 0 {
		if err := decodeStrictJSON(req.Body, &input); err != nil {
			return jsonErrorResponse(http.StatusBadRequest, err.Error())
		}
	} else {
		input.Activate = true
	}
	view, err := cp.logins.Start(input)
	if err != nil {
		return jsonErrorResponse(http.StatusBadGateway, err.Error())
	}
	return jsonResponse(http.StatusOK, view)
}

func (cp *controlPlane) handleLoginStatusAPI(req pluginapi.ManagementRequest) ([]byte, error) {
	if !strings.EqualFold(req.Method, http.MethodGet) {
		return jsonErrorResponse(http.StatusMethodNotAllowed, "method not allowed")
	}
	sessionID := strings.TrimSpace(req.Query.Get("session_id"))
	if sessionID == "" {
		return jsonErrorResponse(http.StatusBadRequest, "session_id is required")
	}
	view, err := cp.logins.Status(sessionID)
	if err != nil {
		return jsonErrorResponse(http.StatusNotFound, err.Error())
	}
	if view.Status == pilogin.StatusConnected {
		cp.quota.ClearCache()
	}
	return jsonResponse(http.StatusOK, view)
}

func (cp *controlPlane) handleLoginCallbackAPI(req pluginapi.ManagementRequest) ([]byte, error) {
	if !strings.EqualFold(req.Method, http.MethodPost) {
		return jsonErrorResponse(http.StatusMethodNotAllowed, "method not allowed")
	}
	var input struct {
		SessionID   string `json:"session_id"`
		CallbackURL string `json:"callback_url"`
	}
	if err := decodeStrictJSON(req.Body, &input); err != nil {
		return jsonErrorResponse(http.StatusBadRequest, err.Error())
	}
	view, err := cp.logins.SubmitCallback(input.SessionID, input.CallbackURL)
	if err != nil {
		return jsonErrorResponse(http.StatusBadRequest, err.Error())
	}
	cp.quota.ClearCache()
	return jsonResponse(http.StatusOK, view)
}

func (cp *controlPlane) handleLoginCancelAPI(req pluginapi.ManagementRequest) ([]byte, error) {
	if !strings.EqualFold(req.Method, http.MethodDelete) && !strings.EqualFold(req.Method, http.MethodPost) {
		return jsonErrorResponse(http.StatusMethodNotAllowed, "method not allowed")
	}
	sessionID := strings.TrimSpace(req.Query.Get("session_id"))
	if sessionID == "" && len(req.Body) > 0 {
		var body struct {
			SessionID string `json:"session_id"`
		}
		if decodeStrictJSON(req.Body, &body) == nil {
			sessionID = strings.TrimSpace(body.SessionID)
		}
	}
	if sessionID != "" {
		_ = cp.logins.Cancel(sessionID)
	}
	return jsonResponse(http.StatusOK, map[string]string{"status": "canceled"})
}

func decodeStrictJSON(raw []byte, dst any) error {
	if len(raw) > maxManagementRequestBody {
		return errors.New("request body exceeds 64 KiB limit")
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errors.New("invalid JSON request body")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("invalid JSON request body: trailing data")
	}
	return nil
}

func jsonResponse(status int, payload any) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return okEnvelope(pluginapi.ManagementResponse{
		StatusCode: status,
		Headers: http.Header{
			"Cache-Control":          []string{"no-store"},
			"Content-Type":           []string{"application/json; charset=utf-8"},
			"X-Content-Type-Options": []string{"nosniff"},
		},
		Body: body,
	})
}

func jsonErrorResponse(status int, message string) ([]byte, error) {
	return jsonResponse(status, map[string]string{"error": message})
}
