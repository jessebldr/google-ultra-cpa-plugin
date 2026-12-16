package pilogin

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pistore"
)

type fakePTY struct {
	outR *io.PipeReader
	outW *io.PipeWriter
	inR  *io.PipeReader
	inW  *io.PipeWriter

	mu       sync.Mutex
	exitCode int
	done     chan struct{}
	once     sync.Once
}

func newFakePTY() *fakePTY {
	outR, outW := io.Pipe()
	inR, inW := io.Pipe()
	return &fakePTY{
		outR: outR,
		outW: outW,
		inR:  inR,
		inW:  inW,
		done: make(chan struct{}),
	}
}

func (f *fakePTY) finish(code int) {
	f.once.Do(func() {
		f.mu.Lock()
		f.exitCode = code
		f.mu.Unlock()
		_ = f.outW.Close()
		_ = f.inR.Close()
		close(f.done)
	})
}

func (f *fakePTY) Read(p []byte) (int, error)  { return f.outR.Read(p) }
func (f *fakePTY) Write(p []byte) (int, error) { return f.inW.Write(p) }
func (f *fakePTY) Wait() (int, error) {
	<-f.done
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exitCode, nil
}
func (f *fakePTY) Done() <-chan struct{} { return f.done }
func (f *fakePTY) Terminate() error      { f.finish(143); return nil }
func (f *fakePTY) Close() error {
	f.finish(143)
	_ = f.outR.Close()
	_ = f.inW.Close()
	return nil
}

func agentDirFromEnv(env []string) string {
	for _, entry := range env {
		if after, ok := strings.CutPrefix(entry, "PI_CODING_AGENT_DIR="); ok {
			return after
		}
	}
	return ""
}

func writeFakeAuth(agentDir, seed string) error {
	doc := map[string]any{
		"google-ai-ultra": map[string]any{
			"type":    "oauth",
			"access":  "token-" + seed,
			"refresh": "refresh-" + seed,
			"expires": time.Now().UTC().Add(time.Hour).UnixMilli(),
			"dpopKey": map[string]string{
				"kty": "EC",
				"crv": "P-256",
				"x":   "x-" + seed,
				"y":   "y-" + seed,
				"d":   "d-" + seed,
			},
		},
	}
	raw, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(filepath.Join(agentDir, "auth.json"), raw, 0o600); err != nil {
		return err
	}
	models := map[string]any{
		"google-ai-ultra": map[string]any{
			"models": []map[string]any{{"id": "gemini-4-carbon"}},
		},
	}
	rawModels, _ := json.Marshal(models)
	return os.WriteFile(filepath.Join(agentDir, "models-store.json"), rawModels, 0o600)
}

