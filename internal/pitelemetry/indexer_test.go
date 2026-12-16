package pitelemetry

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pistore"
)

func TestIndexerWindowsAttributionErrorsAndLargeLineSafety(t *testing.T) {
	root := t.TempDir()
	sessDir := filepath.Join(root, "pi_lead", "sessions", "--project--")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	tMonthAgo := now.Add(-10 * 24 * time.Hour) // Still in Dec 2026 monthly cycle, outside 7d!
	t3Days := now.Add(-3 * 24 * time.Hour)     // Inside 7d, outside 24h
	t2Hours := now.Add(-2 * time.Hour)         // Inside 5h & 24h, outside 1m
	t20Sec := now.Add(-20 * time.Second)       // Inside 1m burst monitor!
	t10Sec := now.Add(-10 * time.Second)       // 429 error on Account B!

	hugeOtherProviderLine := fmt.Sprintf(`{"type":"message","timestamp":%q,"message":{"role":"assistant","provider":"cliproxy","model":"gpt-6.3-astra","content":[{"type":"text","text":%q}]}}`,
		now.Format(time.RFC3339), strings.Repeat("x", 150_000))

	lines := []string{
		hugeOtherProviderLine,
		// Account A turns:
		fmt.Sprintf(`{"type":"message","timestamp":%q,"message":{"role":"assistant","provider":"google-ai-ultra","model":"gemini-4-carbon","stopReason":"stop","timestamp":%d,"usage":{"input":1000,"output":200,"cacheRead":300,"cacheWrite":0,"reasoning":50,"totalTokens":1500}}}`,
			tMonthAgo.Format(time.RFC3339), tMonthAgo.UnixMilli()),
		fmt.Sprintf(`{"type":"message","timestamp":%q,"message":{"role":"assistant","provider":"google-ai-ultra","model":"gemini-4-hydrogen","stopReason":"stop","timestamp":%d,"usage":{"input":2000,"output":400,"cacheRead":0,"cacheWrite":100,"reasoning":80,"totalTokens":2500}}}`,
			t3Days.Format(time.RFC3339), t3Days.UnixMilli()),
		fmt.Sprintf(`{"type":"message","timestamp":%q,"message":{"role":"assistant","provider":"google-ai-ultra","model":"gemini-4-carbon","stopReason":"toolUse","timestamp":%d,"usage":{"input":500,"output":100,"cacheRead":50,"cacheWrite":0,"reasoning":25,"totalTokens":650}}}`,
			t2Hours.Format(time.RFC3339), t2Hours.UnixMilli()),
		// Account B turns (activated 30 minutes ago):
		fmt.Sprintf(`{"type":"message","timestamp":%q,"message":{"role":"assistant","provider":"google-ai-ultra","model":"gemini-4-carbon","stopReason":"stop","timestamp":%d,"usage":{"input":300,"output":60,"cacheRead":40,"cacheWrite":0,"reasoning":15,"totalTokens":400}}}`,
			t20Sec.Format(time.RFC3339), t20Sec.UnixMilli()),
		fmt.Sprintf(`{"type":"message","timestamp":%q,"message":{"role":"assistant","provider":"google-ai-ultra","model":"gemini-4-carbon","stopReason":"error","errorMessage":"429 Monthly Google AI Ultra allowance reached (resets in 2d 5h). Use a Gemini API key until then.","timestamp":%d,"usage":{"input":0,"output":0,"totalTokens":0}}}`,
			t10Sec.Format(time.RFC3339), t10Sec.UnixMilli()),
	}

	logFile := filepath.Join(sessDir, "session-1.jsonl")
	if err := os.WriteFile(logFile, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	switchAt := now.Add(-30 * time.Minute)
	accounts := []pistore.ProfileSummary{
		{ID: "ultra-a", Label: "Alpha", SignedInAt: now.Add(-12 * 24 * time.Hour)},
		{ID: "ultra-b", Label: "Bravo", Active: true, SignedInAt: switchAt},
	}
	activations := []pistore.ActivationWindow{
		{AccountID: "ultra-a", ActivatedAt: now.Add(-12 * 24 * time.Hour).UnixMilli(), DeactivatedAt: switchAt.UnixMilli()},
		{AccountID: "ultra-b", ActivatedAt: switchAt.UnixMilli(), DeactivatedAt: 0},
	}

	idx := NewIndexer()
	glob := filepath.Join(root, "pi_*", "sessions", "**", "*.jsonl")
	rep := idx.Collect([]string{glob, glob}, activations, accounts, nil, now)

	if rep.IndexedFiles != 1 {
		t.Fatalf("expected 1 deduplicated indexed file, got %d", rep.IndexedFiles)
	}
	if rep.TotalTurns != 5 {
		t.Fatalf("expected 5 google-ai-ultra turns, got %d", rep.TotalTurns)
	}
	if rep.Fleet.Last1m.Requests != 2 || rep.Fleet.Last1m.TotalTokens != 400 || rep.Fleet.Last1m.RateLimit429 != 1 {
		t.Fatalf("unexpected 1m burst counters: %+v", rep.Fleet.Last1m)
	}
	if rep.Fleet.Last5h.Requests != 3 || rep.Fleet.Last5h.TotalTokens != 1050 {
		t.Fatalf("unexpected 5h counters: %+v", rep.Fleet.Last5h)
	}
	if rep.Fleet.Last7d.Requests != 4 || rep.Fleet.Last7d.TotalTokens != 3550 {
		t.Fatalf("unexpected 7d counters: %+v", rep.Fleet.Last7d)
	}
	if rep.Fleet.CurrentMonth.Requests != 5 || rep.Fleet.CurrentMonth.TotalTokens != 5050 || rep.Fleet.CurrentMonth.ThinkingTokens != 170 || rep.Fleet.CurrentMonth.CachedTokens != 490 {
		t.Fatalf("unexpected monthly counters: %+v", rep.Fleet.CurrentMonth)
	}

	accA := rep.ByAccount["ultra-a"]
	if accA.CurrentMonth.Requests != 3 || accA.CurrentMonth.TotalTokens != 4650 {
		t.Fatalf("unexpected Account A monthly attribution: %+v", accA.CurrentMonth)
	}
	accB := rep.ByAccount["ultra-b"]
	if accB.CurrentMonth.Requests != 2 || accB.Errors.Allowance429Count != 1 {
		t.Fatalf("unexpected Account B attribution: month=%+v errors=%+v", accB.CurrentMonth, accB.Errors)
	}
	expectedReset := t10Sec.Add(53 * time.Hour)
	if accB.Errors.ObservedResetAt.Sub(expectedReset).Abs() > time.Second {
		t.Fatalf("expected parsed allowance reset ~%s, got %s", expectedReset, accB.Errors.ObservedResetAt)
	}

	// Verify incremental append tailing + partial-line deferral + truncation reset.
	f, err := os.OpenFile(logFile, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	partial := fmt.Sprintf(`{"type":"message","timestamp":%q,"message":{"role":"assistant","provider":"google-ai-ultra","model":"gemini-4-neon","stopReason":"stop","timestamp":%d,"usage":{"input":100,"output":50,"totalTokens":150}}}`,
		now.Add(-5*time.Second).Format(time.RFC3339), now.Add(-5*time.Second).UnixMilli())
	// Write without trailing '\n' first (simulating an in-flight flush).
	if _, err := f.WriteString(partial[:len(partial)-10]); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	repPartial := idx.Collect([]string{glob}, activations, accounts, nil, now)
	if repPartial.TotalTurns != 5 {
		t.Fatalf("expected incomplete trailing line to wait for newline, got %d turns", repPartial.TotalTurns)
	}

	// Finish writing the rest of the line + '\n'.
	f, err = os.OpenFile(logFile, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(partial[len(partial)-10:] + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	repAppended := idx.Collect([]string{glob}, activations, accounts, nil, now)
	if repAppended.TotalTurns != 6 || repAppended.Fleet.CurrentMonth.TotalTokens != 5200 {
		t.Fatalf("expected incremental tail to pick up 6th turn (5200 tokens), got turns=%d tokens=%d",
			repAppended.TotalTurns, repAppended.Fleet.CurrentMonth.TotalTokens)
	}

	// Rewrite the tail (replacing the 429 line with a larger clean turn while keeping the >150KB prefix identical):
	// tailHash must detect the edit and drop the deleted 429!
	rewrittenLines := append([]string{}, lines[:len(lines)-1]...)
	rewrittenLines = append(rewrittenLines,
		fmt.Sprintf(`{"type":"message","timestamp":%q,"message":{"role":"assistant","provider":"google-ai-ultra","model":"gemini-4-carbon","stopReason":"stop","timestamp":%d,"usage":{"input":500,"output":250,"totalTokens":750}}}`,
			t10Sec.Format(time.RFC3339), t10Sec.UnixMilli()),
		partial,
	)
	if err := os.WriteFile(logFile, []byte(strings.Join(rewrittenLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	repRewritten := idx.Collect([]string{glob}, activations, accounts, nil, now)
	if repRewritten.Fleet.Errors.Allowance429Count != 0 {
		t.Fatalf("expected tail rewrite to invalidate stale 429 count, got %d", repRewritten.Fleet.Errors.Allowance429Count)
	}

	// Verify local paths and non-Google internal URLs are redacted in error summaries.
	sanitized := sanitizeErrorMessage("401 failed reading /home/alice/.pi/agent/auth.json via http://internal-box.local:8317/proxy; see https://ai.dev/connect")
	if strings.Contains(sanitized, "/home/alice") || strings.Contains(sanitized, "internal-box.local") {
		t.Fatalf("expected path and internal host redacted, got %q", sanitized)
	}
	if !strings.Contains(sanitized, "https://ai.dev/connect") {
		t.Fatalf("expected public Google guide link preserved, got %q", sanitized)
	}
}
