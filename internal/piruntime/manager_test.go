package piruntime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFakePiPackage(t *testing.T, root string, broken bool) string {
	t.Helper()
	pkgDir := filepath.Join(root, "node_modules", "@earendil-works", "pi-coding-agent")
	if err := os.MkdirAll(filepath.Join(pkgDir, "dist", "core"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(pkgDir, "package.json"), []byte(`{"name":"@earendil-works/pi-coding-agent","version":"1.10.0","type":"module"}`), 0o644)

	modelsJS := `[{ id: "gemini-4-hydrogen", name: "Gemini 4 Hydrogen", contextWindow: 1048576, maxTokens: 65536, input: ["text","image"], thinkingLevelMap: { low: "low", medium: "medium", high: "high", xhigh: "xhigh" } }]`
	if broken {
		modelsJS = `[]`
	}
	indexJS := `export const VERSION = "1.10.0";
export class ModelRuntime {
  static async create() { return new ModelRuntime(); }
  getModels(provider) { return provider === "google-ai-ultra" ? ` + modelsJS + ` : []; }
}
`
	_ = os.WriteFile(filepath.Join(pkgDir, "dist", "index.js"), []byte(indexJS), 0o644)
	_ = os.WriteFile(filepath.Join(pkgDir, "dist", "core", "auth-storage.js"), []byte(`export class AuthStorage { static inMemory() { return {}; } static fromStorage(s) { return s; } }`), 0o644)
	_ = os.WriteFile(filepath.Join(pkgDir, "dist", "core", "http-dispatcher.js"), []byte(`export function configureHttpDispatcher() {}`), 0o644)
	_ = os.WriteFile(filepath.Join(pkgDir, "dist", "core", "client-identity.js"), []byte(`export function getClientIdentity() { return { userAgent: "detailed", version: "1.10.0" }; }`), 0o644)
	return pkgDir
}

func TestDetectBunBinaryInstallPromotionAndRollback(t *testing.T) {
	nodeBin, _, ok := findNodeBinary("", "")
	if nodeBin == "" || !ok {
		t.Skip("Node >= 22.19 not installed in test environment")
	}

	home := t.TempDir()
	runtimeRoot := filepath.Join(home, "runtime")
	// Isolate PATH so CI environments with a globally installed `pi` shim do not mask BunBinaryOnly detection.
	t.Setenv("PATH", "")
	t.Setenv("ROOM_SEATS", filepath.Join(home, "no-seats"))

	// 1. Simulate a standalone ELF/PE binary without JS modules -> BunBinaryOnly = true.
	fakeCompiled := filepath.Join(home, "fake-compiled-pi")
	_ = os.WriteFile(fakeCompiled, []byte("\x7fELFcompiled-binary"), 0o755)

	mgr := NewManager(Options{
		RuntimeRoot: runtimeRoot,
		PiBinary:    fakeCompiled,
		NodeBinary:  nodeBin,
		HomeDir:     home,
	})
	st0 := mgr.Detect(context.Background())
	if st0.Ready || !st0.BunBinaryOnly {
		t.Fatalf("expected BunBinaryOnly=true and Ready=false before install, got %+v", st0)
	}

	// 2. 1-click Install promotes verified staging -> current!
	mgr.NpmRunner = func(_ context.Context, _, workDir, pkgSpec string, _ []string) error {
		if !strings.HasPrefix(pkgSpec, PackageName+"@") {
			t.Fatalf("unexpected pkgSpec: %s", pkgSpec)
		}
		writeFakePiPackage(t, workDir, false)
		return nil
	}
	st1, err := mgr.Install(context.Background(), "1.10.0")
	if err != nil {
		t.Fatalf("Install valid: %v", err)
	}
	if !st1.Ready || st1.Source != "managed" || st1.PiVersion != "1.10.0" || len(st1.Models) != 1 {
		t.Fatalf("unexpected installed status: %+v", st1)
	}

	// 3. Failed upgrade rolls back and leaves the working current installation intact!
	mgr.NpmRunner = func(_ context.Context, _, workDir, _ string, _ []string) error {
		writeFakePiPackage(t, workDir, true) // 0 models -> probe failure
		return nil
	}
	if _, err := mgr.Install(context.Background(), "1.10.0"); err == nil {
		t.Fatalf("expected broken staging install to fail probe")
	}
	stAfterRollback := mgr.Detect(context.Background())
	if !stAfterRollback.Ready || stAfterRollback.PiVersion != "1.10.0" {
		t.Fatalf("expected existing current runtime preserved after failed install, got %+v", stAfterRollback)
	}
}

func TestSortPathsBySemverDesc(t *testing.T) {
	paths := []string{
		"/opt/slp-pi/1.5.2/node_modules/@earendil-works/pi-coding-agent",
		"/opt/slp-pi/1.10.0/node_modules/@earendil-works/pi-coding-agent",
		"/opt/slp-pi/1.9.1/node_modules/@earendil-works/pi-coding-agent",
	}
	sortPathsBySemverDesc(paths)
	if !strings.Contains(paths[0], "/1.10.0/") || !strings.Contains(paths[1], "/1.9.1/") {
		t.Fatalf("expected 1.10.0 before 1.9.1, got %v", paths)
	}
}

func TestPostPromotionFailureRollsBackEvenWhenFallbackRuntimeExists(t *testing.T) {
	nodeBin, _, ok := findNodeBinary("", "")
	if nodeBin == "" || !ok {
		t.Skip("Node >= 22.19 not installed in test environment")
	}
	h := t.TempDir()
	rt := filepath.Join(h, "rt")
	oldPkg := writeFakePiPackage(t, filepath.Join(rt, "current"), false)
	_ = os.WriteFile(filepath.Join(oldPkg, "sentinel"), []byte("old"), 0o600)

	fallbackPkg := writeFakePiPackage(t, filepath.Join(h, "fallback"), false)
	fallbackBin := filepath.Join(fallbackPkg, "dist", "cli.js")
	_ = os.WriteFile(fallbackBin, []byte("#!/usr/bin/env node\n"), 0o755)

	mgr := NewManager(Options{RuntimeRoot: rt, PiBinary: fallbackBin, NodeBinary: nodeBin, HomeDir: h})
	mgr.NpmRunner = func(_ context.Context, _, dir, _ string, _ []string) error {
		stage := writeFakePiPackage(t, dir, false)
		index := filepath.Join(stage, "dist", "index.js")
		src, _ := os.ReadFile(index)
		return os.WriteFile(index, []byte("if(import.meta.url.includes('/current/')) throw Error('broken after rename');\n"+string(src)), 0o644)
	}

	if _, err := mgr.Install(context.Background(), "1.10.0"); err == nil {
		t.Fatal("expected Install to fail when promoted runtime fails post-promotion probe")
	}
	if _, err := os.Stat(filepath.Join(oldPkg, "sentinel")); err != nil {
		t.Fatalf("expected previous managed runtime restored after post-promotion probe failure: %v", err)
	}
}
