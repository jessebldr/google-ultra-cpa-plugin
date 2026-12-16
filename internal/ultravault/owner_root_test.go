//go:build unix

package ultravault

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Pi's user in a Docker install: the plugin runs as root, the mounted Pi directory belongs to this uid.
const piUID, piGID = 4242, 4243

func requireRoot(t *testing.T) {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("needs root: run the compiled test binary with sudo")
	}
}

func ownerOf(t *testing.T, path string) (int, int) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	st := info.Sys().(*syscall.Stat_t)
	return int(st.Uid), int(st.Gid)
}

func piOwnedDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "pi-accounts")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(dir, piUID, piGID); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writePiOwned(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(path, piUID, piGID); err != nil {
		t.Fatal(err)
	}
}

func TestNativePiSyncAsRootKeepsPiOwner(t *testing.T) {
	requireRoot(t)
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	piDir := piOwnedDir(t)
	authPath := filepath.Join(piDir, "auth.json")
	signedPath := filepath.Join(piDir, "signed-in.json")
	modelsPath := filepath.Join(piDir, "models-store.json")
	raw, _ := json.Marshal(map[string]any{"google-ai-ultra": fixtureCred("alpha", now.Add(time.Hour).UnixMilli(), "n1")})
	writePiOwned(t, authPath, raw)
	writePiOwned(t, signedPath, []byte(`{"google-ai-ultra":1797268800}`))

	sync, bridge := true, false
	vault := NewVault(ResolveConfig(Options{
		VaultDir:          filepath.Join(t.TempDir(), "vault"),
		PiAuthPath:        authPath,
		PiSignedInPath:    signedPath,
		PiModelsStorePath: modelsPath,
		EndpointBridge:    &bridge,
		SyncNativePi:      &sync,
		HomeDir:           t.TempDir(),
	}))
	if _, err := vault.Snapshot(now); err != nil {
		t.Fatal(err)
	}
	beta, err := vault.SaveLogin(SaveLoginInput{Label: "Beta", ActivateInPi: true, Credential: fixtureCred("beta", now.Add(time.Hour).UnixMilli(), "n2")}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vault.ActivateInPi(beta.ID, json.RawMessage(`{"models":[]}`), "test", now); err != nil {
		t.Fatal(err)
	}

	entries, err := os.ReadDir(piDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected only auth.json, signed-in.json and models-store.json, got %v", entries)
	}
	for _, path := range []string{authPath, signedPath, modelsPath} {
		if uid, gid := ownerOf(t, path); uid != piUID || gid != piGID {
			t.Errorf("%s is owned by %d:%d, want %d:%d", filepath.Base(path), uid, gid, piUID, piGID)
		}
	}
}

func TestAtomicWriteAsRootGivesNewEntriesTheDirectoryOwner(t *testing.T) {
	requireRoot(t)
	piDir := piOwnedDir(t)
	nested := filepath.Join(piDir, "agent", "auth.json")
	if err := WithFileLock(nested, time.Second, func(resolved string) error {
		if uid, _ := ownerOf(t, resolved+".lock"); uid != piUID {
			t.Errorf("lock is owned by uid %d, want %d", uid, piUID)
		}
		return AtomicWritePrivate(resolved, []byte("{}"))
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Dir(nested), nested} {
		if uid, gid := ownerOf(t, path); uid != piUID || gid != piGID {
			t.Errorf("%s is owned by %d:%d, want %d:%d", path, uid, gid, piUID, piGID)
		}
	}
}

func TestAtomicWriteKeepsWorkingFileWhenOwnerCannotBeKept(t *testing.T) {
	requireRoot(t)
	path := filepath.Join(piOwnedDir(t), "auth.json")
	writePiOwned(t, path, []byte("working"))
	chownFile = func(*os.File, int, int) error { return syscall.EPERM }
	defer func() { chownFile = (*os.File).Chown }()

	if err := AtomicWritePrivate(path, []byte("replacement")); !errors.Is(err, syscall.EPERM) {
		t.Fatalf("expected EPERM, got %v", err)
	}
	if got, _ := os.ReadFile(path); string(got) != "working" {
		t.Fatalf("working file was replaced: %q", got)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Fatalf("temp file left behind: %v", entries)
	}
}

func TestNativePiRollbackAsRootKeepsPiOwner(t *testing.T) {
	requireRoot(t)
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	piDir := piOwnedDir(t)
	authPath := filepath.Join(piDir, "auth.json")
	signedPath := filepath.Join(piDir, "signed-in.json")
	modelsPath := filepath.Join(piDir, "models-store.json")
	raw, _ := json.Marshal(map[string]any{"google-ai-ultra": fixtureCred("alpha", now.Add(time.Hour).UnixMilli(), "n1")})
	writePiOwned(t, authPath, raw)
	writePiOwned(t, signedPath, []byte(`{"google-ai-ultra":1797268800}`))
	writePiOwned(t, modelsPath, []byte("not json"))

	sync, bridge := true, false
	vault := NewVault(ResolveConfig(Options{
		VaultDir:          filepath.Join(t.TempDir(), "vault"),
		PiAuthPath:        authPath,
		PiSignedInPath:    signedPath,
		PiModelsStorePath: modelsPath,
		EndpointBridge:    &bridge,
		SyncNativePi:      &sync,
		HomeDir:           t.TempDir(),
	}))
	if _, err := vault.Snapshot(now); err != nil {
		t.Fatal(err)
	}
	beta, err := vault.SaveLogin(SaveLoginInput{Label: "Beta", Credential: fixtureCred("beta", now.Add(time.Hour).UnixMilli(), "n2")}, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := vault.ActivateInPi(beta.ID, json.RawMessage(`{"models":[]}`), "test", now); err == nil {
		t.Fatal("expected the unreadable models-store.json to fail the switch")
	}
	if got, _ := os.ReadFile(authPath); string(got) != string(raw) {
		t.Fatalf("auth.json was not rolled back: %s", got)
	}
	for _, path := range []string{authPath, signedPath, modelsPath} {
		if uid, gid := ownerOf(t, path); uid != piUID || gid != piGID {
			t.Errorf("%s is owned by %d:%d after rollback, want %d:%d", filepath.Base(path), uid, gid, piUID, piGID)
		}
	}
}
