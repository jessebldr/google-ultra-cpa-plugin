package pilogin

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pistore"
)

const (
	DefaultUnpaidTermsNotice = "Requests on the Google AI Ultra plan follow Google's Unpaid Services terms: Google may log and review prompts and responses."
	DefaultUnpaidTermsURL    = "https://ai.google.dev/gemini-api/terms#unpaid-services"
	loginSessionTTL          = 10 * time.Minute
	authURLWaitTimeout       = 30 * time.Second
	callbackExchangeTimeout  = 60 * time.Second
)

const (
	StatusStarting        = "starting"
	StatusWaitingCallback = "waiting_callback"
	StatusExchanging      = "exchanging"
	StatusConnected       = "connected"
	StatusError           = "error"
)

var authURLRegex = regexp.MustCompile(`(https://accounts\.google\.com/o/oauth2/v2/auth\?[^\s"<>]+)[\r\n]`)

// StartInput configures a new `pi auth login google-ai-ultra --no-browser` session.
type StartInput struct {
	TargetAccountID string `json:"target_account_id,omitempty"`
	Label           string `json:"label,omitempty"`
	Note            string `json:"note,omitempty"`
	Activate        bool   `json:"activate"`
}

// SessionView is the safe, secret-free representation of an active or completed sign-in flow.
type SessionView struct {
	SessionID         string                  `json:"session_id"`
	Status            string                  `json:"status"`
	AuthURL           string                  `json:"auth_url,omitempty"`
	RedirectURI       string                  `json:"redirect_uri,omitempty"`
	UnpaidTermsNotice string                  `json:"unpaid_terms_notice"`
	UnpaidTermsURL    string                  `json:"unpaid_terms_url"`
	ExpiresAt         time.Time               `json:"expires_at"`
	Error             string                  `json:"error,omitempty"`
	Account           *pistore.ProfileSummary `json:"account,omitempty"`
}

type loginSession struct {
	mu                sync.Mutex
	id                string
	input             StartInput
	workDir           string
	proc              ptyProcess
	status            string
	authURL           string
	redirectURI       string
	expectedState     string
	unpaidNotice      string
	unpaidURL         string
	outputBuf         strings.Builder
	callbackSubmitted bool
	savedAccount      *pistore.ProfileSummary
	errMsg            string
	expiresAt         time.Time
	readyCh           chan struct{}
	readyOnce         sync.Once
	finishedCh        chan struct{}
	finishedOnce      sync.Once
}

func (s *loginSession) markReady() {
	s.readyOnce.Do(func() { close(s.readyCh) })
}

func (s *loginSession) markFinished() {
	s.markReady()
	s.finishedOnce.Do(func() { close(s.finishedCh) })
}

func (s *loginSession) viewLocked() SessionView {
	notice := s.unpaidNotice
	if notice == "" {
		notice = DefaultUnpaidTermsNotice
	}
	termsURL := s.unpaidURL
	if termsURL == "" {
		termsURL = DefaultUnpaidTermsURL
	}
	var accCopy *pistore.ProfileSummary
	if s.savedAccount != nil {
		cp := *s.savedAccount
		accCopy = &cp
	}
	return SessionView{
		SessionID:         s.id,
		Status:            s.status,
		AuthURL:           s.authURL,
		RedirectURI:       s.redirectURI,
		UnpaidTermsNotice: notice,
		UnpaidTermsURL:    termsURL,
		ExpiresAt:         s.expiresAt,
		Error:             s.errMsg,
		Account:           accCopy,
	}
}

// Manager coordinates browser-driven `pi auth login google-ai-ultra --no-browser` sessions.
type Manager struct {
	mu       sync.Mutex
	store    *pistore.Store
	starter  PTYStarter
	now      func() time.Time
	sessions map[string]*loginSession
}

