package main

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/pibridge"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/piruntime"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultraadapter"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultratelemetry"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

const (
	quotaCacheTTL     = 60 * time.Second
	quotaRefreshFloor = 10 * time.Second
	loginSessionTTL   = 15 * time.Minute
)

type quotaCacheEntry struct {
	quota     ultratelemetry.AccountQuota
	fetchedAt time.Time
}

type loginSession struct {
	ID                 string                     `json:"session_id"`
	CPAState           string                     `json:"cpa_state,omitempty"`
	TargetAccountID    string                     `json:"target_account_id,omitempty"`
	Label              string                     `json:"label,omitempty"`
	Note               string                     `json:"note,omitempty"`
	ActivateInPi       bool                       `json:"activate_in_pi"`
	Status             string                     `json:"status"` // "starting", "waiting", "completed", "error", "cancelled"
	AuthURL            string                     `json:"auth_url,omitempty"`
	RedirectURI        string                     `json:"redirect_uri,omitempty"`
	Notices            []string                   `json:"notices,omitempty"`
	PromptPlaceholder  string                     `json:"prompt_placeholder,omitempty"`
	WaitingForCallback bool                       `json:"waiting_for_callback"`
	Error              string                     `json:"error,omitempty"`
	SavedAccount       *ultravault.AccountSummary `json:"saved_account,omitempty"`
	ExpiresAt          time.Time                  `json:"expires_at"`
}

type pluginController struct {
	cfgSnap atomic.Pointer[pluginConfigSnapshot]
	cfgMu   sync.Mutex

	vault        *ultravault.Vault
	rtMgr        *piruntime.Manager
	pool         *pibridge.Pool
	thoughtCache *ultraadapter.ThoughtReplayCache
	pacer        *ultraadapter.Pacer
	telemetry    *ultratelemetry.Collector

	quotaMu          sync.Mutex
	quotaCache       map[string]quotaCacheEntry
	quotaLastRefresh map[string]time.Time
	quotaLocks       sync.Map

	loginMu       sync.Mutex
	loginSessions map[string]*loginSession
	stateToLogin  map[string]string

	reconcilePending atomic.Bool
	bootstrapOnce    atomic.Bool
}

func newPluginController() *pluginController {
	def := defaultConfigSnapshot()
	vaultCfg := buildVaultConfig(def)
	v := ultravault.NewVault(vaultCfg)
	rtOpts := buildRuntimeOptions(def, vaultCfg)
	rtMgr := piruntime.NewManager(rtOpts)

	c := &pluginController{
		vault:            v,
		rtMgr:            rtMgr,
		thoughtCache:     ultraadapter.NewThoughtReplayCache(30 * time.Minute),
		pacer:            ultraadapter.NewPacer(0, 0),
		telemetry:        ultratelemetry.NewCollector(vaultCfg.PiSessionGlobs),
		quotaCache:       make(map[string]quotaCacheEntry),
		quotaLastRefresh: make(map[string]time.Time),
		loginSessions:    make(map[string]*loginSession),
		stateToLogin:     make(map[string]string),
	}
	c.cfgSnap.Store(&def)
	c.pool = pibridge.NewPool(filepath.Join(vaultCfg.VaultDir, "ipc"), func(accountID string, grantGeneration uint64, updated ultravault.PiCredential) error {
		_, err := c.vault.CommitRefreshCAS(accountID, grantGeneration, updated, clockNow())
		return err
	})
	return c
}

func buildVaultConfig(snap pluginConfigSnapshot) ultravault.Config {
	eb := snap.EndpointBridgeDefault
	return ultravault.ResolveConfig(ultravault.Options{
		VaultDir:          snap.VaultDir,
		HostAuthDir:       snap.HostAuthDir,
		PiAuthPath:        snap.PiAuthPath,
		PiSignedInPath:    snap.PiSignedInPath,
		PiModelsStorePath: snap.PiModelsStorePath,
		PiSessionGlobs:    snap.PiSessionGlobs,
		SyncNativePi:      snap.SyncNativePi,
		AutoRotate:        snap.AutoRotate,
		EndpointBridge:    &eb,
		PilotEndDate:      snap.PilotEndDate,
	})
}

