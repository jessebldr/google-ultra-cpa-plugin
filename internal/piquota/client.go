package piquota

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pilogin"
	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pistore"
)

const (
	DefaultEndpoint = "https://generativelanguage.googleapis.com/v1alpha:getUsagePerUserQuota"
	CacheTTL        = 60 * time.Second
	RefreshFloor    = 10 * time.Second
	RequestTimeout  = 10 * time.Second
	tokenMinLead    = 2 * time.Minute
)

// ModelShare represents one entry in Google's modelUsages array (share of consumed allowance).
type ModelShare struct {
	ModelID        string  `json:"modelId"`
	UsedPercentage float64 `json:"usedPercentage"`
}

// Snapshot holds the normalized upstream Google AI Ultra quota state for one account.
type Snapshot struct {
	Available           bool         `json:"available"`
	RemainingPercentage float64      `json:"remaining_percentage"`
	UsedPercentage      float64      `json:"used_percentage"`
	ResetTime           string       `json:"reset_time,omitempty"`
	ResetAt             time.Time    `json:"reset_at,omitzero"`
	ModelUsages         []ModelShare `json:"model_usages,omitempty"`
	FetchedAt           time.Time    `json:"fetched_at,omitzero"`
	ErrorKey            string       `json:"error_key,omitempty"`
	Error               string       `json:"error,omitempty"`
	AuthRejected        bool         `json:"auth_rejected,omitempty"`
}

// HTTPDoer abstracts http.Client for deterministic tests.
type HTTPDoer interface {
	Do(*http.Request) (*http.Response, error)
}

// TokenRefresher renews an expired 1-hour access token through Pi's own CLI.
type TokenRefresher func(ctx context.Context, piBinary, proxyURL string, cred pistore.OAuthCredential) (pilogin.RefreshResult, error)

type cacheEntry struct {
	snapshot  Snapshot
	fetchedAt time.Time
}

// Client queries and caches Google's v1alpha:getUsagePerUserQuota per stored Pi Ultra account.
type Client struct {
	Endpoint      string
	HTTPClient    func(proxyURL string) HTTPDoer
	Refresher     TokenRefresher
	Now           func() time.Time
	accountLocks  sync.Map
	mu            sync.Mutex
	cache         map[string]cacheEntry
	lastForcedRun map[string]time.Time
}

func NewClient() *Client {
	return &Client{
		Endpoint:      DefaultEndpoint,
		HTTPClient:    defaultHTTPClient,
		Refresher:     pilogin.RefreshProfileToken,
		Now:           func() time.Time { return time.Now().UTC() },
		cache:         make(map[string]cacheEntry),
		lastForcedRun: make(map[string]time.Time),
	}
}

func (c *Client) ClearCache() {
	c.mu.Lock()
	c.cache = make(map[string]cacheEntry)
	c.mu.Unlock()
}

// FetchAll fetches upstream quota concurrently (bounded to 4 workers) for all non-disabled accounts.
// refreshTarget may be "", "all", or one specific account ID.
func (c *Client) FetchAll(ctx context.Context, store *pistore.Store, accounts []pistore.ProfileSummary, refreshTarget string) map[string]Snapshot {
	out := make(map[string]Snapshot, len(accounts))
	if len(accounts) == 0 {
		return out
	}
	var outMu sync.Mutex
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup

	for _, acc := range accounts {
		if acc.Disabled {
			continue
		}
		accID := acc.ID
		force := refreshTarget == "all" || (refreshTarget != "" && refreshTarget == accID)
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			snap := c.FetchAccount(ctx, store, accID, force)
			outMu.Lock()
			out[accID] = snap
			outMu.Unlock()
		}()
	}
	wg.Wait()
	return out
}

// FetchAccount returns cached or live upstream quota for accountID.
func (c *Client) FetchAccount(ctx context.Context, store *pistore.Store, accountID string, force bool) Snapshot {
	now := c.now()
	forceAllowed := false
	if force {
		forceAllowed = c.allowForceRefresh(accountID, now)
		if !forceAllowed {
			if cached, ok := c.getCached(accountID, now); ok {
				return cached
			}
		}
	} else if cached, ok := c.getCached(accountID, now); ok {
		return cached
	}

	lock := c.lockFor(accountID)
	lock.Lock()
	defer lock.Unlock()

	now = c.now()
	if !forceAllowed {
		if cached, ok := c.getCached(accountID, now); ok {
			return cached
		}
	}

	snap := c.fetchLive(ctx, store, accountID, now)
	c.setCached(accountID, snap, now)
	return snap
}

