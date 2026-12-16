package main

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/pibridge"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultraadapter"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

const (
	attrAuthKind      = "auth_kind"
	authKindOAuth     = "oauth"
	attrPath          = "path"
	attrSource        = "source"
	attrSourceBackend = "source_backend"
	authSourceFile    = "file"
)

const (
	methodQuotaIdentifier = "quota.identifier"
	methodQuotaDescribe   = "quota.describe"
	methodQuotaFetch      = "quota.fetch"
	methodQuotaReset      = "quota.reset"
)

type quotaDescribeResponse struct {
	SupportedProviders []string `json:"supported_providers,omitempty"`
	DisplayName        string   `json:"display_name,omitempty"`
	SupportsReset      bool     `json:"supports_reset,omitempty"`
}

type quotaFetchRequest struct {
	AuthIndex string            `json:"auth_index"`
	Metadata  map[string]any    `json:"metadata,omitempty"`
	Attrs     map[string]string `json:"attributes,omitempty"`
}

type quotaSubscription struct {
	Plan     string `json:"plan,omitempty"`
	TierName string `json:"tierName,omitempty"`
	TierID   string `json:"tierId,omitempty"`
}

type quotaMetric struct {
	Key    string  `json:"key"`
	Label  string  `json:"label"`
	Value  float64 `json:"value"`
	Unit   string  `json:"unit,omitempty"`
	Format string  `json:"format,omitempty"`
}

type quotaBucket struct {
	Window            string  `json:"window,omitempty"`
	RemainingFraction float64 `json:"remainingFraction"`
	ResetTime         string  `json:"resetTime,omitempty"`
	Description       string  `json:"description,omitempty"`
}

type quotaGroup struct {
	DisplayName string        `json:"displayName,omitempty"`
	Buckets     []quotaBucket `json:"buckets,omitempty"`
}

type quotaFetchResponse struct {
	Subscription *quotaSubscription `json:"subscription,omitempty"`
	Summary      []quotaMetric      `json:"summary,omitempty"`
	Groups       []quotaGroup       `json:"groups,omitempty"`
}

// ---- AuthProvider & ModelProvider RPC handlers ----

func handleParseAuth(raw []byte) ([]byte, error) {
	var req pluginapi.AuthParseRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	hostSummary := req.Host
	if strings.TrimSpace(hostSummary.AuthDir) == "" && strings.TrimSpace(req.Path) != "" {
		hostSummary.AuthDir = filepath.Dir(strings.TrimSpace(req.Path))
	}
	ctrl.NoteHostConfig(hostSummary)

	if isHostProbeDoc(req.RawJSON) {
		return okEnvelope(pluginapi.AuthParseResponse{Handled: true})
	}
	if req.Provider != "" && !strings.EqualFold(strings.TrimSpace(req.Provider), providerName) {
		return okEnvelope(pluginapi.AuthParseResponse{Handled: false})
	}
	fileName := filepath.Base(strings.TrimSpace(req.FileName))
	if fileName == "." || fileName == ".." {
		fileName = ""
	}
	hasPrefix := strings.HasPrefix(strings.ToLower(fileName), providerName+"-")
	if !hasPrefix && !looksLikeOurProjection(req.RawJSON) {
		return okEnvelope(pluginapi.AuthParseResponse{Handled: false})
	}

	now := clockNow()
	doc, suppressed, hasExplicitDisabled, err := decodeProjectionDocWithFlags(req.RawJSON)
	if err != nil {
		return nil, err
	}
	if !suppressed && doc.AccountID != "" && hasExplicitDisabled {
		if ctrl.vault.SyncHostDisabled(doc.AccountID, doc.ProjectionEpoch, doc.Disabled, now) {
			ctrl.CancelAccountInvocations(doc.AccountID)
		}
	}

	if !ctrl.EndpointBridgeEnabled() || suppressed || strings.TrimSpace(doc.AccountID) == "" {
		return okEnvelope(pluginapi.AuthParseResponse{Handled: true})
	}

	acc, err := ctrl.vault.GetAccount(doc.AccountID, now)
	if err != nil || acc == nil {
		return okEnvelope(pluginapi.AuthParseResponse{Handled: true})
	}
	// If an older or un-epoched projection was restored on disk and lags behind the vault, rewrite it asynchronously!
	curEpoch := ctrl.vault.CurrentProjectionEpoch()
	if doc.Disabled != acc.Disabled || doc.ProjectionEpoch == 0 || (curEpoch > 0 && doc.ProjectionEpoch < curEpoch) {
		ctrl.ScheduleProjectionReconcile()
	}

	doc.GrantGeneration = acc.GrantGeneration
	doc.Label = acc.Label
	doc.Disabled = acc.Disabled
	doc.DpopThumbprint = acc.DpopThumbprint
	doc.SignedInAt = acc.SignedInAt
	if exp := acc.Credential.ExpiresTime(); !exp.IsZero() {
		doc.ExpiresAt = exp.Format(time.RFC3339)
	}
	auth := buildProjectionAuthData(doc, fileName, req.Path)
	return okEnvelope(pluginapi.AuthParseResponse{Handled: true, Auth: auth})
}

