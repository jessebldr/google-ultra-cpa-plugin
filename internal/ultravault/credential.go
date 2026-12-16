package ultravault

import (
	"bytes"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	mathrand "math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	PiProviderID           = "google-ai-ultra"
	CPAProviderName        = "google-ultra-cpa"
	SignInWindowDays       = 7
	SignInWindow           = SignInWindowDays * 24 * time.Hour
	ReauthWarningLead      = 48 * time.Hour
	DefaultPilotEndDate    = "2027-01-09"
	properLockfileStaleAge = 30 * time.Second
)

var defaultLockTimeout = 10 * time.Second

func setLockTimeoutForTest(d time.Duration) {
	defaultLockTimeout = d
}

// DpopJWK mirrors Pi's ECDSA P-256 JWK inside auth.json["google-ai-ultra"].dpopKey.
type DpopJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	D   string `json:"d"`
}

func (k DpopJWK) Valid() bool {
	return strings.TrimSpace(k.Kty) == "EC" &&
		strings.TrimSpace(k.Crv) == "P-256" &&
		strings.TrimSpace(k.X) != "" &&
		strings.TrimSpace(k.Y) != "" &&
		strings.TrimSpace(k.D) != ""
}

// PublicThumbprint computes a 16-hex-char RFC 7638 JWK SHA-256 thumbprint prefix over public coordinates (crv, kty, x, y).
func (k DpopJWK) PublicThumbprint() string {
	if strings.TrimSpace(k.Kty) == "" || strings.TrimSpace(k.Crv) == "" ||
		strings.TrimSpace(k.X) == "" || strings.TrimSpace(k.Y) == "" {
		return ""
	}
	type canonicalPublic struct {
		Crv string `json:"crv"`
		Kty string `json:"kty"`
		X   string `json:"x"`
		Y   string `json:"y"`
	}
	raw, err := json.Marshal(canonicalPublic{
		Crv: strings.TrimSpace(k.Crv),
		Kty: strings.TrimSpace(k.Kty),
		X:   strings.TrimSpace(k.X),
		Y:   strings.TrimSpace(k.Y),
	})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:16]
}

// PiCredential matches the exact JSON shape Pi's AuthStorage reads and writes for "google-ai-ultra".
type PiCredential struct {
	Type      string                     `json:"type"`
	Access    string                     `json:"access"`
	Refresh   string                     `json:"refresh"`
	Expires   int64                      `json:"expires"` // Unix milliseconds
	DpopKey   DpopJWK                    `json:"dpopKey"`
	DpopNonce string                     `json:"dpopNonce,omitempty"`
	Extra     map[string]json.RawMessage `json:"-"`
}

func (c *PiCredential) UnmarshalJSON(data []byte) error {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return err
	}
	// Unwrap {"google-ai-ultra": {...}} if the user pasted a full Pi auth.json file.
	if nested, ok := rawMap[PiProviderID]; ok && len(bytes.TrimSpace(nested)) > 0 {
		var nestedMap map[string]json.RawMessage
		if json.Unmarshal(nested, &nestedMap) == nil {
			if _, hasAccess := nestedMap["access"]; hasAccess {
				data = nested
				rawMap = nestedMap
			}
		}
	}

	var plain struct {
		Type      string  `json:"type"`
		Access    string  `json:"access"`
		Refresh   string  `json:"refresh"`
		Expires   float64 `json:"expires"`
		DpopKey   DpopJWK `json:"dpopKey"`
		DpopNonce string  `json:"dpopNonce"`
	}
	if err := json.Unmarshal(data, &plain); err != nil {
		return err
	}
	for _, k := range []string{"type", "access", "refresh", "expires", "dpopKey", "dpopNonce"} {
		delete(rawMap, k)
	}
	if len(rawMap) == 0 {
		rawMap = nil
	}
	expMs := int64(plain.Expires)
	if expMs > 0 && expMs < 100_000_000_000 {
		expMs *= 1000
	}
	typ := strings.TrimSpace(plain.Type)
	if typ == "" {
		typ = "oauth"
	}
	*c = PiCredential{
		Type:      typ,
		Access:    strings.TrimSpace(plain.Access),
		Refresh:   strings.TrimSpace(plain.Refresh),
		Expires:   expMs,
		DpopKey:   plain.DpopKey,
		DpopNonce: strings.TrimSpace(plain.DpopNonce),
		Extra:     rawMap,
	}
	return nil
}

