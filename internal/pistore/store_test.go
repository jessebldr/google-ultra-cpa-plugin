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
