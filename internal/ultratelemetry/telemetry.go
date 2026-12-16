package ultratelemetry

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultraadapter"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
)

const (
	maxBridgeEvents  = 50000
	maxRetentionAge  = 35 * 24 * time.Hour
	maxTrackedFiles  = 4096
	maxRemainderByte = 512 * 1024
)

// ModelQuotaShare represents one entry in Google's v1alpha:getUsagePerUserQuota modelUsages array.
type ModelQuotaShare struct {
	ModelID        string  `json:"modelId"`
	UsedPercentage float64 `json:"usedPercentage"`
}

// AccountQuota represents the live upstream monthly allowance snapshot for one account.
// Missing upstream fields keep Available=false (unknown) rather than reporting 0% remaining.
type AccountQuota struct {
	Available           bool              `json:"available"`
	RemainingPercentage float64           `json:"remaining_percentage"`
	UsedPercentage      float64           `json:"used_percentage"`
	ResetTime           time.Time         `json:"reset_time,omitzero"`
	ModelUsages         []ModelQuotaShare `json:"model_usages,omitempty"`
	HTTPStatus          int               `json:"http_status,omitempty"`
	AuthRejected        bool              `json:"auth_rejected,omitempty"`
	Error               string            `json:"error,omitempty"`
	FetchedAt           time.Time         `json:"fetched_at,omitzero"`
}

// ParseQuotaResponse decodes Google's v1alpha:getUsagePerUserQuota response conservatively.
func ParseQuotaResponse(status int, body string, now time.Time) AccountQuota {
	q := AccountQuota{
		HTTPStatus: status,
		FetchedAt:  now.UTC(),
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		q.AuthRejected = true
		q.Error = "Google rejected the Bearer token; re-authenticate this account."
		return q
	}
	if status != http.StatusOK {
		q.Error = strings.TrimSpace(body)
		if len(q.Error) > 180 {
			q.Error = q.Error[:180]
		}
		if q.Error == "" {
			q.Error = "Upstream quota endpoint returned non-200 status"
		}
		return q
	}

	var raw struct {
		RemainingPercentage *float64          `json:"remainingPercentage"`
		ResetTime           string            `json:"resetTime"`
		ModelUsages         []ModelQuotaShare `json:"modelUsages"`
	}
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		q.Error = "Invalid JSON from upstream quota endpoint"
		return q
	}
	if raw.RemainingPercentage == nil || math.IsNaN(*raw.RemainingPercentage) || math.IsInf(*raw.RemainingPercentage, 0) {
		// Treat missing remainingPercentage as unknown, never as 0% exhausted quota.
		q.Error = "Upstream response omitted remainingPercentage"
		return q
	}

	rem := max(0.0, min(100.0, *raw.RemainingPercentage))
	q.Available = true
	q.RemainingPercentage = math.Round(rem*10) / 10
	q.UsedPercentage = math.Round((100.0-rem)*10) / 10

	if rt := strings.TrimSpace(raw.ResetTime); rt != "" {
		if parsed, err := time.Parse(time.RFC3339, rt); err == nil {
			q.ResetTime = parsed.UTC()
		} else if parsedNano, err2 := time.Parse(time.RFC3339Nano, rt); err2 == nil {
			q.ResetTime = parsedNano.UTC()
		}
	}
	if len(raw.ModelUsages) > 0 {
		shares := make([]ModelQuotaShare, 0, len(raw.ModelUsages))
		for _, mu := range raw.ModelUsages {
			if strings.TrimSpace(mu.ModelID) == "" {
				continue
			}
			shares = append(shares, ModelQuotaShare{
				ModelID:        strings.TrimSpace(mu.ModelID),
				UsedPercentage: math.Round(max(0, mu.UsedPercentage)*10) / 10,
			})
		}
		sort.Slice(shares, func(i, j int) bool {
			return shares[i].UsedPercentage > shares[j].UsedPercentage
		})
		q.ModelUsages = shares
	}
	return q
}

// WindowBucket aggregates request, token, and error counts over one rolling or monthly window.
type WindowBucket struct {
	WindowID      string  `json:"window_id"`
	Requests      int64   `json:"requests"`
	BridgeCalls   int64   `json:"bridge_calls"`
	PiDirectCalls int64   `json:"pi_direct_calls"`
	InputTokens   int64   `json:"input_tokens"`
	CachedTokens  int64   `json:"cached_tokens"`
	OutputTokens  int64   `json:"output_tokens"`
	ThoughtTokens int64   `json:"thought_tokens"`
	TotalTokens   int64   `json:"total_tokens"`
	RateLimit429  int64   `json:"rate_limit_429"`
	Allowance429  int64   `json:"allowance_429"`
	AuthErrors    int64   `json:"auth_errors"`
	OtherErrors   int64   `json:"other_errors"`
	CurrentRPM    float64 `json:"current_rpm,omitempty"`
}