func handleModelsForAuth(raw []byte) ([]byte, error) {
	var req pluginapi.AuthModelRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	ctrl.NoteHostConfig(req.Host)

	if !ctrl.EndpointBridgeEnabled() {
		return okEnvelope(pluginapi.ModelResponse{
			Provider: providerName,
			Models:   []pluginapi.ModelInfo{},
		})
	}

	doc, suppressed, err := decodeProjectionDoc(req.StorageJSON)
	if err != nil || suppressed || doc.AccountID == "" {
		return okEnvelope(pluginapi.ModelResponse{
			Provider: providerName,
			Models:   []pluginapi.ModelInfo{},
		})
	}
	acc, err := ctrl.vault.GetAccount(doc.AccountID, clockNow())
	if err != nil || acc == nil || acc.Disabled {
		return okEnvelope(pluginapi.ModelResponse{
			Provider: providerName,
			Models:   []pluginapi.ModelInfo{},
		})
	}

	st := ctrl.rtMgr.Detect(context.Background())
	ptrs := ultraadapter.BuildCPAModelList(st.Models)
	models := make([]pluginapi.ModelInfo, 0, len(ptrs))
	for _, m := range ptrs {
		if m != nil {
			models = append(models, *m)
		}
	}
	return okEnvelope(pluginapi.ModelResponse{
		Provider: providerName,
		Models:   models,
	})
}

func handleRefreshAuth(raw []byte) ([]byte, error) {
	var req pluginapi.AuthRefreshRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	ctrl.NoteHostConfig(req.Host)

	if !ctrl.EndpointBridgeEnabled() {
		return nil, requireEndpointBridgeEnabledErr()
	}
	doc, suppressed, err := decodeProjectionDoc(req.StorageJSON)
	if err != nil || suppressed || doc.AccountID == "" {
		return nil, pluginStatusError{status: http.StatusUnauthorized, message: "Google Ultra account projection is inactive"}
	}
	now := clockNow()
	acc, err := ctrl.vault.GetAccount(doc.AccountID, now)
	if err != nil {
		return nil, pluginStatusError{status: http.StatusUnauthorized, message: err.Error()}
	}

	if exp := acc.Credential.ExpiresTime(); exp.IsZero() || exp.Before(now.Add(10*time.Minute)) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		_ = ctrl.FetchAccountQuota(ctx, acc.ID, true)
		cancel()
		if updated, getErr := ctrl.vault.GetAccount(doc.AccountID, clockNow()); getErr == nil && updated != nil {
			acc = updated
		}
	}

	doc.GrantGeneration = acc.GrantGeneration
	doc.Label = acc.Label
	doc.Disabled = acc.Disabled
	doc.DpopThumbprint = acc.DpopThumbprint
	if exp := acc.Credential.ExpiresTime(); !exp.IsZero() {
		doc.ExpiresAt = exp.Format(time.RFC3339)
	}

	existingPath := ""
	if req.Attributes != nil {
		existingPath = strings.TrimSpace(req.Attributes[attrPath])
	}
	fname := ultravault.ProjectionFileName(acc.ID)
	if existingPath != "" {
		fname = filepath.Base(existingPath)
	}
	authData := buildProjectionAuthData(doc, fname, existingPath)
	nextRefresh := clockNow().Add(25 * time.Minute)
	if exp := acc.Credential.ExpiresTime(); !exp.IsZero() {
		if cand := exp.Add(-10 * time.Minute); cand.After(clockNow().Add(time.Minute)) {
			nextRefresh = cand
		}
	}
	return okEnvelope(pluginapi.AuthRefreshResponse{
		Auth:             authData,
		NextRefreshAfter: nextRefresh,
	})
}

