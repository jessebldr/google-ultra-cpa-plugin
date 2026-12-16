package ultraadapter

import (
	"context"
	mathrand "math/rand/v2"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const minAllowanceRetrySeconds = 300

// Pacer enforces per-account minimum and jittered intervals between upstream requests.
type Pacer struct {
	mu      sync.Mutex
	nextAt  map[string]time.Time
	minWait time.Duration
	maxWait time.Duration
}

func NewPacer(minWait, maxWait time.Duration) *Pacer {
	if maxWait < minWait {
		maxWait = minWait
	}
	return &Pacer{
		nextAt:  make(map[string]time.Time),
		minWait: minWait,
		maxWait: maxWait,
	}
}

func (p *Pacer) Reconfigure(minWait, maxWait time.Duration) {
	if p == nil {
		return
	}
	if maxWait < minWait {
		maxWait = minWait
	}
	p.mu.Lock()
	p.minWait = minWait
	p.maxWait = maxWait
	p.mu.Unlock()
}

func (p *Pacer) WaitTurn(ctx context.Context, accountID string) error {
	if p == nil || accountID == "" {
		return nil
	}
	p.mu.Lock()
	minW, maxW := p.minWait, p.maxWait
	if maxW <= 0 {
		p.mu.Unlock()
		return nil
	}
	now := time.Now()
	scheduled := now
	if readyAt, ok := p.nextAt[accountID]; ok && readyAt.After(now) {
		scheduled = readyAt
	}
	gap := minW
	if maxW > minW {
		gap += time.Duration(mathrand.Int64N(int64(maxW-minW) + 1))
	}
	p.nextAt[accountID] = scheduled.Add(gap)
	delay := scheduled.Sub(now)
	p.mu.Unlock()

	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// FailureClassification categorizes an upstream Google AI Ultra / Pi runtime failure for CPA failover and vault cooling.
type FailureClassification struct {
	HTTPStatus       int
	Kind             string // "bad_request", "not_on_plan", "auth", "monthly_quota", "rate_limit", "upstream"
	Message          string
	RetryAfter       time.Duration
	ParkAccountUntil time.Time
}

var (
	allowanceReachedRe   = regexp.MustCompile(`(?i)reached\s+(?:your\s+monthly|today's)\s+.*?(?:allowance|limit)`)
	allowanceSanitizedRe = regexp.MustCompile(`(?i)rate\s+limit\s+exceeded(?:\s+for\s+model\s+\S+)?\s*\((?:limit:\s*([1-9]\d*)\s+)?(?:tokens|requests|usage|allowance)\s+per\s+(?:month|day)\)`)
	zeroLimitRe          = regexp.MustCompile(`(?i)rate\s+limit\s+exceeded(?:\s+for\s+model\s+\S+)?\s*\(limit:\s*0\s+`)
	resetOnDatePattern   = regexp.MustCompile(`(?i)resets?\s+on\s+([A-Za-z]{3,9}\s+\d{1,2},\s+\d{4})`)
)

func ClassifyFailure(upstreamStatus int, headers map[string]string, errMsg string, now time.Time) FailureClassification {
	now = now.UTC()
	msg := strings.TrimSpace(errMsg)
	lower := strings.ToLower(msg)
	retryAfter := parseRetryAfter(headers, now)

	// 1. Model or feature not included in the Google AI Ultra plan (non-retryable).
	if strings.Contains(lower, "is not available on the google ai ultra plan") ||
		zeroLimitRe.MatchString(msg) ||
		(strings.Contains(lower, "please upgrade your tier") && !strings.Contains(lower, "please retry in") && retryAfter == 0) {
		st := upstreamStatus
		if st < 400 {
			st = http.StatusBadRequest
		}
		return FailureClassification{
			HTTPStatus: st,
			Kind:       "not_on_plan",
			Message:    firstNonEmptyStr(msg, "Model is not available on the Google AI Ultra plan"),
		}
	}

	// 2. Monthly or daily Google AI Ultra plan allowance exhausted across all plan models on this account.
	isAllowance := allowanceReachedRe.MatchString(msg) ||
		allowanceSanitizedRe.MatchString(msg) ||
		strings.Contains(lower, "monthly google ai ultra allowance reached") ||
		strings.Contains(lower, "monthly usage allowance") ||
		(upstreamStatus == http.StatusTooManyRequests && retryAfter >= minAllowanceRetrySeconds*time.Second)

	if isAllowance {
		resetAt := parseAllowanceReset(msg, now)
		if resetAt.IsZero() {
			if retryAfter >= minAllowanceRetrySeconds*time.Second {
				resetAt = now.Add(retryAfter)
			} else {
				resetAt = nextPacificMonthReset(now)
			}
		}
		wait := resetAt.Sub(now)
		if retryAfter > wait {
			wait = retryAfter
		}
		return FailureClassification{
			HTTPStatus:       http.StatusTooManyRequests,
			Kind:             "monthly_quota",
			Message:          firstNonEmptyStr(msg, "Google AI Ultra monthly allowance exhausted on this account"),
			RetryAfter:       max(time.Minute, wait),
			ParkAccountUntil: resetAt,
		}
	}

	// 3. Authentication / plan eligibility rejection.
	if upstreamStatus == http.StatusUnauthorized || upstreamStatus == http.StatusPaymentRequired || upstreamStatus == http.StatusForbidden ||
		strings.Contains(lower, "run /login to sign in again") ||
		strings.Contains(lower, "does not have an eligible google ai ultra plan") ||
		strings.Contains(lower, "re-authenticate") || strings.Contains(lower, "sign in again") ||
		strings.Contains(lower, "invalid_grant") || strings.Contains(lower, "unauthenticated") {
		status := upstreamStatus
		if status != http.StatusUnauthorized && status != http.StatusForbidden && status != http.StatusPaymentRequired {
			status = http.StatusUnauthorized
		}
		return FailureClassification{
			HTTPStatus: status,
			Kind:       "auth",
			Message:    firstNonEmptyStr(msg, "Google AI Ultra credential expired or requires re-authentication"),
		}
	}

	// 4. Per-minute / burst 429 rate limit.
	if upstreamStatus == http.StatusTooManyRequests || strings.Contains(lower, "rate limit") || strings.Contains(lower, "too many requests") || strings.Contains(lower, "429") {
		wait := retryAfter
		if wait <= 0 {
			wait = 15 * time.Second
		}
		return FailureClassification{
			HTTPStatus:       http.StatusTooManyRequests,
			Kind:             "rate_limit",
			Message:          firstNonEmptyStr(msg, "Google AI Ultra burst rate limit reached"),
			RetryAfter:       wait,
			ParkAccountUntil: now.Add(min(wait, 2*time.Minute)),
		}
	}

	if upstreamStatus >= 400 && upstreamStatus < 500 {
		return FailureClassification{
			HTTPStatus: upstreamStatus,
			Kind:       "bad_request",
			Message:    firstNonEmptyStr(msg, "Invalid Google AI Ultra request"),
		}
	}

	status := upstreamStatus
	if status < 400 {
		status = http.StatusBadGateway
	}
	return FailureClassification{
		HTTPStatus: status,
		Kind:       "upstream",
		Message:    firstNonEmptyStr(msg, "Google AI Ultra stream failed"),
	}
}

func parseRetryAfter(headers map[string]string, now time.Time) time.Duration {
	for k, v := range headers {
		if !strings.EqualFold(k, "retry-after") {
			continue
		}
		v = strings.TrimSpace(v)
		if secs, err := strconv.Atoi(v); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
		if t, err := http.ParseTime(v); err == nil && t.After(now) {
			return t.Sub(now)
		}
	}
	return 0
}

func pacificLocation() *time.Location {
	if loc, err := time.LoadLocation("America/Los_Angeles"); err == nil {
		return loc
	}
	return time.FixedZone("PST", -8*3600)
}

func parseAllowanceReset(msg string, now time.Time) time.Time {
	m := resetOnDatePattern.FindStringSubmatch(msg)
	if len(m) < 2 {
		return time.Time{}
	}
	loc := pacificLocation()
	for _, layout := range []string{"Jan 2, 2006", "January 2, 2006"} {
		if parsed, err := time.ParseInLocation(layout, strings.TrimSpace(m[1]), loc); err == nil {
			cand := time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, loc).UTC()
			if cand.After(now) {
				return cand
			}
		}
	}
	return time.Time{}
}

func nextPacificMonthReset(now time.Time) time.Time {
	loc := pacificLocation()
	local := now.In(loc)
	y, m := local.Year(), local.Month()+1
	if m > 12 {
		y++
		m = 1
	}
	return time.Date(y, m, 1, 0, 0, 0, 0, loc).UTC()
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
