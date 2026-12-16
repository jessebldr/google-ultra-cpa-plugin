package pistore

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	ProviderID               = "google-ai-ultra"
	SignInWindowDays         = 7
	SignInWindow             = SignInWindowDays * 24 * time.Hour
	ReauthWarningLead        = 48 * time.Hour
	DefaultPilotEndDate      = "2027-01-09"
	DefaultRateLimitCooldown = 5 * time.Minute
	DefaultAllowanceCooldown = time.Hour
)

// Config holds resolved host paths and rotation policy for Pi's Google AI Ultra store.
type Config struct {
	ActiveAuthPath    string
	ProfilesDir       string
	SignedInPath      string
	ModelsStorePath   string
	SessionGlobs      []string
	PiBinary          string
	ProxyURL          string
	AutoRotateDefault bool
	RateLimitCooldown time.Duration
	AllowanceCooldown time.Duration
	PilotEndDate      string
}

// Options carries optional user-configured overrides from plugins.configs.pi-ultra-cpa.
type Options struct {
	ActiveAuthPath    string
	ProfilesDir       string
	SignedInPath      string
	ModelsStorePath   string
	SessionGlobs      []string
	PiBinary          string
	ProxyURL          string
	AutoRotate        *bool
	RateLimitCooldown string
	AllowanceCooldown string
	PilotEndDate      string
	HomeDir           string
}