func buildRuntimeOptions(snap pluginConfigSnapshot, vaultCfg ultravault.Config) piruntime.Options {
	proxyURL := strings.TrimSpace(snap.ProxyURL)
	if proxyURL == "" {
		proxyURL = strings.TrimSpace(snap.HostProxyURL)
	}
	return piruntime.Options{
		RuntimeRoot:  filepath.Join(vaultCfg.VaultDir, "pi-runtime"),
		PiPackageDir: snap.PiPackageDir,
		PiBinary:     snap.PiBinary,
		NodeBinary:   snap.NodeBinary,
		NpmBinary:    snap.NpmBinary,
		NpmVersion:   snap.PiNpmVersion,
		ProxyURL:     proxyURL,
	}
}

func (c *pluginController) ConfigSnapshot() pluginConfigSnapshot {
	if ptr := c.cfgSnap.Load(); ptr != nil {
		return *ptr
	}
	return defaultConfigSnapshot()
}

func (c *pluginController) ApplyConfig(configYAML []byte) error {
	c.cfgMu.Lock()
	defer c.cfgMu.Unlock()

	prev := c.ConfigSnapshot()
	next, err := parseAndValidateSettings(prev, configYAML)
	if err != nil {
		return err
	}

	vaultCfg := buildVaultConfig(next)
	c.vault.Reconfigure(vaultCfg)
	if next.EndpointBridgeExplicit != nil || next.AutoRotate != nil {
		_, _ = c.vault.SetRuntimeToggles(next.EndpointBridgeExplicit, next.AutoRotate, clockNow())
	}

	c.rtMgr.Reconfigure(buildRuntimeOptions(next, vaultCfg))
	c.pacer.Reconfigure(next.MinTokenInterval, next.MaxTokenInterval)
	c.telemetry.SetSessionGlobs(vaultCfg.PiSessionGlobs)
	c.pool.SetScratchDir(filepath.Join(vaultCfg.VaultDir, "ipc"))
	c.pool.Reopen()
	c.cfgSnap.Store(&next)

	if next.AutoBootstrapPi && c.bootstrapOnce.CompareAndSwap(false, true) {
		go func() {
			defer recoverGoroutine("auto_bootstrap_pi")
			st := c.rtMgr.Detect(context.Background())
			if !st.Ready && st.NodeSupported {
				_, _ = c.rtMgr.Install(context.Background(), next.PiNpmVersion)
			}
		}()
	}

	c.ScheduleProjectionReconcile()
	return nil
}

func (c *pluginController) NoteHostConfig(host pluginapi.HostConfigSummary) {
	authDir := strings.TrimSpace(host.AuthDir)
	proxyURL := strings.TrimSpace(host.ProxyURL)
	if authDir == "" && proxyURL == "" {
		return
	}
	c.cfgMu.Lock()
	cur := c.ConfigSnapshot()
	changed := false
	if authDir != "" && cur.HostAuthDir == "" {
		cur.HostAuthDir = authDir
		changed = true
	}
	if proxyURL != "" && cur.HostProxyURL == "" {
		cur.HostProxyURL = proxyURL
		changed = true
	}
	if changed {
		vaultCfg := buildVaultConfig(cur)
		c.vault.Reconfigure(vaultCfg)
		c.rtMgr.Reconfigure(buildRuntimeOptions(cur, vaultCfg))
		c.telemetry.SetSessionGlobs(vaultCfg.PiSessionGlobs)
		c.pool.SetScratchDir(filepath.Join(vaultCfg.VaultDir, "ipc"))
		c.cfgSnap.Store(&cur)
	}
	c.cfgMu.Unlock()
}

func (c *pluginController) EndpointBridgeEnabled() bool {
	return c.vault.EndpointBridgeEnabled()
}

func (c *pluginController) EffectiveProxyURL(accountProxy string) string {
	if p := strings.TrimSpace(accountProxy); p != "" {
		return p
	}
	snap := c.ConfigSnapshot()
	if p := strings.TrimSpace(snap.ProxyURL); p != "" {
		return p
	}
	return strings.TrimSpace(snap.HostProxyURL)
}