func (c *Client) fetchLive(ctx context.Context, store *pistore.Store, accountID string, now time.Time) Snapshot {
	prof, _, err := store.GetProfile(accountID, now)
	if err != nil {
		return Snapshot{FetchedAt: now, ErrorKey: "err_generic", Error: "Account profile could not be loaded."}
	}
	cfg := store.Config()
	cred := prof.Credential
	origThumb := prof.DpopThumbprint

	bearer := strings.TrimSpace(cred.Access)
	refreshedOnce := false

	if !cred.AccessTokenValid(now, tokenMinLead) {
		if strings.TrimSpace(cfg.PiBinary) == "" {
			return Snapshot{
				FetchedAt: now,
				ErrorKey:  "err_token_expired",
				Error:     "The 1-hour access token has expired; run a Pi turn or configure pi_binary so Pi can renew it.",
			}
		}
		res, refErr := c.refreshToken(ctx, cfg.PiBinary, cfg.ProxyURL, cred)
		if refErr != nil {
			if errors.Is(refErr, pilogin.ErrSignInInvalid) || res.AuthRejected {
				return Snapshot{
					FetchedAt:    now,
					ErrorKey:     "err_rejected",
					Error:        "Google AI Ultra sign-in is no longer valid. Sign in again.",
					AuthRejected: true,
				}
			}
			return Snapshot{
				FetchedAt: now,
				ErrorKey:  "err_token_expired",
				Error:     "Pi could not refresh the access token.",
			}
		}
		bearer = res.BearerToken
		cred = res.Credential
		refreshedOnce = true
		_ = store.UpdateRefreshedCredential(accountID, origThumb, cred, now)
	}

	snap, status, reqErr := c.requestQuota(ctx, cfg.ProxyURL, bearer, now)
	if reqErr == nil {
		return snap
	}

	// If an apparently unexpired access token was rejected with 401 and Pi CLI is available,
	// let Pi refresh once and retry before declaring the session invalid.
	if status == http.StatusUnauthorized && !refreshedOnce && strings.TrimSpace(cfg.PiBinary) != "" {
		res, refErr := c.refreshToken(ctx, cfg.PiBinary, cfg.ProxyURL, cred)
		if refErr == nil && res.BearerToken != "" {
			_ = store.UpdateRefreshedCredential(accountID, origThumb, res.Credential, now)
			if retrySnap, retryStatus, retryErr := c.requestQuota(ctx, cfg.ProxyURL, res.BearerToken, now); retryErr == nil {
				return retrySnap
			} else {
				status = retryStatus
			}
		} else if errors.Is(refErr, pilogin.ErrSignInInvalid) || res.AuthRejected {
			return Snapshot{
				FetchedAt:    now,
				ErrorKey:     "err_rejected",
				Error:        "Google AI Ultra sign-in is no longer valid. Sign in again.",
				AuthRejected: true,
			}
		}
	}

	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return Snapshot{
			FetchedAt:    now,
			ErrorKey:     "err_rejected",
			Error:        "Google rejected this Google AI Ultra session. Sign in again.",
			AuthRejected: status == http.StatusUnauthorized,
		}
	case http.StatusTooManyRequests:
		return Snapshot{
			FetchedAt: now,
			ErrorKey:  "err_rate_limited",
			Error:     "Google rate-limited the quota request. Try again shortly.",
		}
	default:
		if status >= 500 {
			return Snapshot{
				FetchedAt: now,
				ErrorKey:  "err_upstream",
				Error:     "Google quota service is temporarily unavailable.",
			}
		}
		return Snapshot{
			FetchedAt: now,
			ErrorKey:  "err_generic",
			Error:     "Upstream quota could not be read for this account.",
		}
	}
}

