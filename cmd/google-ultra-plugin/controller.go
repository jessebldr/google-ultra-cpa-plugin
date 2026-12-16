package main

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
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
	quotaCacheTTL           = 60 * time.Second
	quotaRefreshFloor       = 10 * time.Second
	loginSessionTTL         = 15 * time.Minute
	autoRotateCheckInterval = 60 * time.Second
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

	// Generation-bound Mode B execution admission & per-account cancellation.
	admMu          sync.Mutex
	bridgeEpoch    uint64
	bridgeCtx      context.Context
	bridgeCancel   context.CancelFunc
	invSeq         uint64
	accountCancels map[string]map[uint64]context.CancelFunc
	quiesced       bool

	// Autonomous background auto-rotation monitor.
	monitorCancel context.CancelFunc
	monitorDone   chan struct{}

	// Serialized dirty-generation CPA projection reconciler.
	reconcileMu          sync.Mutex
	reconcileWg          sync.WaitGroup
	reconcileReqGen      atomic.Uint64
	reconcileDoneGen     atomic.Uint64
	reconcileWakeRunning atomic.Bool
	probeMu              sync.Mutex

	quotaMu          sync.Mutex
	quotaCache       map[string]quotaCacheEntry
	quotaLastRefresh map[string]time.Time
	quotaLocks       sync.Map

	loginMu       sync.Mutex
	loginSessions map[string]*loginSession
	stateToLogin  map[string]string

	bootstrapOnce atomic.Bool
}