// ModelAggregate totals usage per Google AI Ultra model over the current month.
type ModelAggregate struct {
	Model         string `json:"model"`
	Requests      int64  `json:"requests"`
	InputTokens   int64  `json:"input_tokens"`
	CachedTokens  int64  `json:"cached_tokens"`
	OutputTokens  int64  `json:"output_tokens"`
	ThoughtTokens int64  `json:"thought_tokens"`
	TotalTokens   int64  `json:"total_tokens"`
	Errors429     int64  `json:"errors_429"`
}

// AccountTelemetry summarizes observed traffic and error timestamps for one account.
type AccountTelemetry struct {
	AccountID           string                  `json:"account_id"`
	Windows             map[string]WindowBucket `json:"windows"`
	ModelsMonth         []ModelAggregate        `json:"models_month,omitempty"`
	LastRequestAt       time.Time               `json:"last_request_at,omitzero"`
	LastBurst429At      time.Time               `json:"last_burst_429_at,omitzero"`
	LastAllowance429At  time.Time               `json:"last_allowance_429_at,omitzero"`
	AllowanceResetUntil time.Time               `json:"allowance_reset_until,omitzero"`
	LastAuthErrorAt     time.Time               `json:"last_auth_error_at,omitzero"`
	LastErrorSnippet    string                  `json:"last_error_snippet,omitempty"`
}

// ActivityBucket counts requests by physical model, including failed attempts.
type ActivityBucket struct {
	Start    time.Time        `json:"start"`
	Requests map[string]int64 `json:"requests"`
}

func newSeries(startMs, stepMs int64, count int) []ActivityBucket {
	buckets := make([]ActivityBucket, count)
	for i := range buckets {
		buckets[i] = ActivityBucket{Start: time.UnixMilli(startMs + int64(i)*stepMs).UTC(), Requests: make(map[string]int64)}
	}
	return buckets
}

// Activity contains only fleet counts, never account identifiers or error snippets.
type Activity struct {
	Fleet  map[string]WindowBucket     `json:"fleet"`
	Series map[string][]ActivityBucket `json:"series"`
}

type Summary struct {
	Activity
	ModelsMonth    []ModelAggregate            `json:"models_month"`
	ByAccount      map[string]AccountTelemetry `json:"by_account"`
	IndexedPiFiles int                         `json:"indexed_pi_files"`
	BridgeCalls    int                         `json:"bridge_calls"`
}

type usageEvent struct {
	tsMs          int64
	source        string // "bridge" or "pi"
	accountID     string // set directly for bridge calls; resolved via AccountAt for Pi calls
	model         string
	inputTokens   int64
	cachedTokens  int64
	outputTokens  int64
	thoughtTokens int64
	totalTokens   int64
	errKind       string // "", "rate_limit", "monthly_quota", "auth", "other"
	errSnippet    string
	resetAtMs     int64
}

type tailedFile struct {
	size                int64
	mtimeNs             int64
	offset              int64
	headLen             int
	headHash            [32]byte
	discardingOversized bool
	remainder           []byte
	events              []usageEvent
}

// Collector tracks Mode B bridge calls and incrementally tails local Pi .jsonl session logs.
type Collector struct {
	mu           sync.Mutex
	globs        []string
	bridgeEvents []usageEvent
	piFiles      map[string]*tailedFile
}

func NewCollector(globs []string) *Collector {
	return &Collector{
		globs:   append([]string(nil), globs...),
		piFiles: make(map[string]*tailedFile),
	}
}

func (c *Collector) SetSessionGlobs(globs []string) {
	c.mu.Lock()
	c.globs = append([]string(nil), globs...)
	c.mu.Unlock()
}

