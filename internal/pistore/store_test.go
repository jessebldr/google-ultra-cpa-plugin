package pistore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func fixtureCredential(seed string, expiresMs int64, nonce string) OAuthCredential {
	return OAuthCredential{
		Type:    "oauth",
		Access:  "test-access-" + seed,
		Refresh: "test-refresh-" + seed,
		Expires: expiresMs,
		DpopKey: DpopJWK{
			Kty: "EC",
			Crv: "P-256",
			X:   "pub-x-" + seed,
			Y:   "pub-y-" + seed,
			D:   "priv-d-" + seed,
		},
		DpopNonce: nonce,
	}
}

func TestStoreAdoptSwitchSymlinkAndHarvest(t *testing.T) {
	root := t.TempDir()
	sharedDir := filepath.Join(root, "pi-accounts")
	if err := os.MkdirAll(sharedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sharedAuth := filepath.Join(sharedDir, "auth.json")
	signedInPath := filepath.Join(sharedDir, "signed-in.json")

	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	credA := fixtureCredential("alpha", now.Add(30*time.Minute).UnixMilli(), "nonce-a1")

	initialAuth := map[string]any{
		"openai-codex":    map[string]any{"type": "oauth", "access": "codex-a", "refresh": "codex-r", "expires": now.Add(time.Hour).UnixMilli()},
		"google-ai-ultra": credA,
	}
	rawInitial, _ := json.MarshalIndent(initialAuth, "", "  ")
	if err := os.WriteFile(sharedAuth, rawInitial, 0o600); err != nil {
		t.Fatal(err)
	}
	signedInA := now.Add(-48 * time.Hour).Unix()
	rawSigned, _ := json.Marshal(map[string]int64{"google-ai-ultra": signedInA, "openai-codex": 1700000000})
	if err := os.WriteFile(signedInPath, rawSigned, 0o600); err != nil {
		t.Fatal(err)
	}

	activePath := sharedAuth
	if runtime.GOOS != "windows" {
		seatDir := filepath.Join(root, "pi_lead")
		if err := os.MkdirAll(seatDir, 0o700); err != nil {
			t.Fatal(err)
		}
		seatLink := filepath.Join(seatDir, "auth.json")
		if err := os.Symlink(sharedAuth, seatLink); err != nil {
			t.Fatal(err)
		}
		activePath = seatLink
	}

	cfg := ResolveConfig(Options{
		ActiveAuthPath:  activePath,
		ProfilesDir:     filepath.Join(sharedDir, "ultra-profiles"),
		SignedInPath:    signedInPath,
		ModelsStorePath: filepath.Join(sharedDir, "models-store.json"),
		HomeDir:         root,
	})
	store := NewStore(cfg)

	snap, err := store.Snapshot(now)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap.Accounts) != 1 {
		t.Fatalf("expected 1 adopted account, got %d", len(snap.Accounts))
	}
	accA := snap.Accounts[0]
	if !accA.Active || accA.SignedInAt.Unix() != signedInA {
		t.Fatalf("unexpected adopted account state: %+v", accA)
	}

	// Simulate Pi refreshing Account A directly in sharedAuth before switching to Account B.
	refreshedA := fixtureCredential("alpha", now.Add(55*time.Minute).UnixMilli(), "nonce-a2-refreshed")
	updatedAuth := map[string]any{
		"openai-codex":    map[string]any{"type": "oauth", "access": "codex-a", "refresh": "codex-r", "expires": now.Add(time.Hour).UnixMilli()},
		"google-ai-ultra": refreshedA,
	}
	rawUpdated, _ := json.Marshal(updatedAuth)
	if err := os.WriteFile(sharedAuth, rawUpdated, 0o600); err != nil {
		t.Fatal(err)
	}

	// Save Account B and activate it immediately.
	tSwitch := now.Add(10 * time.Minute)
	credB := fixtureCredential("bravo", tSwitch.Add(time.Hour).UnixMilli(), "nonce-b1")
	accB, err := store.SaveLogin(SaveLoginInput{
		Label:         "Studio Ultra",
		Note:          "Secondary pool",
		Activate:      true,
		Credential:    credB,
		ModelsCatalog: json.RawMessage(`{"models":[{"id":"gemini-4-carbon"}]}`),
	}, tSwitch)
	if err != nil {
		t.Fatalf("SaveLogin B: %v", err)
	}
	if !accB.Active || accB.Label != "Studio Ultra" {
		t.Fatalf("expected Account B active, got %+v", accB)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Lstat(activePath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected %s to remain a symlink after switch", activePath)
		}
	}

	// Verify openai-codex survived in auth.json and signed-in.json updated to Account B's sign-in time.
	var afterSwitch map[string]json.RawMessage
	rawAfter, err := os.ReadFile(sharedAuth)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawAfter, &afterSwitch); err != nil {
		t.Fatal(err)
	}
	if _, ok := afterSwitch["openai-codex"]; !ok {
		t.Fatalf("expected openai-codex provider entry to survive switch")
	}
	if gotSigned := readSignedInTimestamp(signedInPath); gotSigned != tSwitch.Unix() {
		t.Fatalf("expected signed-in.json timestamp %d, got %d", tSwitch.Unix(), gotSigned)
	}

	// Switch back to Account A and confirm Pi's refreshed nonce-a2-refreshed was harvested and restored.
	tBack := tSwitch.Add(10 * time.Minute)
	if _, err := store.Activate(accA.ID, "manual", tBack); err != nil {
		t.Fatalf("Activate A: %v", err)
	}
	restoredCred, ok, err := readAuthFileCredential(sharedAuth)
	if err != nil || !ok {
		t.Fatalf("readAuthFileCredential: ok=%v err=%v", ok, err)
	}
	if restoredCred.DpopNonce != "nonce-a2-refreshed" {
		t.Fatalf("expected harvested DPoP nonce %q, got %q", "nonce-a2-refreshed", restoredCred.DpopNonce)
	}
	if gotSigned := readSignedInTimestamp(signedInPath); gotSigned != signedInA {
		t.Fatalf("expected signed-in.json restored to %d, got %d", signedInA, gotSigned)
	}

	// Verify activation timeline attribution across A -> B -> A.
	snap2, err := store.Snapshot(tBack)
	if err != nil {
		t.Fatal(err)
	}
	if got := AccountAt(snap2.Activations, snap2.Accounts, now.UnixMilli()); got != accA.ID {
		t.Fatalf("at t=now expected %s, got %s", accA.ID, got)
	}
	if got := AccountAt(snap2.Activations, snap2.Accounts, tSwitch.Add(2*time.Minute).UnixMilli()); got != accB.ID {
		t.Fatalf("at t=tSwitch+2m expected %s, got %s", accB.ID, got)
	}
	if got := AccountAt(snap2.Activations, snap2.Accounts, tBack.Add(time.Minute).UnixMilli()); got != accA.ID {
		t.Fatalf("at t=tBack+1m expected %s, got %s", accA.ID, got)
	}
}