func (c *pluginController) QuiesceAndStop() {
	c.loginMu.Lock()
	ids := make([]string, 0, len(c.loginSessions))
	for id, sess := range c.loginSessions {
		if sess.Status == "starting" || sess.Status == "waiting" {
			ids = append(ids, id)
			sess.Status = "cancelled"
		}
	}
	c.loginMu.Unlock()

	for _, id := range ids {
		_ = c.CancelLogin(id)
	}
	c.pool.QuiesceAndStop(3 * time.Second)
}

func (c *pluginController) AcquireWorker(ctx context.Context, accountProxy string) (*pibridge.Worker, piruntime.Status, error) {
	st := c.rtMgr.Detect(ctx)
	if !st.Ready {
		msg := st.Diagnostic
		if msg == "" {
			msg = "Official @earendil-works/pi-coding-agent runtime is not installed"
		}
		return nil, st, errors.New(msg)
	}
	wk, err := c.pool.Acquire(ctx, st.NodePath, st.PackageDir, c.EffectiveProxyURL(accountProxy))
	if err != nil {
		return nil, st, err
	}
	return wk, st, nil
}

// ScheduleProjectionReconcile triggers asynchronous Mode A <-> Mode B CPA scheduling AuthFile synchronization
// outside lifecycle and auth.parse locks so synchronous host.auth.save callbacks never deadlock.
func (c *pluginController) ScheduleProjectionReconcile() {
	if !c.reconcilePending.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer recoverGoroutine("reconcile_projections")
		defer c.reconcilePending.Store(false)
		time.Sleep(25 * time.Millisecond)
		c.ReconcileCPAProjectionsNow()
	}()
}

func (c *pluginController) ReconcileCPAProjectionsNow() {
	if hostAPI.Load() == nil && hostCallOverride == nil {
		return
	}
	docs, bridgeOn, err := c.vault.BuildProjections(clockNow())
	if err != nil {
		return
	}

	var listed struct {
		Files []pluginapi.HostAuthFileEntry `json:"files"`
	}
	hasHostList := callHostJSON(pluginabi.MethodHostAuthList, nil, &listed) == nil

	if !bridgeOn {
		// Mode A: create ZERO new CPA files, and suppress any previously projected Mode B files
		// by saving a minimal suppressed marker so auth.parse returns Handled=true with 0 Auth records.
		if !hasHostList {
			return
		}
		for _, entry := range listed.Files {
			if isOurHostEntry(entry) && entry.Name != "" {
				suppressedRaw, _ := json.Marshal(map[string]any{
					"type":       providerName,
					"suppressed": true,
				})
				saveReq, _ := json.Marshal(pluginapi.HostAuthSaveRequest{
					Name: filepath.Base(entry.Name),
					JSON: suppressedRaw,
				})
				_ = callHostJSON(pluginabi.MethodHostAuthSave, saveReq, nil)
			}
		}
		return
	}

	// Mode B: materialize one secret-free CPA scheduling projection per vault account.
	activeFiles := make(map[string]struct{}, len(docs))
	for _, doc := range docs {
		fname := ultravault.ProjectionFileName(doc.AccountID)
		activeFiles[fname] = struct{}{}
		rawDoc, err := json.Marshal(doc)
		if err != nil {
			continue
		}
		saveReq, _ := json.Marshal(pluginapi.HostAuthSaveRequest{
			Name: fname,
			JSON: rawDoc,
		})
		_ = callHostJSON(pluginabi.MethodHostAuthSave, saveReq, nil)
	}

	// Suppress any stale Mode B projection whose account was deleted from the vault.
	if hasHostList {
		for _, entry := range listed.Files {
			fname := filepath.Base(entry.Name)
			if isOurHostEntry(entry) && fname != "" && fname != "." {
				if _, keep := activeFiles[fname]; !keep {
					suppressedRaw, _ := json.Marshal(map[string]any{
						"type":       providerName,
						"suppressed": true,
					})
					saveReq, _ := json.Marshal(pluginapi.HostAuthSaveRequest{
						Name: fname,
						JSON: suppressedRaw,
					})
					_ = callHostJSON(pluginabi.MethodHostAuthSave, saveReq, nil)
				}
			}
		}
	}
}

