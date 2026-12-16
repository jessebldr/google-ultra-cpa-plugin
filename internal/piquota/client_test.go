package piquota

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pilogin"
	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pistore"
)

func testCred(seed string, exp time.Time) pistore.OAuthCredential {
	return pistore.OAuthCredential{
		Type:    "oauth",
		Access:  "bearer-" + seed,
		Refresh: "refresh-" + seed,
		Expires: exp.UnixMilli(),
		DpopKey: pistore.DpopJWK{
			Kty: "EC",
			Crv: "P-256",
			X:   "x-" + seed,
			Y:   "y-" + seed,
			D:   "d-" + seed,
		},
	}
}

func TestFetchQuotaCachingThrottleRefreshAndProto3Zero(t *testing.T) {
	now := time.Date(2026, 12, 16, 11, 0, 0, 0, time.UTC)
	var upstreamHits atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		if r.URL.Path != "/v1alpha:getUsagePerUserQuota" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		switch r.Header.Get("Authorization") {
		case "Bearer bearer-live":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"remainingPercentage": 87,
				"resetTime": "2027-01-01T08:00:00Z",
				"modelUsages": [
					{"modelId": "gemini-4-hydrogen", "usedPercentage": 0.1},
					{"modelId": "gemini-4-carbon", "usedPercentage": 99.9}
				]
			}`))
		case "Bearer bearer-refreshed":
			// Simulate proto3 omitting remainingPercentage when 0% remains (100% used).
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"resetTime": "2027-01-01T08:00:00Z",
				"modelUsages": [{"modelId": "gemini-4-carbon", "usedPercentage": 100}]
			}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()

	root := t.TempDir()
	store := pistore.NewStore(pistore.ResolveConfig(pistore.Options{
		ActiveAuthPath: filepath.Join(root, "auth.json"),
		ProfilesDir:    filepath.Join(root, "profiles"),
		SignedInPath:   filepath.Join(root, "signed-in.json"),
		PiBinary:       "/usr/bin/fake-pi",
		HomeDir:        root,
	}))

	liveAcc, err := store.SaveLogin(pistore.SaveLoginInput{
		Label:      "Live Account",
		Activate:   true,
		Credential: testCred("live", now.Add(45*time.Minute)),
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	expiredAcc, err := store.SaveLogin(pistore.SaveLoginInput{
		Label:      "Standby Expired Token",
		Activate:   false,
		Credential: testCred("expired", now.Add(-10*time.Minute)),
	}, now)
	if err != nil {
		t.Fatal(err)
	}

	clock := now
	client := NewClient()
	client.Endpoint = srv.URL + "/v1alpha:getUsagePerUserQuota"
	client.Now = func() time.Time { return clock }
	client.Refresher = func(_ context.Context, _, _ string, cred pistore.OAuthCredential) (pilogin.RefreshResult, error) {
		next := cred
		next.Access = "bearer-refreshed"
		next.Expires = clock.Add(time.Hour).UnixMilli()
		next.DpopNonce = "nonce-after-refresh"
		return pilogin.RefreshResult{
			BearerToken: "bearer-refreshed",
			Credential:  next,
		}, nil
	}

	snap1 := client.FetchAccount(context.Background(), store, liveAcc.ID, false)
	if !snap1.Available || snap1.RemainingPercentage != 87 || snap1.UsedPercentage != 13 {
		t.Fatalf("unexpected live quota snapshot: %+v", snap1)
	}
	if len(snap1.ModelUsages) != 2 || snap1.ModelUsages[0].ModelID != "gemini-4-carbon" || snap1.ModelUsages[0].UsedPercentage != 99.9 {
		t.Fatalf("expected sorted model usages, got %+v", snap1.ModelUsages)
	}
	if hits := upstreamHits.Load(); hits != 1 {
		t.Fatalf("expected 1 upstream call, got %d", hits)
	}

	// Second non-forced read within 60s serves cache.
	clock = clock.Add(5 * time.Second)
	_ = client.FetchAccount(context.Background(), store, liveAcc.ID, false)
	if hits := upstreamHits.Load(); hits != 1 {
		t.Fatalf("expected cached response without upstream hit, got %d", hits)
	}

	// Forced refresh works once, then is throttled for 10s.
	_ = client.FetchAccount(context.Background(), store, liveAcc.ID, true)
	if hits := upstreamHits.Load(); hits != 2 {
		t.Fatalf("expected forced refresh to hit upstream (2), got %d", hits)
	}
	clock = clock.Add(3 * time.Second)
	_ = client.FetchAccount(context.Background(), store, liveAcc.ID, true)
	if hits := upstreamHits.Load(); hits != 2 {
		t.Fatalf("expected 10s throttle to suppress repeat force refresh, got %d", hits)
	}

	// Expired standby account refreshes through Refresher, persists updated DPoP nonce, and parses proto3 0% remaining.
	snap2 := client.FetchAccount(context.Background(), store, expiredAcc.ID, false)
	if !snap2.Available || snap2.RemainingPercentage != 0 || snap2.UsedPercentage != 100 {
		t.Fatalf("expected 0%% remaining / 100%% used, got %+v", snap2)
	}
	savedStandby, _, err := store.GetProfile(expiredAcc.ID, clock)
	if err != nil {
		t.Fatal(err)
	}
	if savedStandby.Credential.DpopNonce != "nonce-after-refresh" {
		t.Fatalf("expected refreshed DPoP nonce persisted to standby profile, got %q", savedStandby.Credential.DpopNonce)
	}
}