func newPluginController() *pluginController {
	def := defaultConfigSnapshot()
	vaultCfg := buildVaultConfig(def)
	v := ultravault.NewVault(vaultCfg)
	rtOpts := buildRuntimeOptions(def, vaultCfg)
	rtMgr := piruntime.NewManager(rtOpts)
	bCtx, bCancel := context.WithCancel(context.Background())

	c := &pluginController{
		vault:            v,
		rtMgr:            rtMgr,
		thoughtCache:     ultraadapter.NewThoughtReplayCache(30 * time.Minute),
		pacer:            ultraadapter.NewPacer(0, 0),
		telemetry:        ultratelemetry.NewCollector(vaultCfg.PiSessionGlobs),
		bridgeEpoch:      1,
		bridgeCtx:        bCtx,
		bridgeCancel:     bCancel,
		accountCancels:   make(map[string]map[uint64]context.CancelFunc),
		quotaCache:       make(map[string]quotaCacheEntry),
		quotaLastRefresh: make(map[string]time.Time),
		loginSessions:    make(map[string]*loginSession),
		stateToLogin:     make(map[string]string),
	}
	c.cfgSnap.Store(&def)
	v.SetHostProbeFunc(c.ProbeHostConfig)
	c.pool = pibridge.NewPool(filepath.Join(vaultCfg.VaultDir, "ipc"), func(accountID string, grantGeneration uint64, updated ultravault.PiCredential) error {
		committed, err := c.vault.CommitRefreshCAS(accountID, grantGeneration, updated, clockNow())
		if err != nil {
			return err
		}
		if !committed {
			return errors.New("stale grant generation or deleted account; refresh rejected")
		}
		return nil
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
	// Do not create state.json during plugin.register before HostAuthDir is known; only clear stale UI overrides if state.json already exists.
	if err := c.vault.ClearPersistedConfigOverridesIfPresent(next.EndpointBridgeExplicit != nil, next.AutoRotate != nil); err != nil {
		return err
	}

	c.rtMgr.Reconfigure(buildRuntimeOptions(next, vaultCfg))
	c.pacer.Reconfigure(next.MinTokenInterval, next.MaxTokenInterval)
	c.telemetry.SetSessionGlobs(vaultCfg.PiSessionGlobs)
	c.pool.SetScratchDir(filepath.Join(vaultCfg.VaultDir, "ipc"))
	c.pool.Reopen()
	c.cfgSnap.Store(&next)

	bridgeOn := c.vault.EndpointBridgeEnabled()
	c.rotateBridgeEpoch(bridgeOn, false)
	c.ensureAutoRotateMonitor()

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

// NoteHostConfig records host-supplied AuthDir (for non-overlap validation only — NEVER moving VaultDir!)
// and updates HostProxyURL dynamically (including clearing it when the host removes proxy-url).
func (c *pluginController) NoteHostConfig(host pluginapi.HostConfigSummary) {
	authDir := strings.TrimSpace(host.AuthDir)
	proxyURL := strings.TrimSpace(host.ProxyURL)

	c.cfgMu.Lock()
	defer c.cfgMu.Unlock()

	cur := c.ConfigSnapshot()
	changed := false
	if authDir != "" && cur.HostAuthDir != authDir {
		_ = c.vault.SetHostAuthDir(authDir)
		cur.HostAuthDir = authDir
		changed = true
	}
	if cur.HostProxyURL != proxyURL {
		cur.HostProxyURL = proxyURL
		changed = true
	}
	if changed {
		vaultCfg := c.vault.Config()
		c.rtMgr.Reconfigure(buildRuntimeOptions(cur, vaultCfg))
		c.cfgSnap.Store(&cur)
	}
}

// ProbeHostConfig triggers a zero-write auth.parse callback via host.auth.save so CPA supplies
// its current HostConfigSummary (AuthDir + ProxyURL) before any vault write or after a host config reload.
// Because auth.parse returns an intentional sentinel error for host_probe, CPA aborts before os.WriteFile.
// ProbeHostConfig discovers CPA's live HostConfigSummary (AuthDir + ProxyURL) using a random
// 128-bit nonce probe filename serialized with projection reconciliation so zero probe files remain on disk.
func (c *pluginController) ProbeHostConfig() {
	if hostAPI.Load() == nil {
		return
	}
	c.reconcileMu.Lock()
	defer c.reconcileMu.Unlock()
	c.probeHostConfigLocked()
}

func (c *pluginController) probeHostConfigLocked() {
	if hostAPI.Load() == nil {
		return
	}
	c.probeMu.Lock()
	defer c.probeMu.Unlock()

	var rnd [16]byte
	_, _ = cryptorand.Read(rnd[:])
	probeName := fmt.Sprintf(".%s-hostprobe-%s.json", providerName, hex.EncodeToString(rnd[:]))
	probeDoc, _ := json.Marshal(map[string]any{
		"type":       providerName,
		"host_probe": true,
	})
	req, _ := json.Marshal(pluginapi.HostAuthSaveRequest{
		Name: probeName,
		JSON: probeDoc,
	})
	var saved pluginapi.HostAuthSaveResponse
	_ = callHostJSON(pluginabi.MethodHostAuthSave, req, &saved)
	if savedPath := strings.TrimSpace(saved.Path); savedPath != "" {
		_ = os.Remove(savedPath)
		if c.ConfigSnapshot().HostAuthDir == "" {
			c.NoteHostConfig(pluginapi.HostConfigSummary{AuthDir: filepath.Dir(savedPath)})
		}
	} else if authDir := strings.TrimSpace(c.ConfigSnapshot().HostAuthDir); authDir != "" {
		_ = os.Remove(filepath.Join(authDir, probeName))
	}
}

func (c *pluginController) ValidateStorageSafety() error {
	if c.ConfigSnapshot().HostAuthDir == "" && hostAPI.Load() != nil {
		c.ProbeHostConfig()
	}
	return c.vault.Config().ValidateNonOverlappingPaths()
}

func (c *pluginController) isQuiesced() bool {
	c.admMu.Lock()
	q := c.quiesced
	c.admMu.Unlock()
	return q
}

func (c *pluginController) EndpointBridgeEnabled() bool {
	if c.isQuiesced() {
		return false
	}
	return c.vault.EndpointBridgeEnabled()
}

// BeginBridgeInvocation binds an execution request to the current Mode B admission epoch.
// If Mode B is disabled or transitions B -> A while paced or streaming, invCtx cancels immediately.
func (c *pluginController) BeginBridgeInvocation(parent context.Context) (context.Context, uint64, context.CancelFunc, error) {
	if !c.vault.EndpointBridgeEnabled() {
		return nil, 0, nil, requireEndpointBridgeEnabledErr()
	}
	c.admMu.Lock()
	if c.quiesced {
		c.admMu.Unlock()
		return nil, 0, nil, pluginStatusError{status: 503, message: "Google Ultra plugin is quiescing"}
	}
	epoch := c.bridgeEpoch
	baseCtx := c.bridgeCtx
	c.admMu.Unlock()

	invCtx, cancel := context.WithCancel(parent)
	stopWatch := context.AfterFunc(baseCtx, cancel)
	wrappedCancel := func() {
		stopWatch()
		cancel()
	}
	return invCtx, epoch, wrappedCancel, nil
}

func (c *pluginController) BridgeEpochMatches(epoch uint64) bool {
	if !c.vault.EndpointBridgeEnabled() {
		return false
	}
	c.admMu.Lock()
	ok := !c.quiesced && c.bridgeEpoch == epoch
	c.admMu.Unlock()
	return ok
}

func (c *pluginController) rotateBridgeEpoch(bridgeOn bool, markQuiesced bool) {
	c.admMu.Lock()
	prevCancel := c.bridgeCancel
	if !bridgeOn || markQuiesced {
		c.bridgeEpoch++
		bCtx, bCancel := context.WithCancel(context.Background())
		c.bridgeCtx = bCtx
		c.bridgeCancel = bCancel
	} else if c.quiesced {
		c.bridgeEpoch++
		bCtx, bCancel := context.WithCancel(context.Background())
		c.bridgeCtx = bCtx
		c.bridgeCancel = bCancel
	}
	c.quiesced = markQuiesced
	c.admMu.Unlock()

	if (!bridgeOn || markQuiesced) && prevCancel != nil {
		prevCancel()
	}
	if !bridgeOn || markQuiesced {
		c.pool.AbortAllStreams()
	}
}

func (c *pluginController) AttachAccountInvocation(parent context.Context, accountID string) (context.Context, func()) {
	acctCtx, cancel := context.WithCancel(parent)
	c.admMu.Lock()
	c.invSeq++
	seq := c.invSeq
	if c.accountCancels[accountID] == nil {
		c.accountCancels[accountID] = make(map[uint64]context.CancelFunc)
	}
	c.accountCancels[accountID][seq] = cancel
	c.admMu.Unlock()

	unregister := func() {
		c.admMu.Lock()
		if m := c.accountCancels[accountID]; m != nil {
			delete(m, seq)
			if len(m) == 0 {
				delete(c.accountCancels, accountID)
			}
		}
		c.admMu.Unlock()
		cancel()
	}
	return acctCtx, unregister
}

// CancelAccountInvocations aborts only in-flight invocations bound to accountID without disturbing other accounts.
func (c *pluginController) CancelAccountInvocations(accountID string) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return
	}
	c.admMu.Lock()
	m := c.accountCancels[accountID]
	delete(c.accountCancels, accountID)
	cancels := make([]context.CancelFunc, 0, len(m))
	for _, fn := range m {
		cancels = append(cancels, fn)
	}
	c.admMu.Unlock()

	for _, fn := range cancels {
		fn()
	}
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
	c.rotateBridgeEpoch(false, true)
	c.stopAutoRotateMonitor()
	c.reconcileWg.Wait()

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
	c.pool.QuiesceAndStop(16 * time.Second)
}

func (c *pluginController) ensureAutoRotateMonitor() {
	c.admMu.Lock()
	if c.quiesced || c.monitorCancel != nil {
		c.admMu.Unlock()
		return
	}
	mCtx, mCancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.monitorCancel = mCancel
	c.monitorDone = done
	c.admMu.Unlock()

	go func() {
		defer close(done)
		defer recoverGoroutine("auto_rotate_monitor")
		ticker := time.NewTicker(autoRotateCheckInterval)
		defer ticker.Stop()
		for {
			select {
			case <-mCtx.Done():
				return
			case <-ticker.C:
				c.runBackgroundAutoRotateCheck(mCtx)
			}
		}
	}()
}

func (c *pluginController) stopAutoRotateMonitor() {
	c.admMu.Lock()
	cancel := c.monitorCancel
	done := c.monitorDone
	c.monitorCancel = nil
	c.monitorDone = nil
	c.admMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (c *pluginController) runBackgroundAutoRotateCheck(ctx context.Context) {
	now := clockNow()
	snap, err := c.vault.Snapshot(now)
	if err != nil || !snap.AutoRotate || !snap.SyncNativePi || len(snap.Accounts) < 2 {
		return
	}
	rtStatus := c.rtMgr.Detect(ctx)
	quotas := make(map[string]ultratelemetry.AccountQuota, len(snap.Accounts))
	if rtStatus.Ready {
		for _, acc := range snap.Accounts {
			if ctx.Err() != nil {
				return
			}
			if !acc.Disabled {
				quotas[acc.ID] = c.FetchAccountQuota(ctx, acc.ID, false)
			}
		}
	}
	telem := c.telemetry.Collect(snap, now)
	signals := buildRotationSignals(snap.Accounts, quotas, telem)
	_, _, _ = c.vault.EvaluateAutoRotate(signals, ultraadapter.PiModelsStoreCatalogJSON(rtStatus.Models), clockNow())
}

func buildRotationSignals(
	accounts []ultravault.AccountSummary,
	quotas map[string]ultratelemetry.AccountQuota,
	telem ultratelemetry.Summary,
) map[string]ultravault.RotationSignal {
	signals := make(map[string]ultravault.RotationSignal, len(accounts))
	for _, acc := range accounts {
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
	return signals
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
	wk, err := c.pool.Acquire(ctx, st.NodePath, st.PackageDir, st.Revision, c.EffectiveProxyURL(accountProxy))
	if err != nil {
		return nil, st, err
	}
	return wk, st, nil
}

// ScheduleProjectionReconcile bumps the dirty generation counter and wakes the single serialized reconciler loop.
func (c *pluginController) ScheduleProjectionReconcile() {
	c.reconcileReqGen.Add(1)
	c.spawnReconcileWorker()
}

func (c *pluginController) spawnReconcileWorker() {
	if c.isQuiesced() {
		return
	}
	if !c.reconcileWakeRunning.CompareAndSwap(false, true) {
		return
	}
	c.reconcileWg.Add(1)
	go func() {
		defer c.reconcileWg.Done()
		defer recoverGoroutine("reconcile_projections")
		for i := 0; i < 4; i++ {
			if c.isQuiesced() {
				c.reconcileWakeRunning.Store(false)
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		if c.isQuiesced() {
			c.reconcileWakeRunning.Store(false)
			return
		}
		err := c.ReconcileCPAProjectionsNow()
		c.reconcileWakeRunning.Store(false)
		if !c.isQuiesced() && err == nil && c.reconcileDoneGen.Load() < c.reconcileReqGen.Load() {
			c.spawnReconcileWorker()
		}
	}()
}

// ReconcileCPAProjectionsNow runs serialized projection reconciliation passes until reconcileDoneGen catches up with reconcileReqGen.
// Failed passes are NEVER marked complete so overlapping and subsequent callers observe and retry the failure.
func (c *pluginController) ReconcileCPAProjectionsNow() error {
	if hostAPI.Load() == nil && getHostCallOverride() == nil {
		return nil
	}
	target := c.reconcileReqGen.Add(1)

	c.reconcileMu.Lock()
	defer c.reconcileMu.Unlock()

	for {
		curTarget := max(target, c.reconcileReqGen.Load())
		if c.reconcileDoneGen.Load() >= curTarget {
			return nil
		}
		if err := c.runOneProjectionPass(); err != nil {
			return err
		}
		c.reconcileDoneGen.Store(curTarget)
		if c.reconcileReqGen.Load() <= curTarget {
			return nil
		}
	}
}

func (c *pluginController) runOneProjectionPass() error {
	if c.ConfigSnapshot().HostAuthDir == "" && hostAPI.Load() != nil {
		c.probeHostConfigLocked()
	}
	now := clockNow()

	// Step 1: Query host.auth.list first and sync any administrative CPA disable/enable change before overwriting projections!
	var listed struct {
		Files []pluginapi.HostAuthFileEntry `json:"files"`
	}
	hasHostList := callHostJSON(pluginabi.MethodHostAuthList, nil, &listed) == nil
	if hasHostList {
		for _, entry := range listed.Files {
			if !isOurHostEntry(entry) || entry.AuthIndex == "" {
				continue
			}
			getReq, _ := json.Marshal(pluginapi.HostAuthGetRequest{AuthIndex: entry.AuthIndex})
			var got pluginapi.HostAuthGetResponse
			if callHostJSON(pluginabi.MethodHostAuthGet, getReq, &got) == nil {
				if doc, suppressed, err := decodeProjectionDoc(got.JSON); err == nil && !suppressed && doc.AccountID != "" {
					if c.vault.SyncHostDisabled(doc.AccountID, doc.ProjectionEpoch, entry.Disabled || doc.Disabled, now) {
						c.CancelAccountInvocations(doc.AccountID)
					}
				}
			}
		}
	}

	plan, err := c.vault.PlanProjections(now)
	if err != nil {
		return err
	}

	var firstSaveErr error
	suppressSet := make(map[string]struct{}, len(plan.SuppressFiles))
	for _, f := range plan.SuppressFiles {
		if fname := filepath.Base(strings.TrimSpace(f)); fname != "" && fname != "." {
			suppressSet[fname] = struct{}{}
		}
	}

	if !plan.BridgeEnabled {
		if hasHostList {
			for _, entry := range listed.Files {
				if isOurHostEntry(entry) && entry.Name != "" {
					suppressSet[filepath.Base(entry.Name)] = struct{}{}
				}
			}
		}
		for fname := range suppressSet {
			suppressedRaw, _ := json.Marshal(map[string]any{
				"type":             providerName,
				"suppressed":       true,
				"projection_epoch": plan.ProjectionEpoch,
			})
			saveReq, _ := json.Marshal(pluginapi.HostAuthSaveRequest{
				Name: fname,
				JSON: suppressedRaw,
			})
			if saveErr := callHostJSON(pluginabi.MethodHostAuthSave, saveReq, nil); saveErr != nil && firstSaveErr == nil {
				firstSaveErr = saveErr
			}
		}
		return firstSaveErr
	}

	// Mode B: write active projections with monotonically bumped ProjectionEpoch so CPA's fsnotify hash check always triggers!
	activeFiles := make(map[string]struct{}, len(plan.ActiveDocs))
	var savedFiles []string
	for _, doc := range plan.ActiveDocs {
		fname := ultravault.ProjectionFileName(doc.AccountID)
		activeFiles[fname] = struct{}{}
		delete(suppressSet, fname)
		rawDoc, mErr := json.Marshal(doc)
		if mErr != nil {
			continue
		}
		saveReq, _ := json.Marshal(pluginapi.HostAuthSaveRequest{
			Name: fname,
			JSON: rawDoc,
		})
		if saveErr := callHostJSON(pluginabi.MethodHostAuthSave, saveReq, nil); saveErr != nil {
			if firstSaveErr == nil {
				firstSaveErr = saveErr
			}
			continue
		}
		savedFiles = append(savedFiles, fname)
	}
	c.vault.RecordProjectedFiles(savedFiles)

	if hasHostList {
		for _, entry := range listed.Files {
			fname := filepath.Base(entry.Name)
			if isOurHostEntry(entry) && fname != "" && fname != "." {
				if _, keep := activeFiles[fname]; !keep {
					suppressSet[fname] = struct{}{}
				}
			}
		}
	}
	for fname := range suppressSet {
		suppressedRaw, _ := json.Marshal(map[string]any{
			"type":             providerName,
			"suppressed":       true,
			"projection_epoch": plan.ProjectionEpoch,
		})
		saveReq, _ := json.Marshal(pluginapi.HostAuthSaveRequest{
			Name: fname,
			JSON: suppressedRaw,
		})
		if saveErr := callHostJSON(pluginabi.MethodHostAuthSave, saveReq, nil); saveErr != nil && firstSaveErr == nil {
			firstSaveErr = saveErr
		}
	}
	return firstSaveErr
}

func isOurHostEntry(entry pluginapi.HostAuthFileEntry) bool {
	base := strings.ToLower(filepath.Base(entry.Name))
	if strings.Contains(base, "-hostprobe-") || strings.HasPrefix(base, "."+providerName+"-hostprobe") {
		return false
	}
	if strings.EqualFold(entry.Provider, providerName) || strings.EqualFold(entry.Type, providerName) {
		return true
	}
	return strings.HasPrefix(base, providerName+"-")
}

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
	if err := c.ValidateStorageSafety(); err != nil {
		return loginSession{}, err
	}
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
				cur.AuthURL = ""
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
	if err := c.ValidateStorageSafety(); err != nil {
		return ultravault.AccountSummary{}, err
	}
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
	_ = c.ReconcileCPAProjectionsNow()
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
	for _, secret := range []string{"code=", "access_token", "refresh_token", "ya29."} {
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