func isOurHostEntry(entry pluginapi.HostAuthFileEntry) bool {
	if strings.EqualFold(entry.Provider, providerName) || strings.EqualFold(entry.Type, providerName) {
		return true
	}
	return strings.HasPrefix(strings.ToLower(filepath.Base(entry.Name)), providerName+"-")
}

// FetchAccountQuota reads Google's v1alpha:getUsagePerUserQuota through the warm Pi runtime worker.
func (c *pluginController) FetchAccountQuota(ctx context.Context, accountID string, forceRefresh bool) ultratelemetry.AccountQuota {
	now := clockNow()
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return ultratelemetry.AccountQuota{Error: "account_id is missing", FetchedAt: now}
	}

	lockAny, _ := c.quotaLocks.LoadOrStore(accountID, &sync.Mutex{})
	acctLock := lockAny.(*sync.Mutex)
	acctLock.Lock()
	defer acctLock.Unlock()

	c.quotaMu.Lock()
	cached, hasCached := c.quotaCache[accountID]
	lastRef := c.quotaLastRefresh[accountID]
	if hasCached && now.Sub(cached.fetchedAt) < quotaCacheTTL {
		if !forceRefresh || (!lastRef.IsZero() && now.Sub(lastRef) < quotaRefreshFloor) {
			c.quotaMu.Unlock()
			return cached.quota
		}
	}
	if forceRefresh {
		c.quotaLastRefresh[accountID] = now
	}
	c.quotaMu.Unlock()

	acc, err := c.vault.GetAccount(accountID, now)
	if err != nil {
		return ultratelemetry.AccountQuota{Error: err.Error(), FetchedAt: now}
	}

	wk, _, err := c.AcquireWorker(ctx, acc.ProxyURL)
	if err != nil {
		return ultratelemetry.AccountQuota{Error: err.Error(), FetchedAt: now}
	}

	quotaURL := strings.TrimSpace(c.ConfigSnapshot().QuotaEndpointOverride)
	qCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	res, err := wk.FetchQuota(qCtx, acc.ID, acc.GrantGeneration, acc.Credential, quotaURL)
	var parsed ultratelemetry.AccountQuota
	if err != nil {
		parsed = ultratelemetry.AccountQuota{Error: err.Error(), FetchedAt: clockNow()}
	} else {
		parsed = ultratelemetry.ParseQuotaResponse(res.Status, res.Body, clockNow())
	}

	c.quotaMu.Lock()
	c.quotaCache[accountID] = quotaCacheEntry{quota: parsed, fetchedAt: clockNow()}
	c.quotaMu.Unlock()
	return parsed
}

func (c *pluginController) ClearQuotaCache(accountID string) {
	c.quotaMu.Lock()
	if accountID == "" {
		c.quotaCache = make(map[string]quotaCacheEntry)
	} else {
		delete(c.quotaCache, accountID)
	}
	c.quotaMu.Unlock()
}

// ---- Official Pi Runtime OAuth Login Flow ----