func NewManager(store *pistore.Store, starter PTYStarter) *Manager {
	if starter == nil {
		starter = startPTYCommand
	}
	return &Manager{
		store:    store,
		starter:  starter,
		now:      func() time.Time { return time.Now().UTC() },
		sessions: make(map[string]*loginSession),
	}
}

// Start launches `pi auth login google-ai-ultra --no-browser` inside a fresh staging directory,
// waits until Pi prints Google's authorization URL (up to 30s), and returns the session view.
func (m *Manager) Start(input StartInput) (SessionView, error) {
	cfg := m.store.Config()
	piBinary := strings.TrimSpace(cfg.PiBinary)
	if piBinary == "" {
		return SessionView{}, errors.New("Pi binary was not found. Set pi_binary under plugins.configs.pi-ultra-cpa or add pi to PATH.")
	}

	now := m.now()
	m.cleanupExpired(now)

	workDir, err := os.MkdirTemp("", "pi-ultra-login-*")
	if err != nil {
		return SessionView{}, fmt.Errorf("create staging dir: %w", err)
	}
	_ = os.Chmod(workDir, 0o700)
	if err := os.WriteFile(filepath.Join(workDir, "auth.json"), []byte("{}\n"), 0o600); err != nil {
		_ = os.RemoveAll(workDir)
		return SessionView{}, fmt.Errorf("seed staging auth.json: %w", err)
	}

	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		_ = os.RemoveAll(workDir)
		return SessionView{}, err
	}
	sessionID := hex.EncodeToString(idBytes)

	proc, err := m.starter(piBinary, []string{"auth", "login", pistore.ProviderID, "--no-browser"}, buildAgentEnv(workDir, cfg.ProxyURL))
	if err != nil {
		_ = os.RemoveAll(workDir)
		return SessionView{}, fmt.Errorf("start pi auth login: %w", err)
	}

	sess := &loginSession{
		id:           sessionID,
		input:        input,
		workDir:      workDir,
		proc:         proc,
		status:       StatusStarting,
		unpaidNotice: DefaultUnpaidTermsNotice,
		unpaidURL:    DefaultUnpaidTermsURL,
		expiresAt:    now.Add(loginSessionTTL),
		readyCh:      make(chan struct{}),
		finishedCh:   make(chan struct{}),
	}

	m.mu.Lock()
	m.sessions[sessionID] = sess
	m.mu.Unlock()

	go m.monitorSession(sess)

	select {
	case <-sess.readyCh:
	case <-time.After(authURLWaitTimeout):
		_ = m.Cancel(sessionID)
		return SessionView{}, errors.New("timed out waiting for Pi to print the Google sign-in URL")
	}

	sess.mu.Lock()
	view := sess.viewLocked()
	sess.mu.Unlock()
	if view.Status == StatusError {
		return view, errors.New(view.Error)
	}
	return view, nil
}

// Status returns the current state of a login session.
func (m *Manager) Status(sessionID string) (SessionView, error) {
	now := m.now()
	m.mu.Lock()
	sess, ok := m.sessions[strings.TrimSpace(sessionID)]
	m.mu.Unlock()
	if !ok {
		return SessionView{}, errors.New("sign-in session was not found or has expired")
	}
	sess.mu.Lock()
	if now.After(sess.expiresAt) && sess.status != StatusConnected && sess.status != StatusError {
		sess.status = StatusError
		sess.errMsg = "sign-in session expired; start a new sign-in"
		go func() {
			_ = sess.proc.Close()
			_ = os.RemoveAll(sess.workDir)
		}()
	}
	view := sess.viewLocked()
	sess.mu.Unlock()
	return view, nil
}

