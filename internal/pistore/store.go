package pistore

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

const maxActivationHistory = 512

// Profile persists one machine-bound Pi Google AI Ultra credential plus non-secret metadata.
type Profile struct {
	ID             string          `json:"id"`
	Label          string          `json:"label"`
	Note           string          `json:"note,omitempty"`
	Email          string          `json:"email,omitempty"`
	Subject        string          `json:"subject,omitempty"`
	DpopThumbprint string          `json:"dpop_thumbprint"`
	SignedInAt     int64           `json:"signed_in_at"`
	CreatedAt      int64           `json:"created_at"`
	UpdatedAt      int64           `json:"updated_at"`
	Disabled       bool            `json:"disabled,omitempty"`
	CooldownUntil  int64           `json:"cooldown_until,omitempty"`
	CooldownReason string          `json:"cooldown_reason,omitempty"`
	Credential     OAuthCredential `json:"credential"`
}

// ProfileSummary is the non-secret view of a stored profile exposed to UI and JSON routes.
type ProfileSummary struct {
	ID              string    `json:"id"`
	Label           string    `json:"label"`
	Note            string    `json:"note,omitempty"`
	Email           string    `json:"email,omitempty"`
	Subject         string    `json:"subject,omitempty"`
	DpopThumbprint  string    `json:"dpop_thumbprint"`
	Active          bool      `json:"active"`
	Disabled        bool      `json:"disabled"`
	SignedInAt      time.Time `json:"signed_in_at"`
	ReauthDueAt     time.Time `json:"reauth_due_at"`
	ReauthWarning   bool      `json:"reauth_warning"`
	ReauthExpired   bool      `json:"reauth_expired"`
	AccessExpiresAt time.Time `json:"access_expires_at"`
	AccessTokenLive bool      `json:"access_token_live"`
	CooldownUntil   time.Time `json:"cooldown_until,omitzero"`
	CooldownReason  string    `json:"cooldown_reason,omitempty"`
	CoolingDown     bool      `json:"cooling_down"`
	HealthState     string    `json:"health_state"` // "active", "standby", "warning", "reauth_due", "cooling", "disabled"
}

