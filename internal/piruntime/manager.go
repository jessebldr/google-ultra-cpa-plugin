package piruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	PackageName            = "@earendil-works/pi-coding-agent"
	DefaultTestedPiVersion = "1.10.0"
	minNodeMajor           = 22
	minNodeMinor           = 19
)

// CatalogModel describes one Google AI Ultra model discovered from the official Pi runtime.
type CatalogModel struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	ContextWindow  int64    `json:"context_window"`
	MaxTokens      int64    `json:"max_tokens"`
	Input          []string `json:"input"`
	ThinkingLevels []string `json:"thinking_levels"`
}

// Status reports the detected Node.js + @earendil-works/pi-coding-agent runtime health.
type Status struct {
	Ready         bool           `json:"ready"`
	Source        string         `json:"source,omitempty"`
	PackageDir    string         `json:"package_dir,omitempty"`
	PiVersion     string         `json:"pi_version,omitempty"`
	Revision      int64          `json:"revision,omitempty"`
	NodePath      string         `json:"node_path,omitempty"`
	NodeVersion   string         `json:"node_version,omitempty"`
	NodeSupported bool           `json:"node_supported"`
	NpmPath       string         `json:"npm_path,omitempty"`
	BunBinaryOnly bool           `json:"bun_binary_only,omitempty"`
	Installing    bool           `json:"installing"`
	Diagnostic    string         `json:"diagnostic,omitempty"`
	Models        []CatalogModel `json:"models,omitempty"`
}

// Options configures Pi runtime discovery and managed npm bootstrap paths.
type Options struct {
	RuntimeRoot  string
	PiPackageDir string
	PiBinary     string
	NodeBinary   string
	NpmBinary    string
	NpmVersion   string
	ProxyURL     string
	HomeDir      string
}

type cachedProbe struct {
	nodePath string
	pkgDir   string
	mtimeNs  int64
	version  string
	models   []CatalogModel
	errMsg   string
}

// Manager discovers, probes, and optionally bootstraps @earendil-works/pi-coding-agent.
type Manager struct {
	mu         sync.Mutex
	opts       Options
	installing bool
	lastProbe  cachedProbe
	NpmRunner  func(ctx context.Context, npmBin string, workDir string, pkgSpec string, env []string) error
}

func NewManager(opts Options) *Manager {
	return &Manager{opts: opts}
}

func (m *Manager) Reconfigure(opts Options) {
	m.mu.Lock()
	m.opts = opts
	m.lastProbe = cachedProbe{}
	m.mu.Unlock()
}

// Detect locates Node >= 22.19 and @earendil-works/pi-coding-agent, probing its actual ESM imports.
func (m *Manager) Detect(ctx context.Context) Status {
	m.mu.Lock()
	opts := m.opts
	installing := m.installing
	prevProbe := m.lastProbe
	m.mu.Unlock()

	st := Status{Installing: installing}
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}

	nodePath, nodeVer, nodeOK := findNodeBinary(opts.NodeBinary, home)
	st.NodePath = nodePath
	st.NodeVersion = nodeVer
	st.NodeSupported = nodeOK
	st.NpmPath = findNpmBinary(opts.NpmBinary, nodePath, home)

	if nodePath == "" {
		st.Diagnostic = "Node.js 22.19+ was not found. Install Node.js 22.19 or newer so the official Pi runtime can execute."
		return st
	}
	if !nodeOK {
		st.Diagnostic = fmt.Sprintf("Detected Node.js %s at %s, which is older than Pi's required Node >= 22.19.0.", nodeVer, nodePath)
		return st
	}

	candidates, sawCompiledBinary := candidatePackageRoots(opts, home)
	foundAnyPackageJSON := false

	for _, cand := range candidates {
		pkgJSON := filepath.Join(cand.dir, "package.json")
		info, err := os.Stat(pkgJSON)
		if err != nil || info.IsDir() {
			continue
		}
		if !isPiCodingAgentPackage(pkgJSON) {
			continue
		}
		foundAnyPackageJSON = true

		if prevProbe.nodePath == nodePath && prevProbe.pkgDir == cand.dir && prevProbe.mtimeNs == info.ModTime().UnixNano() {
			if prevProbe.errMsg == "" {
				st.Ready = true
				st.Source = cand.source
				st.PackageDir = cand.dir
				st.PiVersion = prevProbe.version
				st.Revision = prevProbe.mtimeNs
				st.Models = append([]CatalogModel(nil), prevProbe.models...)
				st.BunBinaryOnly = false
				return st
			}
			st.Diagnostic = prevProbe.errMsg
			continue
		}

		ver, models, probeErr := probePiPackage(ctx, nodePath, cand.dir)
		nextCache := cachedProbe{
			nodePath: nodePath,
			pkgDir:   cand.dir,
			mtimeNs:  info.ModTime().UnixNano(),
			version:  ver,
			models:   models,
		}
		if probeErr != nil {
			nextCache.errMsg = probeErr.Error()
			m.mu.Lock()
			m.lastProbe = nextCache
			m.mu.Unlock()
			st.Diagnostic = probeErr.Error()
			continue
		}

		m.mu.Lock()
		m.lastProbe = nextCache
		m.mu.Unlock()

		st.Ready = true
		st.Source = cand.source
		st.PackageDir = cand.dir
		st.PiVersion = ver
		st.Revision = info.ModTime().UnixNano()
		st.Models = models
		st.BunBinaryOnly = false
		st.Diagnostic = ""
		return st
	}

	st.BunBinaryOnly = sawCompiledBinary && !foundAnyPackageJSON
	if st.Diagnostic == "" {
		if st.BunBinaryOnly {
			st.Diagnostic = "Found a standalone compiled Pi binary without npm JS modules. Click Install Official Pi Runtime to bootstrap @earendil-works/pi-coding-agent."
		} else {
			st.Diagnostic = "Official @earendil-works/pi-coding-agent npm package is not installed yet. Click Install Official Pi Runtime to install it automatically."
		}
	}
	return st
}

