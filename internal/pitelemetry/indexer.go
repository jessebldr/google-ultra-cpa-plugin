package pitelemetry

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pistore"
)

var (
	providerMarker     = []byte(pistore.ProviderID)
	allowanceRegex     = regexp.MustCompile(`(?i)monthly google ai ultra allowance|reached (?:your monthly|today's) .*?(?:allowance|limit)|(?:tokens|requests|usage|allowance) per (?:month|day)`)
	resetsInRegex      = regexp.MustCompile(`(?i)resets in\s+(?:(\d+)d\s*)?(?:(\d+)h\s*)?(?:(\d+)m)?`)
	rateLimitRegex     = regexp.MustCompile(`(?i)\b429\b|rate[ _-]?limit|resource_exhausted|quota`)
	authInvalidRegex   = regexp.MustCompile(`(?i)\b401\b|no longer valid|run /login to sign in again|invalid_grant|unauthorized_client|insufficient authentication scopes`)
	redactEmailPattern = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`)
	redactTokenPattern = regexp.MustCompile(`(?i)\b(ya29\.[A-Za-z0-9._-]+|1//[A-Za-z0-9._-]+|Bearer\s+[^\s"',}]+)`)
	redactPathPattern  = regexp.MustCompile(`(?:(?:/home|/Users|/root|/tmp|/var/folders|/private/tmp|/private/var)/[^\s"':;,)]+|[A-Za-z]:\\[^\s"':;,)]+)`)
	redactURLPattern   = regexp.MustCompile(`(?i)\bhttps?://([^\s/"':;,)]+)([^\s"':;,)]*)`)
)

const (
	ErrorNone               = ""
	ErrorAllowanceExhausted = "allowance_exhausted"
	ErrorRateLimited        = "rate_limited"
	ErrorAuthInvalid        = "auth_invalid"
	ErrorOther              = "other_error"

	headerSampleBytes = 4096
	maxSessionFileAge = 40 * 24 * time.Hour
)

// WindowCounters aggregates local Pi session usage within one rolling or monthly window.
type WindowCounters struct {
	Requests       int64 `json:"requests"`
	FailedRequests int64 `json:"failed_requests"`
	InputTokens    int64 `json:"input_tokens"`
	OutputTokens   int64 `json:"output_tokens"`
	CachedTokens   int64 `json:"cached_tokens"`
	ThinkingTokens int64 `json:"thinking_tokens"`
	TotalTokens    int64 `json:"total_tokens"`
	RateLimit429   int64 `json:"rate_limit_429"`
	AuthErrors     int64 `json:"auth_errors"`
}

// ModelCounters breaks down monthly usage by model ID.
type ModelCounters struct {
	ModelID        string `json:"model_id"`
	Requests       int64  `json:"requests"`
	InputTokens    int64  `json:"input_tokens"`
	OutputTokens   int64  `json:"output_tokens"`
	CachedTokens   int64  `json:"cached_tokens"`
	ThinkingTokens int64  `json:"thinking_tokens"`
	TotalTokens    int64  `json:"total_tokens"`
}

// ErrorSummary records observed 429 / auth failures and timestamps without leaking secrets.
type ErrorSummary struct {
	Burst429Count      int64     `json:"burst_429_count"`
	Allowance429Count  int64     `json:"allowance_429_count"`
	AuthErrorCount     int64     `json:"auth_error_count"`
	OtherErrorCount    int64     `json:"other_error_count"`
	Last429At          time.Time `json:"last_429_at,omitzero"`
	Last429Kind        string    `json:"last_429_kind,omitempty"`
	ObservedResetAt    time.Time `json:"observed_reset_at,omitzero"`
	LastAuthErrorAt    time.Time `json:"last_auth_error_at,omitzero"`
	LastAllowanceErrAt time.Time `json:"last_allowance_error_at,omitzero"`
	LastBurst429At     time.Time `json:"last_burst_429_at,omitzero"`
	LastErrorAt        time.Time `json:"last_error_at,omitzero"`
	LastErrorMessage   string    `json:"last_error_message,omitempty"`
}

// UsageRollup holds all 5 required time windows plus model breakdown and error history.
type UsageRollup struct {
	Last1m       WindowCounters  `json:"last_1m"`
	Last5h       WindowCounters  `json:"last_5h"`
	Last24h      WindowCounters  `json:"last_24h"`
	Last7d       WindowCounters  `json:"last_7d"`
	CurrentMonth WindowCounters  `json:"current_month"`
	CycleStart   time.Time       `json:"cycle_start"`
	Models       []ModelCounters `json:"models,omitempty"`
	Errors       ErrorSummary    `json:"errors"`
	LastTurnAt   time.Time       `json:"last_turn_at,omitzero"`
}

// Report contains fleet-wide and per-account local usage rollups.
type Report struct {
	IndexedFiles int                    `json:"indexed_files"`
	TotalTurns   int64                  `json:"total_turns"`
	Fleet        UsageRollup            `json:"fleet"`
	Unattributed UsageRollup            `json:"unattributed"`
	ByAccount    map[string]UsageRollup `json:"by_account"`
}

type turnEvent struct {
	timestampMs  int64
	model        string
	input        int64
	output       int64
	cached       int64
	thinking     int64
	total        int64
	failed       bool
	errorKind    string
	errorSummary string
	resetAtMs    int64
}

type cachedFile struct {
	offset    int64
	size      int64
	mtimeNano int64
	headLen   int
	headHash  [32]byte
	tailLen   int
	tailHash  [32]byte
	events    []turnEvent
}

// Indexer incrementally indexes Pi session .jsonl files from disk.
type Indexer struct {
	mu    sync.Mutex
	files map[string]cachedFile
}

func NewIndexer() *Indexer {
	return &Indexer{
		files: make(map[string]cachedFile),
	}
}

func (idx *Indexer) ClearCache() {
	idx.mu.Lock()
	idx.files = make(map[string]cachedFile)
	idx.mu.Unlock()
}

type scanWork struct {
	path      string
	size      int64
	mtimeNano int64
	prev      cachedFile
	hasPrev   bool
}

// Collect scans matching session files (skipping unmodified files, tailing appended bytes on
// growing active session files, and parsing cold files in parallel) and attributes each
// google-ai-ultra assistant turn to Fleet and to the account active at its timestamp.
func (idx *Indexer) Collect(
	globs []string,
	activations []pistore.ActivationWindow,
	accounts []pistore.ProfileSummary,
	cycleResetHints map[string]time.Time,
	now time.Time,
) Report {
	now = now.UTC()
	paths := ExpandSessionGlobs(globs)
	ageCutoff := now.Add(-maxSessionFileAge)

	seen := make(map[string]struct{}, len(paths))
	allEvents := make([]turnEvent, 0, 256)
	var pending []scanWork
	indexedCount := 0

	idx.mu.Lock()
	for _, p := range paths {
		seen[p] = struct{}{}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() {
			continue
		}
		if info.ModTime().Before(ageCutoff) {
			delete(idx.files, p)
			continue
		}
		indexedCount++
		size := info.Size()
		mtime := info.ModTime().UnixNano()
		if cached, ok := idx.files[p]; ok {
			if cached.size == size && cached.mtimeNano == mtime {
				allEvents = append(allEvents, cached.events...)
				continue
			}
			pending = append(pending, scanWork{path: p, size: size, mtimeNano: mtime, prev: cached, hasPrev: true})
			continue
		}
		pending = append(pending, scanWork{path: p, size: size, mtimeNano: mtime})
	}
	for p := range idx.files {
		if _, active := seen[p]; !active {
			delete(idx.files, p)
		}
	}
	idx.mu.Unlock()

	if len(pending) > 0 {
		results := make([]cachedFile, len(pending))
		workers := min(max(1, runtime.GOMAXPROCS(0)), 4, len(pending))
		sem := make(chan struct{}, workers)
		var wg sync.WaitGroup
		for i := range pending {
			i := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				results[i] = scanSessionWork(pending[i])
			}()
		}
		wg.Wait()

		idx.mu.Lock()
		for i, w := range pending {
			idx.files[w.path] = results[i]
			allEvents = append(allEvents, results[i].events...)
		}
		idx.mu.Unlock()
	}

	sort.Slice(allEvents, func(i, j int) bool {
		return allEvents[i].timestampMs < allEvents[j].timestampMs
	})

	defaultCycleStart := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	fleetCycleStart := defaultCycleStart
	for _, acc := range accounts {
		if acc.Active {
			if hint := cycleStartFromReset(cycleResetHints[acc.ID], now); !hint.IsZero() {
				fleetCycleStart = hint
			}
			break
		}
	}

	fleetAcc := newRollupBuilder(now, fleetCycleStart)
	unattrAcc := newRollupBuilder(now, fleetCycleStart)
	byAccBuilders := make(map[string]*rollupBuilder, len(accounts))
	for _, acc := range accounts {
		cs := defaultCycleStart
		if hint := cycleStartFromReset(cycleResetHints[acc.ID], now); !hint.IsZero() {
			cs = hint
		}
		byAccBuilders[acc.ID] = newRollupBuilder(now, cs)
	}

	for _, ev := range allEvents {
		fleetAcc.add(ev)
		ownerID := pistore.AccountAt(activations, accounts, ev.timestampMs)
		if builder, ok := byAccBuilders[ownerID]; ok {
			builder.add(ev)
		} else {
			unattrAcc.add(ev)
		}
	}

	byAccount := make(map[string]UsageRollup, len(byAccBuilders))
	for id, b := range byAccBuilders {
		byAccount[id] = b.build()
	}

	return Report{
		IndexedFiles: indexedCount,
		TotalTurns:   int64(len(allEvents)),
		Fleet:        fleetAcc.build(),
		Unattributed: unattrAcc.build(),
		ByAccount:    byAccount,
	}
}