func (c *Collector) RecordBridgeCall(
	accountID string,
	model string,
	inTok, cachedTok, outTok, thoughtTok, totalTok int64,
	errKind string,
	errSnippet string,
	resetUntil time.Time,
	now time.Time,
) {
	if c == nil {
		return
	}
	now = now.UTC()
	inTok = max(0, inTok)
	cachedTok = max(0, cachedTok)
	if cachedTok > inTok {
		inTok = cachedTok
	}
	outTok = max(0, outTok)
	thoughtTok = max(0, thoughtTok)
	if totalTok <= 0 {
		// Google's total_input_tokens already includes total_cached_tokens.
		totalTok = inTok + outTok + thoughtTok
	}
	var resetMs int64
	if !resetUntil.IsZero() {
		resetMs = resetUntil.UTC().UnixMilli()
	}
	if len(errSnippet) > 160 {
		errSnippet = errSnippet[:160]
	}

	ev := usageEvent{
		tsMs:          now.UnixMilli(),
		source:        "bridge",
		accountID:     strings.TrimSpace(accountID),
		model:         strings.TrimSpace(model),
		inputTokens:   max(0, inTok),
		cachedTokens:  max(0, cachedTok),
		outputTokens:  max(0, outTok),
		thoughtTokens: max(0, thoughtTok),
		totalTokens:   max(0, totalTok),
		errKind:       errKind,
		errSnippet:    errSnippet,
		resetAtMs:     resetMs,
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	c.bridgeEvents = append(c.bridgeEvents, ev)
	cutoff := now.Add(-maxRetentionAge).UnixMilli()
	trim := 0
	for trim < len(c.bridgeEvents) && c.bridgeEvents[trim].tsMs < cutoff {
		trim++
	}
	if trim > 0 {
		c.bridgeEvents = append([]usageEvent(nil), c.bridgeEvents[trim:]...)
	}
	if len(c.bridgeEvents) > maxBridgeEvents {
		c.bridgeEvents = append([]usageEvent(nil), c.bridgeEvents[len(c.bridgeEvents)-maxBridgeEvents:]...)
	}
}

func (c *Collector) Collect(snap ultravault.Snapshot, now time.Time) Summary {
	now = now.UTC()
	c.mu.Lock()
	defer c.mu.Unlock()

	c.refreshPiFilesLocked(now)

	nowMs := now.UnixMilli()
	monthStartMs := pacificBillingMonthStart(now).UnixMilli()
	cutoffs := map[string]int64{
		"1m":    nowMs - 60_000,
		"5h":    nowMs - 5*3600_000,
		"24h":   nowMs - 24*3600_000,
		"7d":    nowMs - 7*24*3600_000,
		"month": monthStartMs,
	}

	steps := map[string]int64{"24h": (2 * time.Hour).Milliseconds(), "7d": (24 * time.Hour).Milliseconds()}
	series := make(map[string][]ActivityBucket, len(steps))
	for id, step := range steps {
		series[id] = newSeries(cutoffs[id], step, int((nowMs-cutoffs[id])/step))
	}
	fleet := initWindowMap()
	fleetModels := make(map[string]*ModelAggregate)
	byAcct := make(map[string]*AccountTelemetry, len(snap.Accounts))
	acctModels := make(map[string]map[string]*ModelAggregate, len(snap.Accounts))

	ensureAcct := func(id string) *AccountTelemetry {
		if id == "" {
			return nil
		}
		at, ok := byAcct[id]
		if !ok {
			at = &AccountTelemetry{
				AccountID: id,
				Windows:   initWindowMap(),
			}
			byAcct[id] = at
			acctModels[id] = make(map[string]*ModelAggregate)
		}
		return at
	}
	for _, a := range snap.Accounts {
		ensureAcct(a.ID)
	}

	ingest := func(ev usageEvent) {
		if ev.tsMs > nowMs {
			return
		}
		acctID := ev.accountID
		if acctID == "" && ev.source == "pi" {
			acctID = ultravault.AccountAt(snap.Activations, snap.Accounts, ev.tsMs)
		}
		at := ensureAcct(acctID)
		evTime := time.UnixMilli(ev.tsMs).UTC()

		if at != nil {
			if evTime.After(at.LastRequestAt) {
				at.LastRequestAt = evTime
			}
			switch ev.errKind {
			case "rate_limit":
				if evTime.After(at.LastBurst429At) {
					at.LastBurst429At = evTime
					at.LastErrorSnippet = ev.errSnippet
				}
			case "monthly_quota":
				if evTime.After(at.LastAllowance429At) {
					at.LastAllowance429At = evTime
					at.LastErrorSnippet = ev.errSnippet
					if ev.resetAtMs > 0 {
						at.AllowanceResetUntil = time.UnixMilli(ev.resetAtMs).UTC()
					}
				}
			case "auth":
				if evTime.After(at.LastAuthErrorAt) {
					at.LastAuthErrorAt = evTime
					at.LastErrorSnippet = ev.errSnippet
				}
			}
		}

		if ev.tsMs >= cutoffs["7d"] {
			_, model, ok := ultraadapter.ResolveModel(ev.model)
			if !ok {
				model = "other"
			}
			for id, buckets := range series {
				if elapsed := ev.tsMs - cutoffs[id]; elapsed >= 0 {
					// The rolling totals include both the cutoff and now.
					i := min(int(elapsed/steps[id]), len(buckets)-1)
					buckets[i].Requests[model]++
				}
			}
		}

		for winID, minMs := range cutoffs {
			if ev.tsMs < minMs {
				continue
			}
			fb := fleet[winID]
			addEventToBucket(&fb, ev)
			fleet[winID] = fb

			if at != nil {
				ab := at.Windows[winID]
				addEventToBucket(&ab, ev)
				at.Windows[winID] = ab
			}
		}

		if ev.tsMs >= monthStartMs && ev.model != "" {
			addEventToModel(fleetModels, ev)
			if at != nil {
				addEventToModel(acctModels[acctID], ev)
			}
		}
	}

	for _, ev := range c.bridgeEvents {
		ingest(ev)
	}
	for _, tf := range c.piFiles {
		for _, ev := range tf.events {
			ingest(ev)
		}
	}

	// Populate CurrentRPM on 1m buckets.
	fb1 := fleet["1m"]
	fb1.CurrentRPM = float64(fb1.Requests)
	fleet["1m"] = fb1

	outAccts := make(map[string]AccountTelemetry, len(byAcct))
	for id, at := range byAcct {
		ab1 := at.Windows["1m"]
		ab1.CurrentRPM = float64(ab1.Requests)
		at.Windows["1m"] = ab1
		at.ModelsMonth = sortedModels(acctModels[id])
		outAccts[id] = *at
	}

	return Summary{
		Activity:       Activity{Fleet: fleet, Series: series},
		ModelsMonth:    sortedModels(fleetModels),
		ByAccount:      outAccts,
		IndexedPiFiles: len(c.piFiles),
		BridgeCalls:    len(c.bridgeEvents),
	}
}

func initWindowMap() map[string]WindowBucket {
	m := make(map[string]WindowBucket, 5)
	for _, id := range []string{"1m", "5h", "24h", "7d", "month"} {
		m[id] = WindowBucket{WindowID: id}
	}
	return m
}

func addEventToBucket(b *WindowBucket, ev usageEvent) {
	b.Requests++
	if ev.source == "bridge" {
		b.BridgeCalls++
	} else {
		b.PiDirectCalls++
	}
	b.InputTokens += ev.inputTokens
	b.CachedTokens += ev.cachedTokens
	b.OutputTokens += ev.outputTokens
	b.ThoughtTokens += ev.thoughtTokens
	b.TotalTokens += ev.totalTokens
	switch ev.errKind {
	case "rate_limit":
		b.RateLimit429++
	case "monthly_quota":
		b.Allowance429++
	case "auth":
		b.AuthErrors++
	case "other":
		b.OtherErrors++
	}
}

func addEventToModel(m map[string]*ModelAggregate, ev usageEvent) {
	agg, ok := m[ev.model]
	if !ok {
		agg = &ModelAggregate{Model: ev.model}
		m[ev.model] = agg
	}
	agg.Requests++
	agg.InputTokens += ev.inputTokens
	agg.CachedTokens += ev.cachedTokens
	agg.OutputTokens += ev.outputTokens
	agg.ThoughtTokens += ev.thoughtTokens
	agg.TotalTokens += ev.totalTokens
	if ev.errKind == "rate_limit" || ev.errKind == "monthly_quota" {
		agg.Errors429++
	}
}

func sortedModels(m map[string]*ModelAggregate) []ModelAggregate {
	if len(m) == 0 {
		return nil
	}
	out := make([]ModelAggregate, 0, len(m))
	for _, v := range m {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TotalTokens != out[j].TotalTokens {
			return out[i].TotalTokens > out[j].TotalTokens
		}
		return out[i].Requests > out[j].Requests
	})
	return out
}

