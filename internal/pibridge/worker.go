package pibridge

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/piruntime"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
)

//go:embed worker.mjs
var embeddedWorkerScript []byte

// CredCommitFunc durably commits a refreshed credential under (accountID, grantGeneration) CAS
// before the Node worker's AuthStorage.modify transaction resolves.
type CredCommitFunc func(accountID string, grantGeneration uint64, updated ultravault.PiCredential) error

// InitInfo captures the handshake metadata returned when a warm Node worker starts.
type InitInfo struct {
	PiVersion   string                   `json:"pi_version"`
	NodeVersion string                   `json:"node_version"`
	Models      []piruntime.CatalogModel `json:"models"`
}

// HTTPResponseEvent reports the upstream HTTP status and headers observed by Pi's ModelRuntime.onResponse.
type HTTPResponseEvent struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
}

// StreamChatInput carries one normalized Pi ModelRuntime.streamSimple invocation.
type StreamChatInput struct {
	AccountID       string                  `json:"account_id"`
	GrantGeneration uint64                  `json:"grant_generation"`
	Credential      ultravault.PiCredential `json:"credential"`
	PhysicalModelID string                  `json:"physical_model_id"`
	Context         any                     `json:"context"`
	Reasoning       string                  `json:"reasoning,omitempty"`
	MaxTokens       int                     `json:"max_tokens,omitempty"`
	ToolChoice      string                  `json:"tool_choice,omitempty"`
	BaseURLOverride string                  `json:"base_url_override,omitempty"`
}

// StreamChatResult is Pi's authoritative terminal AssistantMessage state.
type StreamChatResult struct {
	HTTPStatus    int               `json:"http_status"`
	HTTPHeaders   map[string]string `json:"http_headers"`
	StopReason    string            `json:"stop_reason"`
	RawStopReason string            `json:"raw_stop_reason"`
	ErrorMessage  string            `json:"error_message"`
	ResponseID    string            `json:"response_id"`
	Usage         json.RawMessage   `json:"usage"`
	Content       []json.RawMessage `json:"content"`
}

// QuotaHTTPResult is the raw response from generativelanguage.googleapis.com/v1alpha:getUsagePerUserQuota.
type QuotaHTTPResult struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
}

type LoginNotifyPayload struct {
	Type        string `json:"type"`
	URL         string `json:"url,omitempty"`
	RedirectURI string `json:"redirectUri,omitempty"`
	Message     string `json:"message,omitempty"`
}