func scanSessionWork(w scanWork) cachedFile {
	f, err := os.Open(w.path)
	if err != nil {
		return cachedFile{size: w.size, mtimeNano: w.mtimeNano}
	}
	defer f.Close()

	headBuf := make([]byte, headerSampleBytes)
	headN, _ := io.ReadFull(f, headBuf)
	headSum := sha256.Sum256(headBuf[:headN])

	if w.hasPrev && w.size >= w.prev.offset && w.prev.offset > 0 && w.prev.headLen > 0 && headN >= w.prev.headLen {
		prevPrefixSum := sha256.Sum256(headBuf[:w.prev.headLen])
		tailMatch := false
		if prevPrefixSum == w.prev.headHash && w.prev.tailLen > 0 && w.prev.offset >= int64(w.prev.tailLen) {
			tailCheck := make([]byte, w.prev.tailLen)
			if n, tailErr := f.ReadAt(tailCheck, w.prev.offset-int64(w.prev.tailLen)); (tailErr == nil || errors.Is(tailErr, io.EOF)) && n == w.prev.tailLen {
				tailMatch = sha256.Sum256(tailCheck) == w.prev.tailHash
			}
		}
		if tailMatch {
			if _, seekErr := f.Seek(w.prev.offset, io.SeekStart); seekErr == nil {
				added, newOffset := parseReaderFromOffset(f, w.prev.offset)
				tailLen, tailSum := sampleTailAtOffset(f, newOffset)
				combined := make([]turnEvent, 0, len(w.prev.events)+len(added))
				combined = append(combined, w.prev.events...)
				combined = append(combined, added...)
				return cachedFile{
					offset:    newOffset,
					size:      w.size,
					mtimeNano: w.mtimeNano,
					headLen:   headN,
					headHash:  headSum,
					tailLen:   tailLen,
					tailHash:  tailSum,
					events:    combined,
				}
			}
		}
	}

	if _, seekErr := f.Seek(0, io.SeekStart); seekErr != nil {
		return cachedFile{size: w.size, mtimeNano: w.mtimeNano}
	}
	events, endOffset := parseReaderFromOffset(f, 0)
	tailLen, tailSum := sampleTailAtOffset(f, endOffset)
	return cachedFile{
		offset:    endOffset,
		size:      w.size,
		mtimeNano: w.mtimeNano,
		headLen:   headN,
		headHash:  headSum,
		tailLen:   tailLen,
		tailHash:  tailSum,
		events:    events,
	}
}

