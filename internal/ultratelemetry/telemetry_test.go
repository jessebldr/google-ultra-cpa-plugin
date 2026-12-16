package ultratelemetry

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
)

func TestRollingSeriesBoundaries(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 34, 56, 789000000, time.UTC)
	c := NewCollector(nil)
	for _, event := range []struct {
		age   time.Duration
		model string
	}{
		{7*24*time.Hour + time.Millisecond, "too-old"},
		{7 * 24 * time.Hour, "gemini-4-carbon"},
		{24 * time.Hour, "gemini-flash-lite-latest"},
		{22 * time.Hour, "google-ai-ultra/gemini-4-neon"},
		{time.Millisecond, "unknown"},
		{0, "gemini-4-hydrogen"},
		{-time.Millisecond, "future"},
	} {
		c.RecordBridgeCall("test", event.model, 1, 0, 1, 0, 2, "", "", time.Time{}, now.Add(-event.age))
	}
	summary := c.Collect(ultravault.Snapshot{}, now)
	day, week := summary.Series["24h"], summary.Series["7d"]
	if len(day) != 12 || len(week) != 7 || !day[0].Start.Equal(now.Add(-24*time.Hour)) || !week[0].Start.Equal(now.Add(-7*24*time.Hour)) {
		t.Fatalf("wrong rolling windows: %+v", summary.Series)
	}
	if day[0].Requests["gemini-3.5-flash-lite"] != 1 || day[1].Requests["gemini-4-neon"] != 1 || day[11].Requests["other"] != 1 || day[11].Requests["gemini-4-hydrogen"] != 1 || week[0].Requests["gemini-4-carbon"] != 1 {
		t.Fatalf("wrong bucket assignment: %+v", summary.Series)
	}
	for id, expected := range map[string]int64{"24h": 4, "7d": 5} {
		var total int64
		for _, bucket := range summary.Series[id] {
			for _, count := range bucket.Requests {
				total += count
			}
		}
		if total != expected || total != summary.Fleet[id].Requests {
			t.Fatalf("%s: got %d chart requests and %d fleet requests, want %d", id, total, summary.Fleet[id].Requests, expected)
		}
	}
}

func TestConservativeQuotaParsingAndIncrementalPiPlusBridgeTelemetry(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	// 1. Missing remainingPercentage MUST return Available=false (unknown), NEVER 0% remaining!
	unknownQ := ParseQuotaResponse(200, `{"resetTime":"2027-01-01T08:00:00Z"}`, now)
	if unknownQ.Available {
		t.Fatalf("expected missing remainingPercentage to report Available=false, got %+v", unknownQ)
	}

	liveQ := ParseQuotaResponse(200, `{"remainingPercentage":87,"resetTime":"2027-01-01T08:00:00Z","modelUsages":[{"modelId":"gemini-4-carbon","usedPercentage":99.9}]}`, now)
	if !liveQ.Available || liveQ.RemainingPercentage != 87 || liveQ.UsedPercentage != 13 || len(liveQ.ModelUsages) != 1 {
		t.Fatalf("unexpected live quota parse: %+v", liveQ)
	}

	// 2. Verify incremental partial-line .jsonl tailing + bridge calls across 1m / month windows.
	dir := t.TempDir()
	sessDir := filepath.Join(dir, "pi_lead", "sessions", "sub")
	_ = os.MkdirAll(sessDir, 0o700)
	sessFile := filepath.Join(sessDir, "session.jsonl")

	part1 := fmt.Sprintf(`{"type":"message","message":{"role":"assistant","provider":"google-ai-ultra","model":"gemini-4-carbon","timestamp":%d,"stopReason":"stop","usage":{"input":100,"output":50,"cacheRead":20,"reasoning":10,"totalTokens":170}}}`, now.Add(-20*time.Second).UnixMilli())
	// Write part1 without trailing newline first -> must hold in remainder until newline arrives!
	_ = os.WriteFile(sessFile, []byte(part1), 0o600)

	col := NewCollector([]string{filepath.Join(dir, "pi_*", "sessions", "**", "*.jsonl")})
	snap := ultravault.Snapshot{
		Accounts: []ultravault.AccountSummary{{ID: "acct-1", SignedInAt: now.Add(-24 * time.Hour)}},
		Activations: []ultravault.ActivationWindow{{
			AccountID:   "acct-1",
			ActivatedAt: now.Add(-24 * time.Hour).UnixMilli(),
		}},
	}

	sum0 := col.Collect(snap, now)
	if sum0.Fleet["1m"].Requests != 0 {
		t.Fatalf("expected partial line without newline to wait in remainder, got %d requests", sum0.Fleet["1m"].Requests)
	}

	// Append newline + bridge call!
	f, _ := os.OpenFile(sessFile, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString("\n")
	_ = f.Close()

	col.RecordBridgeCall("acct-1", "gemini-4-neon", 200, 30, 80, 15, 325, "", "", time.Time{}, now.Add(-10*time.Second))

	sum1 := col.Collect(snap, now)
	w1m := sum1.Fleet["1m"]
	if w1m.Requests != 2 || w1m.PiDirectCalls != 1 || w1m.BridgeCalls != 1 || w1m.ThoughtTokens != 25 || w1m.OutputTokens != 120 {
		t.Fatalf("unexpected merged 1m telemetry: %+v", w1m)
	}

	if last := sum1.Series["24h"][11].Requests; last["gemini-4-carbon"] != 1 || last["gemini-4-neon"] != 1 {
		t.Fatalf("missing Pi or bridge event: %v", last)
	}
	if day := sum1.Fleet["24h"]; day.InputTokens != 320 || day.CachedTokens != 50 {
		t.Fatalf("expected cache hit ratio 50/320, got %+v", day)
	}

	// 3. In-place session rewrite with identical byte size and identical mtime must still re-read via header hash!
	rewriteFile := filepath.Join(sessDir, "rewrite.jsonl")
	col2 := NewCollector([]string{rewriteFile})
	for _, tok := range []int64{11, 22} {
		line := fmt.Sprintf(`{"type":"message","message":{"role":"assistant","provider":"google-ai-ultra","model":"gemini-4-carbon","timestamp":%d,"usage":{"input":%d}}}`+"\n", now.UnixMilli(), tok)
		_ = os.WriteFile(rewriteFile, []byte(line), 0o600)
		_ = os.Chtimes(rewriteFile, now, now)
		got := col2.Collect(ultravault.Snapshot{}, now).Fleet["1m"].InputTokens
		if got != tok {
			t.Fatalf("expected in-place rewrite with preserved size/mtime to record %d, got %d", tok, got)
		}
	}
}