// Install bootstraps @earendil-works/pi-coding-agent from npm into an isolated 0700 staging directory,
// probes its ModelRuntime and Google AI Ultra catalog, preserves any previous runtime for rollback, and promotes it.
func (m *Manager) Install(ctx context.Context, versionOverride string) (Status, error) {
	m.mu.Lock()
	if m.installing {
		m.mu.Unlock()
		return m.Detect(ctx), errors.New("an Official Pi Runtime installation is already in progress")
	}
	m.installing = true
	opts := m.opts
	runner := m.NpmRunner
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		m.installing = false
		m.lastProbe = cachedProbe{}
		m.mu.Unlock()
	}()

	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}

	nodePath, nodeVer, nodeOK := findNodeBinary(opts.NodeBinary, home)
	if nodePath == "" {
		return m.Detect(ctx), errors.New("Node.js 22.19+ is not installed on this host")
	}
	if !nodeOK {
		return m.Detect(ctx), fmt.Errorf("Node.js %s is older than required >= 22.19.0", nodeVer)
	}
	npmPath := findNpmBinary(opts.NpmBinary, nodePath, home)
	if npmPath == "" && runner == nil {
		return m.Detect(ctx), errors.New("npm was not found alongside Node.js")
	}

	runtimeRoot := resolveRuntimeRoot(opts, home)
	if runtimeRoot == "" {
		return m.Detect(ctx), errors.New("runtime bootstrap directory is not configured")
	}
	if err := os.MkdirAll(runtimeRoot, 0o700); err != nil {
		return m.Detect(ctx), fmt.Errorf("create runtime root: %w", err)
	}
	_ = os.Chmod(runtimeRoot, 0o700)

	versionSpec := strings.TrimSpace(versionOverride)
	if versionSpec == "" {
		versionSpec = strings.TrimSpace(opts.NpmVersion)
	}
	if versionSpec == "" {
		versionSpec = DefaultTestedPiVersion
	}
	if !isSafeVersionSpec(versionSpec) {
		return m.Detect(ctx), fmt.Errorf("invalid npm version specification %q", versionSpec)
	}

	stagingDir, err := os.MkdirTemp(runtimeRoot, "staging-*")
	if err != nil {
		return m.Detect(ctx), fmt.Errorf("create staging dir: %w", err)
	}
	cleanupStaging := true
	defer func() {
		if cleanupStaging {
			_ = os.RemoveAll(stagingDir)
		}
	}()
	_ = os.Chmod(stagingDir, 0o700)

	seedPkg := []byte("{\n  \"name\": \"google-ultra-cpa-pi-runtime\",\n  \"private\": true\n}\n")
	if err := os.WriteFile(filepath.Join(stagingDir, "package.json"), seedPkg, 0o600); err != nil {
		return m.Detect(ctx), err
	}

	env := buildInstallEnv(nodePath, opts.ProxyURL)
	fullSpec := PackageName + "@" + versionSpec
	if runner != nil {
		err = runner(ctx, npmPath, stagingDir, fullSpec, env)
	} else {
		err = defaultNpmInstall(ctx, npmPath, stagingDir, fullSpec, env)
	}
	if err != nil {
		return m.Detect(ctx), err
	}

	stagedPkgDir := filepath.Join(stagingDir, "node_modules", "@earendil-works", "pi-coding-agent")
	if _, _, probeErr := probePiPackage(ctx, nodePath, stagedPkgDir); probeErr != nil {
		return m.Detect(ctx), fmt.Errorf("staged Pi runtime failed verification probe: %w", probeErr)
	}

	currentDir := filepath.Join(runtimeRoot, "current")
	previousDir := filepath.Join(runtimeRoot, "previous")
	_ = os.RemoveAll(previousDir)

	hadCurrent := false
	if _, statErr := os.Stat(currentDir); statErr == nil {
		if err := os.Rename(currentDir, previousDir); err != nil {
			return m.Detect(ctx), fmt.Errorf("rotate previous runtime: %w", err)
		}
		hadCurrent = true
	}
	if err := os.Rename(stagingDir, currentDir); err != nil {
		if hadCurrent {
			_ = os.Rename(previousDir, currentDir)
		}
		return m.Detect(ctx), fmt.Errorf("promote staged Pi runtime: %w", err)
	}
	cleanupStaging = false

	m.mu.Lock()
	m.lastProbe = cachedProbe{}
	m.mu.Unlock()

	expectedPromotedPkg := filepath.Clean(filepath.Join(currentDir, "node_modules", "@earendil-works", "pi-coding-agent"))
	if _, _, postErr := probePiPackage(ctx, nodePath, expectedPromotedPkg); postErr != nil {
		_ = os.RemoveAll(currentDir)
		if hadCurrent {
			_ = os.Rename(previousDir, currentDir)
		}
		m.mu.Lock()
		m.lastProbe = cachedProbe{}
		m.mu.Unlock()
		return m.Detect(ctx), fmt.Errorf("promoted Pi runtime failed post-install probe: %w", postErr)
	}

	finalStatus := m.Detect(ctx)
	if !finalStatus.Ready {
		_ = os.RemoveAll(currentDir)
		if hadCurrent {
			_ = os.Rename(previousDir, currentDir)
		}
		m.mu.Lock()
		m.lastProbe = cachedProbe{}
		m.mu.Unlock()
		return m.Detect(ctx), errors.New(finalStatus.Diagnostic)
	}
	return finalStatus, nil
}