// ResolveConfig fills omitted settings using either a multi-seat layout (ROOM_SEATS /
// ~/.room-seats/pi-accounts) when present on disk, or Pi's standard ~/.pi/agent directory.
func ResolveConfig(opts Options) Config {
	home := strings.TrimSpace(opts.HomeDir)
	if home == "" {
		home, _ = os.UserHomeDir()
	}

	seatsRoot := expandUserPath(strings.TrimSpace(os.Getenv("ROOM_SEATS")), home)
	if seatsRoot == "" && home != "" {
		seatsRoot = filepath.Join(home, ".room-seats")
	}
	multiSeatAccountsDir := ""
	if seatsRoot != "" {
		candidate := filepath.Join(seatsRoot, "pi-accounts")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			multiSeatAccountsDir = candidate
		}
	}

	piAgentDir := expandUserPath(strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")), home)
	if piAgentDir == "" && home != "" {
		piAgentDir = filepath.Join(home, ".pi", "agent")
	}

	activeAuth := expandUserPath(opts.ActiveAuthPath, home)
	if activeAuth == "" {
		if multiSeatAccountsDir != "" {
			activeAuth = filepath.Join(multiSeatAccountsDir, "auth.json")
		} else if piAgentDir != "" {
			activeAuth = filepath.Join(piAgentDir, "auth.json")
		}
	}

	authParent := filepath.Dir(activeAuth)
	if resolved, err := ResolveTargetPath(activeAuth); err == nil && resolved != "" {
		authParent = filepath.Dir(resolved)
	}

	profilesDir := expandUserPath(opts.ProfilesDir, home)
	if profilesDir == "" && authParent != "" {
		profilesDir = filepath.Join(authParent, "ultra-profiles")
	}

	signedInPath := expandUserPath(opts.SignedInPath, home)
	if signedInPath == "" && authParent != "" {
		signedInPath = filepath.Join(authParent, "signed-in.json")
	}

	modelsStorePath := expandUserPath(opts.ModelsStorePath, home)
	if modelsStorePath == "" && authParent != "" {
		modelsStorePath = filepath.Join(authParent, "models-store.json")
	}

	globs := make([]string, 0, len(opts.SessionGlobs))
	for _, g := range opts.SessionGlobs {
		if expanded := expandUserPath(g, home); expanded != "" {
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

	piBinary := expandUserPath(opts.PiBinary, home)
	if piBinary == "" {
		piBinary = discoverPiBinary(home, seatsRoot)
	}

	rateCooldown := DefaultRateLimitCooldown
	if parsed, err := time.ParseDuration(strings.TrimSpace(opts.RateLimitCooldown)); err == nil && parsed > 0 {
		rateCooldown = parsed
	}
	allowanceCooldown := DefaultAllowanceCooldown
	if parsed, err := time.ParseDuration(strings.TrimSpace(opts.AllowanceCooldown)); err == nil && parsed > 0 {
		allowanceCooldown = parsed
	}

	pilotEnd := strings.TrimSpace(opts.PilotEndDate)
	if _, err := time.Parse("2006-01-02", pilotEnd); err != nil {
		pilotEnd = DefaultPilotEndDate
	}

	autoRotate := false
	if opts.AutoRotate != nil {
		autoRotate = *opts.AutoRotate
	}

	return Config{
		ActiveAuthPath:    activeAuth,
		ProfilesDir:       profilesDir,
		SignedInPath:      signedInPath,
		ModelsStorePath:   modelsStorePath,
		SessionGlobs:      globs,
		PiBinary:          piBinary,
		ProxyURL:          strings.TrimSpace(opts.ProxyURL),
		AutoRotateDefault: autoRotate,
		RateLimitCooldown: rateCooldown,
		AllowanceCooldown: allowanceCooldown,
		PilotEndDate:      pilotEnd,
	}
}

// PilotEndTime parses PilotEndDate as the end of that calendar day in UTC (inclusive through 23:59:59Z).
func (c Config) PilotEndTime() time.Time {
	t, err := time.Parse("2006-01-02", c.PilotEndDate)
	if err != nil {
		t, _ = time.Parse("2006-01-02", DefaultPilotEndDate)
	}
	return t.UTC().Add(24*time.Hour - time.Second)
}

func expandUserPath(raw, home string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if raw == "~" {
		return home
	}
	if strings.HasPrefix(raw, "~/") || strings.HasPrefix(raw, `~\`) {
		if home != "" {
			return filepath.Join(home, raw[2:])
		}
	}
	return filepath.Clean(raw)
}

func discoverPiBinary(home, seatsRoot string) string {
	if found, err := exec.LookPath("pi"); err == nil && found != "" {
		return found
	}
	if home != "" {
		candidates := []string{
			filepath.Join(home, ".local", "bin", binaryName("pi")),
			filepath.Join(home, ".bun", "bin", binaryName("pi")),
		}
		if runtime.GOOS == "windows" {
			candidates = append(candidates,
				filepath.Join(home, "AppData", "Roaming", "npm", "pi.cmd"),
				filepath.Join(home, ".local", "bin", "pi.cmd"),
			)
		}
		for _, candidate := range candidates {
			if isExecutableFile(candidate) {
				return candidate
			}
		}
	}
	if seatsRoot != "" {
		for _, role := range []string{"peer", "lead", "supervisor"} {
			seatConfig := filepath.Join(seatsRoot, "pi_"+role, "pi-seat.json")
			raw, err := os.ReadFile(seatConfig)
			if err != nil {
				continue
			}
			var doc struct {
				BinaryPath string `json:"binaryPath"`
			}
			if json.Unmarshal(raw, &doc) == nil && isExecutableFile(doc.BinaryPath) {
				return doc.BinaryPath
			}
		}
	}
	return ""
}

func binaryName(base string) string {
	if runtime.GOOS == "windows" {
		return base + ".exe"
	}
	return base
}

func isExecutableFile(path string) bool {
	path = strings.TrimSpace(path)
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	if runtime.GOOS == "windows" {
		lower := strings.ToLower(path)
		return strings.HasSuffix(lower, ".exe") || strings.HasSuffix(lower, ".cmd") ||
			strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".js") ||
			strings.HasSuffix(lower, ".mjs")
	}
	return info.Mode()&0o111 != 0 || strings.HasSuffix(strings.ToLower(path), ".js")
}
