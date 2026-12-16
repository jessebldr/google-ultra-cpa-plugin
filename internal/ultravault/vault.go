package ultravault

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxActivationHistory = 512
	vaultMarkerFileName  = ".google-ultra-vault"
)

// Config specifies the private vault directory and optional native Pi auth/session paths.
type Config struct {
	VaultDir             string
	HostAuthDir          string
	PiAuthPath           string
	PiSignedInPath       string
	PiModelsStorePath    string
	PiSessionGlobs       []string
	SyncNativePi         bool
	SyncNativePiExplicit *bool
	AutoRotateDefault    bool
	EndpointBridgeDef    bool
	PilotEndDate         string
}

// Options carries raw configuration settings before path expansion.
type Options struct {
	VaultDir          string
	HostAuthDir       string
	PiAuthPath        string
	PiSignedInPath    string
	PiModelsStorePath string
	PiSessionGlobs    []string
	SyncNativePi      *bool
	AutoRotate        *bool
	EndpointBridge    *bool
	PilotEndDate      string
	HomeDir           string
}

// ResolveConfig derives deterministic absolute paths for both standalone CLIProxyAPI hosts and multi-seat Pi hosts.
// Note: VaultDir NEVER depends on HostAuthDir so late host callbacks cannot shift the authoritative account store.
func ResolveConfig(opts Options) Config {
	home := absClean(opts.HomeDir)
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = absClean(h)
		}
	}

	seatsRoot := expandPath(strings.TrimSpace(os.Getenv("ROOM_SEATS")), home)
	if seatsRoot == "" && home != "" {
		seatsRoot = filepath.Join(home, ".room-seats")
	}
	multiSeatDir := ""
	if seatsRoot != "" {
		cand := filepath.Join(seatsRoot, "pi-accounts")
		if info, err := os.Stat(cand); err == nil && info.IsDir() {
			multiSeatDir = cand
		}
	}

	piAgentDir := expandPath(strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")), home)
	if piAgentDir == "" && home != "" {
		piAgentDir = filepath.Join(home, ".pi", "agent")
	}

	piAuth := expandPath(opts.PiAuthPath, home)
	if piAuth == "" {
		if multiSeatDir != "" {
			piAuth = filepath.Join(multiSeatDir, "auth.json")
		} else if piAgentDir != "" {
			piAuth = filepath.Join(piAgentDir, "auth.json")
		}
	}

	piParent := ""
	if piAuth != "" {
		piParent = filepath.Dir(piAuth)
		if resolved, err := ResolveTargetPath(piAuth); err == nil && resolved != "" {
			piParent = filepath.Dir(resolved)
		}
	}

	signedIn := expandPath(opts.PiSignedInPath, home)
	if signedIn == "" && piParent != "" {
		signedIn = filepath.Join(piParent, "signed-in.json")
	}
	modelsStore := expandPath(opts.PiModelsStorePath, home)
	if modelsStore == "" && piParent != "" {
		modelsStore = filepath.Join(piParent, "models-store.json")
	}

	vaultDir := expandPath(opts.VaultDir, home)
	if vaultDir == "" {
		if home != "" {
			vaultDir = filepath.Join(home, ".local", "share", "google-ultra-cpa", "vault")
		} else {
			vaultDir = absClean(filepath.Join(os.TempDir(), "google-ultra-cpa-vault"))
		}
	}
	hostAuthDir := expandPath(opts.HostAuthDir, home)

	endpointBridge := true
	if opts.EndpointBridge != nil {
		endpointBridge = *opts.EndpointBridge
	}

	var syncExplicit *bool
	syncPi := !endpointBridge
	if opts.SyncNativePi != nil {
		val := *opts.SyncNativePi
		syncPi = val
		syncExplicit = &val
	}

	var globs []string
	for _, g := range opts.PiSessionGlobs {
		if expanded := expandPath(g, home); expanded != "" {
			globs = append(globs, expanded)
		}
	}
	if len(globs) == 0 {
		if seatsRoot != "" {
			if info, err := os.Stat(seatsRoot); err == nil && info.IsDir() {
				globs = append(globs, filepath.Join(seatsRoot, "pi_*", "sessions", "**", "*.jsonl"))
			}
		}
		if piAgentDir != "" {
			globs = append(globs, filepath.Join(piAgentDir, "sessions", "**", "*.jsonl"))
		}
	}

	autoRotate := false
	if opts.AutoRotate != nil {
		autoRotate = *opts.AutoRotate
	}

	pilotEnd := strings.TrimSpace(opts.PilotEndDate)
	if _, err := time.Parse("2006-01-02", pilotEnd); err != nil {
		pilotEnd = DefaultPilotEndDate
	}

	return Config{
		VaultDir:             vaultDir,
		HostAuthDir:          hostAuthDir,
		PiAuthPath:           piAuth,
		PiSignedInPath:       signedIn,
		PiModelsStorePath:    modelsStore,
		PiSessionGlobs:       globs,
		SyncNativePi:         syncPi,
		SyncNativePiExplicit: syncExplicit,
		AutoRotateDefault:    autoRotate,
		EndpointBridgeDef:    endpointBridge,
		PilotEndDate:         pilotEnd,
	}
}

// ValidateNonOverlappingPaths rejects configurations where VaultDir, Vault subdirectories (including symlinks),
// or native Pi files overlap CPA's auth-dir.
func (c Config) ValidateNonOverlappingPaths() error {
	if c.HostAuthDir == "" {
		return nil
	}
	hostClean := canonicalPathWithExistingAncestors(c.HostAuthDir)
	for _, vPath := range []string{
		c.VaultDir,
		filepath.Join(c.VaultDir, "accounts"),
		filepath.Join(c.VaultDir, "state.json"),
		filepath.Join(c.VaultDir, "ipc"),
		filepath.Join(c.VaultDir, "pi-runtime"),
	} {
		if c.VaultDir != "" && pathsOverlap(hostClean, canonicalPathWithExistingAncestors(vPath)) {
			return fmt.Errorf("vault path %q must not overlap CLIProxyAPI auth-dir %q", vPath, c.HostAuthDir)
		}
	}
	for _, p := range []struct{ name, val string }{
		{"pi_auth_path", c.PiAuthPath},
		{"pi_signed_in_path", c.PiSignedInPath},
		{"pi_models_store_path", c.PiModelsStorePath},
	} {
		if p.val != "" && pathsOverlap(hostClean, canonicalPathWithExistingAncestors(p.val)) {
			return fmt.Errorf("%s %q must not reside inside CLIProxyAPI auth-dir %q", p.name, p.val, c.HostAuthDir)
		}
	}
	return nil
}

func (c Config) validateTargetFile(targetPath string) error {
	if err := c.ValidateNonOverlappingPaths(); err != nil {
		return err
	}
	if c.HostAuthDir == "" || strings.TrimSpace(targetPath) == "" {
		return nil
	}
	hostClean := canonicalPathWithExistingAncestors(c.HostAuthDir)
	targetClean := canonicalPathWithExistingAncestors(targetPath)
	if pathsOverlap(hostClean, targetClean) {
		return fmt.Errorf("refusing to write private state %q inside CLIProxyAPI auth-dir %q", targetPath, c.HostAuthDir)
	}
	return nil
}