// SubmitCallback validates a pasted loopback callback URL from the user's browser and hands it to
// the waiting `pi auth login` PTY process to complete the DPoP authorization-code exchange.
func (m *Manager) SubmitCallback(sessionID, rawCallbackURL string) (SessionView, error) {
	m.mu.Lock()
	sess, ok := m.sessions[strings.TrimSpace(sessionID)]
	m.mu.Unlock()
	if !ok {
		return SessionView{}, errors.New("sign-in session was not found or has expired")
	}

	now := m.now()
	sess.mu.Lock()
	if now.After(sess.expiresAt) && sess.status != StatusConnected {
		sess.status = StatusError
		sess.errMsg = "sign-in session expired; start a new sign-in"
		sess.mu.Unlock()
		_ = m.Cancel(sessionID)
		return SessionView{}, errors.New("sign-in session expired; start a new sign-in")
	}
	if sess.status == StatusConnected {
		view := sess.viewLocked()
		sess.mu.Unlock()
		return view, nil
	}
	if sess.status == StatusError {
		errMsg := sess.errMsg
		sess.mu.Unlock()
		return SessionView{}, errors.New(errMsg)
	}
	if sess.callbackSubmitted {
		sess.mu.Unlock()
		return SessionView{}, errors.New("a callback URL has already been submitted for this sign-in session")
	}
	expectedState := sess.expectedState
	expectedRedirect := sess.redirectURI
	sess.mu.Unlock()

	normalized, err := ValidateLoopbackCallbackURL(rawCallbackURL, expectedState, expectedRedirect)
	if err != nil {
		return SessionView{}, err
	}

	sess.mu.Lock()
	if m.now().After(sess.expiresAt) && sess.status != StatusConnected {
		sess.status = StatusError
		sess.errMsg = "sign-in session expired; start a new sign-in"
		sess.mu.Unlock()
		_ = m.Cancel(sessionID)
		return SessionView{}, errors.New("sign-in session expired; start a new sign-in")
	}
	if sess.status == StatusConnected {
		view := sess.viewLocked()
		sess.mu.Unlock()
		return view, nil
	}
	sess.callbackSubmitted = true
	sess.status = StatusExchanging
	sess.mu.Unlock()

	if _, err := sess.proc.Write([]byte(normalized + "\r")); err != nil {
		return SessionView{}, fmt.Errorf("send callback URL to Pi: %w", err)
	}

	select {
	case <-sess.finishedCh:
	case <-time.After(callbackExchangeTimeout):
		_ = m.Cancel(sessionID)
		return SessionView{}, errors.New("timed out waiting for Pi to finish exchanging the Google authorization code")
	}

	sess.mu.Lock()
	view := sess.viewLocked()
	sess.mu.Unlock()
	if view.Status == StatusError {
		return view, errors.New(view.Error)
	}
	return view, nil
}

// Cancel stops a running `pi auth login` subprocess and removes its temporary staging directory.
func (m *Manager) Cancel(sessionID string) error {
	m.mu.Lock()
	sess, ok := m.sessions[strings.TrimSpace(sessionID)]
	if ok {
		delete(m.sessions, strings.TrimSpace(sessionID))
	}
	m.mu.Unlock()
	if !ok {
		return nil
	}
	_ = sess.proc.Close()
	_ = os.RemoveAll(sess.workDir)
	return nil
}

// Shutdown terminates all active login subprocesses cleanly on plugin unload or quiesce.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	active := make([]*loginSession, 0, len(m.sessions))
	for id, sess := range m.sessions {
		active = append(active, sess)
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	for _, sess := range active {
		_ = sess.proc.Close()
		_ = os.RemoveAll(sess.workDir)
	}
}

func (m *Manager) cleanupExpired(now time.Time) {
	m.mu.Lock()
	var stale []*loginSession
	for id, sess := range m.sessions {
		sess.mu.Lock()
		expired := now.After(sess.expiresAt.Add(2 * time.Minute))
		done := sess.status == StatusConnected || sess.status == StatusError
		if expired || (done && now.After(sess.expiresAt)) {
			stale = append(stale, sess)
			delete(m.sessions, id)
		}
		sess.mu.Unlock()
	}
	m.mu.Unlock()
	for _, sess := range stale {
		_ = sess.proc.Close()
		_ = os.RemoveAll(sess.workDir)
	}
}