func handleLoginStart(raw []byte) ([]byte, error) {
	var req pluginapi.AuthLoginStartRequest
	_ = json.Unmarshal(raw, &req)
	ctrl.NoteHostConfig(req.Host)

	var stateBytes [16]byte
	_, _ = cryptorand.Read(stateBytes[:])
	state := hex.EncodeToString(stateBytes[:])
	expiresAt := clockNow().Add(loginSessionTTL)

	baseURL := strings.TrimSpace(ctrl.ConfigSnapshot().LoginBaseURL)
	targetURL := resourceBasePath + loginResourcePath + "?state=" + state
	if baseURL != "" {
		targetURL = strings.TrimRight(baseURL, "/") + targetURL
	}
	return okEnvelope(pluginapi.AuthLoginStartResponse{
		Provider:  providerName,
		URL:       targetURL,
		State:     state,
		ExpiresAt: expiresAt,
	})
}

func handleLoginPoll(raw []byte) ([]byte, error) {
	var req pluginapi.AuthLoginPollRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	ctrl.NoteHostConfig(req.Host)

	if !ctrl.EndpointBridgeEnabled() {
		return okEnvelope(pluginapi.AuthLoginPollResponse{
			Status:  pluginapi.AuthLoginStatusError,
			Message: "Mode A (Native Pi Control Plane) stores accounts privately; use the Google Ultra Usage page to add or switch Pi accounts without creating CPA proxy AuthFiles.",
		})
	}

	sess, ok := ctrl.GetLoginSession(strings.TrimSpace(req.State))
	if !ok {
		return okEnvelope(pluginapi.AuthLoginPollResponse{
			Status:  pluginapi.AuthLoginStatusPending,
			Message: "Open the Google Ultra sign-in page to start authentication.",
		})
	}
	switch sess.Status {
	case "completed":
		if sess.SavedAccount == nil {
			return okEnvelope(pluginapi.AuthLoginPollResponse{
				Status:  pluginapi.AuthLoginStatusError,
				Message: "Sign-in finished without an account summary",
			})
		}
		acc := sess.SavedAccount
		expStr := ""
		if !acc.AccessExpiresAt.IsZero() {
			expStr = acc.AccessExpiresAt.Format(time.RFC3339)
		}
		plan, _ := ctrl.vault.PlanProjections(clockNow())
		doc := ultravault.CPAProjectionDocument{
			Type:            providerName,
			AuthKind:        authKindOAuth,
			AccountID:       acc.ID,
			GrantGeneration: acc.GrantGeneration,
			ProjectionEpoch: plan.ProjectionEpoch,
			Label:           acc.Label,
			Note:            acc.Note,
			Email:           acc.Email,
			DpopThumbprint:  acc.DpopThumbprint,
			SignedInAt:      acc.SignedInAt.Unix(),
			ExpiresAt:       expStr,
		}
		fname := ultravault.ProjectionFileName(acc.ID)
		return okEnvelope(pluginapi.AuthLoginPollResponse{
			Status:  pluginapi.AuthLoginStatusSuccess,
			Message: "Google AI Ultra account connected via official Pi runtime",
			Auth:    buildProjectionAuthData(doc, fname, ""),
		})
	case "error", "cancelled":
		msg := sess.Error
		if msg == "" {
			msg = "Google AI Ultra sign-in cancelled"
		}
		return okEnvelope(pluginapi.AuthLoginPollResponse{
			Status:  pluginapi.AuthLoginStatusError,
			Message: msg,
		})
	default:
		return okEnvelope(pluginapi.AuthLoginPollResponse{
			Status:  pluginapi.AuthLoginStatusPending,
			Message: "Waiting for Google AI Ultra authorization in official Pi runtime",
		})
	}
}