func defaultNpmInstall(ctx context.Context, npmBin, workDir, pkgSpec string, env []string) error {
	installCtx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()

	var cmd *exec.Cmd
	lower := strings.ToLower(npmBin)
	if runtime.GOOS == "windows" && (strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")) {
		comspec := strings.TrimSpace(os.Getenv("COMSPEC"))
		if comspec == "" {
			comspec = "cmd.exe"
		}
		cmd = exec.CommandContext(installCtx, comspec, "/c", npmBin, "install", "--no-audit", "--no-fund", "--save-exact", pkgSpec)
	} else {
		cmd = exec.CommandContext(installCtx, npmBin, "install", "--no-audit", "--no-fund", "--save-exact", pkgSpec)
	}
	cmd.Dir = workDir
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		tail := strings.TrimSpace(out.String())
		if len(tail) > 400 {
			tail = tail[len(tail)-400:]
		}
		return fmt.Errorf("npm install %s failed: %v (%s)", pkgSpec, err, tail)
	}
	return nil
}

const probeScript = `
import { pathToFileURL } from "node:url";
import { join } from "node:path";
import { readFileSync } from "node:fs";

const pkgDir = process.argv[1];
const pkg = JSON.parse(readFileSync(join(pkgDir, "package.json"), "utf8"));
const rootMod = await import(pathToFileURL(join(pkgDir, "dist", "index.js")).href);
const authMod = await import(pathToFileURL(join(pkgDir, "dist", "core", "auth-storage.js")).href);
const httpMod = await import(pathToFileURL(join(pkgDir, "dist", "core", "http-dispatcher.js")).href);
const idMod = await import(pathToFileURL(join(pkgDir, "dist", "core", "client-identity.js")).href);

if (typeof rootMod.ModelRuntime?.create !== "function") throw new Error("ModelRuntime.create missing");
if (typeof authMod.AuthStorage?.fromStorage !== "function") throw new Error("AuthStorage.fromStorage missing");
if (typeof httpMod.configureHttpDispatcher !== "function") throw new Error("configureHttpDispatcher missing");
if (typeof idMod.getClientIdentity !== "function") throw new Error("getClientIdentity missing");

const rt = await rootMod.ModelRuntime.create({
  credentials: authMod.AuthStorage.inMemory({}),
  modelsPath: null,
  allowModelNetwork: false,
  refreshOnCreate: false,
});
const rawModels = rt.getModels("google-ai-ultra") || [];
if (rawModels.length === 0) throw new Error("google-ai-ultra provider reported 0 models");
const models = rawModels.map((m) => ({
  id: m.id,
  name: m.name || m.id,
  context_window: m.contextWindow || 1048576,
  max_tokens: m.maxTokens || 65536,
  input: Array.isArray(m.input) ? m.input : ["text"],
  thinking_levels: Object.entries(m.thinkingLevelMap || {})
    .filter(([, v]) => typeof v === "string" && v.length > 0)
    .map(([k]) => k),
}));
process.stdout.write(JSON.stringify({ version: pkg.version || rootMod.VERSION || "unknown", models }));
`