func (m *Manager) monitorSession(sess *loginSession) {
	defer func() {
		_ = sess.proc.Close()
		_ = os.RemoveAll(sess.workDir)
		sess.markFinished()
	}()

	buf := make([]byte, 4096)
	for {
		n, readErr := sess.proc.Read(buf)
		if n > 0 {
			chunk := string(buf[:n])
			sess.mu.Lock()
			if sess.outputBuf.Len() < 64*1024 {
				sess.outputBuf.WriteString(chunk)
			}
			plain := ansiPattern.ReplaceAllString(sess.outputBuf.String(), "")
			if sess.authURL == "" {
				if foundURL, redirectURI, state, ok := extractGoogleAuthorizeURL(plain); ok {
					sess.authURL = foundURL
					sess.redirectURI = redirectURI
					sess.expectedState = state
					if sess.status == StatusStarting {
						sess.status = StatusWaitingCallback
					}
					sess.markReady()
				}
			}
			sess.mu.Unlock()
		}
		if readErr != nil {
			if !errors.Is(readErr, io.EOF) {
				_ = readErr
			}
			break
		}
	}

	exitCode, _ := sess.proc.Wait()
	cred, catalog, loadErr := readStagedLoginResult(sess.workDir)

	sess.mu.Lock()
	defer sess.mu.Unlock()

	if exitCode == 0 && loadErr == nil {
		saved, saveErr := m.store.SaveLogin(pistore.SaveLoginInput{
			TargetAccountID: sess.input.TargetAccountID,
			Label:           sess.input.Label,
			Note:            sess.input.Note,
			Activate:        sess.input.Activate,
			Credential:      cred,
			ModelsCatalog:   catalog,
		}, m.now())
		if saveErr != nil {
			sess.status = StatusError
			sess.errMsg = "save Pi Google AI Ultra account: " + saveErr.Error()
			return
		}
		sess.savedAccount = &saved
		sess.status = StatusConnected
		sess.errMsg = ""
		return
	}

	cleaned := extractFailureLine(sess.outputBuf.String())
	if cleaned == "" {
		if loadErr != nil && exitCode == 0 {
			cleaned = loadErr.Error()
		} else {
			cleaned = fmt.Sprintf("Pi sign-in exited with code %d", exitCode)
		}
	}
	sess.status = StatusError
	sess.errMsg = cleaned
}

func extractGoogleAuthorizeURL(plain string) (authURL, redirectURI, state string, ok bool) {
	sub := authURLRegex.FindStringSubmatch(plain)
	if len(sub) < 2 {
		return "", "", "", false
	}
	match := strings.TrimRight(sub[1], ".,);]")
	parsed, err := url.Parse(match)
	if err != nil || parsed.Scheme != "https" || !strings.EqualFold(parsed.Hostname(), "accounts.google.com") {
		return "", "", "", false
	}
	q := parsed.Query()
	redirectURI = strings.TrimSpace(q.Get("redirect_uri"))
	state = strings.TrimSpace(q.Get("state"))
	if redirectURI == "" || state == "" {
		return "", "", "", false
	}
	return parsed.String(), redirectURI, state, true
}