// Google resets monthly allowance at Pacific midnight on the 1st of the month (08:00 UTC in winter / 07:00 UTC PDT).
func pacificBillingMonthStart(now time.Time) time.Time {
	loc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		loc = time.FixedZone("PST", -8*3600)
	}
	local := now.In(loc)
	startLocal := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
	return startLocal.UTC()
}

// ---- Incremental .jsonl Pi session scanner ----

func (c *Collector) refreshPiFilesLocked(now time.Time) {
	if len(c.globs) == 0 {
		if len(c.piFiles) > 0 {
			c.piFiles = make(map[string]*tailedFile)
		}
		return
	}
	cutoffTime := now.Add(-maxRetentionAge)
	discovered := discoverJSONLFiles(c.globs, cutoffTime)
	if len(discovered) > maxTrackedFiles {
		discovered = discovered[len(discovered)-maxTrackedFiles:]
	}

	seen := make(map[string]struct{}, len(discovered))
	for _, path := range discovered {
		seen[path] = struct{}{}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		tf, ok := c.piFiles[path]
		if !ok || info.Size() < tf.offset {
			tf = &tailedFile{}
			c.piFiles[path] = tf
		}
		if info.Size() == tf.size && info.ModTime().UnixNano() == tf.mtimeNs && tf.headLen > 0 {
			if fileHeadMatches(path, tf.headLen, tf.headHash) {
				continue
			}
		}
		tailPiSessionFile(path, info, tf, cutoffTime.UnixMilli())
	}

	for existing := range c.piFiles {
		if _, ok := seen[existing]; !ok {
			delete(c.piFiles, existing)
		}
	}
}