func probePiPackage(ctx context.Context, nodePath, pkgDir string) (string, []CatalogModel, error) {
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, nodePath, "--input-type=module", "-e", probeScript, pkgDir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		if len(msg) > 280 {
			msg = msg[:280]
		}
		return "", nil, fmt.Errorf("probe Pi runtime at %s: %s", pkgDir, msg)
	}

	var parsed struct {
		Version string         `json:"version"`
		Models  []CatalogModel `json:"models"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &parsed); err != nil {
		return "", nil, fmt.Errorf("decode Pi runtime probe output: %w", err)
	}
	if len(parsed.Models) == 0 {
		return "", nil, errors.New("Pi runtime reported no google-ai-ultra models")
	}
	return parsed.Version, parsed.Models, nil
}

type pkgCandidate struct {
	dir    string
	source string
}

func candidatePackageRoots(opts Options, home string) ([]pkgCandidate, bool) {
	var list []pkgCandidate
	seen := make(map[string]struct{})
	sawCompiled := false

	add := func(dir, source string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		clean := filepath.Clean(dir)
		if _, ok := seen[clean]; ok {
			return
		}
		seen[clean] = struct{}{}
		list = append(list, pkgCandidate{dir: clean, source: source})
	}

	if explicit := expandOptPath(opts.PiPackageDir, home); explicit != "" {
		add(explicit, "configured")
	}

	if root := resolveRuntimeRoot(opts, home); root != "" {
		add(filepath.Join(root, "current", "node_modules", "@earendil-works", "pi-coding-agent"), "managed")
	}

	checkBinary := func(binPath, source string) {
		binPath = expandOptPath(binPath, home)
		if binPath == "" {
			return
		}
		info, err := os.Stat(binPath)
		if err != nil || info.IsDir() {
			return
		}
		lower := strings.ToLower(binPath)
		if runtime.GOOS == "windows" && (strings.HasSuffix(lower, ".cmd") || strings.HasSuffix(lower, ".bat")) {
			shimNeighbor := filepath.Join(filepath.Dir(binPath), "node_modules", "@earendil-works", "pi-coding-agent")
			add(shimNeighbor, source)
			return
		}
		realBin := binPath
		if resolved, err := filepath.EvalSymlinks(binPath); err == nil && resolved != "" {
			realBin = resolved
		}
		if isNativeCompiledExecutable(realBin) {
			sawCompiled = true
			return
		}
		if pkgRoot := walkUpToPiPackage(filepath.Dir(realBin)); pkgRoot != "" {
			add(pkgRoot, source)
		}
	}

	if opts.PiBinary != "" {
		checkBinary(opts.PiBinary, "configured")
	}
	if found, err := exec.LookPath("pi"); err == nil && found != "" {
		checkBinary(found, "system")
	}
	if home != "" {
		checkBinary(filepath.Join(home, ".local", "bin", "pi"), "system")
		if runtime.GOOS == "windows" {
			checkBinary(filepath.Join(home, "AppData", "Roaming", "npm", "pi.cmd"), "system")
		}
		// Check active seat binaryPath before globbing historical slp-pi versions.
		seatsRoot := expandOptPath(strings.TrimSpace(os.Getenv("ROOM_SEATS")), home)
		if seatsRoot == "" {
			seatsRoot = filepath.Join(home, ".room-seats")
		}
		for _, role := range []string{"peer", "lead", "supervisor"} {
			raw, err := os.ReadFile(filepath.Join(seatsRoot, "pi_"+role, "pi-seat.json"))
			if err != nil {
				continue
			}
			var doc struct {
				BinaryPath string `json:"binaryPath"`
			}
			if json.Unmarshal(raw, &doc) == nil && doc.BinaryPath != "" {
				checkBinary(doc.BinaryPath, "seats")
			}
		}

		// Standard slp-pi managed installations: ~/.local/share/slp-pi/<ver>/node_modules/@earendil-works/pi-coding-agent
		slpGlob := filepath.Join(home, ".local", "share", "slp-pi", "*", "node_modules", "@earendil-works", "pi-coding-agent")
		if matches, err := filepath.Glob(slpGlob); err == nil && len(matches) > 0 {
			sortPathsBySemverDesc(matches)
			for _, p := range matches {
				add(p, "system")
			}
		}
	}

	return list, sawCompiled
}

func walkUpToPiPackage(startDir string) string {
	dir := filepath.Clean(startDir)
	for depth := 0; depth < 8; depth++ {
		pkgPath := filepath.Join(dir, "package.json")
		if isPiCodingAgentPackage(pkgPath) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func isPiCodingAgentPackage(pkgJSONPath string) bool {
	raw, err := os.ReadFile(pkgJSONPath)
	if err != nil {
		return false
	}
	var doc struct {
		Name string `json:"name"`
	}
	return json.Unmarshal(raw, &doc) == nil && doc.Name == PackageName
}

func isNativeCompiledExecutable(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [4]byte
	n, _ := f.Read(magic[:])
	if n < 2 {
		return false
	}
	if magic[0] == 0x7f && magic[1] == 'E' && magic[2] == 'L' && magic[3] == 'F' {
		return true
	}
	if magic[0] == 'M' && magic[1] == 'Z' {
		return true
	}
	if n == 4 {
		// Mach-O 64-bit / universal magic bytes
		if (magic[0] == 0xcf && magic[1] == 0xfa && magic[2] == 0xed && magic[3] == 0xfe) ||
			(magic[0] == 0xfe && magic[1] == 0xed && magic[2] == 0xfa && magic[3] == 0xcf) ||
			(magic[0] == 0xca && magic[1] == 0xfe && magic[2] == 0xba && magic[3] == 0xbe) {
			return true
		}
	}
	return false
}

func resolveRuntimeRoot(opts Options, home string) string {
	if r := expandOptPath(opts.RuntimeRoot, home); r != "" {
		return r
	}
	if home != "" {
		return filepath.Join(home, ".config", "google-ultra-cpa", "pi-runtime")
	}
	return ""
}

func findNodeBinary(override, home string) (path string, version string, supported bool) {
	var candidates []string
	if exp := expandOptPath(override, home); exp != "" {
		candidates = append(candidates, exp)
	}
	if found, err := exec.LookPath("node"); err == nil && found != "" {
		candidates = append(candidates, found)
	}
	if home != "" {
		for _, globPat := range []string{
			filepath.Join(home, ".nvm", "versions", "node", "*", "bin", exeName("node")),
			filepath.Join(home, ".local", "share", "fnm", "node-versions", "*", "installation", "bin", exeName("node")),
		} {
			if matches, err := filepath.Glob(globPat); err == nil {
				sortPathsBySemverDesc(matches)
				candidates = append(candidates, matches...)
			}
		}
		candidates = append(candidates,
			filepath.Join(home, ".local", "bin", exeName("node")),
			filepath.Join(home, ".volta", "bin", exeName("node")),
		)
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates, `C:\Program Files\nodejs\node.exe`)
	} else {
		candidates = append(candidates, "/usr/local/bin/node", "/opt/homebrew/bin/node", "/usr/bin/node")
	}

	var fallbackPath, fallbackVer string
	seen := make(map[string]struct{})
	for _, cand := range candidates {
		if _, ok := seen[cand]; ok {
			continue
		}
		seen[cand] = struct{}{}
		ver, ok := checkNodeVersion(cand)
		if ver == "" {
			continue
		}
		if ok {
			return cand, ver, true
		}
		if fallbackPath == "" {
			fallbackPath, fallbackVer = cand, ver
		}
	}
	return fallbackPath, fallbackVer, false
}

func checkNodeVersion(nodeBin string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, nodeBin, "--version").Output()
	if err != nil {
		return "", false
	}
	ver := strings.TrimSpace(string(out))
	clean := strings.TrimPrefix(ver, "v")
	parts := strings.Split(clean, ".")
	if len(parts) < 2 {
		return ver, false
	}
	maj, err1 := strconv.Atoi(parts[0])
	minNum, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		return ver, false
	}
	ok := maj > minNodeMajor || (maj == minNodeMajor && minNum >= minNodeMinor)
	return ver, ok
}

func findNpmBinary(override, nodePath, home string) string {
	if exp := expandOptPath(override, home); exp != "" {
		if _, err := os.Stat(exp); err == nil {
			return exp
		}
	}
	if nodePath != "" {
		dir := filepath.Dir(nodePath)
		names := []string{"npm"}
		if runtime.GOOS == "windows" {
			names = []string{"npm.cmd", "npm.exe", "npm"}
		}
		for _, n := range names {
			cand := filepath.Join(dir, n)
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return cand
			}
		}
	}
	if found, err := exec.LookPath("npm"); err == nil && found != "" {
		return found
	}
	return ""
}

func buildInstallEnv(nodePath, proxyURL string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+4)
	nodeDir := filepath.Dir(nodePath)
	wrotePath := false
	for _, entry := range base {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if strings.EqualFold(k, "PATH") {
			out = append(out, k+"="+nodeDir+string(os.PathListSeparator)+v)
			wrotePath = true
			continue
		}
		if proxyURL != "" && (strings.EqualFold(k, "HTTPS_PROXY") || strings.EqualFold(k, "HTTP_PROXY")) {
			continue
		}
		out = append(out, entry)
	}
	if !wrotePath {
		out = append(out, "PATH="+nodeDir)
	}
	if proxyURL != "" {
		out = append(out, "HTTPS_PROXY="+proxyURL, "HTTP_PROXY="+proxyURL)
	}
	return out
}

func isSafeVersionSpec(spec string) bool {
	if spec == "" || len(spec) > 64 {
		return false
	}
	for _, r := range spec {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '.' || r == '-' || r == '+' || r == '^' || r == '~' {
			continue
		}
		return false
	}
	return true
}

func expandOptPath(raw, home string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var out string
	switch {
	case raw == "~":
		out = home
	case strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`):
		if home != "" {
			out = filepath.Join(home, raw[2:])
		} else {
			out = raw
		}
	default:
		out = raw
	}
	if abs, err := filepath.Abs(out); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(out)
}

func exeName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func sortPathsBySemverDesc(paths []string) {
	sort.Slice(paths, func(i, j int) bool {
		vi := extractPathSemver(paths[i])
		vj := extractPathSemver(paths[j])
		for k := range 3 {
			if vi[k] != vj[k] {
				return vi[k] > vj[k]
			}
		}
		return paths[i] > paths[j]
	})
}

func extractPathSemver(p string) [3]int {
	for _, seg := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		clean := strings.TrimPrefix(seg, "v")
		parts := strings.Split(clean, ".")
		if len(parts) < 2 {
			continue
		}
		maj, e1 := strconv.Atoi(parts[0])
		minNum, e2 := strconv.Atoi(parts[1])
		if e1 != nil || e2 != nil {
			continue
		}
		patch := 0
		if len(parts) >= 3 {
			patchStr, _, _ := strings.Cut(parts[2], "-")
			patch, _ = strconv.Atoi(patchStr)
		}
		return [3]int{maj, minNum, patch}
	}
	return [3]int{}
}