func sampleTailAtOffset(f *os.File, endOffset int64) (int, [32]byte) {
	if endOffset <= 0 {
		return 0, [32]byte{}
	}
	sampleLen := int(min(int64(headerSampleBytes), endOffset))
	buf := make([]byte, sampleLen)
	n, err := f.ReadAt(buf, endOffset-int64(sampleLen))
	if (err != nil && !errors.Is(err, io.EOF)) || n <= 0 {
		return 0, [32]byte{}
	}
	return n, sha256.Sum256(buf[:n])
}

func parseReaderFromOffset(r io.Reader, startOffset int64) ([]turnEvent, int64) {
	reader := bufio.NewReaderSize(r, 256*1024)
	offset := startOffset
	var events []turnEvent

	for {
		line, consumed, completeLine, readErr := readBoundedLineCounted(reader, 8<<20)
		if completeLine {
			offset += int64(consumed)
			if len(line) > 0 && bytes.Contains(line, providerMarker) {
				if ev, ok := decodeTurnLine(line); ok {
					events = append(events, ev)
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	return events, offset
}

// readBoundedLineCounted reads one newline-terminated line and reports exact bytes consumed.
// If EOF arrives before a trailing '\n' (an in-flight partial write), completeLine is false so the
// partial tail will be re-read cleanly on the next scan once Pi finishes flushing the line.
func readBoundedLineCounted(r *bufio.Reader, maxBytes int) (line []byte, consumed int, completeLine bool, err error) {
	var acc []byte
	overflow := false
	for {
		chunk, readErr := r.ReadSlice('\n')
		consumed += len(chunk)
		if readErr == nil {
			completeLine = true
			trimmed := trimLineEnding(chunk)
			if !overflow {
				if len(acc) == 0 && len(trimmed) <= maxBytes {
					return trimmed, consumed, true, nil
				}
				if len(acc)+len(trimmed) <= maxBytes {
					acc = append(acc, trimmed...)
					return acc, consumed, true, nil
				}
			}
			return nil, consumed, true, nil
		}
		if errors.Is(readErr, bufio.ErrBufferFull) {
			if !overflow {
				if len(acc)+len(chunk) <= maxBytes {
					acc = append(acc, chunk...)
				} else {
					overflow = true
					acc = nil
				}
			}
			continue
		}
		// EOF or I/O error before '\n'.
		if len(chunk) > 0 && chunk[len(chunk)-1] == '\n' {
			completeLine = true
			trimmed := trimLineEnding(chunk)
			if !overflow && len(acc)+len(trimmed) <= maxBytes {
				acc = append(acc, trimmed...)
				return acc, consumed, true, readErr
			}
			return nil, consumed, true, readErr
		}
		return nil, consumed, false, readErr
	}
}

func trimLineEnding(b []byte) []byte {
	if len(b) > 0 && b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	if len(b) > 0 && b[len(b)-1] == '\r' {
		b = b[:len(b)-1]
	}
	return b
}

func cycleStartFromReset(resetAt, now time.Time) time.Time {
	if resetAt.IsZero() || !resetAt.After(now) || resetAt.Sub(now) > 36*24*time.Hour {
		return time.Time{}
	}
	return resetAt.UTC().AddDate(0, -1, 0)
}

type rollupBuilder struct {
	nowMs        int64
	cut1mMs      int64
	cut5hMs      int64
	cut24hMs     int64
	cut7dMs      int64
	cycleStart   time.Time
	cycleStartMs int64
	rollup       UsageRollup
	models       map[string]*ModelCounters
}

func newRollupBuilder(now, cycleStart time.Time) *rollupBuilder {
	nowMs := now.UnixMilli()
	return &rollupBuilder{
		nowMs:        nowMs,
		cut1mMs:      now.Add(-time.Minute).UnixMilli(),
		cut5hMs:      now.Add(-5 * time.Hour).UnixMilli(),
		cut24hMs:     now.Add(-24 * time.Hour).UnixMilli(),
		cut7dMs:      now.Add(-7 * 24 * time.Hour).UnixMilli(),
		cycleStart:   cycleStart,
		cycleStartMs: cycleStart.UnixMilli(),
		rollup:       UsageRollup{CycleStart: cycleStart},
		models:       make(map[string]*ModelCounters),
	}
}

func (b *rollupBuilder) add(ev turnEvent) {
	if ev.timestampMs > 0 {
		t := time.UnixMilli(ev.timestampMs).UTC()
		if t.After(b.rollup.LastTurnAt) {
			b.rollup.LastTurnAt = t
		}
	}
	if ev.timestampMs >= b.cut1mMs {
		addWindow(&b.rollup.Last1m, ev)
	}
	if ev.timestampMs >= b.cut5hMs {
		addWindow(&b.rollup.Last5h, ev)
	}
	if ev.timestampMs >= b.cut24hMs {
		addWindow(&b.rollup.Last24h, ev)
	}
	if ev.timestampMs >= b.cut7dMs {
		addWindow(&b.rollup.Last7d, ev)
	}
	if ev.timestampMs >= b.cycleStartMs {
		addWindow(&b.rollup.CurrentMonth, ev)
		modelID := ev.model
		if modelID == "" {
			modelID = "unknown"
		}
		mc, ok := b.models[modelID]
		if !ok {
			mc = &ModelCounters{ModelID: modelID}
			b.models[modelID] = mc
		}
		mc.Requests++
		mc.InputTokens += ev.input
		mc.OutputTokens += ev.output
		mc.CachedTokens += ev.cached
		mc.ThinkingTokens += ev.thinking
		mc.TotalTokens += ev.total
	}

	if ev.failed && ev.timestampMs >= min(b.cut7dMs, b.cycleStartMs) {
		evTime := time.UnixMilli(ev.timestampMs).UTC()
		switch ev.errorKind {
		case ErrorAllowanceExhausted:
			b.rollup.Errors.Allowance429Count++
			if evTime.After(b.rollup.Errors.Last429At) {
				b.rollup.Errors.Last429At = evTime
				b.rollup.Errors.Last429Kind = ErrorAllowanceExhausted
			}
			if evTime.After(b.rollup.Errors.LastAllowanceErrAt) {
				b.rollup.Errors.LastAllowanceErrAt = evTime
				if ev.resetAtMs > 0 {
					b.rollup.Errors.ObservedResetAt = time.UnixMilli(ev.resetAtMs).UTC()
				}
			}
		case ErrorRateLimited:
			b.rollup.Errors.Burst429Count++
			if evTime.After(b.rollup.Errors.Last429At) {
				b.rollup.Errors.Last429At = evTime
				b.rollup.Errors.Last429Kind = ErrorRateLimited
			}
			if evTime.After(b.rollup.Errors.LastBurst429At) {
				b.rollup.Errors.LastBurst429At = evTime
			}
		case ErrorAuthInvalid:
			b.rollup.Errors.AuthErrorCount++
			if evTime.After(b.rollup.Errors.LastAuthErrorAt) {
				b.rollup.Errors.LastAuthErrorAt = evTime
			}
		default:
			b.rollup.Errors.OtherErrorCount++
		}
		if evTime.After(b.rollup.Errors.LastErrorAt) {
			b.rollup.Errors.LastErrorAt = evTime
			b.rollup.Errors.LastErrorMessage = ev.errorSummary
		}
	}
}

func addWindow(w *WindowCounters, ev turnEvent) {
	w.Requests++
	if ev.failed {
		w.FailedRequests++
	}
	w.InputTokens += ev.input
	w.OutputTokens += ev.output
	w.CachedTokens += ev.cached
	w.ThinkingTokens += ev.thinking
	w.TotalTokens += ev.total
	if ev.errorKind == ErrorAllowanceExhausted || ev.errorKind == ErrorRateLimited {
		w.RateLimit429++
	}
	if ev.errorKind == ErrorAuthInvalid {
		w.AuthErrors++
	}
}

func (b *rollupBuilder) build() UsageRollup {
	if len(b.models) > 0 {
		list := make([]ModelCounters, 0, len(b.models))
		for _, m := range b.models {
			list = append(list, *m)
		}
		sort.Slice(list, func(i, j int) bool {
			if list[i].TotalTokens != list[j].TotalTokens {
				return list[i].TotalTokens > list[j].TotalTokens
			}
			return list[i].ModelID < list[j].ModelID
		})
		b.rollup.Models = list
	}
	return b.rollup
}

type rawSessionEntry struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		Role         string `json:"role"`
		Provider     string `json:"provider"`
		Model        string `json:"model"`
		StopReason   string `json:"stopReason"`
		ErrorMessage string `json:"errorMessage"`
		Timestamp    int64  `json:"timestamp"`
		Usage        struct {
			Input       int64 `json:"input"`
			Output      int64 `json:"output"`
			CacheRead   int64 `json:"cacheRead"`
			CacheWrite  int64 `json:"cacheWrite"`
			Reasoning   int64 `json:"reasoning"`
			TotalTokens int64 `json:"totalTokens"`
		} `json:"usage"`
	} `json:"message"`
}

func decodeTurnLine(line []byte) (turnEvent, bool) {
	var entry rawSessionEntry
	if json.Unmarshal(line, &entry) != nil {
		return turnEvent{}, false
	}
	if entry.Type != "message" || entry.Message.Role != "assistant" || entry.Message.Provider != pistore.ProviderID {
		return turnEvent{}, false
	}

	tsMs := entry.Message.Timestamp
	if tsMs > 0 && tsMs < 100_000_000_000 {
		tsMs *= 1000
	}
	if tsMs <= 0 && entry.Timestamp != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, entry.Timestamp); err == nil {
			tsMs = parsed.UnixMilli()
		} else if parsed, err := time.Parse(time.RFC3339, entry.Timestamp); err == nil {
			tsMs = parsed.UnixMilli()
		}
	}
	if tsMs <= 0 {
		return turnEvent{}, false
	}

	u := entry.Message.Usage
	cached := max(0, u.CacheRead) + max(0, u.CacheWrite)
	input := max(0, u.Input)
	output := max(0, u.Output)
	thinking := max(0, u.Reasoning)
	total := max(0, u.TotalTokens)
	if total == 0 {
		total = input + output + cached
	}

	errMsg := strings.TrimSpace(entry.Message.ErrorMessage)
	failed := entry.Message.StopReason == "error" || errMsg != ""
	kind, summary, resetAtMs := classifyTurnError(failed, errMsg, tsMs)

	return turnEvent{
		timestampMs:  tsMs,
		model:        strings.TrimSpace(entry.Message.Model),
		input:        input,
		output:       output,
		cached:       cached,
		thinking:     thinking,
		total:        total,
		failed:       failed,
		errorKind:    kind,
		errorSummary: summary,
		resetAtMs:    resetAtMs,
	}, true
}