func (c *pluginController) StartLogin(cpaState, targetAccountID, label, note string, activateInPi bool) (loginSession, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	wk, st, err := c.AcquireWorker(ctx, "")
	if err != nil {
		return loginSession{}, err
	}

	var idBytes [12]byte
	_, _ = cryptorand.Read(idBytes[:])
	sessID := "login_" + hex.EncodeToString(idBytes[:])
	now := clockNow()

	sess := &loginSession{
		ID:              sessID,
		CPAState:        strings.TrimSpace(cpaState),
		TargetAccountID: strings.TrimSpace(targetAccountID),
		Label:           strings.TrimSpace(label),
		Note:            strings.TrimSpace(note),
		ActivateInPi:    activateInPi,
		Status:          "starting",
		ExpiresAt:       now.Add(loginSessionTTL),
	}

	c.loginMu.Lock()
	c.pruneExpiredLoginsLocked(now)
	c.loginSessions[sessID] = sess
	if sess.CPAState != "" {
		c.stateToLogin[sess.CPAState] = sessID
	}
	cp := cloneLoginSession(sess)
	c.loginMu.Unlock()

	catalogJSON := ultraadapter.PiModelsStoreCatalogJSON(st.Models)

	go func() {
		defer recoverGoroutine("pi_oauth_login")
		loginCtx, loginCancel := context.WithTimeout(context.Background(), loginSessionTTL)
		defer loginCancel()

		cred, runErr := wk.RunLogin(loginCtx, sessID, func(ev pibridge.LoginNotifyPayload) {
			c.loginMu.Lock()
			cur := c.loginSessions[sessID]
			if cur != nil && cur.Status != "cancelled" {
				switch ev.Type {
				case "auth_url":
					cur.AuthURL = ev.URL
					cur.RedirectURI = ev.RedirectURI
					if cur.Status == "starting" {
						cur.Status = "waiting"
					}
				case "info":
					if msg := strings.TrimSpace(ev.Message); msg != "" {
						cur.Notices = appendUniqueString(cur.Notices, msg)
					}
				}
			}
			c.loginMu.Unlock()
		}, func(pr pibridge.LoginPromptPayload) {
			c.loginMu.Lock()
			cur := c.loginSessions[sessID]
			if cur != nil && cur.Status != "cancelled" {
				cur.Status = "waiting"
				cur.WaitingForCallback = true
				cur.PromptPlaceholder = pr.Placeholder
			}
			c.loginMu.Unlock()
		})

		if runErr != nil {
			c.loginMu.Lock()
			if cur := c.loginSessions[sessID]; cur != nil && cur.Status != "cancelled" {
				cur.Status = "error"
				cur.Error = sanitizePublicError(runErr.Error())
			}
			c.loginMu.Unlock()
			return
		}

		summary, saveErr := c.vault.SaveLogin(ultravault.SaveLoginInput{
			TargetAccountID: sess.TargetAccountID,
			Label:           sess.Label,
			Note:            sess.Note,
			ActivateInPi:    sess.ActivateInPi,
			Credential:      cred,
			ModelsCatalog:   catalogJSON,
		}, clockNow())

		c.loginMu.Lock()
		cur := c.loginSessions[sessID]
		if cur != nil {
			if saveErr != nil {
				cur.Status = "error"
				cur.Error = sanitizePublicError(saveErr.Error())
			} else {
				cur.Status = "completed"
				cur.AuthURL = "" // wipe transient OAuth URL once exchange completes
				cur.SavedAccount = &summary
			}
		}
		c.loginMu.Unlock()

		if saveErr == nil {
			c.thoughtCache.InvalidateAccount(summary.ID)
			c.ClearQuotaCache(summary.ID)
			c.ScheduleProjectionReconcile()
		}
	}()

	// Wait briefly (up to 600ms) for Pi's ModelRuntime.login to emit auth_url so the first UI response already includes it!
	deadline := time.Now().Add(600 * time.Millisecond)
	for time.Now().Before(deadline) {
		snap, ok := c.GetLoginSession(sessID)
		if !ok || snap.AuthURL != "" || snap.Status == "error" || snap.Status == "completed" {
			return snap, nil
		}
		time.Sleep(25 * time.Millisecond)
	}
	snap, _ := c.GetLoginSession(sessID)
	if snap.ID == "" {
		return cp, nil
	}
	return snap, nil
}

func (c *pluginController) GetLoginSession(sessionID string) (loginSession, bool) {
	c.loginMu.Lock()
	defer c.loginMu.Unlock()
	c.pruneExpiredLoginsLocked(clockNow())
	if realID, ok := c.stateToLogin[sessionID]; ok {
		sessionID = realID
	}
	sess, ok := c.loginSessions[sessionID]
	if !ok {
		return loginSession{}, false
	}
	return cloneLoginSession(sess), true
}