// ValidateLoopbackCallbackURL normalizes a browser-copied loopback callback URL (adding http:// when
// the browser address bar omitted it) and verifies its host, code/error parameters, and OAuth state.
func ValidateLoopbackCallbackURL(raw, expectedState, expectedRedirect string) (string, error) {
	compact := strings.Join(strings.Fields(raw), "")
	if compact == "" {
		return "", errors.New("paste the final loopback callback URL from your browser's address bar")
	}
	if !strings.HasPrefix(strings.ToLower(compact), "http://") && !strings.HasPrefix(strings.ToLower(compact), "https://") {
		compact = "http://" + compact
	}
	parsed, err := url.Parse(compact)
	if err != nil || parsed.Host == "" {
		return "", errors.New("enter a valid loopback callback URL such as http://127.0.0.1:<port>/oauth2callback?code=...")
	}
	host := strings.ToLower(parsed.Hostname())
	ip := net.ParseIP(host)
	isLoopback := host == "localhost" || (ip != nil && ip.IsLoopback())
	if !isLoopback {
		return "", errors.New("callback URL must point to 127.0.0.1 or localhost")
	}
	if expectedRedirect != "" {
		if exp, expErr := url.Parse(expectedRedirect); expErr == nil {
			if exp.Port() != "" && parsed.Port() != "" && exp.Port() != parsed.Port() {
				return "", fmt.Errorf("callback URL port %s does not match this sign-in session's port %s (make sure you pasted the URL from the latest sign-in link)", parsed.Port(), exp.Port())
			}
		}
	}
	q := parsed.Query()
	if oauthErr := strings.TrimSpace(q.Get("error")); oauthErr != "" {
		if oauthErr == "access_denied" {
			return "", errors.New("Google sign-in was canceled (access_denied)")
		}
		return "", fmt.Errorf("Google sign-in returned an error: %s", SanitizeOutput(oauthErr))
	}
	if strings.TrimSpace(q.Get("code")) == "" {
		return "", errors.New("callback URL is missing the authorization code (?code=...)")
	}
	if expectedState != "" && strings.TrimSpace(q.Get("state")) != expectedState {
		return "", errors.New("callback URL state does not match this sign-in session; open the current Google link and try again")
	}
	return parsed.String(), nil
}

func readStagedLoginResult(workDir string) (pistore.OAuthCredential, json.RawMessage, error) {
	rawAuth, err := os.ReadFile(filepath.Join(workDir, "auth.json"))
	if err != nil {
		return pistore.OAuthCredential{}, nil, fmt.Errorf("read staged auth.json: %w", err)
	}
	var authDoc map[string]json.RawMessage
	if err := json.Unmarshal(rawAuth, &authDoc); err != nil {
		return pistore.OAuthCredential{}, nil, fmt.Errorf("decode staged auth.json: %w", err)
	}
	rawCred, ok := authDoc[pistore.ProviderID]
	if !ok {
		return pistore.OAuthCredential{}, nil, errors.New("Pi did not write a google-ai-ultra credential")
	}
	var cred pistore.OAuthCredential
	if err := json.Unmarshal(rawCred, &cred); err != nil {
		return pistore.OAuthCredential{}, nil, fmt.Errorf("decode google-ai-ultra credential: %w", err)
	}
	if err := cred.Validate(); err != nil {
		return pistore.OAuthCredential{}, nil, err
	}

	var catalog json.RawMessage
	if rawModels, err := os.ReadFile(filepath.Join(workDir, "models-store.json")); err == nil {
		var modelsDoc map[string]json.RawMessage
		if json.Unmarshal(rawModels, &modelsDoc) == nil {
			catalog = modelsDoc[pistore.ProviderID]
		}
	}
	return cred, catalog, nil
}

func extractFailureLine(rawOutput string) string {
	sanitized := SanitizeOutput(rawOutput)
	lines := strings.Split(sanitized, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" || strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
			continue
		}
		lower := strings.ToLower(line)
		if strings.Contains(lower, "failed") || strings.Contains(lower, "error") ||
			strings.Contains(lower, "mismatch") || strings.Contains(lower, "canceled") ||
			strings.Contains(lower, "cancelled") || strings.Contains(lower, "did not grant") ||
			strings.Contains(lower, "requires an interactive terminal") {
			return line
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" && !strings.HasPrefix(line, "Open this URL") && !strings.HasPrefix(line, "Continue with Google") {
			return line
		}
	}
	return ""
}