// ---- Mode B Executor RPC handlers (with independent Mode A HTTP 403 gate & epoch cancellation) ----

func requireEndpointBridgeEnabledErr() error {
	return pluginStatusError{
		status:  http.StatusForbidden,
		message: "Google Ultra endpoint_bridge is disabled (Mode A: Native Pi Control Plane). Enable endpoint_bridge in Google Ultra Usage or config.yaml to serve /v1/* requests.",
	}
}

func requireEndpointBridgeEnabled() error {
	if !ctrl.EndpointBridgeEnabled() {
		return requireEndpointBridgeEnabledErr()
	}
	return nil
}

func handleExecute(raw []byte) ([]byte, error) {
	invCtx, epoch, cancel, err := ctrl.BeginBridgeInvocation(context.Background())
	if err != nil {
		return nil, err
	}
	defer cancel()

	var req pluginapi.ExecutorRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}

	prep, err := prepareBridgeInvocation(invCtx, epoch, req)
	if err != nil {
		return nil, err
	}
	asm, piRes, err := runPreparedBridgeInvocation(invCtx, prep, nil)
	if err != nil {
		return nil, err
	}
	payload := asm.BuildNonStreamJSON(piRes)
	return okEnvelope(pluginapi.ExecutorResponse{
		Payload: payload,
		Headers: http.Header{"Content-Type": []string{"application/json"}},
	})
}

func handleExecuteStream(raw []byte) ([]byte, error) {
	invCtx, epoch, cancel, err := ctrl.BeginBridgeInvocation(context.Background())
	if err != nil {
		return nil, err
	}

	var req executorStreamRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		cancel()
		return nil, err
	}

	prepared, err := prepareBridgeInvocation(invCtx, epoch, req.ExecutorRequest)
	if err != nil {
		cancel()
		return nil, err
	}

	headers := http.Header{"Content-Type": []string{"text/event-stream"}}
	if req.StreamID == "" {
		defer cancel()
		var chunks []pluginapi.ExecutorStreamChunk
		asm, _, execErr := runPreparedBridgeInvocation(invCtx, prepared, func(frame []byte) error {
			chunks = append(chunks, pluginapi.ExecutorStreamChunk{Payload: frame})
			return nil
		})
		if execErr != nil {
			return nil, execErr
		}
		chunks = append(chunks, pluginapi.ExecutorStreamChunk{Payload: asm.DoneFrame()})
		return okEnvelope(synchronousStreamResponse{Headers: headers, Chunks: chunks})
	}

	go func(streamID string, prep preparedInvocation, sCtx context.Context, sCancel context.CancelFunc) {
		defer recoverGoroutine("execute_stream_" + streamID)
		defer sCancel()

		var streamErr error
		defer func() {
			streamClose(streamID, streamErr)
		}()

		asm, _, execErr := runPreparedBridgeInvocation(sCtx, prep, func(frame []byte) error {
			if emitErr := streamEmit(streamID, frame); emitErr != nil {
				sCancel()
				return emitErr
			}
			return nil
		})
		if execErr != nil {
			if !errors.Is(execErr, context.Canceled) {
				streamErr = execErr
			} else if !ctrl.EndpointBridgeEnabled() {
				streamErr = requireEndpointBridgeEnabledErr()
			}
			return
		}
		_ = streamEmit(streamID, asm.DoneFrame())
	}(req.StreamID, prepared, invCtx, cancel)

	return okEnvelope(synchronousStreamResponse{Headers: headers})
}

func handleCountTokens(_ []byte) ([]byte, error) {
	if err := requireEndpointBridgeEnabled(); err != nil {
		return nil, err
	}
	return nil, pluginStatusError{
		status:  http.StatusNotImplemented,
		message: "Google AI Ultra Interactions API does not expose standalone token counting",
	}
}

func handleHTTPRequest(_ []byte) ([]byte, error) {
	if err := requireEndpointBridgeEnabled(); err != nil {
		return nil, err
	}
	return nil, pluginStatusError{
		status:  http.StatusForbidden,
		message: "Direct passthrough HTTP requests are disabled; use standard model generation endpoints",
	}
}