func (c *pluginController) SubmitLoginCallback(sessionID, callbackURL string) (loginSession, error) {
	callbackURL = strings.TrimSpace(callbackURL)
	if !strings.HasPrefix(callbackURL, "http://127.0.0.1:") && !strings.HasPrefix(callbackURL, "http://localhost:") {
		return loginSession{}, errors.New("paste the full http://127.0.0.1:<port>/oauth2callback?code=...&state=... redirect URL from your browser address bar")
	}

	c.loginMu.Lock()
	if realID, ok := c.stateToLogin[sessionID]; ok {
		sessionID = realID
	}
	_, ok := c.loginSessions[sessionID]
	c.loginMu.Unlock()
	if !ok {
		return loginSession{}, errors.New("sign-in session was not found or has expired")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	wk, _, err := c.AcquireWorker(ctx, "")
	if err != nil {
		return loginSession{}, err
	}
	if err := wk.SubmitLoginCallback(ctx, sessionID, callbackURL); err != nil {
		return loginSession{}, err
	}

	// Wait up to 8s for token exchange to finish so the UI gets immediate completion feedback.
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		snap, exists := c.GetLoginSession(sessionID)
		if !exists {
			break
		}
		if snap.Status == "completed" || snap.Status == "error" {
			return snap, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	snap, _ := c.GetLoginSession(sessionID)
	return snap, nil
}

func (c *pluginController) CancelLogin(sessionID string) error {
	c.loginMu.Lock()
	if realID, ok := c.stateToLogin[sessionID]; ok {
		sessionID = realID
	}
	if sess, ok := c.loginSessions[sessionID]; ok {
		sess.Status = "cancelled"
		sess.AuthURL = ""
	}
	c.loginMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	wk, _, err := c.AcquireWorker(ctx, "")
	if err != nil {
		return nil
	}
	return wk.CancelLogin(ctx, sessionID)
}

func (c *pluginController) ImportCredential(targetAccountID, label, note, rawJSON string, activateInPi bool) (ultravault.AccountSummary, error) {
	var cred ultravault.PiCredential
	if err := json.Unmarshal([]byte(strings.TrimSpace(rawJSON)), &cred); err != nil {
		return ultravault.AccountSummary{}, fmt.Errorf("parse Pi google-ai-ultra credential JSON: %w", err)
	}
	if err := cred.Validate(); err != nil {
		return ultravault.AccountSummary{}, err
	}
	st := c.rtMgr.Detect(context.Background())
	summary, err := c.vault.SaveLogin(ultravault.SaveLoginInput{
		TargetAccountID: targetAccountID,
		Label:           label,
		Note:            note,
		ActivateInPi:    activateInPi,
		Credential:      cred,
		ModelsCatalog:   ultraadapter.PiModelsStoreCatalogJSON(st.Models),
	}, clockNow())
	if err != nil {
		return ultravault.AccountSummary{}, err
	}
	c.thoughtCache.InvalidateAccount(summary.ID)
	c.ClearQuotaCache(summary.ID)
	c.ScheduleProjectionReconcile()
	return summary, nil
}

func (c *pluginController) pruneExpiredLoginsLocked(now time.Time) {
	for id, sess := range c.loginSessions {
		if now.After(sess.ExpiresAt) {
			if sess.CPAState != "" {
				delete(c.stateToLogin, sess.CPAState)
			}
			delete(c.loginSessions, id)
		}
	}
}

func cloneLoginSession(s *loginSession) loginSession {
	cp := *s
	cp.Notices = append([]string(nil), s.Notices...)
	if s.SavedAccount != nil {
		accCp := *s.SavedAccount
		cp.SavedAccount = &accCp
	}
	return cp
}

func appendUniqueString(list []string, val string) []string {
	for _, existing := range list {
		if existing == val {
			return list
		}
	}
	return append(list, val)
}

func sanitizePublicError(msg string) string {
	msg = strings.TrimSpace(msg)
	lower := strings.ToLower(msg)
	for _, secret := range []string{"code=", "access_token", "refresh_token"} {
		if strings.Contains(lower, secret) {
			return "OAuth exchange failed; start a fresh sign-in session and try again."
		}
	}
	if len(msg) > 260 {
		msg = msg[:260]
	}
	return msg
}

func recoverGoroutine(label string) {
	if rec := recover(); rec != nil {
		log.Printf("google-ultra-cpa: recovered panic in %s: %v\n%s", label, rec, debug.Stack())
	}
}
