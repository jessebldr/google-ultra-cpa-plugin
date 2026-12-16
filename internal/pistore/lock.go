package pistore

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	// properLockfileStaleAge matches Pi's FileAuthStorageBackend proper-lockfile stale threshold (30s).
	properLockfileStaleAge = 30 * time.Second
	defaultLockTimeout     = 10 * time.Second
)

func setLockTimeoutForTest(d time.Duration) {
	defaultLockTimeout = d
}

// ResolveTargetPath follows symlinks when path already exists as a symlink so writes
// update the underlying shared auth.json instead of replacing a seat symlink.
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

// WithFileLock acquires <resolvedTargetPath>.lock using atomic directory creation, matching
// proper-lockfile in @earendil-works/pi-coding-agent so concurrent Pi turns and account
// switches serialize cleanly.
func WithFileLock(path string, timeout time.Duration, fn func(resolvedPath string) error) error {
	resolved, err := ResolveTargetPath(path)
	if err != nil {
		return err
	}
	if timeout <= 0 {
		timeout = defaultLockTimeout
	}
	if err := os.MkdirAll(filepath.Dir(resolved), 0o700); err != nil {
		return fmt.Errorf("create parent dir for %s: %w", resolved, err)
	}
	lockPath := resolved + ".lock"
	deadline := time.Now().Add(timeout)
	attempt := 0
	for {
		err := os.Mkdir(lockPath, 0o700)
		if err == nil {
			defer func() { _ = os.Remove(lockPath) }()
			return fn(resolved)
		}
		if !errors.Is(err, os.ErrExist) {
			return fmt.Errorf("acquire lock %s: %w", lockPath, err)
		}
		if info, statErr := os.Stat(lockPath); statErr == nil {
			if time.Since(info.ModTime()) > properLockfileStaleAge {
				_ = os.Remove(lockPath)
				continue
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for lock %s", lockPath)
		}
		sleep := min(time.Duration(10*(1<<min(attempt, 6)))*time.Millisecond, 250*time.Millisecond)
		jitter := time.Duration(rand.Int64N(int64(sleep/2) + 1))
		time.Sleep(sleep + jitter)
		attempt++
	}
}

// AtomicWritePrivate writes data to targetPath (resolving any existing symlink first) via a
// sibling temporary file with mode 0600 and atomic rename.
func AtomicWritePrivate(path string, data []byte) error {
	resolved, err := ResolveTargetPath(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(resolved)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dir, "."+filepath.Base(resolved)+".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmpFile.Chmod(0o600); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, resolved); err != nil {
		return err
	}
	cleanup = false
	return nil
}