func canonicalPathWithExistingAncestors(raw string) string {
	clean := absClean(raw)
	if clean == "" {
		return ""
	}
	cur := clean
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil && resolved != "" {
			out := filepath.Clean(resolved)
			for i := len(tail) - 1; i >= 0; i-- {
				out = filepath.Join(out, tail[i])
			}
			return filepath.Clean(out)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func (c Config) PilotEndTime() time.Time {
	t, err := time.Parse("2006-01-02", c.PilotEndDate)
	if err != nil {
		t, _ = time.Parse("2006-01-02", DefaultPilotEndDate)
	}
	return t.UTC().Add(24*time.Hour - time.Second)
}

func absClean(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func expandPath(raw, home string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if raw == "~" {
		return absClean(home)
	}
	if strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		if home != "" {
			return absClean(filepath.Join(home, raw[2:]))
		}
	}
	return absClean(raw)
}

func pathsOverlap(a, b string) bool {
	return isSubpath(a, b) || isSubpath(b, a)
}

func isSubpath(parent, child string) bool {
	if parent == "" || child == "" {
		return false
	}
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")
}

// Account persists one Google AI Ultra account inside the plugin-owned private vault.
// AccountID is permanent across re-logins; GrantGeneration increments whenever the OAuth grant is replaced.
type Account struct {
	ID              string       `json:"id"`
	GrantGeneration uint64       `json:"grant_generation"`
	Label           string       `json:"label"`
	Note            string       `json:"note,omitempty"`
	Email           string       `json:"email,omitempty"`
	DpopThumbprint  string       `json:"dpop_thumbprint"`
	SignedInAt      int64        `json:"signed_in_at"`
	CreatedAt       int64        `json:"created_at"`
	UpdatedAt       int64        `json:"updated_at"`
	Disabled        bool         `json:"disabled,omitempty"`
	ProxyURL        string       `json:"proxy_url,omitempty"`
	Priority        int          `json:"priority,omitempty"`
	Weight          int          `json:"weight,omitempty"`
	CooldownUntil   int64        `json:"cooldown_until,omitempty"`
	CooldownReason  string       `json:"cooldown_reason,omitempty"`
	Credential      PiCredential `json:"credential"`
}

// AccountSummary is the secret-free view of an Account exposed to UI and CPA projections.
type AccountSummary struct {
	ID              string    `json:"id"`
	GrantGeneration uint64    `json:"grant_generation"`
	ProjectionFile  string    `json:"projection_file"`
	Label           string    `json:"label"`
	Note            string    `json:"note,omitempty"`
	Email           string    `json:"email,omitempty"`
	DpopThumbprint  string    `json:"dpop_thumbprint"`
	ActiveInPi      bool      `json:"active_in_pi"`
	Disabled        bool      `json:"disabled"`
	ProxyURL        string    `json:"proxy_url,omitempty"`
	Priority        int       `json:"priority,omitempty"`
	Weight          int       `json:"weight,omitempty"`
	SignedInAt      time.Time `json:"signed_in_at,omitzero"`
	ReauthDueAt     time.Time `json:"reauth_due_at,omitzero"`
	ReauthWarning   bool      `json:"reauth_warning"`
	ReauthExpired   bool      `json:"reauth_expired"`
	AccessExpiresAt time.Time `json:"access_expires_at,omitzero"`
	AccessTokenLive bool      `json:"access_token_live"`
	CooldownUntil   time.Time `json:"cooldown_until,omitzero"`
	CooldownReason  string    `json:"cooldown_reason,omitempty"`
	CoolingDown     bool      `json:"cooling_down"`
	HealthState     string    `json:"health_state"`
}

// CPAProjectionDocument is the secret-free scheduling record materialized into CPA's auth-dir ONLY in Mode B.
// ProjectionEpoch increments on transitions so CPA's fsnotify content-hash check always reloads re-enabled projections.
type CPAProjectionDocument struct {
	Type            string `json:"type"`
	AuthKind        string `json:"auth_kind"`
	AccountID       string `json:"account_id"`
	GrantGeneration uint64 `json:"grant_generation"`
	ProjectionEpoch uint64 `json:"projection_epoch"`
	Label           string `json:"label"`
	Email           string `json:"email,omitempty"`
	Note            string `json:"note,omitempty"`
	DpopThumbprint  string `json:"dpop_thumbprint,omitempty"`
	SignedInAt      int64  `json:"signed_in_at,omitempty"`
	ExpiresAt       string `json:"expires_at,omitempty"`
	ProxyURL        string `json:"proxy_url,omitempty"`
	Priority        int    `json:"priority,omitempty"`
	Weight          int    `json:"weight,omitempty"`
	Disabled        bool   `json:"disabled,omitempty"`
}

// ProjectionPlan describes the desired Mode A or Mode B CPA projection file state.
type ProjectionPlan struct {
	BridgeEnabled   bool
	ProjectionEpoch uint64
	ActiveDocs      []CPAProjectionDocument
	SuppressFiles   []string
}

func ProjectionFileName(accountID string) string {
	return CPAProviderName + "-" + strings.ToLower(strings.TrimSpace(accountID)) + ".json"
}

// ActivationWindow records when an account was active in native Pi auth.json (Unix ms).
type ActivationWindow struct {
	AccountID     string `json:"account_id"`
	ActivatedAt   int64  `json:"activated_at"`
	DeactivatedAt int64  `json:"deactivated_at,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// State persists vault-wide mode overrides, projection tracking, selected Pi account, and activation timeline.
type State struct {
	SelectedPiAccountID string             `json:"selected_pi_account_id,omitempty"`
	EndpointBridge      *bool              `json:"endpoint_bridge,omitempty"`
	AutoRotate          *bool              `json:"auto_rotate,omitempty"`
	ProjectionEpoch     uint64             `json:"projection_epoch,omitempty"`
	ProjectedFiles      []string           `json:"projected_files,omitempty"`
	LastProjectedBridge *bool              `json:"last_projected_bridge,omitempty"`
	LastRotationAt      int64              `json:"last_rotation_at,omitempty"`
	LastRotationReason  string             `json:"last_rotation_reason,omitempty"`
	Activations         []ActivationWindow `json:"activations,omitempty"`
}

// Snapshot is a consistent point-in-time read of all vault accounts and runtime mode state.
type Snapshot struct {
	Accounts            []AccountSummary   `json:"accounts"`
	SelectedPiAccountID string             `json:"selected_pi_account_id,omitempty"`
	EndpointBridge      bool               `json:"endpoint_bridge"`
	SyncNativePi        bool               `json:"sync_native_pi"`
	AutoRotate          bool               `json:"auto_rotate"`
	LastRotationAt      time.Time          `json:"last_rotation_at,omitzero"`
	LastRotationReason  string             `json:"last_rotation_reason,omitempty"`
	Activations         []ActivationWindow `json:"activations,omitempty"`
	PilotEndDate        string             `json:"pilot_end_date"`
	PilotEndAt          time.Time          `json:"pilot_end_at"`
}

type SaveLoginInput struct {
	TargetAccountID string
	Label           string
	Note            string
	Email           string
	ActivateInPi    bool
	Credential      PiCredential
	ModelsCatalog   json.RawMessage
}

type UpdateMetaInput struct {
	AccountID     string
	Label         *string
	Note          *string
	Disabled      *bool
	ClearCooldown bool
}

type RotationSignal struct {
	HasUpstreamQuota    bool
	RemainingPercentage float64
	QuotaResetAt        time.Time
	AuthRejected        bool
	ObservedAllowanceAt time.Time
	AllowanceResetAt    time.Time
	ObservedBurst429At  time.Time
	ObservedAuthErrAt   time.Time
}

// Vault is the single authoritative owner of Google AI Ultra accounts across Mode A and Mode B.
type Vault struct {
	mu                     sync.Mutex
	cfg                    Config
	knownHostDirs          map[string]struct{}
	hostAuthVerified       bool
	pendingClearBridge     bool
	pendingClearAutoRotate bool
	requireHostAuth        func() bool
	ensureHostKnown        func()
}

func NewVault(cfg Config) *Vault {
	known := make(map[string]struct{})
	if cfg.HostAuthDir != "" {
		known[canonicalPathWithExistingAncestors(cfg.HostAuthDir)] = struct{}{}
	}
	return &Vault{
		cfg:              cfg,
		knownHostDirs:    known,
		hostAuthVerified: cfg.HostAuthDir != "",
	}
}

func (v *Vault) SetHostProbeFunc(requireHost func() bool, probeFn func()) {
	v.mu.Lock()
	v.requireHostAuth = requireHost
	v.ensureHostKnown = probeFn
	v.mu.Unlock()
}

func (v *Vault) IsHostAuthVerified() bool {
	v.mu.Lock()
	ok := v.hostAuthVerified
	v.mu.Unlock()
	return ok
}

func (v *Vault) CheckStorageAllowed() error {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.checkStorageAllowedLocked()
}

func (v *Vault) CurrentProjectionEpoch() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.loadStateLocked().ProjectionEpoch
}

func (v *Vault) ensureHostDiscovered() {
	v.mu.Lock()
	need := !v.hostAuthVerified && v.ensureHostKnown != nil && (v.requireHostAuth == nil || v.requireHostAuth())
	fn := v.ensureHostKnown
	v.mu.Unlock()
	if need && fn != nil {
		fn()
	}
}

func (v *Vault) checkStorageAllowedLocked() error {
	if v.requireHostAuth != nil && v.requireHostAuth() && !v.hostAuthVerified {
		return errors.New("CLIProxyAPI host auth-dir could not be verified; refusing private vault operation")
	}
	if err := v.cfg.ValidateNonOverlappingPaths(); err != nil {
		return err
	}
	for hostDir := range v.knownHostDirs {
		if hostDir == "" {
			continue
		}
		for _, vPath := range []string{
			v.cfg.VaultDir,
			filepath.Join(v.cfg.VaultDir, "accounts"),
			filepath.Join(v.cfg.VaultDir, "state.json"),
			filepath.Join(v.cfg.VaultDir, "ipc"),
			filepath.Join(v.cfg.VaultDir, "pi-runtime"),
		} {
			if v.cfg.VaultDir != "" && pathsOverlap(hostDir, canonicalPathWithExistingAncestors(vPath)) {
				return fmt.Errorf("vault path %q must not overlap CLIProxyAPI auth-dir %q", vPath, hostDir)
			}
		}
		for _, p := range []struct{ name, val string }{
			{"pi_auth_path", v.cfg.PiAuthPath},
			{"pi_signed_in_path", v.cfg.PiSignedInPath},
			{"pi_models_store_path", v.cfg.PiModelsStorePath},
		} {
			if p.val != "" && pathsOverlap(hostDir, canonicalPathWithExistingAncestors(p.val)) {
				return fmt.Errorf("%s %q must not reside inside CLIProxyAPI auth-dir %q", p.name, p.val, hostDir)
			}
		}
	}
	return nil
}

func (v *Vault) validateWriteTargetLocked(targetPath string) error {
	if err := v.checkStorageAllowedLocked(); err != nil {
		return err
	}
	if strings.TrimSpace(targetPath) == "" {
		return nil
	}
	targetClean := canonicalPathWithExistingAncestors(targetPath)
	for hostDir := range v.knownHostDirs {
		if hostDir != "" && pathsOverlap(hostDir, targetClean) {
			return fmt.Errorf("refusing to write private state %q inside CLIProxyAPI auth-dir %q", targetPath, hostDir)
		}
	}
	return v.cfg.validateTargetFile(targetPath)
}

func (v *Vault) ensureVaultMarkerLocked() error {
	if strings.TrimSpace(v.cfg.VaultDir) == "" {
		return errors.New("vault_dir is empty")
	}
	markerPath := filepath.Join(v.cfg.VaultDir, vaultMarkerFileName)
	if err := v.validateWriteTargetLocked(markerPath); err != nil {
		return err
	}
	if info, err := os.Stat(markerPath); err == nil && !info.IsDir() {
		return nil
	}
	if entries, err := os.ReadDir(v.cfg.VaultDir); err == nil {
		for _, e := range entries {
			switch e.Name() {
			case vaultMarkerFileName, "accounts", "state.json", "ipc", "pi-runtime":
			default:
				return fmt.Errorf("refusing to use non-empty foreign directory %q without %s ownership marker", v.cfg.VaultDir, vaultMarkerFileName)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return AtomicWritePrivate(markerPath, []byte("google-ultra-cpa-vault-v1\n"))
}

func (v *Vault) Config() Config {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.cfg
}

func (v *Vault) Reconfigure(cfg Config, clearBridgeOverride, clearAutoRotateOverride bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.cfg = cfg
	if v.knownHostDirs == nil {
		v.knownHostDirs = make(map[string]struct{})
	}
	if cfg.HostAuthDir != "" {
		v.knownHostDirs[canonicalPathWithExistingAncestors(cfg.HostAuthDir)] = struct{}{}
	}
	v.hostAuthVerified = cfg.HostAuthDir != ""
	// Reset pending clear flags to match THIS generation's explicit YAML flags so they never carry over into another vault!
	v.pendingClearBridge = clearBridgeOverride
	v.pendingClearAutoRotate = clearAutoRotateOverride
}

func (v *Vault) SetHostAuthDir(hostAuthDir string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if strings.TrimSpace(hostAuthDir) == "" {
		return nil
	}
	if v.knownHostDirs == nil {
		v.knownHostDirs = make(map[string]struct{})
	}
	v.cfg.HostAuthDir = absClean(hostAuthDir)
	v.knownHostDirs[canonicalPathWithExistingAncestors(v.cfg.HostAuthDir)] = struct{}{}
	v.hostAuthVerified = true
	return v.checkStorageAllowedLocked()
}

func (v *Vault) flushPendingOverrideClearsLocked(st *State) {
	if !v.pendingClearBridge && !v.pendingClearAutoRotate {
		return
	}
	if v.checkStorageAllowedLocked() != nil {
		return
	}
	if _, err := os.Stat(v.statePathLocked()); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// No state.json on disk contains stale overrides -> pending clear is already satisfied!
			v.pendingClearBridge = false
			v.pendingClearAutoRotate = false
		}
		return
	}
	next := *st
	changed := false
	if v.pendingClearBridge && next.EndpointBridge != nil {
		next.EndpointBridge = nil
		next.ProjectionEpoch++
		changed = true
	}
	if v.pendingClearAutoRotate && next.AutoRotate != nil {
		next.AutoRotate = nil
		changed = true
	}
	if !changed {
		v.pendingClearBridge = false
		v.pendingClearAutoRotate = false
		return
	}
	// Only clear pendingClear* flags AFTER state.json write durably succeeds (preserving override on transient read-only vault)!
	if err := v.writeStateLocked(next); err == nil {
		*st = next
		v.pendingClearBridge = false
		v.pendingClearAutoRotate = false
	}
}

func (v *Vault) EndpointBridgeEnabled() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	st := v.loadStateLocked()
	if v.pendingClearBridge {
		return v.cfg.EndpointBridgeDef
	}
	return v.effectiveEndpointBridgeLocked(st)
}

func (v *Vault) SetRuntimeToggles(endpointBridge *bool, autoRotate *bool, now time.Time) (Snapshot, error) {
	v.ensureHostDiscovered()
	v.mu.Lock()
	defer v.mu.Unlock()
	now = now.UTC()
	if err := v.checkStorageAllowedLocked(); err != nil {
		return Snapshot{}, err
	}
	accounts, st, err := v.reconcileLocked(now)
	if err != nil {
		return Snapshot{}, err
	}
	if endpointBridge != nil {
		b := *endpointBridge
		if st.EndpointBridge == nil || *st.EndpointBridge != b {
			st.ProjectionEpoch++
		}
		st.EndpointBridge = &b
		v.pendingClearBridge = false
	}
	if autoRotate != nil {
		a := *autoRotate
		st.AutoRotate = &a
		v.pendingClearAutoRotate = false
	}
	if err := v.writeStateLocked(st); err != nil {
		return Snapshot{}, err
	}
	return v.buildSnapshotLocked(accounts, st, now), nil
}

func (v *Vault) Snapshot(now time.Time) (Snapshot, error) {
	v.ensureHostDiscovered()
	v.mu.Lock()
	defer v.mu.Unlock()
	now = now.UTC()
	accounts, st, err := v.reconcileLocked(now)
	if err != nil {
		return Snapshot{}, err
	}
	return v.buildSnapshotLocked(accounts, st, now), nil
}

func (v *Vault) GetAccount(accountID string, now time.Time) (*Account, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return nil, errors.New("account_id is required")
	}
	accounts, _, err := v.reconcileLocked(now.UTC())
	if err != nil {
		return nil, err
	}
	for i := range accounts {
		if accounts[i].ID == accountID {
			cp := accounts[i]
			return &cp, nil
		}
	}
	return nil, fmt.Errorf("account %q was not found", accountID)
}

// SyncHostDisabled persists administrative disable/enable toggles made through CPA's /auth-files/status API
// ONLY when the incoming projection matches the current ProjectionEpoch (rejecting legacy epoch=0 or stale files).
// Returns true if the account transitioned from enabled to disabled.
func (v *Vault) SyncHostDisabled(accountID string, projectionEpoch uint64, hostDisabled bool, now time.Time) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return false
	}
	st := v.loadStateLocked()
	if st.ProjectionEpoch > 0 && projectionEpoch < st.ProjectionEpoch {
		return false
	}
	accounts, err := v.loadAccountsLocked()
	if err != nil {
		return false
	}
	for i := range accounts {
		if accounts[i].ID == accountID {
			if accounts[i].Disabled != hostDisabled {
				wasEnabled := !accounts[i].Disabled
				accounts[i].Disabled = hostDisabled
				accounts[i].UpdatedAt = now.UTC().Unix()
				_ = v.writeAccountLocked(accounts[i])
				return wasEnabled && hostDisabled
			}
			return false
		}
	}
	return false
}

// CommitRefreshCAS atomically persists a token refresh produced by Pi's ModelRuntime ONLY when
// GrantGeneration still matches expectedGeneration. Returns (false, nil) if a newer re-login or deletion superseded it.
func (v *Vault) CommitRefreshCAS(accountID string, expectedGeneration uint64, updated PiCredential, now time.Time) (bool, error) {
	v.ensureHostDiscovered()
	v.mu.Lock()
	defer v.mu.Unlock()
	now = now.UTC()

	if err := v.checkStorageAllowedLocked(); err != nil {
		return false, err
	}
	if err := updated.Validate(); err != nil {
		return false, err
	}
	accounts, st, err := v.reconcileLocked(now)
	if err != nil {
		return false, err
	}
	idx := -1
	for i := range accounts {
		if accounts[i].ID == accountID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}
	acc := accounts[idx]
	if expectedGeneration == 0 || acc.GrantGeneration != expectedGeneration {
		return false, nil
	}
	if acc.DpopThumbprint != "" && updated.Thumbprint() != "" && acc.DpopThumbprint != updated.Thumbprint() {
		return false, nil
	}
	if !CredentialIsFresher(updated, acc.Credential) {
		return true, nil
	}

	acc.Credential = updated
	acc.DpopThumbprint = updated.Thumbprint()
	acc.UpdatedAt = now.Unix()
	if err := v.writeAccountLocked(acc); err != nil {
		return false, err
	}

	if v.syncPiActiveLocked(st) && st.SelectedPiAccountID == acc.ID && v.cfg.PiAuthPath != "" {
		_ = WithFileLock(v.cfg.PiAuthPath, defaultLockTimeout, func(resolved string) error {
			cur, ok, readErr := readPiAuthCredential(resolved)
			if readErr == nil && ok {
				if cur.Thumbprint() != acc.DpopThumbprint || !CredentialIsFresher(acc.Credential, cur) {
					return nil
				}
			}
			return writePiAuthCredential(resolved, acc.Credential)
		})
	}
	return true, nil
}

// SaveLogin stores a newly completed login or imported credential, incrementing GrantGeneration when updating an account.
func (v *Vault) SaveLogin(input SaveLoginInput, now time.Time) (AccountSummary, error) {
	v.ensureHostDiscovered()
	v.mu.Lock()
	defer v.mu.Unlock()
	now = now.UTC()

	if err := v.checkStorageAllowedLocked(); err != nil {
		return AccountSummary{}, err
	}
	if err := input.Credential.Validate(); err != nil {
		return AccountSummary{}, err
	}
	accounts, st, err := v.reconcileLocked(now)
	if err != nil {
		return AccountSummary{}, err
	}

	thumb := input.Credential.Thumbprint()
	targetIdx := -1
	if tid := strings.TrimSpace(input.TargetAccountID); tid != "" {
		for i := range accounts {
			if accounts[i].ID == tid {
				targetIdx = i
				break
			}
		}
	}
	if targetIdx < 0 && thumb != "" {
		for i := range accounts {
			if accounts[i].DpopThumbprint == thumb {
				targetIdx = i
				break
			}
		}
	}

	var saved Account
	var prevAcc Account
	hadPrevAcc := false
	supersededThumb := ""
	if targetIdx >= 0 {
		prevAcc = accounts[targetIdx]
		hadPrevAcc = true
		saved = accounts[targetIdx]
		supersededThumb = saved.DpopThumbprint
		saved.GrantGeneration++
		saved.DpopThumbprint = thumb
		saved.SignedInAt = now.Unix()
		saved.UpdatedAt = now.Unix()
		saved.CooldownUntil = 0
		saved.CooldownReason = ""
		saved.Disabled = false
		saved.Credential = input.Credential
		if lbl := strings.TrimSpace(input.Label); lbl != "" {
			saved.Label = lbl
		}
		if note := strings.TrimSpace(input.Note); note != "" {
			saved.Note = note
		}
		if email := strings.TrimSpace(input.Email); email != "" {
			saved.Email = email
		}
		accounts[targetIdx] = saved
	} else {
		id := v.uniqueAccountIDLocked(accounts)
		lbl := strings.TrimSpace(input.Label)
		if lbl == "" {
			if strings.TrimSpace(input.Email) != "" {
				lbl = strings.TrimSpace(input.Email)
			} else {
				lbl = fmt.Sprintf("Google Ultra %d", len(accounts)+1)
			}
		}
		saved = Account{
			ID:              id,
			GrantGeneration: 1,
			Label:           lbl,
			Note:            strings.TrimSpace(input.Note),
			Email:           strings.TrimSpace(input.Email),
			DpopThumbprint:  thumb,
			SignedInAt:      now.Unix(),
			CreatedAt:       now.Unix(),
			UpdatedAt:       now.Unix(),
			Credential:      input.Credential,
		}
		accounts = append(accounts, saved)
	}

	if err := v.writeAccountLocked(saved); err != nil {
		return AccountSummary{}, err
	}
	rollbackAccount := func() {
		if hadPrevAcc {
			_ = v.writeAccountLocked(prevAcc)
		} else {
			_ = os.Remove(filepath.Join(v.accountsDirLocked(), saved.ID+".json"))
		}
	}

	syncEnabled := v.syncPiActiveLocked(st)
	explicitSyncOff := v.cfg.SyncNativePiExplicit != nil && !*v.cfg.SyncNativePiExplicit
	shouldSyncPi := false
	if !explicitSyncOff && v.cfg.PiAuthPath != "" {
		if syncEnabled && (input.ActivateInPi || st.SelectedPiAccountID == "" || st.SelectedPiAccountID == saved.ID) {
			shouldSyncPi = true
		} else if input.ActivateInPi {
			shouldSyncPi = true
		}
	}

	if shouldSyncPi {
		if err := v.projectToNativePiLocked(&st, saved, supersededThumb, input.ModelsCatalog, "login", now); err != nil {
			rollbackAccount()
			return AccountSummary{}, err
		}
	} else {
		if len(bytes.TrimSpace(input.ModelsCatalog)) > 0 && syncEnabled && v.cfg.PiModelsStorePath != "" {
			if err := writePiModelsCatalog(v.cfg.PiModelsStorePath, input.ModelsCatalog); err != nil {
				rollbackAccount()
				return AccountSummary{}, err
			}
		}
		if err := v.writeStateLocked(st); err != nil {
			rollbackAccount()
			return AccountSummary{}, err
		}
	}

	return summarizeAccount(saved, st.SelectedPiAccountID == saved.ID, now), nil
}

func (v *Vault) ActivateInPi(accountID string, modelsCatalog json.RawMessage, reason string, now time.Time) (AccountSummary, error) {
	v.ensureHostDiscovered()
	v.mu.Lock()
	defer v.mu.Unlock()
	now = now.UTC()
	accountID = strings.TrimSpace(accountID)

	if err := v.checkStorageAllowedLocked(); err != nil {
		return AccountSummary{}, err
	}

	if v.cfg.SyncNativePiExplicit != nil && !*v.cfg.SyncNativePiExplicit {
		return AccountSummary{}, errors.New("sync_native_pi is disabled in configuration")
	}
	accounts, st, err := v.reconcileLocked(now)
	if err != nil {
		return AccountSummary{}, err
	}
	var target *Account
	for i := range accounts {
		if accounts[i].ID == accountID {
			target = &accounts[i]
			break
		}
	}
	if target == nil {
		return AccountSummary{}, fmt.Errorf("account %q was not found", accountID)
	}
	if target.Disabled {
		return AccountSummary{}, fmt.Errorf("account %q is disabled; enable it before activating", target.Label)
	}
	if reason == "" {
		reason = "manual"
	}
	if err := v.projectToNativePiLocked(&st, *target, "", modelsCatalog, reason, now); err != nil {
		return AccountSummary{}, err
	}
	return summarizeAccount(*target, true, now), nil
}

func (v *Vault) UpdateMeta(input UpdateMetaInput, now time.Time) (AccountSummary, error) {
	v.ensureHostDiscovered()
	v.mu.Lock()
	defer v.mu.Unlock()
	now = now.UTC()
	id := strings.TrimSpace(input.AccountID)

	if err := v.checkStorageAllowedLocked(); err != nil {
		return AccountSummary{}, err
	}
	accounts, st, err := v.reconcileLocked(now)
	if err != nil {
		return AccountSummary{}, err
	}
	idx := -1
	for i := range accounts {
		if accounts[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return AccountSummary{}, fmt.Errorf("account %q was not found", id)
	}
	acc := accounts[idx]
	if input.Label != nil {
		lbl := strings.TrimSpace(*input.Label)
		if lbl == "" {
			return AccountSummary{}, errors.New("account label cannot be empty")
		}
		if len(lbl) > 120 {
			lbl = lbl[:120]
		}
		acc.Label = lbl
	}
	if input.Note != nil {
		note := strings.TrimSpace(*input.Note)
		if len(note) > 280 {
			note = note[:280]
		}
		acc.Note = note
	}
	stateDirty := false
	if input.Disabled != nil {
		if *input.Disabled && v.syncPiActiveLocked(st) && st.SelectedPiAccountID == acc.ID {
			return AccountSummary{}, errors.New("switch Pi to another account before disabling the active Pi account")
		}
		if acc.Disabled != *input.Disabled {
			acc.Disabled = *input.Disabled
			st.ProjectionEpoch++
			stateDirty = true
		}
	}
	if input.ClearCooldown {
		acc.CooldownUntil = 0
		acc.CooldownReason = ""
	}
	acc.UpdatedAt = now.Unix()
	if err := v.writeAccountLocked(acc); err != nil {
		return AccountSummary{}, err
	}
	if stateDirty {
		if err := v.writeStateLocked(st); err != nil {
			return AccountSummary{}, err
		}
	}
	return summarizeAccount(acc, st.SelectedPiAccountID == acc.ID, now), nil
}

func (v *Vault) Delete(accountID string, removeActiveFromPi bool, now time.Time) error {
	v.ensureHostDiscovered()
	v.mu.Lock()
	defer v.mu.Unlock()
	now = now.UTC()
	id := strings.TrimSpace(accountID)

	if err := v.checkStorageAllowedLocked(); err != nil {
		return err
	}
	accFile := filepath.Join(v.accountsDirLocked(), id+".json")
	if err := v.validateWriteTargetLocked(accFile); err != nil {
		return err
	}
	if err := v.validateWriteTargetLocked(v.statePathLocked()); err != nil {
		return err
	}

	var resolvedAuth string
	var hasResolvedAuth bool
	if removeActiveFromPi && v.cfg.PiAuthPath != "" && (v.cfg.SyncNativePiExplicit == nil || *v.cfg.SyncNativePiExplicit) {
		if rPath, resErr := ResolveTargetPath(v.cfg.PiAuthPath); resErr == nil && rPath != "" {
			if err := v.validateWriteTargetLocked(rPath); err != nil {
				return err
			}
			resolvedAuth = rPath
			hasResolvedAuth = true
		}
	}

	accounts, st, err := v.reconcileLocked(now)
	if err != nil {
		return err
	}
	var target *Account
	for i := range accounts {
		if accounts[i].ID == id {
			target = &accounts[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("account %q was not found", id)
	}

	if st.SelectedPiAccountID == target.ID || removeActiveFromPi {
		if v.syncPiActiveLocked(st) && st.SelectedPiAccountID == target.ID && !removeActiveFromPi {
			return errors.New("switch Pi to another account or confirm signing out Pi's active auth.json before deleting")
		}
		if hasResolvedAuth {
			if _, statErr := os.Stat(resolvedAuth); statErr == nil {
				err := WithFileLock(v.cfg.PiAuthPath, defaultLockTimeout, func(resolved string) error {
					if err := v.validateWriteTargetLocked(resolved); err != nil {
						return err
					}
					cur, ok, readErr := readPiAuthCredential(resolved)
					if readErr != nil || !ok {
						return readErr
					}
					if cur.Thumbprint() != target.DpopThumbprint {
						return nil
					}
					return removePiAuthCredential(resolved)
				})
				if err != nil {
					return err
				}
			}
		}
		if st.SelectedPiAccountID == target.ID {
			closeOpenActivation(&st, now.UnixMilli())
			st.SelectedPiAccountID = ""
			if err := v.writeStateLocked(st); err != nil {
				return err
			}
		}
	}

	if err := os.Remove(filepath.Join(v.accountsDirLocked(), target.ID+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (v *Vault) ParkAccount(accountID string, reason string, until time.Time, now time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	accounts, err := v.loadAccountsLocked()
	if err != nil {
		return
	}
	untilUnix := until.UTC().Unix()
	for i := range accounts {
		if accounts[i].ID == accountID {
			// Never shorten an already-longer cooldown (e.g. a concurrent burst 429 finishing after a monthly park).
			if until.After(now) && untilUnix > accounts[i].CooldownUntil {
				accounts[i].CooldownUntil = untilUnix
				accounts[i].CooldownReason = reason
				accounts[i].UpdatedAt = now.UTC().Unix()
				_ = v.writeAccountLocked(accounts[i])
			}
			return
		}
	}
}

func (v *Vault) EvaluateAutoRotate(signals map[string]RotationSignal, modelsCatalog json.RawMessage, now time.Time) (string, string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	now = now.UTC()

	accounts, st, err := v.reconcileLocked(now)
	if err != nil {
		return "", "", err
	}
	if !v.effectiveAutoRotateLocked(st) || !v.syncPiActiveLocked(st) || st.SelectedPiAccountID == "" || len(accounts) < 2 {
		return "", "", nil
	}

	activeIdx := -1
	for i := range accounts {
		if accounts[i].ID == st.SelectedPiAccountID {
			activeIdx = i
			break
		}
	}
	if activeIdx < 0 {
		return "", "", nil
	}
	active := &accounts[activeIdx]
	activeSinceMs := currentActivationStartMs(st, active.ID)
	sig := signals[active.ID]

	trigger := ""
	coolUntil := int64(0)
	reauthDue := time.Unix(active.SignedInAt, 0).UTC().Add(SignInWindow)
	switch {
	case active.SignedInAt > 0 && !reauthDue.After(now):
		trigger = "7d_sign_in_expired"
	case sig.AuthRejected:
		trigger = "auth_rejected"
	case !sig.ObservedAuthErrAt.IsZero() && sig.ObservedAuthErrAt.UnixMilli() >= activeSinceMs:
		trigger = "observed_auth_error"
	case sig.HasUpstreamQuota && sig.RemainingPercentage <= 0:
		trigger = "quota_exhausted"
		if !sig.QuotaResetAt.IsZero() && sig.QuotaResetAt.After(now) {
			coolUntil = sig.QuotaResetAt.Unix()
		} else {
			coolUntil = now.Add(time.Hour).Unix()
		}
	case !sig.HasUpstreamQuota && !sig.ObservedAllowanceAt.IsZero() && sig.ObservedAllowanceAt.UnixMilli() >= activeSinceMs &&
		((!sig.AllowanceResetAt.IsZero() && sig.AllowanceResetAt.After(now)) ||
			(sig.AllowanceResetAt.IsZero() && now.Sub(sig.ObservedAllowanceAt) <= time.Hour)):
		trigger = "monthly_allowance_429"
		if !sig.AllowanceResetAt.IsZero() && sig.AllowanceResetAt.After(now) {
			coolUntil = sig.AllowanceResetAt.Unix()
		} else {
			coolUntil = now.Add(time.Hour).Unix()
		}
	case !sig.ObservedBurst429At.IsZero() && sig.ObservedBurst429At.UnixMilli() >= activeSinceMs &&
		now.Sub(sig.ObservedBurst429At) <= 5*time.Minute:
		trigger = "rate_limit_429"
		coolUntil = sig.ObservedBurst429At.Add(5 * time.Minute).Unix()
	}

	if trigger == "" {
		return "", "", nil
	}
	if coolUntil > now.Unix() && coolUntil > active.CooldownUntil {
		active.CooldownUntil = coolUntil
		active.CooldownReason = trigger
		active.UpdatedAt = now.Unix()
		_ = v.writeAccountLocked(*active)
	}

	bestIdx := -1
	bestScore := -1.0
	for i := range accounts {
		cand := accounts[i]
		if cand.ID == active.ID || cand.Disabled || cand.CooldownUntil > now.Unix() {
			continue
		}
		candDue := time.Unix(cand.SignedInAt, 0).UTC().Add(SignInWindow)
		if cand.SignedInAt > 0 && !candDue.After(now) {
			continue
		}
		cs := signals[cand.ID]
		if cs.AuthRejected || (cs.HasUpstreamQuota && cs.RemainingPercentage <= 0) {
			continue
		}
		score := 50.0
		if cs.HasUpstreamQuota {
			score = cs.RemainingPercentage * 1000
		}
		score += max(0, candDue.Sub(now).Hours()/24.0)
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return "", "", nil
	}

	chosen := accounts[bestIdx]
	st.LastRotationAt = now.Unix()
	st.LastRotationReason = fmt.Sprintf("%s -> %s (%s)", active.Label, chosen.Label, trigger)
	if err := v.projectToNativePiLocked(&st, chosen, "", modelsCatalog, "auto_rotate:"+trigger, now); err != nil {
		return "", "", err
	}
	return chosen.ID, trigger, nil
}

// PlanProjections computes the desired Mode A or Mode B CPA projection plan with a monotonic ProjectionEpoch.
// On Mode A <-> Mode B transitions, ProjectionEpoch increments so CPA's fsnotify hash check always re-evaluates files.
func (v *Vault) PlanProjections(now time.Time) (ProjectionPlan, error) {
	v.ensureHostDiscovered()
	v.mu.Lock()
	defer v.mu.Unlock()
	now = now.UTC()

	if err := v.checkStorageAllowedLocked(); err != nil {
		return ProjectionPlan{}, err
	}
	accounts, st, err := v.reconcileLocked(now)
	if err != nil {
		return ProjectionPlan{}, err
	}
	bridgeOn := v.effectiveEndpointBridgeLocked(st)
	stateDirty := false
	if st.ProjectionEpoch == 0 {
		st.ProjectionEpoch = 1
		stateDirty = true
	}
	if st.LastProjectedBridge == nil || *st.LastProjectedBridge != bridgeOn {
		st.ProjectionEpoch++
		b := bridgeOn
		st.LastProjectedBridge = &b
		stateDirty = true
	}

	if !bridgeOn {
		if stateDirty {
			_ = v.writeStateLocked(st)
		}
		return ProjectionPlan{
			BridgeEnabled:   false,
			ProjectionEpoch: st.ProjectionEpoch,
			SuppressFiles:   append([]string(nil), st.ProjectedFiles...),
		}, nil
	}

	activeSet := make(map[string]struct{}, len(accounts))
	docs := make([]CPAProjectionDocument, 0, len(accounts))
	for _, acc := range accounts {
		fname := ProjectionFileName(acc.ID)
		activeSet[fname] = struct{}{}
		expStr := ""
		if exp := acc.Credential.ExpiresTime(); !exp.IsZero() {
			expStr = exp.Format(time.RFC3339)
		}
		docs = append(docs, CPAProjectionDocument{
			Type:            CPAProviderName,
			AuthKind:        "oauth",
			AccountID:       acc.ID,
			GrantGeneration: acc.GrantGeneration,
			ProjectionEpoch: st.ProjectionEpoch,
			Label:           acc.Label,
			Email:           acc.Email,
			Note:            acc.Note,
			DpopThumbprint:  acc.DpopThumbprint,
			SignedInAt:      acc.SignedInAt,
			ExpiresAt:       expStr,
			ProxyURL:        acc.ProxyURL,
			Priority:        acc.Priority,
			Weight:          acc.Weight,
			Disabled:        acc.Disabled,
		})
	}

	var suppress []string
	trackedSet := make(map[string]struct{}, len(st.ProjectedFiles)+len(activeSet))
	for _, prev := range st.ProjectedFiles {
		if _, active := activeSet[prev]; !active {
			suppress = append(suppress, prev)
		} else {
			trackedSet[prev] = struct{}{}
		}
	}
	for fname := range activeSet {
		if _, had := trackedSet[fname]; !had {
			trackedSet[fname] = struct{}{}
			stateDirty = true
		}
	}
	if len(suppress) > 0 {
		stateDirty = true
	}
	nextTracked := make([]string, 0, len(trackedSet))
	for fname := range trackedSet {
		nextTracked = append(nextTracked, fname)
	}
	sort.Strings(nextTracked)
	st.ProjectedFiles = nextTracked
	if stateDirty {
		_ = v.writeStateLocked(st)
	}

	return ProjectionPlan{
		BridgeEnabled:   true,
		ProjectionEpoch: st.ProjectionEpoch,
		ActiveDocs:      docs,
		SuppressFiles:   suppress,
	}, nil
}

// RecordProjectedFiles marks projection filenames that were successfully written to CPA's auth-dir
// so a subsequent switch to Mode A knows to suppress them even if host.auth.list is empty.
func (v *Vault) RecordProjectedFiles(files []string) {
	if len(files) == 0 {
		return
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	st := v.loadStateLocked()
	set := make(map[string]struct{}, len(st.ProjectedFiles)+len(files))
	for _, f := range st.ProjectedFiles {
		set[f] = struct{}{}
	}
	changed := false
	for _, f := range files {
		if _, ok := set[f]; !ok {
			set[f] = struct{}{}
			changed = true
		}
	}
	if !changed {
		return
	}
	merged := make([]string, 0, len(set))
	for f := range set {
		merged = append(merged, f)
	}
	sort.Strings(merged)
	st.ProjectedFiles = merged
	_ = v.writeStateLocked(st)
}

func AccountAt(activations []ActivationWindow, accounts []AccountSummary, timestampMs int64) string {
	for i := len(activations) - 1; i >= 0; i-- {
		w := activations[i]
		if timestampMs < w.ActivatedAt {
			continue
		}
		if w.DeactivatedAt == 0 || timestampMs < w.DeactivatedAt {
			return w.AccountID
		}
	}
	if len(accounts) == 1 && !accounts[0].SignedInAt.IsZero() && timestampMs >= accounts[0].SignedInAt.UnixMilli() {
		return accounts[0].ID
	}
	return ""
}

// ---- Internal vault reconciliation & recoverable file switch helpers ----

func (v *Vault) effectiveEndpointBridgeLocked(st State) bool {
	if v.pendingClearBridge {
		return v.cfg.EndpointBridgeDef
	}
	if st.EndpointBridge != nil {
		return *st.EndpointBridge
	}
	return v.cfg.EndpointBridgeDef
}

func (v *Vault) effectiveAutoRotateLocked(st State) bool {
	if v.pendingClearAutoRotate {
		return v.cfg.AutoRotateDefault
	}
	if st.AutoRotate != nil {
		return *st.AutoRotate
	}
	return v.cfg.AutoRotateDefault
}

func (v *Vault) syncPiActiveLocked(st State) bool {
	if v.cfg.SyncNativePiExplicit != nil {
		return *v.cfg.SyncNativePiExplicit
	}
	return !v.effectiveEndpointBridgeLocked(st)
}

func (v *Vault) accountsDirLocked() string {
	return filepath.Join(v.cfg.VaultDir, "accounts")
}

func (v *Vault) statePathLocked() string {
	return filepath.Join(v.cfg.VaultDir, "state.json")
}

func (v *Vault) reconcileLocked(now time.Time) ([]Account, State, error) {
	if v.checkStorageAllowedLocked() != nil {
		return nil, State{}, nil
	}
	accounts, err := v.loadAccountsLocked()
	if err != nil {
		return nil, State{}, err
	}
	st := v.loadStateLocked()
	v.flushPendingOverrideClearsLocked(&st)

	if !v.syncPiActiveLocked(st) || strings.TrimSpace(v.cfg.PiAuthPath) == "" {
		return accounts, st, nil
	}

	resolvedAuth, err := ResolveTargetPath(v.cfg.PiAuthPath)
	if err != nil {
		return accounts, st, nil
	}

	var liveCred PiCredential
	hasLive := false
	confirmedAbsent := false

	if info, statErr := os.Stat(resolvedAuth); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			confirmedAbsent = true
		}
	} else if !info.IsDir() {
		var innerErr error
		lockErr := WithFileLock(v.cfg.PiAuthPath, defaultLockTimeout, func(target string) error {
			c, ok, readErr := readPiAuthCredential(target)
			innerErr = readErr
			if readErr == nil {
				if ok {
					liveCred = c
					hasLive = true
				} else {
					confirmedAbsent = true
				}
			}
			return nil
		})
		if lockErr != nil || innerErr != nil {
			return accounts, st, nil
		}
	}

	if !hasLive {
		if confirmedAbsent && st.SelectedPiAccountID != "" {
			closeOpenActivation(&st, now.UnixMilli())
			st.SelectedPiAccountID = ""
			_ = v.writeStateLocked(st)
		}
		return accounts, st, nil
	}

	accounts, stateDirty, err := v.adoptOrHarvestLiveGrantLocked(accounts, &st, liveCred, resolvedAuth, now)
	if err != nil {
		return nil, State{}, err
	}
	if stateDirty {
		_ = v.writeStateLocked(st)
	}
	return accounts, st, nil
}

func (v *Vault) adoptOrHarvestLiveGrantLocked(accounts []Account, st *State, liveCred PiCredential, resolvedAuth string, now time.Time) ([]Account, bool, error) {
	thumb := liveCred.Thumbprint()
	matchIdx := -1
	for i := range accounts {
		if thumb != "" && accounts[i].DpopThumbprint == thumb {
			matchIdx = i
			break
		}
	}

	stateDirty := false
	if matchIdx >= 0 {
		acc := accounts[matchIdx]
		if CredentialIsFresher(liveCred, acc.Credential) {
			acc.Credential = liveCred
			acc.UpdatedAt = now.Unix()
			accounts[matchIdx] = acc
			_ = v.writeAccountLocked(acc)
		}
		if acc.SignedInAt <= 0 {
			if signedAt := readPiSignedInTimestamp(v.cfg.PiSignedInPath); signedAt > 0 {
				acc.SignedInAt = signedAt
				acc.UpdatedAt = now.Unix()
				accounts[matchIdx] = acc
				_ = v.writeAccountLocked(acc)
			}
		}
		if st.SelectedPiAccountID != acc.ID {
			closeOpenActivation(st, now.UnixMilli())
			st.SelectedPiAccountID = acc.ID
			startMs := now.UnixMilli()
			if len(st.Activations) == 0 && acc.SignedInAt > 0 {
				startMs = acc.SignedInAt * 1000
			}
			st.Activations = appendActivation(st.Activations, ActivationWindow{
				AccountID:   acc.ID,
				ActivatedAt: startMs,
				Reason:      "reconciled",
			})
			stateDirty = true
		}
		return accounts, stateDirty, nil
	}

	signedAt := readPiSignedInTimestamp(v.cfg.PiSignedInPath)
	if signedAt <= 0 {
		if info, statErr := os.Stat(resolvedAuth); statErr == nil {
			signedAt = info.ModTime().UTC().Unix()
		} else {
			signedAt = now.Unix()
		}
	}
	id := v.uniqueAccountIDLocked(accounts)
	adopted := Account{
		ID:              id,
		GrantGeneration: 1,
		Label:           fmt.Sprintf("Google Ultra %d", len(accounts)+1),
		DpopThumbprint:  thumb,
		SignedInAt:      signedAt,
		CreatedAt:       now.Unix(),
		UpdatedAt:       now.Unix(),
		Credential:      liveCred,
	}
	if err := v.writeAccountLocked(adopted); err != nil {
		return nil, false, err
	}
	accounts = append(accounts, adopted)

	closeOpenActivation(st, now.UnixMilli())
	st.SelectedPiAccountID = adopted.ID
	startMs := now.UnixMilli()
	if len(st.Activations) == 0 && signedAt > 0 {
		startMs = signedAt * 1000
	}
	st.Activations = appendActivation(st.Activations, ActivationWindow{
		AccountID:   adopted.ID,
		ActivatedAt: startMs,
		Reason:      "adopted",
	})
	return accounts, true, nil
}

// projectToNativePiLocked executes the multi-file switch (auth.json + signed-in.json + models-store.json)
// entirely inside the resolved auth.json file lock, preserving/adopting any externally changed grant first
// and rolling back auth.json if signed-in.json fails to commit.
func (v *Vault) projectToNativePiLocked(st *State, target Account, supersededThumb string, modelsCatalog json.RawMessage, reason string, now time.Time) error {
	if strings.TrimSpace(v.cfg.PiAuthPath) == "" {
		return errors.New("pi_auth_path is not configured")
	}
	if err := v.validateWriteTargetLocked(v.cfg.PiAuthPath); err != nil {
		return err
	}
	if v.cfg.PiSignedInPath != "" {
		if err := v.validateWriteTargetLocked(v.cfg.PiSignedInPath); err != nil {
			return err
		}
	}
	if len(bytes.TrimSpace(modelsCatalog)) > 0 && v.cfg.PiModelsStorePath != "" {
		if err := v.validateWriteTargetLocked(v.cfg.PiModelsStorePath); err != nil {
			return err
		}
	}
	signedAt := target.SignedInAt
	if signedAt <= 0 {
		signedAt = now.Unix()
	}

	err := WithFileLock(v.cfg.PiAuthPath, defaultLockTimeout, func(resolved string) error {
		prevAuthBytes, prevExistErr := os.ReadFile(resolved)
		hadPrevAuth := prevExistErr == nil

		if cur, ok, readErr := readPiAuthCredential(resolved); readErr == nil && ok {
			if curThumb := cur.Thumbprint(); curThumb != "" && curThumb != target.DpopThumbprint && curThumb != supersededThumb {
				if existingList, loadErr := v.loadAccountsLocked(); loadErr == nil {
					_, _, _ = v.adoptOrHarvestLiveGrantLocked(existingList, st, cur, resolved, now)
				}
			} else if curThumb == target.DpopThumbprint && CredentialIsFresher(cur, target.Credential) {
				target.Credential = cur
				target.UpdatedAt = now.Unix()
				_ = v.writeAccountLocked(target)
			}
		}

		var prevSignedBytes []byte
		hadPrevSigned := false
		if v.cfg.PiSignedInPath != "" {
			if b, rErr := os.ReadFile(v.cfg.PiSignedInPath); rErr == nil {
				prevSignedBytes = b
				hadPrevSigned = true
			}
		}

		restoreAuthAndSigned := func() {
			if hadPrevAuth {
				_ = AtomicWritePrivate(resolved, prevAuthBytes)
			} else {
				_ = os.Remove(resolved)
			}
			if v.cfg.PiSignedInPath != "" {
				if hadPrevSigned {
					_ = AtomicWritePrivate(v.cfg.PiSignedInPath, prevSignedBytes)
				} else {
					_ = os.Remove(v.cfg.PiSignedInPath)
				}
			}
		}

		if err := writePiAuthCredential(resolved, target.Credential); err != nil {
			return err
		}
		if v.cfg.PiSignedInPath != "" {
			if err := writePiSignedInTimestamp(v.cfg.PiSignedInPath, signedAt); err != nil {
				if hadPrevAuth {
					_ = AtomicWritePrivate(resolved, prevAuthBytes)
				} else {
					_ = os.Remove(resolved)
				}
				return err
			}
		}
		if len(bytes.TrimSpace(modelsCatalog)) > 0 && v.cfg.PiModelsStorePath != "" {
			if err := writePiModelsCatalog(v.cfg.PiModelsStorePath, modelsCatalog); err != nil {
				restoreAuthAndSigned()
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	nowMs := now.UnixMilli()
	if st.SelectedPiAccountID != target.ID || currentActivationStartMs(*st, target.ID) == 0 {
		closeOpenActivation(st, nowMs)
		st.SelectedPiAccountID = target.ID
		st.Activations = appendActivation(st.Activations, ActivationWindow{
			AccountID:   target.ID,
			ActivatedAt: nowMs,
			Reason:      reason,
		})
	}
	return v.writeStateLocked(*st)
}

func (v *Vault) buildSnapshotLocked(accounts []Account, st State, now time.Time) Snapshot {
	summaries := make([]AccountSummary, 0, len(accounts))
	for _, acc := range accounts {
		summaries = append(summaries, summarizeAccount(acc, st.SelectedPiAccountID == acc.ID, now))
	}
	sort.SliceStable(summaries, func(i, j int) bool {
		if summaries[i].ActiveInPi != summaries[j].ActiveInPi {
			return summaries[i].ActiveInPi
		}
		if summaries[i].Disabled != summaries[j].Disabled {
			return !summaries[i].Disabled
		}
		return strings.ToLower(summaries[i].Label) < strings.ToLower(summaries[j].Label)
	})
	var lastRot time.Time
	if st.LastRotationAt > 0 {
		lastRot = time.Unix(st.LastRotationAt, 0).UTC()
	}
	acts := make([]ActivationWindow, len(st.Activations))
	copy(acts, st.Activations)

	return Snapshot{
		Accounts:            summaries,
		SelectedPiAccountID: st.SelectedPiAccountID,
		EndpointBridge:      v.effectiveEndpointBridgeLocked(st),
		SyncNativePi:        v.syncPiActiveLocked(st),
		AutoRotate:          v.effectiveAutoRotateLocked(st),
		LastRotationAt:      lastRot,
		LastRotationReason:  st.LastRotationReason,
		Activations:         acts,
		PilotEndDate:        v.cfg.PilotEndDate,
		PilotEndAt:          v.cfg.PilotEndTime(),
	}
}

func summarizeAccount(acc Account, activeInPi bool, now time.Time) AccountSummary {
	var signedIn, reauthDue time.Time
	reauthWarn, reauthExp := false, false
	if acc.SignedInAt > 0 {
		signedIn = time.Unix(acc.SignedInAt, 0).UTC()
		reauthDue = signedIn.Add(SignInWindow)
		rem := reauthDue.Sub(now)
		reauthExp = rem <= 0
		reauthWarn = !reauthExp && rem <= ReauthWarningLead
	}
	accessExp := acc.Credential.ExpiresTime()
	accessLive := !accessExp.IsZero() && accessExp.After(now)

	var coolUntil time.Time
	cooling := false
	if acc.CooldownUntil > 0 {
		coolUntil = time.Unix(acc.CooldownUntil, 0).UTC()
		cooling = coolUntil.After(now)
	}

	state := "ready"
	switch {
	case acc.Disabled:
		state = "disabled"
	case reauthExp:
		state = "reauth_due"
	case cooling:
		state = "cooling"
	case reauthWarn:
		state = "warning"
	case activeInPi:
		state = "active_pi"
	}

	return AccountSummary{
		ID:              acc.ID,
		GrantGeneration: acc.GrantGeneration,
		ProjectionFile:  ProjectionFileName(acc.ID),
		Label:           acc.Label,
		Note:            acc.Note,
		Email:           acc.Email,
		DpopThumbprint:  acc.DpopThumbprint,
		ActiveInPi:      activeInPi,
		Disabled:        acc.Disabled,
		ProxyURL:        acc.ProxyURL,
		Priority:        acc.Priority,
		Weight:          acc.Weight,
		SignedInAt:      signedIn,
		ReauthDueAt:     reauthDue,
		ReauthWarning:   reauthWarn,
		ReauthExpired:   reauthExp,
		AccessExpiresAt: accessExp,
		AccessTokenLive: accessLive,
		CooldownUntil:   coolUntil,
		CooldownReason:  acc.CooldownReason,
		CoolingDown:     cooling,
		HealthState:     state,
	}
}

func (v *Vault) uniqueAccountIDLocked(existing []Account) string {
	taken := make(map[string]struct{}, len(existing))
	for _, a := range existing {
		taken[a.ID] = struct{}{}
	}
	for {
		cand := randomAccountID()
		if _, used := taken[cand]; !used {
			return cand
		}
	}
}

func (v *Vault) loadAccountsLocked() ([]Account, error) {
	dir := v.accountsDirLocked()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	accounts := make([]Account, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var a Account
		if json.Unmarshal(raw, &a) != nil || a.ID == "" {
			continue
		}
		if a.GrantGeneration == 0 {
			a.GrantGeneration = 1
		}
		if a.DpopThumbprint == "" {
			a.DpopThumbprint = a.Credential.Thumbprint()
		}
		accounts = append(accounts, a)
	}
	sort.Slice(accounts, func(i, j int) bool {
		if accounts[i].CreatedAt != accounts[j].CreatedAt {
			return accounts[i].CreatedAt < accounts[j].CreatedAt
		}
		return accounts[i].ID < accounts[j].ID
	})
	return accounts, nil
}

func (v *Vault) writeAccountLocked(a Account) error {
	if err := v.ensureVaultMarkerLocked(); err != nil {
		return err
	}
	target := filepath.Join(v.accountsDirLocked(), a.ID+".json")
	if err := v.validateWriteTargetLocked(target); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(a, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return AtomicWritePrivate(target, raw)
}

func (v *Vault) loadStateLocked() State {
	raw, err := os.ReadFile(v.statePathLocked())
	if err != nil {
		return State{}
	}
	var st State
	if json.Unmarshal(raw, &st) != nil {
		return State{}
	}
	return st
}

func (v *Vault) writeStateLocked(st State) error {
	if err := v.ensureVaultMarkerLocked(); err != nil {
		return err
	}
	target := v.statePathLocked()
	if err := v.validateWriteTargetLocked(target); err != nil {
		return err
	}
	if len(st.Activations) > maxActivationHistory {
		st.Activations = st.Activations[len(st.Activations)-maxActivationHistory:]
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return AtomicWritePrivate(target, raw)
}

func currentActivationStartMs(st State, accountID string) int64 {
	for i := len(st.Activations) - 1; i >= 0; i-- {
		if st.Activations[i].AccountID == accountID && st.Activations[i].DeactivatedAt == 0 {
			return st.Activations[i].ActivatedAt
		}
	}
	return 0
}

func closeOpenActivation(st *State, atMs int64) {
	for i := range st.Activations {
		if st.Activations[i].DeactivatedAt == 0 {
			if atMs < st.Activations[i].ActivatedAt {
				atMs = st.Activations[i].ActivatedAt
			}
			st.Activations[i].DeactivatedAt = atMs
		}
	}
}

func appendActivation(list []ActivationWindow, next ActivationWindow) []ActivationWindow {
	list = append(list, next)
	if len(list) > maxActivationHistory {
		list = list[len(list)-maxActivationHistory:]
	}
	return list
}

func readPiAuthCredential(resolvedPath string) (PiCredential, bool, error) {
	raw, err := os.ReadFile(resolvedPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return PiCredential{}, false, nil
		}
		return PiCredential{}, false, err
	}
	raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	if len(raw) == 0 {
		return PiCredential{}, false, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return PiCredential{}, false, err
	}
	entry, ok := doc[PiProviderID]
	if !ok || len(bytes.TrimSpace(entry)) == 0 {
		return PiCredential{}, false, nil
	}
	var cred PiCredential
	if err := json.Unmarshal(entry, &cred); err != nil {
		return PiCredential{}, false, err
	}
	if err := cred.Validate(); err != nil {
		return PiCredential{}, false, err
	}
	return cred, true, nil
}

func writePiAuthCredential(resolvedPath string, cred PiCredential) error {
	doc := make(map[string]json.RawMessage)
	if raw, err := os.ReadFile(resolvedPath); err == nil {
		raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &doc); err != nil {
				return fmt.Errorf("parse existing auth.json: %w", err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	encoded, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	doc[PiProviderID] = encoded
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return AtomicWritePrivate(resolvedPath, out)
}

func removePiAuthCredential(resolvedPath string) error {
	raw, err := os.ReadFile(resolvedPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	if len(raw) == 0 {
		return nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	delete(doc, PiProviderID)
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return AtomicWritePrivate(resolvedPath, out)
}

func readPiSignedInTimestamp(path string) int64 {
	if strings.TrimSpace(path) == "" {
		return 0
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return 0
	}
	switch val := doc[PiProviderID].(type) {
	case float64:
		return int64(val)
	case int64:
		return val
	}
	return 0
}

func writePiSignedInTimestamp(path string, unixSeconds int64) error {
	doc := make(map[string]any)
	if raw, err := os.ReadFile(path); err == nil {
		raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &doc); err != nil {
				return fmt.Errorf("parse existing signed-in.json: %w", err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	doc[PiProviderID] = unixSeconds
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return AtomicWritePrivate(path, out)
}

func writePiModelsCatalog(path string, providerCatalog json.RawMessage) error {
	doc := make(map[string]json.RawMessage)
	if raw, err := os.ReadFile(path); err == nil {
		raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &doc); err != nil {
				return fmt.Errorf("parse existing models-store.json: %w", err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	doc[PiProviderID] = providerCatalog
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return AtomicWritePrivate(path, out)
}