func classifyTurnError(failed bool, errMsg string, tsMs int64) (kind string, summary string, resetAtMs int64) {
	if !failed {
		return ErrorNone, "", 0
	}
	sanitized := sanitizeErrorMessage(errMsg)
	switch {
	case allowanceRegex.MatchString(errMsg):
		kind = ErrorAllowanceExhausted
		if d := parseResetsInDuration(errMsg); d > 0 {
			resetAtMs = tsMs + d.Milliseconds()
		}
	case authInvalidRegex.MatchString(errMsg):
		kind = ErrorAuthInvalid
	case rateLimitRegex.MatchString(errMsg):
		kind = ErrorRateLimited
	default:
		kind = ErrorOther
	}
	return kind, sanitized, resetAtMs
}

func parseResetsInDuration(text string) time.Duration {
	m := resetsInRegex.FindStringSubmatch(text)
	if len(m) < 4 {
		return 0
	}
	days, _ := strconv.Atoi(m[1])
	hours, _ := strconv.Atoi(m[2])
	mins, _ := strconv.Atoi(m[3])
	return time.Duration(days)*24*time.Hour + time.Duration(hours)*time.Hour + time.Duration(mins)*time.Minute
}

func sanitizeErrorMessage(raw string) string {
	clean := strings.Join(strings.Fields(raw), " ")
	clean = redactTokenPattern.ReplaceAllString(clean, "[REDACTED_TOKEN]")
	clean = redactEmailPattern.ReplaceAllString(clean, "[REDACTED_EMAIL]")
	clean = redactURLPattern.ReplaceAllStringFunc(clean, func(full string) string {
		lower := strings.ToLower(full)
		if strings.HasPrefix(lower, "https://ai.dev") || strings.HasPrefix(lower, "https://ai.google.dev") {
			return full
		}
		return "[REDACTED_URL]"
	})
	clean = redactPathPattern.ReplaceAllString(clean, "[REDACTED_PATH]")
	if len(clean) > 220 {
		clean = clean[:220] + "…"
	}
	return clean
}