func fileHeadMatches(path string, headLen int, want [32]byte) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, headLen)
	n, _ := io.ReadFull(f, buf)
	return n == headLen && sha256.Sum256(buf) == want
}

func tailPiSessionFile(path string, info os.FileInfo, tf *tailedFile, cutoffMs int64) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	// Verify the leading 256-byte header fingerprint so in-place file replacement (even at equal/larger size) resets offset to 0.
	var hdrBuf [256]byte
	hdrN, _ := io.ReadFull(f, hdrBuf[:])
	if tf.headLen > 0 {
		if hdrN < tf.headLen || sha256.Sum256(hdrBuf[:tf.headLen]) != tf.headHash {
			*tf = tailedFile{}
		}
	}
	if tf.headLen == 0 && hdrN > 0 {
		tf.headLen = hdrN
		tf.headHash = sha256.Sum256(hdrBuf[:hdrN])
	}

	if _, err := f.Seek(tf.offset, io.SeekStart); err != nil {
		*tf = tailedFile{}
		_, _ = f.Seek(0, io.SeekStart)
	}

	reader := bufio.NewReaderSize(f, 64*1024)
	pos := tf.offset
	for {
		chunk, readErr := reader.ReadBytes('\n')
		if len(chunk) > 0 {
			pos += int64(len(chunk))
			if chunk[len(chunk)-1] != '\n' {
				if !tf.discardingOversized {
					if len(tf.remainder)+len(chunk) <= maxRemainderByte {
						tf.remainder = append(tf.remainder, chunk...)
					} else {
						tf.remainder = nil
						tf.discardingOversized = true
					}
				}
			} else {
				if tf.discardingOversized {
					tf.discardingOversized = false
					tf.remainder = nil
				} else {
					var line []byte
					if len(tf.remainder) > 0 {
						line = append(tf.remainder, chunk...)
						tf.remainder = nil
					} else {
						line = chunk
					}
					if ev, ok := parsePiSessionLine(line, cutoffMs); ok {
						tf.events = append(tf.events, ev)
					}
				}
			}
		}
		if readErr != nil {
			break
		}
	}
	tf.offset = pos
	tf.size = info.Size()
	tf.mtimeNs = info.ModTime().UnixNano()
}

var (
	piAllowanceRe    = regexp.MustCompile(`(?i)reached\s+(?:your\s+monthly|today's)\s+.*?(?:allowance|limit)`)
	piResetOnPattern = regexp.MustCompile(`(?i)resets?\s+on\s+([A-Za-z]{3,9}\s+\d{1,2},\s+\d{4})`)
)