type preparedInvocation struct {
	bridgeEpoch uint64
	accountID   string
	account     *ultravault.Account
	worker      *pibridge.Worker
	converted   ultraadapter.ConvertedPiRequest
	scope       ultraadapter.CacheScope
	baseURL     string
}

func checkAccountDispatchable(acc *ultravault.Account, now time.Time) error {
	if acc == nil {
		return pluginStatusError{status: http.StatusUnauthorized, message: "Google Ultra account was not found"}
	}
	if acc.Disabled {
		return pluginStatusError{status: http.StatusForbidden, message: "Google Ultra account is disabled"}
	}
	if acc.CooldownUntil > now.Unix() {
		retrySecs := max(1, int(acc.CooldownUntil-now.Unix()))
		reason := acc.CooldownReason
		if reason == "" {
			reason = "cooldown"
		}
		return pluginStatusError{
			status:            http.StatusTooManyRequests,
			message:           fmt.Sprintf("Google Ultra account %q is cooling down (%s)", acc.Label, reason),
			retryable:         true,
			retryAfterSeconds: retrySecs,
		}
	}
	return nil
}

func prepareBridgeInvocation(ctx context.Context, bridgeEpoch uint64, req pluginapi.ExecutorRequest) (preparedInvocation, error) {
	if !ctrl.BridgeEpochMatches(bridgeEpoch) {
		return preparedInvocation{}, requireEndpointBridgeEnabledErr()
	}
	if err := ctrl.ValidateStorageSafety(); err != nil {
		return preparedInvocation{}, pluginStatusError{status: http.StatusBadRequest, message: err.Error()}
	}
	doc, suppressed, err := decodeProjectionDoc(req.StorageJSON)
	if err != nil || suppressed || strings.TrimSpace(doc.AccountID) == "" {
		return preparedInvocation{}, pluginStatusError{
			status:  http.StatusUnauthorized,
			message: "Google Ultra scheduling credential is missing account_id",
		}
	}
	now := clockNow()
	acc, err := ctrl.vault.GetAccount(doc.AccountID, now)
	if err != nil {
		return preparedInvocation{}, pluginStatusError{status: http.StatusUnauthorized, message: err.Error()}
	}
	if err := checkAccountDispatchable(acc, now); err != nil {
		return preparedInvocation{}, err
	}

	callerScope := extractTrustedCallerScope(req)
	scope := ultraadapter.CacheScope{
		CallerScope:     callerScope,
		AccountID:       acc.ID,
		GrantGeneration: acc.GrantGeneration,
	}

	payload := req.Payload
	if len(bytes.TrimSpace(payload)) == 0 {
		payload = req.OriginalRequest
	}
	conv, err := ultraadapter.InteractionsToPiRequest(payload, req.Model, scope, ctrl.thoughtCache, now)
	if err != nil {
		return preparedInvocation{}, pluginStatusError{status: http.StatusBadRequest, message: err.Error()}
	}
	scope.PhysicalModelID = conv.PhysicalModelID
	scope.SessionScope = conv.SessionScope
	scope.TurnPrefixDigest = conv.TurnPrefixDigest

	wk, _, err := ctrl.AcquireWorker(ctx, acc.ProxyURL)
	if err != nil {
		return preparedInvocation{}, pluginStatusError{
			status:  http.StatusServiceUnavailable,
			message: "Official Pi Runtime is not ready: " + err.Error(),
		}
	}

	return preparedInvocation{
		bridgeEpoch: bridgeEpoch,
		accountID:   acc.ID,
		account:     acc,
		worker:      wk,
		converted:   conv,
		scope:       scope,
		baseURL:     strings.TrimSpace(ctrl.ConfigSnapshot().InteractionsBaseURLOverride),
	}, nil
}