type LoginPromptPayload struct {
	Message     string `json:"message,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
}

const perCallEventQueueCap = 2048

type pendingCall struct {
	events     chan wireEnvelope
	done       chan wireEnvelope
	overflowed atomic.Bool
	abortSent  atomic.Bool
}

// Worker supervises one persistent warm Node.js sidecar process bound to one proxy policy.
type Worker struct {
	nodePath   string
	pkgDir     string
	proxyURL   string
	onCommit   CredCommitFunc
	scriptPath string

	cmd        *exec.Cmd
	stdin      io.WriteCloser
	writeMu    sync.Mutex
	jobCleanup func()
	preCleanup func()

	seq     atomic.Uint64
	mu      sync.Mutex
	pending map[string]*pendingCall
	closed  bool
	closeEr error
	doneCh  chan struct{}
	waitCh  chan struct{}
	info    InitInfo

	stderrTailMu sync.Mutex
	stderrLines  []string
}

func startWorker(ctx context.Context, nodePath, pkgDir, proxyURL, scratchDir string, onCommit CredCommitFunc) (*Worker, error) {
	nodePath = strings.TrimSpace(nodePath)
	pkgDir = strings.TrimSpace(pkgDir)
	if nodePath == "" || pkgDir == "" {
		return nil, errors.New("Node.js and @earendil-works/pi-coding-agent paths are required")
	}
	if absNode, err := filepath.Abs(nodePath); err == nil {
		nodePath = absNode
	}
	if absPkg, err := filepath.Abs(pkgDir); err == nil {
		pkgDir = absPkg
	}
	if strings.TrimSpace(scratchDir) == "" {
		scratchDir = os.TempDir()
	}
	if absScratch, err := filepath.Abs(scratchDir); err == nil {
		scratchDir = absScratch
	}
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		return nil, fmt.Errorf("create bridge scratch dir: %w", err)
	}
	scriptFile, err := os.CreateTemp(scratchDir, "google-ultra-pi-worker-*.mjs")
	if err != nil {
		return nil, fmt.Errorf("create worker script: %w", err)
	}
	scriptPath, err := filepath.Abs(scriptFile.Name())
	if err != nil {
		scriptPath = scriptFile.Name()
	}
	if err := scriptFile.Chmod(0o600); err != nil {
		_ = scriptFile.Close()
		_ = os.Remove(scriptPath)
		return nil, err
	}
	if _, err := scriptFile.Write(embeddedWorkerScript); err != nil {
		_ = scriptFile.Close()
		_ = os.Remove(scriptPath)
		return nil, err
	}
	if err := scriptFile.Close(); err != nil {
		_ = os.Remove(scriptPath)
		return nil, err
	}

	cmd := exec.Command(nodePath, scriptPath)
	cmd.Dir = filepath.Dir(pkgDir)
	cmd.Env = buildCleanWorkerEnv(proxyURL)

	preClean, err := configureChildProcess(cmd)
	if err != nil {
		_ = os.Remove(scriptPath)
		return nil, err
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		preClean()
		_ = os.Remove(scriptPath)
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		preClean()
		_ = os.Remove(scriptPath)
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		preClean()
		_ = os.Remove(scriptPath)
		return nil, err
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		preClean()
		_ = os.Remove(scriptPath)
		return nil, fmt.Errorf("start Pi Node sidecar: %w", err)
	}
	jobClean, jobErr := postStartChildProcess(cmd)
	if jobErr != nil {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		preClean()
		_ = os.Remove(scriptPath)
		return nil, jobErr
	}

	w := &Worker{
		nodePath:   nodePath,
		pkgDir:     pkgDir,
		proxyURL:   proxyURL,
		onCommit:   onCommit,
		scriptPath: scriptPath,
		cmd:        cmd,
		stdin:      stdin,
		jobCleanup: jobClean,
		preCleanup: preClean,
		pending:    make(map[string]*pendingCall),
		doneCh:     make(chan struct{}),
		waitCh:     make(chan struct{}),
	}

	go w.drainStderr(stderr)
	go w.readLoop(stdout)
	go w.waitLoop()

	initCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var initRes InitInfo
	err = w.call(initCtx, "init", map[string]any{
		"pkg_dir":   pkgDir,
		"proxy_url": proxyURL,
	}, nil, &initRes)
	if err != nil {
		_ = w.Close(3 * time.Second)
		return nil, fmt.Errorf("initialize Pi sidecar worker: %w", err)
	}
	w.info = initRes
	return w, nil
}

// buildCleanWorkerEnv strips ambient proxy environment variables so Pi's ??= proxy assignment
// honors the explicit plugin/account proxy policy rather than a stray shell environment variable.
func buildCleanWorkerEnv(proxyURL string) []string {
	proxyURL = strings.TrimSpace(proxyURL)
	base := os.Environ()
	out := make([]string, 0, len(base)+4)
	for _, entry := range base {
		k, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch strings.ToUpper(strings.TrimSpace(k)) {
		case "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "NO_PROXY=127.0.0.1,localhost,::1", "no_proxy=127.0.0.1,localhost,::1")
	if proxyURL != "" {
		out = append(out,
			"HTTPS_PROXY="+proxyURL,
			"https_proxy="+proxyURL,
			"HTTP_PROXY="+proxyURL,
			"http_proxy="+proxyURL,
		)
	}
	return out
}

func (w *Worker) Info() InitInfo {
	return w.info
}

func (w *Worker) Alive() bool {
	select {
	case <-w.doneCh:
		return false
	default:
		return true
	}
}

func (w *Worker) FetchQuota(ctx context.Context, accountID string, grantGeneration uint64, cred ultravault.PiCredential, quotaURL string) (QuotaHTTPResult, error) {
	var res QuotaHTTPResult
	err := w.call(ctx, "fetch_quota", map[string]any{
		"account_id":       accountID,
		"grant_generation": grantGeneration,
		"credential":       cred,
		"quota_url":        quotaURL,
	}, nil, &res)
	return res, err
}

func (w *Worker) StreamChat(
	ctx context.Context,
	in StreamChatInput,
	onHTTPResp func(HTTPResponseEvent),
	onProviderEvent func(json.RawMessage),
) (StreamChatResult, error) {
	var res StreamChatResult
	err := w.call(ctx, "stream_chat", in, func(ev wireEnvelope) {
		switch ev.Event {
		case "http_response":
			if onHTTPResp != nil {
				var hr HTTPResponseEvent
				if json.Unmarshal(ev.Payload, &hr) == nil {
					onHTTPResp(hr)
				}
			}
		case "provider_event":
			if onProviderEvent != nil && len(ev.Payload) > 0 {
				cp := make(json.RawMessage, len(ev.Payload))
				copy(cp, ev.Payload)
				onProviderEvent(cp)
			}
		}
	}, &res)
	return res, err
}

func (w *Worker) RunLogin(
	ctx context.Context,
	sessionID string,
	onNotify func(LoginNotifyPayload),
	onPrompt func(LoginPromptPayload),
) (ultravault.PiCredential, error) {
	var res struct {
		Credential ultravault.PiCredential `json:"credential"`
	}
	err := w.call(ctx, "login_start", map[string]any{"session_id": sessionID}, func(ev wireEnvelope) {
		switch ev.Event {
		case "login_notify":
			if onNotify != nil {
				var p LoginNotifyPayload
				if json.Unmarshal(ev.Payload, &p) == nil {
					onNotify(p)
				}
			}
		case "login_prompt":
			if onPrompt != nil {
				var p LoginPromptPayload
				if json.Unmarshal(ev.Payload, &p) == nil {
					onPrompt(p)
				}
			}
		}
	}, &res)
	if err != nil {
		return ultravault.PiCredential{}, err
	}
	if err := res.Credential.Validate(); err != nil {
		return ultravault.PiCredential{}, err
	}
	return res.Credential, nil
}

func (w *Worker) SubmitLoginCallback(ctx context.Context, sessionID, callbackURL string) error {
	var ack map[string]any
	return w.call(ctx, "login_submit", map[string]any{
		"session_id":   sessionID,
		"callback_url": callbackURL,
	}, nil, &ack)
}

func (w *Worker) CancelLogin(ctx context.Context, sessionID string) error {
	var ack map[string]any
	return w.call(ctx, "login_cancel", map[string]any{
		"session_id": sessionID,
	}, nil, &ack)
}

// Close settles in-flight Pi credential refreshes via the shutdown RPC before closing stdin.
// Pi's upstream token refresh timeout is 15s, so timeout defaults to 16s when unset.
func (w *Worker) Close(timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 16 * time.Second
	}
	rpcBudget := timeout
	if rpcBudget > 16*time.Second {
		rpcBudget = 16 * time.Second
	}
	if w.Alive() {
		shutCtx, cancel := context.WithTimeout(context.Background(), rpcBudget)
		var ack map[string]any
		_ = w.call(shutCtx, "shutdown", map[string]any{}, nil, &ack)
		cancel()
	}
	w.writeMu.Lock()
	_ = w.stdin.Close()
	w.writeMu.Unlock()

	killWait := 2 * time.Second
	if timeout < killWait {
		killWait = timeout
	}
	select {
	case <-w.waitCh:
	case <-time.After(killWait):
		if w.cmd != nil && w.cmd.Process != nil {
			_ = w.cmd.Process.Kill()
		}
		<-w.waitCh
	}
	return nil
}

func (w *Worker) call(ctx context.Context, op string, params any, onEvent func(wireEnvelope), out any) error {
	id := fmt.Sprintf("g_%d", w.seq.Add(1))
	pc := &pendingCall{
		events: make(chan wireEnvelope, perCallEventQueueCap),
		done:   make(chan wireEnvelope, 1),
	}

	w.mu.Lock()
	if w.closed {
		err := w.closeEr
		w.mu.Unlock()
		if err == nil {
			err = errors.New("pi runtime worker is closed")
		}
		return err
	}
	w.pending[id] = pc
	w.mu.Unlock()

	defer func() {
		w.mu.Lock()
		delete(w.pending, id)
		w.mu.Unlock()
	}()

	rawParams, err := json.Marshal(params)
	if err != nil {
		return err
	}
	// Atomically check ctx.Err() under writeMu so a context cancelled during json.Marshal
	// never transmits a request frame across the pipe after Mode B -> Mode A cancellation.
	if err := w.sendFrameIfContextLive(ctx, wireEnvelope{
		Type:   "req",
		ID:     id,
		Op:     op,
		Params: rawParams,
	}); err != nil {
		return err
	}

	finishWithResponse := func(res wireEnvelope) error {
		for {
			select {
			case ev := <-pc.events:
				if !pc.overflowed.Load() && onEvent != nil {
					onEvent(ev)
				}
			default:
				if pc.overflowed.Load() {
					return errors.New("pi runtime stream event queue overflowed due to slow downstream consumer")
				}
				if !res.OK {
					msg := strings.TrimSpace(res.Error)
					if msg == "" {
						msg = "pi runtime worker call failed"
					}
					return errors.New(msg)
				}
				if out != nil && len(res.Result) > 0 {
					if err := json.Unmarshal(res.Result, out); err != nil {
						return fmt.Errorf("decode worker %s result: %w", op, err)
					}
				}
				return nil
			}
		}
	}

	for {
		select {
		case ev := <-pc.events:
			if !pc.overflowed.Load() && onEvent != nil {
				onEvent(ev)
			}
		case res := <-pc.done:
			return finishWithResponse(res)
		case <-ctx.Done():
			if op == "stream_chat" && pc.abortSent.CompareAndSwap(false, true) {
				rawAbort, _ := json.Marshal(map[string]any{"target_id": id})
				_ = w.sendFrame(wireEnvelope{
					Type:   "req",
					ID:     fmt.Sprintf("abort_%s", id),
					Op:     "abort",
					Params: rawAbort,
				})
			}
			return ctx.Err()
		case <-w.doneCh:
			select {
			case res := <-pc.done:
				return finishWithResponse(res)
			default:
			}
			w.mu.Lock()
			cerr := w.closeEr
			w.mu.Unlock()
			if cerr != nil {
				return cerr
			}
			return errors.New("pi runtime worker terminated unexpectedly")
		}
	}
}

func (w *Worker) sendFrameIfContextLive(ctx context.Context, env wireEnvelope) error {
	// Pre-encode the entire binary GUP1 frame before acquiring writeMu so zero json.Marshal work
	// sits between the final ctx.Err() check and the atomic write to w.stdin!
	buf, err := encodeFrame(env)
	if err != nil {
		return err
	}
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err = w.stdin.Write(buf)
	return err
}

// AbortAllStreams synchronously aborts only stream_chat requests allocated at or before the current sequence
// cutoff, guaranteeing that any stream started after AbortAllStreams returns can never be cancelled by it.
func (w *Worker) AbortAllStreams() {
	if !w.Alive() {
		return
	}
	cutoff := w.seq.Load()
	if cutoff == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var ack map[string]any
	_ = w.call(ctx, "abort_all_streams", map[string]any{"max_seq": cutoff}, nil, &ack)
}

func (w *Worker) sendFrame(env wireEnvelope) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()
	return writeFrame(w.stdin, env)
}

func (w *Worker) readLoop(stdout io.Reader) {
	var loopErr error
	for {
		frame, err := readFrame(stdout)
		if err != nil {
			if !errors.Is(err, io.EOF) {
				loopErr = err
			}
			break
		}
		switch frame.Type {
		case "event":
			w.mu.Lock()
			pc := w.pending[frame.ID]
			w.mu.Unlock()
			if pc != nil {
				select {
				case pc.events <- frame:
				default:
					pc.overflowed.Store(true)
					if pc.abortSent.CompareAndSwap(false, true) {
						go func(callID string) {
							rawAbort, _ := json.Marshal(map[string]any{"target_id": callID})
							_ = w.sendFrame(wireEnvelope{
								Type:   "req",
								ID:     "overflow_" + callID,
								Op:     "abort",
								Params: rawAbort,
							})
						}(frame.ID)
					}
				}
			}
		case "res":
			w.mu.Lock()
			pc := w.pending[frame.ID]
			w.mu.Unlock()
			if pc != nil {
				select {
				case pc.done <- frame:
				default:
				}
			}
		case "host_req":
			go w.handleHostReq(frame)
		}
	}

	if loopErr != nil && w.cmd != nil && w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
	}
	w.failAll(loopErr)
}

func (w *Worker) handleHostReq(req wireEnvelope) {
	switch req.Op {
	case "cred_commit":
		var payload struct {
			AccountID       string                  `json:"account_id"`
			GrantGeneration uint64                  `json:"grant_generation"`
			Credential      ultravault.PiCredential `json:"credential"`
		}
		if err := json.Unmarshal(req.Params, &payload); err != nil {
			_ = w.sendFrame(wireEnvelope{Type: "host_res", ID: req.ID, OK: false, Error: err.Error()})
			return
		}
		if w.onCommit != nil {
			if err := w.onCommit(payload.AccountID, payload.GrantGeneration, payload.Credential); err != nil {
				_ = w.sendFrame(wireEnvelope{Type: "host_res", ID: req.ID, OK: false, Error: err.Error()})
				return
			}
		}
		rawAck, _ := json.Marshal(map[string]any{"committed": true})
		_ = w.sendFrame(wireEnvelope{Type: "host_res", ID: req.ID, OK: true, Result: rawAck})
	default:
		_ = w.sendFrame(wireEnvelope{Type: "host_res", ID: req.ID, OK: false, Error: "unsupported host op"})
	}
}

// drainStderr reads lines continuously using ReadSlice so lines larger than 64 KiB
// never terminate the reader loop or cause EPIPE in the Node child process.
func (w *Worker) drainStderr(stderr io.Reader) {
	reader := bufio.NewReaderSize(stderr, 32*1024)
	skipUntilNewline := false
	for {
		slice, err := reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if !skipUntilNewline {
				line := sanitizeDiagnosticLine(string(slice))
				w.appendStderrTail(line)
			}
			skipUntilNewline = true
			continue
		}
		if len(slice) > 0 && !skipUntilNewline {
			w.appendStderrTail(sanitizeDiagnosticLine(string(slice)))
		}
		skipUntilNewline = false
		if err != nil {
			return
		}
	}
}

func (w *Worker) appendStderrTail(line string) {
	if line == "" {
		return
	}
	w.stderrTailMu.Lock()
	w.stderrLines = append(w.stderrLines, line)
	if len(w.stderrLines) > 12 {
		w.stderrLines = w.stderrLines[len(w.stderrLines)-12:]
	}
	w.stderrTailMu.Unlock()
}

func sanitizeDiagnosticLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	for _, secretMarker := range []string{
		"access_token", "refresh_token", "client_secret", "authorization",
		"bearer ", "ya29.", "eyjh", "code=", "state=", "dpop", "oauth2callback",
	} {
		if strings.Contains(lower, secretMarker) {
			return "[redacted sidecar auth diagnostic]"
		}
	}
	if len(s) > 240 {
		s = s[:240]
	}
	return s
}

func (w *Worker) waitLoop() {
	waitErr := w.cmd.Wait()
	if w.jobCleanup != nil {
		w.jobCleanup()
	}
	if w.preCleanup != nil {
		w.preCleanup()
	}
	if w.scriptPath != "" {
		_ = os.Remove(w.scriptPath)
	}
	w.stderrTailMu.Lock()
	tail := strings.Join(w.stderrLines, " | ")
	w.stderrTailMu.Unlock()

	var err error
	if waitErr != nil {
		if tail != "" {
			err = fmt.Errorf("pi sidecar exited (%v): %s", waitErr, tail)
		} else {
			err = fmt.Errorf("pi sidecar exited: %w", waitErr)
		}
	}
	w.failAll(err)
	close(w.waitCh)
}

func (w *Worker) failAll(err error) {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	if err != nil {
		w.closeEr = err
	} else {
		w.closeEr = errors.New("pi runtime worker closed")
	}
	close(w.doneCh)
	w.mu.Unlock()
}

// Pool manages warm Node sidecar workers keyed by (nodePath, pkgDir, revision, proxyURL),
// tracking lifecycle epochs so startups racing with QuiesceAndStop are never admitted after Reopen.
type Pool struct {
	mu         sync.Mutex
	cond       *sync.Cond
	scratchDir string
	onCommit   CredCommitFunc
	stopping   bool
	epoch      uint64
	starting   int
	workers    map[string]*Worker
}

func NewPool(scratchDir string, onCommit CredCommitFunc) *Pool {
	p := &Pool{
		scratchDir: scratchDir,
		onCommit:   onCommit,
		epoch:      1,
		workers:    make(map[string]*Worker),
	}
	p.cond = sync.NewCond(&p.mu)
	return p
}

func (p *Pool) SetScratchDir(dir string) {
	p.mu.Lock()
	p.scratchDir = dir
	p.mu.Unlock()
}

func (p *Pool) Reopen() {
	p.mu.Lock()
	if p.stopping {
		p.stopping = false
		p.epoch++
	}
	p.mu.Unlock()
}

func (p *Pool) Acquire(ctx context.Context, nodePath, pkgDir string, revision int64, proxyURL string) (*Worker, error) {
	key := nodePath + "\x00" + pkgDir + "\x00" + strconv.FormatInt(revision, 10) + "\x00" + strings.TrimSpace(proxyURL)

	p.mu.Lock()
	if p.stopping {
		p.mu.Unlock()
		return nil, errors.New("pi runtime pool is quiescing")
	}
	if existing, ok := p.workers[key]; ok {
		if existing.Alive() {
			p.mu.Unlock()
			return existing, nil
		}
		delete(p.workers, key)
	}
	startEpoch := p.epoch
	p.starting++
	scratch := p.scratchDir
	commitFn := p.onCommit
	p.mu.Unlock()

	created, err := startWorker(ctx, nodePath, pkgDir, strings.TrimSpace(proxyURL), scratch, commitFn)

	p.mu.Lock()
	p.starting--
	p.cond.Broadcast()
	if err != nil {
		p.mu.Unlock()
		return nil, err
	}
	if p.stopping || p.epoch != startEpoch {
		p.mu.Unlock()
		_ = created.Close(3 * time.Second)
		return nil, errors.New("pi runtime pool quiesced during worker startup")
	}
	if winner, ok := p.workers[key]; ok && winner.Alive() {
		p.mu.Unlock()
		_ = created.Close(3 * time.Second)
		return winner, nil
	}
	// Evict any older revision workers for the same (nodePath, pkgDir, proxyURL).
	prefix := nodePath + "\x00" + pkgDir + "\x00"
	suffix := "\x00" + strings.TrimSpace(proxyURL)
	var stale []*Worker
	for k, w := range p.workers {
		if k != key && strings.HasPrefix(k, prefix) && strings.HasSuffix(k, suffix) {
			stale = append(stale, w)
			delete(p.workers, k)
		}
	}
	p.workers[key] = created
	p.mu.Unlock()

	for _, old := range stale {
		go func(wk *Worker) { _ = wk.Close(16 * time.Second) }(old)
	}
	return created, nil
}

// AbortAllStreams synchronously aborts in-flight streams allocated before this call across all warm workers.
func (p *Pool) AbortAllStreams() {
	p.mu.Lock()
	active := make([]*Worker, 0, len(p.workers))
	for _, w := range p.workers {
		if w.Alive() {
			active = append(active, w)
		}
	}
	p.mu.Unlock()

	var wg sync.WaitGroup
	for _, w := range active {
		wg.Add(1)
		go func(wk *Worker) {
			defer wg.Done()
			wk.AbortAllStreams()
		}(w)
	}
	wg.Wait()
}

// QuiesceAndStop closes admission, waits for any in-flight worker starts to finish,
// and settles credential writes across all active workers within timeout.
func (p *Pool) QuiesceAndStop(timeout time.Duration) {
	if timeout <= 0 {
		timeout = 16 * time.Second
	}
	p.mu.Lock()
	p.stopping = true
	p.epoch++
	for p.starting > 0 {
		p.cond.Wait()
	}
	active := make([]*Worker, 0, len(p.workers))
	for k, w := range p.workers {
		active = append(active, w)
		delete(p.workers, k)
	}
	p.mu.Unlock()

	var wg sync.WaitGroup
	for _, w := range active {
		wg.Add(1)
		go func(wk *Worker) {
			defer wg.Done()
			_ = wk.Close(timeout)
		}(w)
	}
	wg.Wait()
}