func parsePiSessionLine(line []byte, cutoffMs int64) (usageEvent, bool) {
	if !bytes.Contains(line, []byte(ultravault.PiProviderID)) {
		return usageEvent{}, false
	}
	var entry struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Message   struct {
			Role         string `json:"role"`
			Provider     string `json:"provider"`
			Model        string `json:"model"`
			Timestamp    int64  `json:"timestamp"`
			StopReason   string `json:"stopReason"`
			ErrorMessage string `json:"errorMessage"`
			Usage        struct {
				Input       int64 `json:"input"`
				Output      int64 `json:"output"`
				CacheRead   int64 `json:"cacheRead"`
				Reasoning   int64 `json:"reasoning"`
				TotalTokens int64 `json:"totalTokens"`
			} `json:"usage"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &entry) != nil {
		return usageEvent{}, false
	}
	if entry.Type != "message" || entry.Message.Role != "assistant" || entry.Message.Provider != ultravault.PiProviderID {
		return usageEvent{}, false
	}

	tsMs := entry.Message.Timestamp
	if tsMs <= 0 && entry.Timestamp != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, entry.Timestamp); err == nil {
			tsMs = parsed.UnixMilli()
		}
	}
	if tsMs < cutoffMs {
		return usageEvent{}, false
	}

	// Pi's google-interactions.js sets usage.input = total_input - cached, usage.cacheRead = cached,
	// usage.output = raw_output + thought, and usage.reasoning = thought.
	// Normalize inputTokens = uncached_input + cached so Bridge and Pi Direct share identical Input (Cached) totals.
	thought := max(0, entry.Message.Usage.Reasoning)
	rawOut := max(0, entry.Message.Usage.Output-thought)
	uncachedIn := max(0, entry.Message.Usage.Input)
	cached := max(0, entry.Message.Usage.CacheRead)
	totalIn := uncachedIn + cached
	tot := entry.Message.Usage.TotalTokens
	if tot <= 0 {
		tot = totalIn + rawOut + thought
	}

	errKind := ""
	var resetMs int64
	errMsg := strings.TrimSpace(entry.Message.ErrorMessage)
	if entry.Message.StopReason == "error" || errMsg != "" {
		lower := strings.ToLower(errMsg)
		switch {
		case piAllowanceRe.MatchString(errMsg) || strings.Contains(lower, "monthly google ai ultra allowance reached") || strings.Contains(lower, "monthly usage allowance") || strings.Contains(lower, "allowance reached"):
			errKind = "monthly_quota"
			if m := piResetOnPattern.FindStringSubmatch(errMsg); len(m) >= 2 {
				loc, locErr := time.LoadLocation("America/Los_Angeles")
				if locErr != nil {
					loc = time.FixedZone("PST", -8*3600)
				}
				for _, layout := range []string{"Jan 2, 2006", "January 2, 2006"} {
					if t, err := time.ParseInLocation(layout, strings.TrimSpace(m[1]), loc); err == nil {
						resetMs = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc).UTC().UnixMilli()
						break
					}
				}
			}
		case strings.Contains(lower, "rate limit") || strings.Contains(lower, "429") || strings.Contains(lower, "too many requests"):
			errKind = "rate_limit"
		case strings.Contains(lower, "re-authenticate") || strings.Contains(lower, "sign in again") || strings.Contains(lower, "unauthorized") || strings.Contains(lower, "401") || strings.Contains(lower, "403"):
			errKind = "auth"
		default:
			errKind = "other"
		}
	}
	if len(errMsg) > 160 {
		errMsg = errMsg[:160]
	}

	return usageEvent{
		tsMs:          tsMs,
		source:        "pi",
		model:         strings.TrimSpace(entry.Message.Model),
		inputTokens:   totalIn,
		cachedTokens:  cached,
		outputTokens:  rawOut,
		thoughtTokens: thought,
		totalTokens:   tot,
		errKind:       errKind,
		errSnippet:    errMsg,
		resetAtMs:     resetMs,
	}, true
}

func discoverJSONLFiles(globs []string, cutoff time.Time) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, pat := range globs {
		pat = filepath.Clean(pat)
		if idx := strings.Index(pat, "**"); idx >= 0 {
			prefix := strings.TrimRight(pat[:idx], `/\`)
			if prefix == "" {
				continue
			}
			baseRoots, err := filepath.Glob(prefix)
			if err != nil {
				continue
			}
			for _, root := range baseRoots {
				_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
					if walkErr != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".jsonl") {
						return nil
					}
					if info, err := d.Info(); err == nil && info.ModTime().Before(cutoff) {
						return nil
					}
					if _, dup := seen[p]; !dup {
						seen[p] = struct{}{}
						out = append(out, p)
					}
					return nil
				})
			}
			continue
		}
		matches, err := filepath.Glob(pat)
		if err != nil {
			continue
		}
		for _, p := range matches {
			if !strings.HasSuffix(strings.ToLower(p), ".jsonl") {
				continue
			}
			if _, dup := seen[p]; !dup {
				seen[p] = struct{}{}
				out = append(out, p)
			}
		}
	}
	sort.Strings(out)
	return out
}
