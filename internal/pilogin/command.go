package pilogin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pistore"
)

var (
	ansiPattern   = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]|\x1b\][^\x07]*\x07`)
	secretPattern = regexp.MustCompile(`(?i)((?:code|state|nonce|code_challenge|access_token|refresh_token)=)[^&\s"']+`)
	bearerPattern = regexp.MustCompile(`(?i)\b(ya29\.[A-Za-z0-9._-]+|1//[A-Za-z0-9._-]+)`)
)

type ptyProcess interface {
	Read(p []byte) (int, error)
	Write(p []byte) (int, error)
	Wait() (int, error)
	Done() <-chan struct{}
	Terminate() error
	Close() error
}

// PTYStarter spawns a command attached to a pseudo-terminal. Tests can inject a mock.
type PTYStarter func(binary string, args []string, env []string) (ptyProcess, error)

func resolveCommand(binary string, args []string) (string, []string) {
	return resolveCommandForOS(runtime.GOOS, binary, args)
}

func resolveCommandForOS(goos, binary string, args []string) (string, []string) {
	trimmed := strings.TrimSpace(binary)
	lower := strings.ToLower(trimmed)
	if goos == "windows" {
		switch {
		case strings.HasSuffix(lower, ".js"), strings.HasSuffix(lower, ".mjs"), strings.HasSuffix(lower, ".cjs"):
			nodeExe := "node"
			if goos == runtime.GOOS {
				if found, err := exec.LookPath("node"); err == nil && found != "" {
					nodeExe = found
				}
			}
			return nodeExe, append([]string{trimmed}, args...)
		case strings.HasSuffix(lower, ".cmd"), strings.HasSuffix(lower, ".bat"):
			comspec := strings.TrimSpace(os.Getenv("COMSPEC"))
			if comspec == "" {
				comspec = "cmd.exe"
			}
			return comspec, append([]string{"/c", trimmed}, args...)
		}
	}
	return trimmed, args
}

func buildAgentEnv(agentDir, proxyURL string) []string {
	base := os.Environ()
	filtered := make([]string, 0, len(base)+4)
	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch key {
		case "PI_CODING_AGENT_DIR", "PI_OFFLINE":
			continue
		}
		if proxyURL != "" && (strings.EqualFold(key, "HTTPS_PROXY") || strings.EqualFold(key, "HTTP_PROXY")) {
			continue
		}
		filtered = append(filtered, entry)
	}
	filtered = append(filtered, "PI_CODING_AGENT_DIR="+agentDir, "TERM=xterm-256color")
	if proxyURL != "" {
		filtered = append(filtered, "HTTPS_PROXY="+proxyURL, "HTTP_PROXY="+proxyURL)
	}
	return filtered
}

// SanitizeOutput strips ANSI sequences and redacts OAuth query secrets and Google tokens.
func SanitizeOutput(raw string) string {
	clean := ansiPattern.ReplaceAllString(raw, "")
	clean = secretPattern.ReplaceAllString(clean, "${1}[REDACTED]")
	clean = bearerPattern.ReplaceAllString(clean, "[REDACTED_TOKEN]")
	return strings.TrimSpace(clean)
}

// RefreshResult carries a refreshed Bearer token and updated credential produced by Pi's own CLI.
type RefreshResult struct {
	BearerToken  string
	Credential   pistore.OAuthCredential
	AuthRejected bool
}

// ErrSignInInvalid indicates Pi reported that the 7-day Google AI Ultra grant expired or was revoked.
var ErrSignInInvalid = errors.New("Google AI Ultra sign-in is no longer valid; sign in again")

// RefreshProfileToken invokes `pi auth print-bearer-token --provider google-ai-ultra --min-expiry 2m`
// inside an isolated temporary PI_CODING_AGENT_DIR populated with cred, letting Pi itself execute the
// DPoP refresh with its own client credentials and harvesting the updated auth.json back.
func RefreshProfileToken(ctx context.Context, piBinary, proxyURL string, cred pistore.OAuthCredential) (RefreshResult, error) {
	piBinary = strings.TrimSpace(piBinary)
	if piBinary == "" {
		return RefreshResult{}, errors.New("pi binary path is not configured or found on PATH")
	}
	workDir, err := os.MkdirTemp("", "pi-ultra-refresh-*")
	if err != nil {
		return RefreshResult{}, err
	}
	defer func() { _ = os.RemoveAll(workDir) }()
	_ = os.Chmod(workDir, 0o700)

	authMap := map[string]pistore.OAuthCredential{pistore.ProviderID: cred}
	rawAuth, err := json.MarshalIndent(authMap, "", "  ")
	if err != nil {
		return RefreshResult{}, err
	}
	authPath := filepath.Join(workDir, "auth.json")
	if err := os.WriteFile(authPath, rawAuth, 0o600); err != nil {
		return RefreshResult{}, err
	}

	runCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	exe, args := resolveCommand(piBinary, []string{"auth", "print-bearer-token", "--provider", pistore.ProviderID, "--min-expiry", "2m"})
	cmd := exec.CommandContext(runCtx, exe, args...)
	cmd.Env = buildAgentEnv(workDir, proxyURL)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	if runErr != nil {
		combined := SanitizeOutput(stderr.String() + "\n" + stdout.String())
		lower := strings.ToLower(combined)
		rejected := strings.Contains(lower, "no longer valid") ||
			strings.Contains(lower, "invalid_grant") ||
			strings.Contains(lower, "unauthorized_client") ||
			strings.Contains(lower, "sign in again")
		if rejected {
			return RefreshResult{AuthRejected: true}, ErrSignInInvalid
		}
		if combined == "" {
			combined = runErr.Error()
		}
		return RefreshResult{}, fmt.Errorf("pi auth print-bearer-token failed: %s", combined)
	}

	token := strings.TrimSpace(stdout.String())
	if token == "" {
		return RefreshResult{}, errors.New("pi auth print-bearer-token returned an empty token")
	}

	updated := cred
	if afterRaw, readErr := os.ReadFile(authPath); readErr == nil {
		var parsed map[string]pistore.OAuthCredential
		if json.Unmarshal(afterRaw, &parsed) == nil {
			if next, ok := parsed[pistore.ProviderID]; ok && next.Validate() == nil {
				updated = next
			}
		}
	}
	if updated.Access == "" {
		updated.Access = token
	}
	return RefreshResult{
		BearerToken: token,
		Credential:  updated,
	}, nil
}
