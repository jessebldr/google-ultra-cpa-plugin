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
	Kind             string // "bad_request", "auth", "monthly_quota", "rate_limit", "upstream"
	Message          string
	RetryAfter       time.Duration
	ParkAccountUntil time.Time
}

var resetOnDatePattern = regexp.MustCompile(`(?i)resets?\s+on\s+([A-Za-z]{3,9}\s+\d{1,2},\s+\d{4})`)

func ClassifyFailure(upstreamStatus int, headers map[string]string, errMsg string, now time.Time) FailureClassification {
	now = now.UTC()
	msg := strings.TrimSpace(errMsg)
	lower := strings.ToLower(msg)
	retryAfter := parseRetryAfter(headers, now)

	isAllowance := strings.Contains(lower, "monthly usage allowance") ||
		strings.Contains(lower, "allowance reached") ||
		strings.Contains(lower, "quota exceeded for quota metric") ||
		(upstreamStatus == http.StatusPaymentRequired)

	if isAllowance {
		resetAt := parseAllowanceReset(msg, now)
		if resetAt.IsZero() {
			if retryAfter > 0 {
				resetAt = now.Add(retryAfter)
			} else {
				resetAt = now.Add(time.Hour)
			}
		}
		return FailureClassification{
			HTTPStatus:       http.StatusTooManyRequests,
			Kind:             "monthly_quota",
			Message:          firstNonEmptyStr(msg, "Google AI Ultra monthly allowance exhausted on this account"),
			RetryAfter:       max(retryAfter, resetAt.Sub(now)),
			ParkAccountUntil: resetAt,
		}
	}

	if upstreamStatus == http.StatusUnauthorized || upstreamStatus == http.StatusForbidden ||
		strings.Contains(lower, "re-authenticate") || strings.Contains(lower, "sign in again") ||
		strings.Contains(lower, "invalid_grant") || strings.Contains(lower, "unauthenticated") {
		status := upstreamStatus
		if status != http.StatusUnauthorized && status != http.StatusForbidden {
			status = http.StatusUnauthorized
		}
		return FailureClassification{
			HTTPStatus: status,
			Kind:       "auth",
			Message:    firstNonEmptyStr(msg, "Google AI Ultra credential expired or requires re-authentication"),
		}
	}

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

func parseAllowanceReset(msg string, now time.Time) time.Time {
	m := resetOnDatePattern.FindStringSubmatch(msg)
	if len(m) < 2 {
		return time.Time{}
	}
	for _, layout := range []string{"Jan 2, 2006", "January 2, 2006"} {
		if t, err := time.Parse(layout, strings.TrimSpace(m[1])); err == nil {
			cand := t.UTC().Add(8 * time.Hour) // Pacific midnight
			if cand.After(now) {
				return cand
			}
		}
	}
	return time.Time{}
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