func TestEvaluateAutoRotatePicksHighestRemainingQuota(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	auto := true
	store := NewStore(ResolveConfig(Options{
		ActiveAuthPath: filepath.Join(root, "auth.json"),
		ProfilesDir:    filepath.Join(root, "profiles"),
		SignedInPath:   filepath.Join(root, "signed-in.json"),
		AutoRotate:     &auto,
		HomeDir:        root,
	}))

	a, err := store.SaveLogin(SaveLoginInput{
		Label:      "Account A",
		Activate:   true,
		Credential: fixtureCredential("a", now.Add(time.Hour).UnixMilli(), ""),
	}, now.Add(-24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.SaveLogin(SaveLoginInput{
		Label:      "Account B (35% left)",
		Activate:   false,
		Credential: fixtureCredential("b", now.Add(time.Hour).UnixMilli(), ""),
	}, now.Add(-12*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	c, err := store.SaveLogin(SaveLoginInput{
		Label:      "Account C (91% left)",
		Activate:   false,
		Credential: fixtureCredential("c", now.Add(time.Hour).UnixMilli(), ""),
	}, now.Add(-6*time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	signals := map[string]AccountRotationSignal{
		a.ID: {HasUpstreamQuota: true, RemainingPercentage: 0, QuotaResetAt: now.Add(15 * 24 * time.Hour)},
		b.ID: {HasUpstreamQuota: true, RemainingPercentage: 35},
		c.ID: {HasUpstreamQuota: true, RemainingPercentage: 91},
	}

	chosen, reason, err := store.EvaluateAutoRotate(signals, now)
	if err != nil {
		t.Fatalf("EvaluateAutoRotate: %v", err)
	}
	if chosen != c.ID || reason != "quota_exhausted" {
		t.Fatalf("expected rotation to %s (quota_exhausted), got chosen=%s reason=%s", c.ID, chosen, reason)
	}

	snap, err := store.Snapshot(now)
	if err != nil {
		t.Fatal(err)
	}
	if snap.ActiveAccountID != c.ID {
		t.Fatalf("expected active account %s, got %s", c.ID, snap.ActiveAccountID)
	}
	for _, acc := range snap.Accounts {
		if acc.ID == a.ID && !acc.CoolingDown {
			t.Fatalf("expected exhausted account A to be marked cooling down")
		}
	}
}

func TestStaleQuotaRefreshSameExpiryNonceLockContentionBOMAndRecoveredAllowance(t *testing.T) {
	root := t.TempDir()
	now := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	authPath := filepath.Join(root, "auth.json")
	signedInPath := filepath.Join(root, "signed-in.json")

	// Seed signed-in.json with a UTF-8 BOM and another provider key.
	bomSignedIn := append([]byte("\xef\xbb\xbf"), []byte(`{"openai-codex":1700000000}`)...)
	if err := os.WriteFile(signedInPath, bomSignedIn, 0o600); err != nil {
		t.Fatal(err)
	}

	auto := true
	store := NewStore(ResolveConfig(Options{
		ActiveAuthPath: authPath,
		ProfilesDir:    filepath.Join(root, "profiles"),
		SignedInPath:   signedInPath,
		AutoRotate:     &auto,
		HomeDir:        root,
	}))

	oldCred := fixtureCredential("grant-v1", now.Add(10*time.Minute).UnixMilli(), "nonce-1")
	accA, err := store.SaveLogin(SaveLoginInput{
		Label:      "Alpha",
		Activate:   true,
		Credential: oldCred,
	}, now.Add(-5*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}

	// Verify UTF-8 BOM signed-in.json preserved openai-codex instead of dropping it.
	rawSignedAfter, err := os.ReadFile(signedInPath)
	if err != nil {
		t.Fatal(err)
	}
	var signedMap map[string]int64
	if err := json.Unmarshal(rawSignedAfter, &signedMap); err != nil {
		t.Fatalf("unmarshal signed-in.json: %v", err)
	}
	if signedMap["openai-codex"] != 1700000000 {
		t.Fatalf("expected UTF-8 BOM signed-in.json to preserve openai-codex, got %+v", signedMap)
	}

	// 1. Stale refresh arriving after a fresh re-authentication must not overwrite the new grant.
	origThumb := accA.DpopThumbprint
	freshCred := fixtureCredential("grant-v2", now.Add(time.Hour).UnixMilli(), "nonce-v2")
	reauthedA, err := store.SaveLogin(SaveLoginInput{
		TargetAccountID: accA.ID,
		Label:           "Alpha",
		Activate:        true,
		Credential:      freshCred,
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	staleRefreshed := oldCred
	staleRefreshed.Access = "stale-refreshed-access"
	staleRefreshed.Expires = now.Add(2 * time.Hour).UnixMilli()
	if err := store.UpdateRefreshedCredential(accA.ID, origThumb, staleRefreshed, now.Add(time.Second)); err != nil {
		t.Fatalf("UpdateRefreshedCredential stale: %v", err)
	}
	gotProf, _, err := store.GetProfile(accA.ID, now.Add(2*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if gotProf.DpopThumbprint != reauthedA.DpopThumbprint || gotProf.Credential.Access != freshCred.Access {
		t.Fatalf("stale refresh overwrote new sign-in: got thumb=%s access=%s", gotProf.DpopThumbprint, gotProf.Credential.Access)
	}

	// 2. Same-millisecond dpopNonce update written by Pi right before Activate(B) must be harvested.
	accB, err := store.SaveLogin(SaveLoginInput{
		Label:      "Bravo",
		Activate:   false,
		Credential: fixtureCredential("bravo-v1", now.Add(time.Hour).UnixMilli(), "nonce-b1"),
	}, now.Add(-3*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	sameExpUpdatedNonce := freshCred
	sameExpUpdatedNonce.DpopNonce = "nonce-v2-just-updated"
	if err := writeAuthFileCredential(authPath, sameExpUpdatedNonce); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Activate(accB.ID, "manual", now.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	// Verify Bravo kept its own 3-day-old SignedInAt rather than inheriting Alpha's newer timestamp.
	snapAfterB, err := store.Snapshot(now.Add(6 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range snapAfterB.Accounts {
		if s.ID == accB.ID && s.SignedInAt.Unix() != now.Add(-3*24*time.Hour).Unix() {
			t.Fatalf("Bravo SignedInAt drifted to %d", s.SignedInAt.Unix())
		}
	}
	if _, err := store.Activate(accA.ID, "manual", now.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
	liveAfterBack, ok, err := readAuthFileCredential(authPath)
	if err != nil || !ok || liveAfterBack.DpopNonce != "nonce-v2-just-updated" {
		t.Fatalf("expected same-expiry dpopNonce preserved across A->B->A, got %q", liveAfterBack.DpopNonce)
	}

	// 3. Historical allowance 429 with past reset and live 85% upstream quota must NOT rotate.
	rotatedTo, reason, err := store.EvaluateAutoRotate(map[string]AccountRotationSignal{
		accA.ID: {
			HasUpstreamQuota:    true,
			RemainingPercentage: 85,
			ObservedAllowanceAt: now.Add(-2 * time.Hour),
			AllowanceResetAt:    now.Add(-30 * time.Minute),
		},
		accB.ID: {
			HasUpstreamQuota:    true,
			RemainingPercentage: 95,
		},
	}, now.Add(15*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if rotatedTo != "" || reason != "" {
		t.Fatalf("expected recovered account not to rotate, got rotatedTo=%q reason=%q", rotatedTo, reason)
	}

	// 4. Fresh lock contention must NOT record a false sign-out.
	lockDir := authPath + ".lock"
	if err := os.Mkdir(lockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	origTimeout := defaultLockTimeout
	setLockTimeoutForTest(40 * time.Millisecond)
	snapLocked, err := store.Snapshot(now.Add(20 * time.Second))
	setLockTimeoutForTest(origTimeout)
	_ = os.Remove(lockDir)
	if err != nil {
		t.Fatalf("Snapshot under lock contention: %v", err)
	}
	if snapLocked.ActiveAccountID != accA.ID {
		t.Fatalf("lock contention caused false sign-out: ActiveAccountID=%q, want %q", snapLocked.ActiveAccountID, accA.ID)
	}
}
