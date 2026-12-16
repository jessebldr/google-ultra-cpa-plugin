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

func TestVaultGenerationCASModeToggleSymlinkExternalPiPreserveAndSecretFreeProjection(t *testing.T) {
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

	// Verify explicit sync_native_pi: false in Mode A is honored and does NOT adopt or write native Pi auth.json!
	bridgeOff := false
	syncOff := false
	noSyncVault := NewVault(ResolveConfig(Options{
		VaultDir:       filepath.Join(root, "nosync-vault"),
		PiAuthPath:     piAuthPath,
		EndpointBridge: &bridgeOff,
		SyncNativePi:   &syncOff,
		HomeDir:        root,
	}))
	snapNoSync, err := noSyncVault.Snapshot(now)
	if err != nil || snapNoSync.SyncNativePi || len(snapNoSync.Accounts) != 0 {
		t.Fatalf("expected explicit sync_native_pi=false respected in Mode A, got %+v err=%v", snapNoSync, err)
	}

	// Verify default VaultDir never depends on HostAuthDir!
	cfgA := ResolveConfig(Options{HomeDir: root})
	cfgB := ResolveConfig(Options{HomeDir: root, HostAuthDir: filepath.Join(root, "cpa", "auths")})
	if cfgA.VaultDir != cfgB.VaultDir {
		t.Fatalf("VaultDir must not shift when HostAuthDir becomes known: %q vs %q", cfgA.VaultDir, cfgB.VaultDir)
	}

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
	planA, err := vault.PlanProjections(now)
	if err != nil || planA.BridgeEnabled || len(planA.ActiveDocs) != 0 || len(planA.SuppressFiles) != 0 {
		t.Fatalf("expected 0 CPA projections in fresh Mode A, got %+v", planA)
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
	if committed, err := vault.CommitRefreshCAS(accA.ID, 1, fixtureCred("alpha-v1", now.Add(2*time.Hour).UnixMilli(), "stale"), now.Add(time.Second)); err != nil || committed {
		t.Fatalf("expected stale generation=1 refresh rejected, committed=%v err=%v", committed, err)
	}
	if committed2, err := vault.CommitRefreshCAS(accA.ID, 2, fixtureCred("alpha-v2", now.Add(90*time.Minute).UnixMilli(), "n-v2-rot"), now.Add(2*time.Second)); err != nil || !committed2 {
		t.Fatalf("expected generation=2 refresh committed, committed=%v err=%v", committed2, err)
	}

	// 3. Switch to Mode B -> Mode A -> Mode B: ProjectionEpoch increments & secret-free docs emit cleanly!
	bridgeOn := true
	if _, err := vault.SetRuntimeToggles(&bridgeOn, nil, now.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	planB1, err := vault.PlanProjections(now.Add(3 * time.Second))
	if err != nil || !planB1.BridgeEnabled || len(planB1.ActiveDocs) != 1 {
		t.Fatalf("expected 1 CPA projection in Mode B, got %+v", planB1)
	}
	rawProj, _ := json.Marshal(planB1.ActiveDocs[0])
	if strings.Contains(string(rawProj), "d-alpha") || strings.Contains(string(rawProj), "ref-alpha") {
		t.Fatalf("CPA projection leaked private key or refresh token: %s", string(rawProj))
	}
	vault.RecordProjectedFiles([]string{ProjectionFileName(accA.ID)})

	if _, err := vault.SetRuntimeToggles(&bridgeOff, nil, now.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	planA2, err := vault.PlanProjections(now.Add(4 * time.Second))
	if err != nil || planA2.BridgeEnabled || len(planA2.SuppressFiles) != 1 {
		t.Fatalf("expected 1 SuppressFile on B -> A transition, got %+v", planA2)
	}

	if _, err := vault.SetRuntimeToggles(&bridgeOn, nil, now.Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	planB2, err := vault.PlanProjections(now.Add(5 * time.Second))
	if err != nil || planB2.ProjectionEpoch <= planB1.ProjectionEpoch {
		t.Fatalf("expected strictly higher ProjectionEpoch after B->A->B (%d -> %d)", planB1.ProjectionEpoch, planB2.ProjectionEpoch)
	}

	// 4. External native Pi switch to Charlie: deleting Alpha with removeActiveFromPi=true MUST NOT delete Charlie!
	charlieCred := fixtureCred("charlie-ext", now.Add(time.Hour).UnixMilli(), "nc")
	_ = writePiAuthCredential(sharedAuth, charlieCred)
	// Switch vault to SyncNativePiExplicit=false (simulating Mode B where reconcileLocked didn't pre-adopt Charlie)
	vault.Reconfigure(ResolveConfig(Options{
		VaultDir:          filepath.Join(root, "vault"),
		PiAuthPath:        piAuthPath,
		PiSignedInPath:    signedIn,
		PiModelsStorePath: filepath.Join(sharedDir, "models-store.json"),
		EndpointBridge:    &bridgeOn,
		HomeDir:           root,
	}))
	if err := vault.Delete(accA.ID, true, now.Add(6*time.Second)); err != nil {
		t.Fatalf("Delete Alpha: %v", err)
	}
	preserved, ok, err := readPiAuthCredential(sharedAuth)
	if err != nil || !ok || preserved.Thumbprint() != charlieCred.Thumbprint() {
		t.Fatalf("expected external Charlie credential in Pi auth.json preserved, got ok=%v thumb=%s err=%v", ok, preserved.Thumbprint(), err)
	}
}