func TestManagerPasteCallbackAndStateValidation(t *testing.T) {
	root := t.TempDir()
	fakeBin := filepath.Join(root, "fake-pi")
	if err := os.WriteFile(fakeBin, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := pistore.NewStore(pistore.ResolveConfig(pistore.Options{
		ActiveAuthPath:  filepath.Join(root, "auth.json"),
		ProfilesDir:     filepath.Join(root, "profiles"),
		SignedInPath:    filepath.Join(root, "signed-in.json"),
		ModelsStorePath: filepath.Join(root, "models-store.json"),
		PiBinary:        fakeBin,
		HomeDir:         root,
	}))

	starter := func(_ string, args []string, env []string) (ptyProcess, error) {
		if strings.Join(args, " ") != "auth login google-ai-ultra --no-browser" {
			t.Fatalf("unexpected args: %v", args)
		}
		pty := newFakePTY()
		agentDir := agentDirFromEnv(env)
		go func() {
			_, _ = pty.outW.Write([]byte("Open this URL to sign in:\n  https://accounts.google.com/o/oauth2/v2/auth?client_id=test&redirect_uri=http%3A%2F%2F127.0.0.1%3A43123%2Foauth2callback&response_type=code&state=state-xyz-123&nonce=n1\n"))
			_, _ = pty.outW.Write([]byte(DefaultUnpaidTermsNotice + "\n"))
			_, _ = pty.outW.Write([]byte("Continue with Google in your browser. Paste URL here: "))
			buf := make([]byte, 1024)
			n, err := pty.inR.Read(buf)
			if err != nil || !strings.Contains(string(buf[:n]), "code=auth-code-777") {
				pty.finish(1)
				return
			}
			_ = writeFakeAuth(agentDir, "remote-paste")
			_, _ = pty.outW.Write([]byte("\nGoogle AI Ultra plan connected.\n"))
			pty.finish(0)
		}()
		return pty, nil
	}

	mgr := NewManager(store, starter)
	defer mgr.Shutdown()

	view, err := mgr.Start(StartInput{Label: "Primary Ultra", Note: "Main seat", Activate: true})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if view.Status != StatusWaitingCallback || !strings.HasPrefix(view.AuthURL, "https://accounts.google.com/") {
		t.Fatalf("unexpected initial view: %+v", view)
	}
	if view.RedirectURI != "http://127.0.0.1:43123/oauth2callback" {
		t.Fatalf("unexpected redirect_uri: %q", view.RedirectURI)
	}

	// Wrong OAuth state is rejected before sending to Pi.
	if _, err := mgr.SubmitCallback(view.SessionID, "http://127.0.0.1:43123/oauth2callback?code=abc&state=wrong"); err == nil {
		t.Fatalf("expected state mismatch error")
	}
	// Non-loopback callback host is rejected.
	if _, err := mgr.SubmitCallback(view.SessionID, "https://evil.example.com/oauth2callback?code=abc&state=state-xyz-123"); err == nil {
		t.Fatalf("expected non-loopback rejection")
	}

	// Scheme-less address bar copy ("127.0.0.1:43123/...") succeeds cleanly.
	doneView, err := mgr.SubmitCallback(view.SessionID, "127.0.0.1:43123/oauth2callback?code=auth-code-777&state=state-xyz-123")
	if err != nil {
		t.Fatalf("SubmitCallback: %v", err)
	}
	if doneView.Status != StatusConnected || doneView.Account == nil || !doneView.Account.Active {
		t.Fatalf("expected connected active account, got %+v", doneView)
	}
	if doneView.Account.Label != "Primary Ultra" {
		t.Fatalf("expected label Primary Ultra, got %q", doneView.Account.Label)
	}
}

func TestRealPTYInteractiveTerminalAndRefresh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell fixture runs on Unix")
	}
	root := t.TempDir()
	script := filepath.Join(root, "mock-pi.sh")
	body := `#!/bin/sh
set -eu
if [ "$1" = "auth" ] && [ "$2" = "login" ]; then
  if [ ! -t 0 ] || [ ! -t 1 ]; then
    echo '"pi auth login <provider>" requires an interactive terminal' >&2
    exit 1
  fi
  printf 'Open this URL to sign in:\n  https://accounts.google.com/o/oauth2/v2/auth?client_id=c&redirect_uri=http%%3A%%2F%%2F127.0.0.1%%3A55111%%2Foauth2callback&state=st-real-1&nonce=n\n'
  printf 'Paste final URL here: '
  IFS= read -r line
  case "$line" in
    *code=ok-code*)
      cat > "$PI_CODING_AGENT_DIR/auth.json" <<'EOF'
{"google-ai-ultra":{"type":"oauth","access":"real-pty-access","refresh":"real-pty-refresh","expires":1999999999000,"dpopKey":{"kty":"EC","crv":"P-256","x":"rx","y":"ry","d":"rd"}}}
EOF
      echo "Google AI Ultra plan connected."
      exit 0
      ;;
    *)
      echo "Failed to log in: bad code" >&2
      exit 1
      ;;
  esac
fi

if [ "$1" = "auth" ] && [ "$2" = "print-bearer-token" ]; then
  if grep -q "revoked-refresh" "$PI_CODING_AGENT_DIR/auth.json"; then
    echo "Your Google AI Ultra plan sign-in is no longer valid. Run /login to sign in again." >&2
    exit 1
  fi
  cat > "$PI_CODING_AGENT_DIR/auth.json" <<'EOF'
{"google-ai-ultra":{"type":"oauth","access":"fresh-bearer-999","refresh":"real-pty-refresh","expires":1999999999000,"dpopKey":{"kty":"EC","crv":"P-256","x":"rx","y":"ry","d":"rd"},"dpopNonce":"fresh-nonce-42"}}
EOF
  echo "fresh-bearer-999"
  exit 0
fi
exit 1
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	store := pistore.NewStore(pistore.ResolveConfig(pistore.Options{
		ActiveAuthPath: filepath.Join(root, "auth.json"),
		ProfilesDir:    filepath.Join(root, "profiles"),
		SignedInPath:   filepath.Join(root, "signed-in.json"),
		PiBinary:       script,
		HomeDir:        root,
	}))

	mgr := NewManager(store, nil)
	defer mgr.Shutdown()

	view, err := mgr.Start(StartInput{Label: "Real PTY Account", Activate: true})
	if err != nil {
		t.Fatalf("Start real PTY: %v", err)
	}
	done, err := mgr.SubmitCallback(view.SessionID, "http://127.0.0.1:55111/oauth2callback?code=ok-code&state=st-real-1")
	if err != nil {
		t.Fatalf("SubmitCallback real PTY: %v", err)
	}
	if done.Status != StatusConnected || done.Account == nil {
		t.Fatalf("expected connected account, got %+v", done)
	}

	prof, _, err := store.GetProfile(done.Account.ID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	refreshed, err := RefreshProfileToken(context.Background(), script, "", prof.Credential)
	if err != nil {
		t.Fatalf("RefreshProfileToken: %v", err)
	}
	if refreshed.BearerToken != "fresh-bearer-999" || refreshed.Credential.DpopNonce != "fresh-nonce-42" {
		t.Fatalf("unexpected refresh result: %+v", refreshed)
	}

	revoked := prof.Credential
	revoked.Refresh = "revoked-refresh"
	rejectedRes, err := RefreshProfileToken(context.Background(), script, "", revoked)
	if !errors.Is(err, ErrSignInInvalid) || !rejectedRes.AuthRejected {
		t.Fatalf("expected ErrSignInInvalid + AuthRejected, got res=%+v err=%v", rejectedRes, err)
	}
}

func TestWindowsShimResolutionSplitAuthURLAndCallbackExpiry(t *testing.T) {
	exeCmd, argsCmd := resolveCommandForOS("windows", `C:\Users\dev\AppData\Roaming\npm\pi.cmd`, []string{"auth", "print-bearer-token"})
	baseCmd := strings.ToLower(filepath.Base(strings.ReplaceAll(exeCmd, `\`, "/")))
	if baseCmd != "cmd.exe" && baseCmd != "cmd" && os.Getenv("COMSPEC") == "" {
		t.Fatalf("expected cmd.exe wrapper for .cmd on Windows, got %q", exeCmd)
	}
	if len(argsCmd) < 3 || argsCmd[0] != "/c" || !strings.HasSuffix(argsCmd[1], "pi.cmd") {
		t.Fatalf("unexpected Windows .cmd args: %v", argsCmd)
	}
	exeJS, argsJS := resolveCommandForOS("windows", `C:\pi\cli.js`, []string{"auth", "login"})
	baseJS := strings.ToLower(filepath.Base(strings.ReplaceAll(exeJS, `\`, "/")))
	if (baseJS != "node" && baseJS != "node.exe") || len(argsJS) < 2 || argsJS[0] != `C:\pi\cli.js` {
		t.Fatalf("unexpected Windows .js resolution: exe=%q args=%v", exeJS, argsJS)
	}

	root := t.TempDir()
	fakeBin := filepath.Join(root, "fake-pi")
	if err := os.WriteFile(fakeBin, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := pistore.NewStore(pistore.ResolveConfig(pistore.Options{
		ActiveAuthPath: filepath.Join(root, "auth.json"),
		ProfilesDir:    filepath.Join(root, "profiles"),
		SignedInPath:   filepath.Join(root, "signed-in.json"),
		PiBinary:       fakeBin,
		HomeDir:        root,
	}))

	starter := func(_ string, _ []string, _ []string) (ptyProcess, error) {
		pty := newFakePTY()
		go func() {
			// Write URL split across two chunks mid-state before trailing newline!
			_, _ = pty.outW.Write([]byte("Open this URL to sign in:\n  https://accounts.google.com/o/oauth2/v2/auth?client_id=test&redirect_uri=http%3A%2F%2F127.0.0.1%3A44111%2Foauth2callback&state=half1"))
			time.Sleep(35 * time.Millisecond)
			_, _ = pty.outW.Write([]byte("-half2-complete&nonce=n9\nPaste URL: "))
			buf := make([]byte, 512)
			_, _ = pty.inR.Read(buf)
			pty.finish(1)
		}()
		return pty, nil
	}

	clock := time.Date(2026, 12, 16, 15, 0, 0, 0, time.UTC)
	mgr := NewManager(store, starter)
	mgr.now = func() time.Time { return clock }
	defer mgr.Shutdown()

	view, err := mgr.Start(StartInput{Label: "Split URL Test", Activate: true})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !strings.Contains(view.AuthURL, "state=half1-half2-complete") {
		t.Fatalf("expected complete URL after newline, got truncated %q", view.AuthURL)
	}

	// Advance clock past 10m deadline without calling Status; SubmitCallback must reject it.
	clock = clock.Add(11 * time.Minute)
	if _, err := mgr.SubmitCallback(view.SessionID, "http://127.0.0.1:44111/oauth2callback?code=c1&state=half1-half2-complete"); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expected expired session error on late SubmitCallback, got %v", err)
	}
}