// ActivationWindow records when an account was active in Pi's auth.json (Unix milliseconds).
type ActivationWindow struct {
	AccountID     string `json:"account_id"`
	ActivatedAt   int64  `json:"activated_at"`
	DeactivatedAt int64  `json:"deactivated_at,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// Ledger tracks active account selection, runtime auto-rotation preference, and activation history.
type Ledger struct {
	ActiveAccountID    string             `json:"active_account_id,omitempty"`
	AutoRotate         *bool              `json:"auto_rotate,omitempty"`
	LastRotationAt     int64              `json:"last_rotation_at,omitempty"`
	LastRotationReason string             `json:"last_rotation_reason,omitempty"`
	Activations        []ActivationWindow `json:"activations,omitempty"`
}

// StoreSnapshot is a consistent point-in-time read of all stored profiles and ledger state.
type StoreSnapshot struct {
	Accounts           []ProfileSummary   `json:"accounts"`
	ActiveAccountID    string             `json:"active_account_id,omitempty"`
	AutoRotate         bool               `json:"auto_rotate"`
	LastRotationAt     time.Time          `json:"last_rotation_at,omitzero"`
	LastRotationReason string             `json:"last_rotation_reason,omitempty"`
	Activations        []ActivationWindow `json:"activations,omitempty"`
	ResolvedAuthPath   string             `json:"resolved_auth_path"`
	PilotEndDate       string             `json:"pilot_end_date"`
	PilotEndAt         time.Time          `json:"pilot_end_at"`
}

// SaveLoginInput describes a newly completed `pi auth login google-ai-ultra` credential.
type SaveLoginInput struct {
	TargetAccountID string
	Label           string
	Note            string
	Activate        bool
	Credential      OAuthCredential
	ModelsCatalog   json.RawMessage
}

// UpdateMetaInput modifies non-secret profile fields or clears a cooldown.
type UpdateMetaInput struct {
	AccountID     string
	Label         *string
	Note          *string
	Disabled      *bool
	ClearCooldown bool
}

// AccountRotationSignal supplies upstream quota and observed session errors to EvaluateAutoRotate.
type AccountRotationSignal struct {
	HasUpstreamQuota    bool
	RemainingPercentage float64
	QuotaResetAt        time.Time
	AuthRejected        bool
	ObservedAllowanceAt time.Time
	AllowanceResetAt    time.Time
	ObservedBurst429At  time.Time
	ObservedAuthErrAt   time.Time
}

// Store manages multiple Google AI Ultra profiles and synchronizes the active one into Pi's auth.json.
type Store struct {
	mu  sync.Mutex
	cfg Config
}

func NewStore(cfg Config) *Store {
	return &Store{cfg: cfg}
}

func (s *Store) Config() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg
}

func (s *Store) Reconfigure(cfg Config) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg = cfg
}

// Snapshot reconciles Pi's live auth.json with stored profiles and returns non-secret summaries.
func (s *Store) Snapshot(now time.Time) (StoreSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now = now.UTC()

	profiles, ledger, resolvedAuth, err := s.reconcileLocked(now)
	if err != nil {
		return StoreSnapshot{}, err
	}
	return s.buildSnapshotLocked(profiles, ledger, resolvedAuth, now), nil
}

// GetProfile returns a deep copy of a stored profile (including its credential) for internal use.
func (s *Store) GetProfile(id string, now time.Time) (*Profile, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, false, errors.New("account id is required")
	}
	profiles, ledger, _, err := s.reconcileLocked(now.UTC())
	if err != nil {
		return nil, false, err
	}
	for i := range profiles {
		if profiles[i].ID == id {
			cp := profiles[i]
			return &cp, ledger.ActiveAccountID == cp.ID, nil
		}
	}
	return nil, false, fmt.Errorf("account %q not found", id)
}

// SaveLogin records a freshly authenticated credential from Pi CLI and activates it when requested.
func (s *Store) SaveLogin(input SaveLoginInput, now time.Time) (ProfileSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now = now.UTC()

	if err := input.Credential.Validate(); err != nil {
		return ProfileSummary{}, err
	}
	profiles, ledger, _, err := s.reconcileLocked(now)
	if err != nil {
		return ProfileSummary{}, err
	}

	thumb := input.Credential.Fingerprint()
	email, subject := OfflineIdentity(input.Credential)

	targetIdx := -1
	if targetID := strings.TrimSpace(input.TargetAccountID); targetID != "" {
		for i := range profiles {
			if profiles[i].ID == targetID {
				targetIdx = i
				break
			}
		}
	}
	if targetIdx < 0 && thumb != "" {
		for i := range profiles {
			if profiles[i].DpopThumbprint == thumb {
				targetIdx = i
				break
			}
		}
	}
	if targetIdx < 0 && email != "" {
		for i := range profiles {
			if strings.EqualFold(profiles[i].Email, email) {
				targetIdx = i
				break
			}
		}
	}

	var saved Profile
	if targetIdx >= 0 {
		saved = profiles[targetIdx]
		saved.DpopThumbprint = thumb
		saved.SignedInAt = now.Unix()
		saved.UpdatedAt = now.Unix()
		saved.CooldownUntil = 0
		saved.CooldownReason = ""
		saved.Disabled = false
		saved.Credential = input.Credential
		if label := strings.TrimSpace(input.Label); label != "" {
			saved.Label = label
		}
		if note := strings.TrimSpace(input.Note); note != "" {
			saved.Note = note
		}
		if email != "" {
			saved.Email = email
		}
		if subject != "" {
			saved.Subject = subject
		}
		profiles[targetIdx] = saved
	} else {
		id := s.uniqueProfileIDLocked(profiles, thumb)
		label := strings.TrimSpace(input.Label)
		if label == "" {
			if email != "" {
				label = email
			} else {
				label = fmt.Sprintf("Ultra %d", len(profiles)+1)
			}
		}
		saved = Profile{
			ID:             id,
			Label:          label,
			Note:           strings.TrimSpace(input.Note),
			Email:          email,
			Subject:        subject,
			DpopThumbprint: thumb,
			SignedInAt:     now.Unix(),
			CreatedAt:      now.Unix(),
			UpdatedAt:      now.Unix(),
			Credential:     input.Credential,
		}
		profiles = append(profiles, saved)
	}

	if err := s.writeProfileFileLocked(saved); err != nil {
		return ProfileSummary{}, err
	}
	if len(bytes.TrimSpace(input.ModelsCatalog)) > 0 && s.cfg.ModelsStorePath != "" {
		_ = writeProviderModelsCatalog(s.cfg.ModelsStorePath, input.ModelsCatalog)
	}

	activate := input.Activate || ledger.ActiveAccountID == "" || ledger.ActiveAccountID == saved.ID
	if activate {
		if err := s.activateProfileLocked(&ledger, saved, "login", now); err != nil {
			return ProfileSummary{}, err
		}
	} else if err := s.writeLedgerLocked(ledger); err != nil {
		return ProfileSummary{}, err
	}

	return summarizeProfile(saved, ledger.ActiveAccountID == saved.ID, now), nil
}

// UpdateRefreshedCredential persists an updated access token, expiry, and DPoP nonce produced by Pi CLI.
// If expectedFingerprint no longer matches the stored profile (because a fresh sign-in replaced the grant
// while the refresh ran), the stale refresh result is ignored.
func (s *Store) UpdateRefreshedCredential(id, expectedFingerprint string, cred OAuthCredential, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now = now.UTC()

	if err := cred.Validate(); err != nil {
		return err
	}
	profiles, ledger, _, err := s.reconcileLocked(now)
	if err != nil {
		return err
	}
	idx := -1
	for i := range profiles {
		if profiles[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("account %q not found", id)
	}

	p := profiles[idx]
	expectedFingerprint = strings.TrimSpace(expectedFingerprint)
	if expectedFingerprint != "" && p.DpopThumbprint != "" && p.DpopThumbprint != expectedFingerprint {
		return nil
	}
	if cred.Fingerprint() != "" && p.DpopThumbprint != "" && cred.Fingerprint() != p.DpopThumbprint {
		return nil
	}
	if !credentialIsFresher(cred, p.Credential) {
		return nil
	}

	p.Credential = cred
	p.DpopThumbprint = cred.Fingerprint()
	p.UpdatedAt = now.Unix()
	if email, sub := OfflineIdentity(cred); email != "" || sub != "" {
		if email != "" {
			p.Email = email
		}
		if sub != "" {
			p.Subject = sub
		}
	}
	if err := s.writeProfileFileLocked(p); err != nil {
		return err
	}

	if ledger.ActiveAccountID == p.ID && s.cfg.ActiveAuthPath != "" {
		return WithFileLock(s.cfg.ActiveAuthPath, defaultLockTimeout, func(resolved string) error {
			current, ok, readErr := readAuthFileCredential(resolved)
			if readErr == nil && ok {
				if current.Fingerprint() != p.DpopThumbprint || !credentialIsFresher(p.Credential, current) {
					return nil
				}
			}
			return writeAuthFileCredential(resolved, p.Credential)
		})
	}
	return nil
}

// Activate switches Pi's auth.json and signed-in.json to the requested stored profile.
func (s *Store) Activate(id string, reason string, now time.Time) (ProfileSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now = now.UTC()
	id = strings.TrimSpace(id)

	profiles, ledger, _, err := s.reconcileLocked(now)
	if err != nil {
		return ProfileSummary{}, err
	}
	var target *Profile
	for i := range profiles {
		if profiles[i].ID == id {
			target = &profiles[i]
			break
		}
	}
	if target == nil {
		return ProfileSummary{}, fmt.Errorf("account %q not found", id)
	}
	if target.Disabled {
		return ProfileSummary{}, fmt.Errorf("account %q is disabled; enable it before activating", target.Label)
	}
	if reason == "" {
		reason = "manual"
	}
	if err := s.activateProfileLocked(&ledger, *target, reason, now); err != nil {
		return ProfileSummary{}, err
	}
	return summarizeProfile(*target, true, now), nil
}

// UpdateMeta edits a profile's label, note, disabled state, or clears an active cooldown.
func (s *Store) UpdateMeta(input UpdateMetaInput, now time.Time) (ProfileSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now = now.UTC()
	id := strings.TrimSpace(input.AccountID)

	profiles, ledger, _, err := s.reconcileLocked(now)
	if err != nil {
		return ProfileSummary{}, err
	}
	idx := -1
	for i := range profiles {
		if profiles[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return ProfileSummary{}, fmt.Errorf("account %q not found", id)
	}
	p := profiles[idx]
	if input.Label != nil {
		trimmed := strings.TrimSpace(*input.Label)
		if trimmed == "" {
			return ProfileSummary{}, errors.New("account label cannot be empty")
		}
		if len(trimmed) > 120 {
			trimmed = trimmed[:120]
		}
		p.Label = trimmed
	}
	if input.Note != nil {
		trimmed := strings.TrimSpace(*input.Note)
		if len(trimmed) > 280 {
			trimmed = trimmed[:280]
		}
		p.Note = trimmed
	}
	if input.Disabled != nil {
		if *input.Disabled && ledger.ActiveAccountID == p.ID {
			return ProfileSummary{}, errors.New("switch Pi to another account before disabling the active account")
		}
		p.Disabled = *input.Disabled
	}
	if input.ClearCooldown {
		p.CooldownUntil = 0
		p.CooldownReason = ""
	}
	p.UpdatedAt = now.Unix()
	if err := s.writeProfileFileLocked(p); err != nil {
		return ProfileSummary{}, err
	}
	return summarizeProfile(p, ledger.ActiveAccountID == p.ID, now), nil
}

// Delete removes a stored profile. Deleting the currently active profile requires removeFromPi=true.
func (s *Store) Delete(id string, removeFromPi bool, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now = now.UTC()
	id = strings.TrimSpace(id)

	profiles, ledger, _, err := s.reconcileLocked(now)
	if err != nil {
		return err
	}
	var target *Profile
	for i := range profiles {
		if profiles[i].ID == id {
			target = &profiles[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("account %q not found", id)
	}
	if ledger.ActiveAccountID == target.ID {
		if !removeFromPi {
			return errors.New("cannot delete the active Pi account without signing it out or switching to another account first")
		}
		if s.cfg.ActiveAuthPath != "" {
			if err := WithFileLock(s.cfg.ActiveAuthPath, defaultLockTimeout, func(resolved string) error {
				return removeAuthFileCredential(resolved)
			}); err != nil {
				return err
			}
		}
		closeOpenActivation(&ledger, now.UnixMilli())
		ledger.ActiveAccountID = ""
		if err := s.writeLedgerLocked(ledger); err != nil {
			return err
		}
	}
	profilePath := filepath.Join(s.cfg.ProfilesDir, target.ID+".json")
	if err := os.Remove(profilePath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SetAutoRotate persists the operator's runtime auto-rotation preference in ledger.json.
func (s *Store) SetAutoRotate(enabled bool, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ledger, _, err := s.reconcileLocked(now.UTC())
	if err != nil {
		return err
	}
	ledger.AutoRotate = &enabled
	return s.writeLedgerLocked(ledger)
}

// EvaluateAutoRotate inspects the active account against 7-day expiry, upstream quota exhaustion,
// and observed session 429/auth errors. When auto_rotate is enabled and a healthier standby profile
// exists, it cools the current profile and switches Pi's auth.json automatically.
func (s *Store) EvaluateAutoRotate(signals map[string]AccountRotationSignal, now time.Time) (string, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now = now.UTC()

	profiles, ledger, _, err := s.reconcileLocked(now)
	if err != nil {
		return "", "", err
	}
	if !s.effectiveAutoRotateLocked(ledger) || ledger.ActiveAccountID == "" || len(profiles) < 2 {
		return "", "", nil
	}

	activeIdx := -1
	for i := range profiles {
		if profiles[i].ID == ledger.ActiveAccountID {
			activeIdx = i
			break
		}
	}
	if activeIdx < 0 {
		return "", "", nil
	}

	active := &profiles[activeIdx]
	activeSinceMs := currentActivationStartMs(ledger, active.ID)
	sig := signals[active.ID]

	triggerReason := ""
	cooldownUntil := int64(0)

	reauthDue := time.Unix(active.SignedInAt, 0).UTC().Add(SignInWindow)
	switch {
	case active.SignedInAt > 0 && !reauthDue.After(now):
		triggerReason = "7d_sign_in_expired"
	case sig.AuthRejected:
		triggerReason = "auth_rejected"
	case !sig.ObservedAuthErrAt.IsZero() && sig.ObservedAuthErrAt.UnixMilli() >= activeSinceMs:
		triggerReason = "observed_auth_error"
	case sig.HasUpstreamQuota && sig.RemainingPercentage <= 0:
		triggerReason = "quota_exhausted"
		if !sig.QuotaResetAt.IsZero() && sig.QuotaResetAt.After(now) {
			cooldownUntil = sig.QuotaResetAt.Unix()
		} else {
			cooldownUntil = now.Add(s.cfg.AllowanceCooldown).Unix()
		}
	case !sig.HasUpstreamQuota && !sig.ObservedAllowanceAt.IsZero() && sig.ObservedAllowanceAt.UnixMilli() >= activeSinceMs &&
		((!sig.AllowanceResetAt.IsZero() && sig.AllowanceResetAt.After(now)) ||
			(sig.AllowanceResetAt.IsZero() && now.Sub(sig.ObservedAllowanceAt) <= s.cfg.AllowanceCooldown)):
		triggerReason = "monthly_allowance_429"
		if !sig.AllowanceResetAt.IsZero() && sig.AllowanceResetAt.After(now) {
			cooldownUntil = sig.AllowanceResetAt.Unix()
		} else {
			cooldownUntil = now.Add(s.cfg.AllowanceCooldown).Unix()
		}
	case !sig.ObservedBurst429At.IsZero() && sig.ObservedBurst429At.UnixMilli() >= activeSinceMs &&
		now.Sub(sig.ObservedBurst429At) <= s.cfg.RateLimitCooldown:
		triggerReason = "rate_limit_429"
		cooldownUntil = sig.ObservedBurst429At.Add(s.cfg.RateLimitCooldown).Unix()
	}

	if triggerReason == "" {
		return "", "", nil
	}

	if cooldownUntil > now.Unix() {
		active.CooldownUntil = cooldownUntil
		active.CooldownReason = triggerReason
		active.UpdatedAt = now.Unix()
		_ = s.writeProfileFileLocked(*active)
	}

	bestIdx := -1
	bestScore := -1.0
	for i := range profiles {
		cand := profiles[i]
		if cand.ID == active.ID || cand.Disabled {
			continue
		}
		if cand.CooldownUntil > now.Unix() {
			continue
		}
		candDue := time.Unix(cand.SignedInAt, 0).UTC().Add(SignInWindow)
		if cand.SignedInAt > 0 && !candDue.After(now) {
			continue
		}
		candSig := signals[cand.ID]
		if candSig.AuthRejected || (candSig.HasUpstreamQuota && candSig.RemainingPercentage <= 0) {
			continue
		}
		score := 50.0
		if candSig.HasUpstreamQuota {
			score = candSig.RemainingPercentage * 1000
		}
		remainingDays := candDue.Sub(now).Hours() / 24.0
		score += max(0, remainingDays)
		if score > bestScore {
			bestScore = score
			bestIdx = i
		}
	}

	if bestIdx < 0 {
		return "", "", nil
	}

	chosen := profiles[bestIdx]
	ledger.LastRotationAt = now.Unix()
	ledger.LastRotationReason = fmt.Sprintf("%s -> %s (%s)", active.Label, chosen.Label, triggerReason)
	if err := s.activateProfileLocked(&ledger, chosen, "auto_rotate:"+triggerReason, now); err != nil {
		return "", "", err
	}
	return chosen.ID, triggerReason, nil
}

// AccountAt returns the account ID that was active in Pi's auth.json at timestampMs, or "" if unknown.
func AccountAt(activations []ActivationWindow, profiles []ProfileSummary, timestampMs int64) string {
	for i := len(activations) - 1; i >= 0; i-- {
		w := activations[i]
		if timestampMs < w.ActivatedAt {
			continue
		}
		if w.DeactivatedAt == 0 || timestampMs < w.DeactivatedAt {
			return w.AccountID
		}
	}
	// Single-account bootstrap: if only one profile exists and no multi-account switch occurred before
	// timestampMs, historical google-ai-ultra turns since its sign-in belong to that profile.
	if len(profiles) == 1 && !profiles[0].SignedInAt.IsZero() && timestampMs >= profiles[0].SignedInAt.UnixMilli() {
		return profiles[0].ID
	}
	return ""
}

func currentActivationStartMs(ledger Ledger, accountID string) int64 {
	for i := len(ledger.Activations) - 1; i >= 0; i-- {
		if ledger.Activations[i].AccountID == accountID && ledger.Activations[i].DeactivatedAt == 0 {
			return ledger.Activations[i].ActivatedAt
		}
	}
	return 0
}

func (s *Store) effectiveAutoRotateLocked(ledger Ledger) bool {
	if ledger.AutoRotate != nil {
		return *ledger.AutoRotate
	}
	return s.cfg.AutoRotateDefault
}

func (s *Store) reconcileLocked(now time.Time) ([]Profile, Ledger, string, error) {
	if s.cfg.ProfilesDir != "" {
		if err := os.MkdirAll(s.cfg.ProfilesDir, 0o700); err != nil {
			return nil, Ledger{}, "", fmt.Errorf("ensure profiles dir: %w", err)
		}
	}
	profiles, err := s.loadProfilesLocked()
	if err != nil {
		return nil, Ledger{}, "", err
	}
	ledger := s.loadLedgerLocked()

	resolvedAuth := s.cfg.ActiveAuthPath
	if s.cfg.ActiveAuthPath != "" {
		if r, err := ResolveTargetPath(s.cfg.ActiveAuthPath); err == nil {
			resolvedAuth = r
		}
	}

	if resolvedAuth == "" {
		return profiles, ledger, "", nil
	}

	var liveCred OAuthCredential
	var hasLive bool
	confirmedAbsent := false
	if info, statErr := os.Stat(resolvedAuth); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			confirmedAbsent = true
		}
	} else if !info.IsDir() {
		var innerReadErr error
		lockErr := WithFileLock(s.cfg.ActiveAuthPath, defaultLockTimeout, func(resolved string) error {
			c, ok, readErr := readAuthFileCredential(resolved)
			innerReadErr = readErr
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
		if lockErr != nil || innerReadErr != nil {
			// Lock contention or transient read failure must not record a false sign-out.
			return profiles, ledger, resolvedAuth, nil
		}
	}

	if !hasLive {
		if confirmedAbsent && ledger.ActiveAccountID != "" {
			closeOpenActivation(&ledger, now.UnixMilli())
			ledger.ActiveAccountID = ""
			_ = s.writeLedgerLocked(ledger)
		}
		return profiles, ledger, resolvedAuth, nil
	}

	thumb := liveCred.Fingerprint()
	matchIdx := -1
	for i := range profiles {
		if profiles[i].DpopThumbprint == thumb && thumb != "" {
			matchIdx = i
			break
		}
	}

	ledgerDirty := false
	if matchIdx >= 0 {
		// Harvest fresher access token / expiry / DPoP nonce written directly by running Pi seats.
		p := profiles[matchIdx]
		if credentialIsFresher(liveCred, p.Credential) {
			p.Credential = liveCred
			p.UpdatedAt = now.Unix()
			profiles[matchIdx] = p
			_ = s.writeProfileFileLocked(p)
		}
		if p.SignedInAt <= 0 {
			if signedIn := readSignedInTimestamp(s.cfg.SignedInPath); signedIn > 0 {
				p.SignedInAt = signedIn
				p.UpdatedAt = now.Unix()
				profiles[matchIdx] = p
				_ = s.writeProfileFileLocked(p)
			}
		}
		if ledger.ActiveAccountID != p.ID {
			closeOpenActivation(&ledger, now.UnixMilli())
			ledger.ActiveAccountID = p.ID
			startMs := now.UnixMilli()
			if len(ledger.Activations) == 0 && p.SignedInAt > 0 {
				startMs = p.SignedInAt * 1000
			}
			ledger.Activations = appendActivation(ledger.Activations, ActivationWindow{
				AccountID:   p.ID,
				ActivatedAt: startMs,
				Reason:      "reconciled",
			})
			ledgerDirty = true
		}
	} else {
		// Adopt a pre-existing or externally CLI-logged-in auth.json credential automatically.
		signedIn := readSignedInTimestamp(s.cfg.SignedInPath)
		if signedIn <= 0 {
			if info, err := os.Stat(resolvedAuth); err == nil {
				signedIn = info.ModTime().UTC().Unix()
			} else {
				signedIn = now.Unix()
			}
		}
		email, subject := OfflineIdentity(liveCred)
		id := s.uniqueProfileIDLocked(profiles, thumb)
		label := email
		if label == "" {
			label = fmt.Sprintf("Ultra %d", len(profiles)+1)
		}
		adopted := Profile{
			ID:             id,
			Label:          label,
			Email:          email,
			Subject:        subject,
			DpopThumbprint: thumb,
			SignedInAt:     signedIn,
			CreatedAt:      now.Unix(),
			UpdatedAt:      now.Unix(),
			Credential:     liveCred,
		}
		if err := s.writeProfileFileLocked(adopted); err != nil {
			return nil, Ledger{}, resolvedAuth, err
		}
		profiles = append(profiles, adopted)

		closeOpenActivation(&ledger, now.UnixMilli())
		ledger.ActiveAccountID = adopted.ID
		activatedAtMs := now.UnixMilli()
		if len(ledger.Activations) == 0 && signedIn > 0 {
			activatedAtMs = signedIn * 1000
		}
		ledger.Activations = appendActivation(ledger.Activations, ActivationWindow{
			AccountID:   adopted.ID,
			ActivatedAt: activatedAtMs,
			Reason:      "adopted",
		})
		ledgerDirty = true
	}

	if ledgerDirty {
		_ = s.writeLedgerLocked(ledger)
	}
	return profiles, ledger, resolvedAuth, nil
}

func credentialIsFresher(live, stored OAuthCredential) bool {
	if live.Expires > stored.Expires {
		return true
	}
	if live.Expires < stored.Expires {
		return false
	}
	if live.DpopNonce != "" && live.DpopNonce != stored.DpopNonce {
		return true
	}
	return live.Access != "" && live.Access != stored.Access
}

func (s *Store) activateProfileLocked(ledger *Ledger, target Profile, reason string, now time.Time) error {
	if s.cfg.ActiveAuthPath == "" {
		return errors.New("active_auth_path is not configured")
	}
	// Write signed-in.json first so a failure there aborts before changing Pi's active auth.json.
	if s.cfg.SignedInPath != "" && target.SignedInAt > 0 {
		if err := writeSignedInTimestamp(s.cfg.SignedInPath, target.SignedInAt); err != nil {
			return err
		}
	}
	err := WithFileLock(s.cfg.ActiveAuthPath, defaultLockTimeout, func(resolved string) error {
		// Before overwriting auth.json, harvest any fresher token or DPoP nonce on the outgoing profile.
		if current, ok, readErr := readAuthFileCredential(resolved); readErr == nil && ok {
			if currentThumb := current.Fingerprint(); currentThumb != "" && currentThumb != target.DpopThumbprint {
				profiles, loadErr := s.loadProfilesLocked()
				if loadErr == nil {
					for _, existing := range profiles {
						if existing.DpopThumbprint == currentThumb && credentialIsFresher(current, existing.Credential) {
							existing.Credential = current
							existing.UpdatedAt = now.Unix()
							_ = s.writeProfileFileLocked(existing)
							break
						}
					}
				}
			}
		}
		return writeAuthFileCredential(resolved, target.Credential)
	})
	if err != nil {
		return err
	}

	nowMs := now.UnixMilli()
	if ledger.ActiveAccountID != target.ID || currentActivationStartMs(*ledger, target.ID) == 0 {
		closeOpenActivation(ledger, nowMs)
		ledger.ActiveAccountID = target.ID
		ledger.Activations = appendActivation(ledger.Activations, ActivationWindow{
			AccountID:   target.ID,
			ActivatedAt: nowMs,
			Reason:      reason,
		})
	}
	return s.writeLedgerLocked(*ledger)
}

func (s *Store) buildSnapshotLocked(profiles []Profile, ledger Ledger, resolvedAuth string, now time.Time) StoreSnapshot {
	summaries := make([]ProfileSummary, 0, len(profiles))
	for _, p := range profiles {
		summaries = append(summaries, summarizeProfile(p, ledger.ActiveAccountID == p.ID, now))
	}
	sort.SliceStable(summaries, func(i, j int) bool {
		if summaries[i].Active != summaries[j].Active {
			return summaries[i].Active
		}
		if summaries[i].Disabled != summaries[j].Disabled {
			return !summaries[i].Disabled
		}
		return strings.ToLower(summaries[i].Label) < strings.ToLower(summaries[j].Label)
	})

	var lastRot time.Time
	if ledger.LastRotationAt > 0 {
		lastRot = time.Unix(ledger.LastRotationAt, 0).UTC()
	}
	acts := make([]ActivationWindow, len(ledger.Activations))
	copy(acts, ledger.Activations)

	return StoreSnapshot{
		Accounts:           summaries,
		ActiveAccountID:    ledger.ActiveAccountID,
		AutoRotate:         s.effectiveAutoRotateLocked(ledger),
		LastRotationAt:     lastRot,
		LastRotationReason: ledger.LastRotationReason,
		Activations:        acts,
		ResolvedAuthPath:   resolvedAuth,
		PilotEndDate:       s.cfg.PilotEndDate,
		PilotEndAt:         s.cfg.PilotEndTime(),
	}
}

func summarizeProfile(p Profile, active bool, now time.Time) ProfileSummary {
	var signedIn, reauthDue time.Time
	reauthWarn := false
	reauthExp := false
	if p.SignedInAt > 0 {
		signedIn = time.Unix(p.SignedInAt, 0).UTC()
		reauthDue = signedIn.Add(SignInWindow)
		remaining := reauthDue.Sub(now)
		reauthExp = remaining <= 0
		reauthWarn = !reauthExp && remaining <= ReauthWarningLead
	}
	accessExp := p.Credential.ExpiresTime()
	accessLive := !accessExp.IsZero() && accessExp.After(now)

	var coolUntil time.Time
	cooling := false
	if p.CooldownUntil > 0 {
		coolUntil = time.Unix(p.CooldownUntil, 0).UTC()
		cooling = coolUntil.After(now)
	}

	state := "standby"
	switch {
	case p.Disabled:
		state = "disabled"
	case reauthExp:
		state = "reauth_due"
	case cooling:
		state = "cooling"
	case reauthWarn:
		state = "warning"
	case active:
		state = "active"
	}

	return ProfileSummary{
		ID:              p.ID,
		Label:           p.Label,
		Note:            p.Note,
		Email:           p.Email,
		Subject:         p.Subject,
		DpopThumbprint:  p.DpopThumbprint,
		Active:          active,
		Disabled:        p.Disabled,
		SignedInAt:      signedIn,
		ReauthDueAt:     reauthDue,
		ReauthWarning:   reauthWarn,
		ReauthExpired:   reauthExp,
		AccessExpiresAt: accessExp,
		AccessTokenLive: accessLive,
		CooldownUntil:   coolUntil,
		CooldownReason:  p.CooldownReason,
		CoolingDown:     cooling,
		HealthState:     state,
	}
}

func (s *Store) uniqueProfileIDLocked(existing []Profile, fingerprint string) string {
	base := FormatProfileID(fingerprint)
	taken := make(map[string]struct{}, len(existing))
	for _, p := range existing {
		taken[p.ID] = struct{}{}
	}
	if _, used := taken[base]; !used {
		return base
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s-%d", base, n)
		if _, used := taken[candidate]; !used {
			return candidate
		}
	}
}

func (s *Store) loadProfilesLocked() ([]Profile, error) {
	if s.cfg.ProfilesDir == "" {
		return nil, nil
	}
	entries, err := os.ReadDir(s.cfg.ProfilesDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	profiles := make([]Profile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") || entry.Name() == "ledger.json" {
			continue
		}
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.cfg.ProfilesDir, entry.Name()))
		if err != nil {
			continue
		}
		var p Profile
		if json.Unmarshal(raw, &p) != nil || p.ID == "" {
			continue
		}
		if p.DpopThumbprint == "" {
			p.DpopThumbprint = p.Credential.Fingerprint()
		}
		profiles = append(profiles, p)
	}
	sort.Slice(profiles, func(i, j int) bool {
		if profiles[i].CreatedAt != profiles[j].CreatedAt {
			return profiles[i].CreatedAt < profiles[j].CreatedAt
		}
		return profiles[i].ID < profiles[j].ID
	})
	return profiles, nil
}

func (s *Store) writeProfileFileLocked(p Profile) error {
	if s.cfg.ProfilesDir == "" {
		return errors.New("profiles_dir is not configured")
	}
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return AtomicWritePrivate(filepath.Join(s.cfg.ProfilesDir, p.ID+".json"), raw)
}

func (s *Store) ledgerPathLocked() string {
	if s.cfg.ProfilesDir == "" {
		return ""
	}
	return filepath.Join(s.cfg.ProfilesDir, "ledger.json")
}

func (s *Store) loadLedgerLocked() Ledger {
	path := s.ledgerPathLocked()
	if path == "" {
		return Ledger{}
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Ledger{}
	}
	var l Ledger
	if json.Unmarshal(raw, &l) != nil {
		return Ledger{}
	}
	return l
}

func (s *Store) writeLedgerLocked(l Ledger) error {
	path := s.ledgerPathLocked()
	if path == "" {
		return nil
	}
	if len(l.Activations) > maxActivationHistory {
		l.Activations = l.Activations[len(l.Activations)-maxActivationHistory:]
	}
	raw, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return AtomicWritePrivate(path, raw)
}

func closeOpenActivation(l *Ledger, atMs int64) {
	for i := range l.Activations {
		if l.Activations[i].DeactivatedAt == 0 {
			if atMs < l.Activations[i].ActivatedAt {
				atMs = l.Activations[i].ActivatedAt
			}
			l.Activations[i].DeactivatedAt = atMs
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

func readAuthFileCredential(resolvedPath string) (OAuthCredential, bool, error) {
	raw, err := os.ReadFile(resolvedPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return OAuthCredential{}, false, nil
		}
		return OAuthCredential{}, false, err
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(raw)) == 0 {
		return OAuthCredential{}, false, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return OAuthCredential{}, false, err
	}
	entry, ok := doc[ProviderID]
	if !ok || len(bytes.TrimSpace(entry)) == 0 {
		return OAuthCredential{}, false, nil
	}
	var cred OAuthCredential
	if err := json.Unmarshal(entry, &cred); err != nil {
		return OAuthCredential{}, false, err
	}
	if err := cred.Validate(); err != nil {
		return OAuthCredential{}, false, err
	}
	return cred, true, nil
}

func writeAuthFileCredential(resolvedPath string, cred OAuthCredential) error {
	doc := make(map[string]json.RawMessage)
	if raw, err := os.ReadFile(resolvedPath); err == nil {
		raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
		if len(bytes.TrimSpace(raw)) > 0 {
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
	doc[ProviderID] = encoded
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return AtomicWritePrivate(resolvedPath, out)
}

func removeAuthFileCredential(resolvedPath string) error {
	raw, err := os.ReadFile(resolvedPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	delete(doc, ProviderID)
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return AtomicWritePrivate(resolvedPath, out)
}

func readSignedInTimestamp(path string) int64 {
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
	switch v := doc[ProviderID].(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	}
	return 0
}

func writeSignedInTimestamp(path string, unixSeconds int64) error {
	doc := make(map[string]any)
	if raw, err := os.ReadFile(path); err == nil {
		raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &doc); err != nil {
				return fmt.Errorf("parse existing signed-in.json: %w", err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	doc[ProviderID] = unixSeconds
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return AtomicWritePrivate(path, out)
}

func writeProviderModelsCatalog(path string, providerCatalog json.RawMessage) error {
	doc := make(map[string]json.RawMessage)
	if raw, err := os.ReadFile(path); err == nil {
		raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &doc); err != nil {
				return fmt.Errorf("parse existing models-store.json: %w", err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	doc[ProviderID] = providerCatalog
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	out = append(out, '\n')
	return AtomicWritePrivate(path, out)
}