func (c *Client) requestQuota(ctx context.Context, proxyURL, bearer string, now time.Time) (Snapshot, int, error) {
	endpoint := strings.TrimSpace(c.Endpoint)
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	reqCtx, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Snapshot{}, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", "application/json")

	doer := c.httpClient(proxyURL)
	resp, err := doer.Do(req)
	if err != nil {
		return Snapshot{}, 0, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return Snapshot{}, resp.StatusCode, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Snapshot{}, resp.StatusCode, fmt.Errorf("quota endpoint returned HTTP %d", resp.StatusCode)
	}

	var payload struct {
		RemainingPercentage *float64     `json:"remainingPercentage"`
		ResetTime           string       `json:"resetTime"`
		ModelUsages         []ModelShare `json:"modelUsages"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Snapshot{}, resp.StatusCode, fmt.Errorf("decode quota JSON: %w", err)
	}

	resetStr := strings.TrimSpace(payload.ResetTime)
	if payload.RemainingPercentage == nil && resetStr == "" && len(payload.ModelUsages) == 0 {
		return Snapshot{
			FetchedAt: now,
			ErrorKey:  "err_no_quota",
			Error:     "Google returned an empty quota response for this account.",
		}, 0, nil
	}

	// Proto3 JSON may omit remainingPercentage when its numeric value is 0.0 (100% used).
	remaining := 0.0
	if payload.RemainingPercentage != nil {
		remaining = *payload.RemainingPercentage
	}
	remaining = clampPercent(remaining)
	used := clampPercent(100.0 - remaining)

	var resetAt time.Time
	if resetStr != "" {
		if parsed, parseErr := time.Parse(time.RFC3339, resetStr); parseErr == nil {
			resetAt = parsed.UTC()
			resetStr = resetAt.Format(time.RFC3339)
		}
	}

	shares := make([]ModelShare, 0, len(payload.ModelUsages))
	for _, m := range payload.ModelUsages {
		id := strings.TrimSpace(m.ModelID)
		if id == "" {
			continue
		}
		shares = append(shares, ModelShare{
			ModelID:        id,
			UsedPercentage: clampPercent(m.UsedPercentage),
		})
	}
	sort.SliceStable(shares, func(i, j int) bool {
		if shares[i].UsedPercentage != shares[j].UsedPercentage {
			return shares[i].UsedPercentage > shares[j].UsedPercentage
		}
		return shares[i].ModelID < shares[j].ModelID
	})

	return Snapshot{
		Available:           true,
		RemainingPercentage: remaining,
		UsedPercentage:      used,
		ResetTime:           resetStr,
		ResetAt:             resetAt,
		ModelUsages:         shares,
		FetchedAt:           now,
	}, http.StatusOK, nil
}

func clampPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Max(0, math.Min(100, v))
}

func (c *Client) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

func (c *Client) httpClient(proxyURL string) HTTPDoer {
	if c.HTTPClient != nil {
		return c.HTTPClient(proxyURL)
	}
	return defaultHTTPClient(proxyURL)
}

func (c *Client) refreshToken(ctx context.Context, piBinary, proxyURL string, cred pistore.OAuthCredential) (pilogin.RefreshResult, error) {
	if c.Refresher != nil {
		return c.Refresher(ctx, piBinary, proxyURL, cred)
	}
	return pilogin.RefreshProfileToken(ctx, piBinary, proxyURL, cred)
}

func (c *Client) lockFor(accountID string) *sync.Mutex {
	val, _ := c.accountLocks.LoadOrStore(accountID, &sync.Mutex{})
	return val.(*sync.Mutex)
}

func (c *Client) getCached(accountID string, now time.Time) (Snapshot, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.cache[accountID]
	if ok && now.Sub(entry.fetchedAt) < CacheTTL {
		return entry.snapshot, true
	}
	return Snapshot{}, false
}

func (c *Client) setCached(accountID string, snap Snapshot, now time.Time) {
	c.mu.Lock()
	c.cache[accountID] = cacheEntry{snapshot: snap, fetchedAt: now}
	c.mu.Unlock()
}

func (c *Client) allowForceRefresh(accountID string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if last := c.lastForcedRun[accountID]; !last.IsZero() && now.Sub(last) < RefreshFloor {
		return false
	}
	c.lastForcedRun[accountID] = now
	return true
}

func defaultHTTPClient(rawProxy string) HTTPDoer {
	proxyFn := http.ProxyFromEnvironment
	if trimmed := strings.TrimSpace(rawProxy); trimmed != "" {
		if parsed, err := url.Parse(trimmed); err == nil && parsed.Host != "" {
			proxyFn = http.ProxyURL(parsed)
		}
	}
	return &http.Client{
		Timeout: RequestTimeout,
		Transport: &http.Transport{
			Proxy:               proxyFn,
			TLSHandshakeTimeout: RequestTimeout,
			TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		},
	}
}