func runPreparedBridgeInvocation(
	ctx context.Context,
	prep preparedInvocation,
	onFrame func([]byte) error,
) (*ultraadapter.StreamAssembler, pibridge.StreamChatResult, error) {
	if !ctrl.BridgeEpochMatches(prep.bridgeEpoch) {
		return nil, pibridge.StreamChatResult{}, requireEndpointBridgeEnabledErr()
	}
	acctCtx, detachAcct := ctrl.AttachAccountInvocation(ctx, prep.accountID)
	defer detachAcct()

	if err := ctrl.pacer.WaitTurn(acctCtx, prep.accountID); err != nil {
		if !ctrl.BridgeEpochMatches(prep.bridgeEpoch) {
			return nil, pibridge.StreamChatResult{}, requireEndpointBridgeEnabledErr()
		}
		if latest, lErr := ctrl.vault.GetAccount(prep.accountID, clockNow()); lErr != nil {
			return nil, pibridge.StreamChatResult{}, pluginStatusError{status: http.StatusUnauthorized, message: lErr.Error()}
		} else if dErr := checkAccountDispatchable(latest, clockNow()); dErr != nil {
			return nil, pibridge.StreamChatResult{}, dErr
		}
		return nil, pibridge.StreamChatResult{}, err
	}

	// Revalidate mode admission, account existence, disablement, cooldown, and grant generation AFTER pacing!
	if !ctrl.BridgeEpochMatches(prep.bridgeEpoch) {
		return nil, pibridge.StreamChatResult{}, requireEndpointBridgeEnabledErr()
	}
	nowBefore := clockNow()
	freshAcc, accErr := ctrl.vault.GetAccount(prep.accountID, nowBefore)
	if accErr != nil {
		return nil, pibridge.StreamChatResult{}, pluginStatusError{status: http.StatusUnauthorized, message: accErr.Error()}
	}
	if dispErr := checkAccountDispatchable(freshAcc, nowBefore); dispErr != nil {
		return nil, pibridge.StreamChatResult{}, dispErr
	}
	if freshAcc.GrantGeneration != prep.account.GrantGeneration {
		return nil, pibridge.StreamChatResult{}, pluginStatusError{
			status:    http.StatusConflict,
			message:   "Account grant changed while queued; retry request",
			retryable: true,
		}
	}

	asm := ultraadapter.NewStreamAssembler(prep.converted.PublicModelID)
	var lastHTTP pibridge.HTTPResponseEvent
	var emitFailure error

	streamCtx, cancel := context.WithCancel(acctCtx)
	defer cancel()

	res, callErr := prep.worker.StreamChat(streamCtx, pibridge.StreamChatInput{
		AccountID:       freshAcc.ID,
		GrantGeneration: freshAcc.GrantGeneration,
		Credential:      freshAcc.Credential,
		PhysicalModelID: prep.converted.PhysicalModelID,
		Context:         prep.converted.Context,
		Reasoning:       prep.converted.Reasoning,
		MaxTokens:       prep.converted.MaxTokens,
		ToolChoice:      prep.converted.ToolChoice,
		BaseURLOverride: prep.baseURL,
	}, func(hr pibridge.HTTPResponseEvent) {
		lastHTTP = hr
	}, func(rawEv json.RawMessage) {
		frames := asm.ProcessRawEvent(rawEv)
		if onFrame != nil && emitFailure == nil {
			for _, f := range frames {
				if err := onFrame(f); err != nil {
					emitFailure = err
					cancel()
					break
				}
			}
		}
	})

	if emitFailure != nil {
		return asm, res, emitFailure
	}
	now := clockNow()

	if callErr != nil || res.StopReason == "error" || res.StopReason == "aborted" {
		if !ctrl.BridgeEpochMatches(prep.bridgeEpoch) {
			return asm, res, requireEndpointBridgeEnabledErr()
		}
		if latest, lErr := ctrl.vault.GetAccount(prep.accountID, now); lErr != nil {
			return asm, res, pluginStatusError{status: http.StatusUnauthorized, message: lErr.Error()}
		} else if dErr := checkAccountDispatchable(latest, now); dErr != nil {
			return asm, res, dErr
		}
		if ctx.Err() != nil {
			return asm, res, ctx.Err()
		}
		errMsg := res.ErrorMessage
		if errMsg == "" && callErr != nil {
			errMsg = callErr.Error()
		}
		status := res.HTTPStatus
		headers := res.HTTPHeaders
		if status == 0 {
			status = lastHTTP.Status
			headers = lastHTTP.Headers
		}
		classified := ultraadapter.ClassifyFailure(status, headers, errMsg, now)
		if !classified.ParkAccountUntil.IsZero() {
			ctrl.vault.ParkAccount(freshAcc.ID, classified.Kind, classified.ParkAccountUntil, now)
		}
		u := asm.Usage()
		ctrl.telemetry.RecordBridgeCall(
			freshAcc.ID,
			prep.converted.PublicModelID,
			u.InputTokens, u.CachedTokens, u.OutputTokens, u.ThoughtTokens, u.TotalTokens,
			classified.Kind,
			classified.Message,
			classified.ParkAccountUntil,
			now,
		)
		return asm, res, pluginStatusError{
			status:            classified.HTTPStatus,
			message:           classified.Message,
			retryable:         classified.Kind == "rate_limit" || classified.Kind == "monthly_quota" || classified.Kind == "upstream",
			retryAfterSeconds: int(classified.RetryAfter.Seconds()),
		}
	}

	asm.CommitThoughtSignatures(prep.scope, ctrl.thoughtCache, now)
	u := asm.Usage()
	ctrl.telemetry.RecordBridgeCall(
		freshAcc.ID,
		prep.converted.PublicModelID,
		u.InputTokens, u.CachedTokens, u.OutputTokens, u.ThoughtTokens, u.TotalTokens,
		"",
		"",
		time.Time{},
		now,
	)
	return asm, res, nil
}