// ExpandSessionGlobs resolves file globs including recursive "**" segments across Unix and Windows,
// returning sorted, deduplicated .jsonl file paths.
func ExpandSessionGlobs(patterns []string) []string {
	seen := make(map[string]struct{})
	var out []string

	addFile := func(p string) {
		clean := filepath.Clean(p)
		if _, exists := seen[clean]; exists {
			return
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}

	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		normalized := filepath.FromSlash(strings.ReplaceAll(pattern, `\`, `/`))
		doubleStar := strings.Index(normalized, "**")
		if doubleStar < 0 {
			matches, err := filepath.Glob(normalized)
			if err != nil {
				continue
			}
			for _, m := range matches {
				if info, statErr := os.Stat(m); statErr == nil && !info.IsDir() {
					addFile(m)
				}
			}
			continue
		}

		prefix := strings.TrimRight(normalized[:doubleStar], string(filepath.Separator))
		suffix := strings.TrimLeft(normalized[doubleStar+2:], string(filepath.Separator))
		if prefix == "" {
			prefix = "."
		}
		roots, err := filepath.Glob(prefix)
		if err != nil {
			continue
		}
		nameGlob := filepath.Base(suffix)
		if nameGlob == "" || nameGlob == "." {
			nameGlob = "*.jsonl"
		}

		for _, root := range roots {
			info, statErr := os.Stat(root)
			if statErr != nil || !info.IsDir() {
				continue
			}
			_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
				if walkErr != nil {
					return nil
				}
				if d.IsDir() {
					return nil
				}
				if matched, _ := filepath.Match(nameGlob, d.Name()); matched {
					addFile(path)
				}
				return nil
			})
		}
	}

	sort.Strings(out)
	return out
}