func (c PiCredential) MarshalJSON() ([]byte, error) {
	out := make(map[string]any, len(c.Extra)+6)
	for k, v := range c.Extra {
		out[k] = v
	}
	typ := strings.TrimSpace(c.Type)
	if typ == "" {
		typ = "oauth"
	}
	out["type"] = typ
	out["access"] = c.Access
	out["refresh"] = c.Refresh
	out["expires"] = c.Expires
	out["dpopKey"] = c.DpopKey
	if strings.TrimSpace(c.DpopNonce) != "" {
		out["dpopNonce"] = c.DpopNonce
	} else {
		delete(out, "dpopNonce")
	}
	return json.Marshal(out)
}

func (c PiCredential) Validate() error {
	if !strings.EqualFold(strings.TrimSpace(c.Type), "oauth") {
		return errors.New("credential type must be oauth")
	}
	if strings.TrimSpace(c.Access) == "" {
		return errors.New("credential access token is missing")
	}
	if strings.TrimSpace(c.Refresh) == "" {
		return errors.New("credential refresh token is missing")
	}
	if c.Expires <= 0 {
		return errors.New("credential expiry timestamp is missing")
	}
	if !c.DpopKey.Valid() {
		return errors.New("credential DPoP ECDSA P-256 key is missing or invalid")
	}
	return nil
}

func (c PiCredential) Thumbprint() string {
	return c.DpopKey.PublicThumbprint()
}

func (c PiCredential) ExpiresTime() time.Time {
	if c.Expires <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(c.Expires).UTC()
}

func CredentialIsFresher(candidate, current PiCredential) bool {
	if candidate.Expires > current.Expires {
		return true
	}
	if candidate.Expires < current.Expires {
		return false
	}
	if candidate.DpopNonce != "" && candidate.DpopNonce != current.DpopNonce {
		return true
	}
	return candidate.Access != "" && candidate.Access != current.Access
}

// ResolveTargetPath follows symlinks when path already exists as a symlink so writes update
// the target file in place instead of clobbering seat symlinks.
func ResolveTargetPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("path is empty")
	}
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return filepath.Clean(path), nil
		}
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return "", fmt.Errorf("resolve symlink %s: %w", path, err)
		}
		return resolved, nil
	}
	return filepath.Clean(path), nil
}

// WithFileLock acquires <resolved>.lock using atomic directory creation matching proper-lockfile.
func WithFileLock(path string, timeout time.Duration, fn func(resolvedPath string) error) error {
	resolved, err := ResolveTargetPath(path)
	if err != nil {
		return err
	}
	if timeout <= 0 {
		timeout = defaultLockTimeout
	}
	if err := mkdirAllOwned(filepath.Dir(resolved)); err != nil {
		return err
	}
	lockPath := resolved + ".lock"
	deadline := time.Now().Add(timeout)
	attempt := 0
	for {
		if err := os.Mkdir(lockPath, 0o700); err == nil {
			defer func() { _ = os.Remove(lockPath) }()
			inheritOwner(lockPath)
			return fn(resolved)
		} else if !errors.Is(err, os.ErrExist) {
			return err
		}
		if info, statErr := os.Stat(lockPath); statErr == nil && time.Since(info.ModTime()) > properLockfileStaleAge {
			_ = os.Remove(lockPath)
			continue
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for lock %s", lockPath)
		}
		sleep := min(time.Duration(10*(1<<min(attempt, 6)))*time.Millisecond, 250*time.Millisecond)
		jitter := time.Duration(mathrand.Int64N(int64(sleep/2) + 1))
		time.Sleep(sleep + jitter)
		attempt++
	}
}

// mkdirAllOwned works like os.MkdirAll with mode 0700 and gives each directory it creates the owner of its parent.
func mkdirAllOwned(dir string) error {
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	if parent := filepath.Dir(dir); parent != dir {
		if err := mkdirAllOwned(parent); err != nil {
			return err
		}
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		return err
	}
	inheritOwner(dir)
	return nil
}

// AtomicWritePrivate writes data to path (following any existing symlink) with mode 0600 via atomic rename.
// The new file keeps the owner of the file it replaces, or takes the owner of its directory.
func AtomicWritePrivate(path string, data []byte) error {
	resolved, err := ResolveTargetPath(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(resolved)
	if err := mkdirAllOwned(dir); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(resolved)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := keepOwner(tmp, resolved); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, resolved); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func randomAccountID() string {
	var b [5]byte
	_, _ = cryptorand.Read(b[:])
	return "acct-" + hex.EncodeToString(b[:])
}