// extractTrustedCallerScope reads ONLY host-populated ExecutorRequest.Metadata keys — never client HTTP headers
// and never a shared default string, so replay is automatically disabled when caller identity is unverified.
func extractTrustedCallerScope(req pluginapi.ExecutorRequest) string {
	if req.Metadata == nil {
		return ""
	}
	for _, k := range []string{"caller_scope", "client_key_id", "api_key_hash", "api_key", "tenant_id"} {
		if s, ok := req.Metadata[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// ---- QuotaProvider RPC handlers ----

func handleQuotaDescribe() ([]byte, error) {
	return okEnvelope(quotaDescribeResponse{
		SupportedProviders: []string{providerName},
		DisplayName:        pluginDisplayName,
		SupportsReset:      false,
	})
}

func handleQuotaFetch(raw []byte) ([]byte, error) {
	var req quotaFetchRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	accountID := ""
	if req.Metadata != nil {
		if s, ok := req.Metadata["account_id"].(string); ok {
			accountID = strings.TrimSpace(s)
		}
	}
	if accountID == "" && req.Attrs != nil {
		accountID = strings.TrimSpace(req.Attrs["account_id"])
	}
	if accountID == "" && strings.TrimSpace(req.AuthIndex) != "" {
		getReq, _ := json.Marshal(pluginapi.HostAuthGetRequest{AuthIndex: strings.TrimSpace(req.AuthIndex)})
		var got pluginapi.HostAuthGetResponse
		if callHostJSON(pluginabi.MethodHostAuthGet, getReq, &got) == nil {
			if doc, suppressed, err := decodeProjectionDoc(got.JSON); err == nil && !suppressed {
				accountID = doc.AccountID
			}
		}
	}
	if accountID == "" {
		return errorEnvelope("quota_unavailable", "account_id could not be resolved for auth_index"), nil
	}

	q := ctrl.FetchAccountQuota(context.Background(), accountID, true)
	if !q.Available {
		msg := q.Error
		if msg == "" {
			msg = "Google AI Ultra monthly quota unavailable"
		}
		return errorEnvelope("quota_unavailable", msg), nil
	}

	resetStr := ""
	if !q.ResetTime.IsZero() {
		resetStr = q.ResetTime.Format(time.RFC3339)
	}
	return okEnvelope(quotaFetchResponse{
		Subscription: &quotaSubscription{
			Plan:     "Google AI Ultra",
			TierName: "Pilot Unpaid Services",
			TierID:   "google-ai-ultra",
		},
		Summary: []quotaMetric{
			{Key: "remaining_pct", Label: "Monthly Allowance Remaining", Value: q.RemainingPercentage, Unit: "%"},
			{Key: "used_pct", Label: "Monthly Allowance Used", Value: q.UsedPercentage, Unit: "%"},
		},
		Groups: []quotaGroup{
			{
				DisplayName: "Google AI Ultra Monthly Allowance",
				Buckets: []quotaBucket{
					{
						Window:            "monthly",
						RemainingFraction: q.RemainingPercentage / 100.0,
						ResetTime:         resetStr,
						Description:       fmt.Sprintf("%.1f%% remaining", q.RemainingPercentage),
					},
				},
			},
		},
	})
}

func handleQuotaReset() ([]byte, error) {
	return okEnvelope(map[string]any{"success": false, "message": "Google AI Ultra quota resets automatically on Google's monthly schedule"})
}

// ---- Projection Helpers ----

func isHostProbeDoc(raw []byte) bool {
	if len(bytes.TrimSpace(raw)) == 0 {
		return false
	}
	var probe struct {
		Type      string `json:"type"`
		HostProbe bool   `json:"host_probe"`
	}
	return json.Unmarshal(raw, &probe) == nil && probe.HostProbe && strings.EqualFold(strings.TrimSpace(probe.Type), providerName)
}

func looksLikeOurProjection(raw []byte) bool {
	if len(bytes.TrimSpace(raw)) == 0 {
		return false
	}
	var probe struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(raw, &probe) == nil && strings.EqualFold(strings.TrimSpace(probe.Type), providerName)
}

func decodeProjectionDoc(raw []byte) (ultravault.CPAProjectionDocument, bool, error) {
	doc, suppressed, _, err := decodeProjectionDocWithFlags(raw)
	return doc, suppressed, err
}

func decodeProjectionDocWithFlags(raw []byte) (ultravault.CPAProjectionDocument, bool, bool, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ultravault.CPAProjectionDocument{}, false, false, errors.New("empty Google Ultra projection JSON")
	}
	var marker struct {
		Suppressed bool  `json:"suppressed"`
		Disabled   *bool `json:"disabled"`
	}
	_ = json.Unmarshal(raw, &marker)
	if marker.Suppressed {
		return ultravault.CPAProjectionDocument{}, true, false, nil
	}
	var doc ultravault.CPAProjectionDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ultravault.CPAProjectionDocument{}, false, false, err
	}
	return doc, false, marker.Disabled != nil, nil
}

func buildProjectionAuthData(doc ultravault.CPAProjectionDocument, fileName, existingPath string) pluginapi.AuthData {
	doc.Type = providerName
	doc.AuthKind = authKindOAuth
	if fileName == "" {
		fileName = ultravault.ProjectionFileName(doc.AccountID)
	}
	storage, _ := json.Marshal(doc)

	attrs := map[string]string{
		attrAuthKind: authKindOAuth,
		"account_id": doc.AccountID,
	}
	if existingPath != "" {
		attrs[attrPath] = existingPath
		attrs[attrSource] = existingPath
		attrs[attrSourceBackend] = authSourceFile
	}
	meta := map[string]any{
		"type":                     providerName,
		"account_id":               doc.AccountID,
		"grant_generation":         doc.GrantGeneration,
		"projection_epoch":         doc.ProjectionEpoch,
		"dpop_thumbprint":          doc.DpopThumbprint,
		"refresh_interval_seconds": 1800,
		attrAuthKind:               authKindOAuth,
	}
	if doc.Priority != 0 {
		meta["priority"] = doc.Priority
		attrs["priority"] = strconv.Itoa(doc.Priority)
	}
	if doc.Weight != 0 {
		meta["weight"] = doc.Weight
		attrs["weight"] = strconv.Itoa(doc.Weight)
	}

	nextRef := clockNow().Add(25 * time.Minute)
	if exp, err := time.Parse(time.RFC3339, doc.ExpiresAt); err == nil {
		if cand := exp.Add(-10 * time.Minute); cand.After(clockNow().Add(time.Minute)) {
			nextRef = cand
		}
	}

	label := strings.TrimSpace(doc.Label)
	if label == "" {
		label = "Google Ultra"
	}

	return pluginapi.AuthData{
		Provider:         providerName,
		ID:               fileName,
		FileName:         fileName,
		Label:            label,
		ProxyURL:         strings.TrimSpace(doc.ProxyURL),
		StorageJSON:      storage,
		Metadata:         meta,
		Attributes:       attrs,
		Disabled:         doc.Disabled,
		NextRefreshAfter: nextRef,
	}
}
