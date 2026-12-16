package ultravault

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func fixtureCred(seed string, expMs int64, nonce string) PiCredential {
	return PiCredential{
		Type:    "oauth",
		Access:  "acc-" + seed,
		Refresh: "ref-" + seed,
		Expires: expMs,
		DpopKey: DpopJWK{
			Kty: "EC",
			Crv: "P-256",
			X:   "x-" + seed,
			Y:   "y-" + seed,
			D:   "d-" + seed,
		},
		DpopNonce: nonce,
	}
}

func TestVaultGenerationCASModeToggleSymlinkAndSecretFreeProjection(t *testing.T) {
	root := t.TempDir()
	sharedDir := filepath.Join(root, "pi-accounts")
	if err := os.MkdirAll(sharedDir, 0o700); err != nil {
		t.Fatal(err)
	}
	sharedAuth := filepath.Join(sharedDir, "auth.json")
	signedIn := filepath.Join(sharedDir, "signed-in.json")

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	signedA := now.Add(-48 * time.Hour).Unix()

	initAuth := map[string]any{
		"openai-codex":    map[string]any{"type": "oauth", "access": "c1", "refresh": "r1", "expires": now.Add(time.Hour).UnixMilli()},
		"google-ai-ultra": fixtureCred("alpha-v1", now.Add(30*time.Minute).UnixMilli(), "n1"),
	}
	rawInit, _ := json.Marshal(initAuth)
	_ = os.WriteFile(sharedAuth, rawInit, 0o600)
	_ = os.WriteFile(signedIn, append([]byte("\xef\xbb\xbf"), []byte(`{"google-ai-ultra":1797268800,"openai-codex":1700000000}`)...), 0o600)
	_ = writePiSignedInTimestamp(signedIn, signedA)

	piAuthPath := sharedAuth
	if runtime.GOOS != "windows" {
		seatDir := filepath.Join(root, "pi_lead")
		_ = os.MkdirAll(seatDir, 0o700)
		piAuthPath = filepath.Join(seatDir, "auth.json")
		if err := os.Symlink(sharedAuth, piAuthPath); err != nil {
			t.Fatal(err)
		}
	}

	bridgeOff := false
	syncOn := true
	vault := NewVault(ResolveConfig(Options{
		VaultDir:          filepath.Join(root, "vault"),
		PiAuthPath:        piAuthPath,
		PiSignedInPath:    signedIn,
		PiModelsStorePath: filepath.Join(sharedDir, "models-store.json"),
		EndpointBridge:    &bridgeOff,
		SyncNativePi:      &syncOn,
		HomeDir:           root,
	}))

	// 1. Mode A adopts existing Pi auth.json and emits ZERO CPA projections.
	snap1, err := vault.Snapshot(now)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(snap1.Accounts) != 1 || snap1.EndpointBridge {
		t.Fatalf("expected 1 adopted account in Mode A, got %+v", snap1)
	}
	accA := snap1.Accounts[0]
	projsA, bridgeA, err := vault.BuildProjections(now)
	if err != nil || bridgeA || len(projsA) != 0 {
		t.Fatalf("expected 0 CPA projections in Mode A, got bridge=%v len=%d", bridgeA, len(projsA))
	}

	// 2. GrantGeneration CAS prevents an in-flight refresh of gen=1 from overwriting a fresh re-login (gen=2).
	reauthedA, err := vault.SaveLogin(SaveLoginInput{
		TargetAccountID: accA.ID,
		Label:           "Alpha",
		ActivateInPi:    true,
		Credential:      fixtureCred("alpha-v2", now.Add(time.Hour).UnixMilli(), "n-v2"),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if reauthedA.ID != accA.ID || reauthedA.GrantGeneration != 2 {
		t.Fatalf("expected stable account ID with generation=2, got %+v", reauthedA)
	}

	staleRefresh := fixtureCred("alpha-v1", now.Add(2*time.Hour).UnixMilli(), "stale")
	committed, err := vault.CommitRefreshCAS(accA.ID, 1, staleRefresh, now.Add(time.Second))
	if err != nil || committed {
		t.Fatalf("expected stale generation=1 refresh rejected, committed=%v err=%v", committed, err)
	}

	validRefresh := fixtureCred("alpha-v2", now.Add(90*time.Minute).UnixMilli(), "n-v2-rotated")
	committed2, err := vault.CommitRefreshCAS(accA.ID, 2, validRefresh, now.Add(2*time.Second))
	if err != nil || !committed2 {
		t.Fatalf("expected generation=2 refresh committed, committed=%v err=%v", committed2, err)
	}

	// 3. Switch to Mode B (endpoint_bridge: true): projections materialize WITHOUT leaking DPoP private key or refresh token!
	bridgeOn := true
	if _, err := vault.SetRuntimeToggles(&bridgeOn, nil, now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	projsB, bridgeB, err := vault.BuildProjections(now.Add(3 * time.Second))
	if err != nil || !bridgeB || len(projsB) != 1 {
		t.Fatalf("expected 1 CPA projection in Mode B, got bridge=%v len=%d", bridgeB, len(projsB))
	}
	rawProj, _ := json.Marshal(projsB[0])
	if strings.Contains(string(rawProj), "d-alpha") || strings.Contains(string(rawProj), "ref-alpha") {
		t.Fatalf("CPA projection leaked private key or refresh token: %s", string(rawProj))
	}

	// 4. Add Account B (signed in 3d ago), switch native Pi A -> B -> A, confirm original timestamps & symlink survive.
	accB, err := vault.SaveLogin(SaveLoginInput{
		Label:        "Bravo",
		ActivateInPi: false,
		Credential:   fixtureCred("bravo-v1", now.Add(time.Hour).UnixMilli(), "nb1"),
	}, now.Add(-72*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vault.ActivateInPi(accB.ID, nil, "manual", now.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if gotTS := readPiSignedInTimestamp(signedIn); gotTS != now.Add(-72*time.Hour).Unix() {
		t.Fatalf("expected Bravo original sign-in time restored in signed-in.json, got %d", gotTS)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Lstat(piAuthPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected symlink preserved on %s", piAuthPath)
		}
	}
}
