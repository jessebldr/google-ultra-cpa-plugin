package pibridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/piruntime"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
)

func synthCred(token string, expMs int64) ultravault.PiCredential {
	return ultravault.PiCredential{
		Type:    "oauth",
		Access:  token,
		Refresh: "ref-" + token,
		Expires: expMs,
		DpopKey: ultravault.DpopJWK{
			Kty: "EC",
			Crv: "P-256",
			X:   "WKn-ZIGevcwGIyyrzFoZNBdaq9_TsqzGl96oc0CWuis",
			Y:   "y77t-RvAHRKTsSGdIYUfweuOvwrvDD-Q3Hv5J0fSKbE",
			D:   "Hndv7Zi5_ke_l948661f7631f7631f7631f7631f763",
		},
	}
}

func TestRealPiRuntimeWorkerConcurrentIsolationQuotaAndShutdown(t *testing.T) {
	rtMgr := piruntime.NewManager(piruntime.Options{})
	rtStatus := rtMgr.Detect(context.Background())
	if !rtStatus.Ready {
		t.Skipf("Official Pi runtime not present in test environment: %s", rtStatus.Diagnostic)
	}

	var seenAuthMu sync.Mutex
	seenModelTokens := make(map[string]int)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch {
		case r.URL.Path == "/quota":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"remainingPercentage":87,"resetTime":"2027-01-01T08:00:00Z","echoAuth":%q}`, auth)
		case strings.Contains(r.URL.Path, "interactions:createPerUserQuota"):
			seenAuthMu.Lock()
			seenModelTokens[auth]++
			seenAuthMu.Unlock()

			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fl, _ := w.(http.Flusher)

			events := []string{
				`{"event_type":"step.start","index":0,"step":{"type":"thought"}}`,
				`{"event_type":"step.delta","index":0,"delta":{"type":"thought_summary","content":{"type":"text","text":"plan "}}}`,
				`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"sig_part_1_"}}`,
				`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"sig_part_2"}}`,
				`{"event_type":"step.stop","index":0}`,
				`{"event_type":"step.start","index":1,"step":{"type":"function_call","id":"call_1","name":"lookup"}}`,
				`{"event_type":"step.delta","index":1,"delta":{"type":"arguments_delta","arguments":"{\"q\":\"ultra\"}"}}`,
				`{"event_type":"step.stop","index":1}`,
				`{"event_type":"interaction.completed","interaction":{"id":"int_test_1","status":"requires_action","usage":{"total_input_tokens":20,"total_cached_tokens":5,"total_output_tokens":12,"total_thought_tokens":4,"total_tokens":41}}}`,
			}
			for _, ev := range events {
				_, _ = fmt.Fprintf(w, "data: %s\n\n", ev)
				if fl != nil {
					fl.Flush()
				}
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pool := NewPool(t.TempDir(), nil)
	defer pool.QuiesceAndStop(3 * time.Second)

	wk, err := pool.Acquire(context.Background(), rtStatus.NodePath, rtStatus.PackageDir, "")
	if err != nil {
		t.Fatalf("Acquire warm Pi worker: %v", err)
	}
	if len(wk.Info().Models) < 4 {
		t.Fatalf("expected >= 4 physical google-ai-ultra models from real Pi runtime, got %d", len(wk.Info().Models))
	}

	expFuture := time.Now().Add(30 * time.Minute).UnixMilli()
	qRes, err := wk.FetchQuota(context.Background(), "acct-alpha", 1, synthCred("tok-alpha", expFuture), srv.URL+"/quota")
	if err != nil || qRes.Status != 200 || !strings.Contains(qRes.Body, `"Bearer tok-alpha"`) {
		t.Fatalf("FetchQuota unexpected: status=%d body=%s err=%v", qRes.Status, qRes.Body, err)
	}

	// Run 8 concurrent streams across 2 distinct accounts on the same warm worker and verify 100% bearer isolation + raw SSE + concatenated signature!
	var wg sync.WaitGroup
	var providerEvTotal atomic.Int64
	errCh := make(chan error, 8)

	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			acctID := "acct-alpha"
			tok := "tok-alpha"
			if idx%2 == 1 {
				acctID = "acct-bravo"
				tok = "tok-bravo"
			}
			piCtx := map[string]any{
				"systemPrompt": "Be concise.",
				"messages": []map[string]any{
					{
						"role":      "user",
						"content":   "Lookup ultra",
						"timestamp": time.Now().UnixMilli(),
					},
				},
				"tools": []map[string]any{
					{
						"name":        "lookup",
						"description": "Lookup query",
						"parameters": map[string]any{
							"type":       "object",
							"properties": map[string]any{"q": map[string]any{"type": "string"}},
						},
					},
				},
			}
			res, streamErr := wk.StreamChat(context.Background(), StreamChatInput{
				AccountID:       acctID,
				GrantGeneration: 1,
				Credential:      synthCred(tok, expFuture),
				PhysicalModelID: "gemini-4-carbon",
				Context:         piCtx,
				Reasoning:       "high",
				BaseURLOverride: srv.URL + "/v1beta",
			}, nil, func(_ json.RawMessage) {
				providerEvTotal.Add(1)
			})
			if streamErr != nil {
				errCh <- streamErr
				return
			}
			if res.StopReason != "toolUse" {
				errCh <- fmt.Errorf("expected stopReason=toolUse, got %q (err=%s)", res.StopReason, res.ErrorMessage)
				return
			}
			rawBlocks, _ := json.Marshal(res.Content)
			if !strings.Contains(string(rawBlocks), "sig_part_1_sig_part_2") {
				errCh <- fmt.Errorf("expected concatenated thought signature in Pi result, got %s", string(rawBlocks))
				return
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}

	seenAuthMu.Lock()
	alphaHits := seenModelTokens["Bearer tok-alpha"]
	bravoHits := seenModelTokens["Bearer tok-bravo"]
	seenAuthMu.Unlock()
	if alphaHits != 4 || bravoHits != 4 {
		t.Fatalf("expected 4 isolated requests per account, got alpha=%d bravo=%d", alphaHits, bravoHits)
	}
	if providerEvTotal.Load() != 8*9 {
		t.Fatalf("expected 72 raw provider SSE frames across 8 streams, got %d", providerEvTotal.Load())
	}

	// Verify QuiesceAndStop + Reopen cleanly stops the child and allows a fresh worker after rollback.
	pool.QuiesceAndStop(3 * time.Second)
	if wk.Alive() {
		t.Fatalf("expected worker stopped after QuiesceAndStop")
	}
	pool.Reopen()
	wk2, err := pool.Acquire(context.Background(), rtStatus.NodePath, rtStatus.PackageDir, "")
	if err != nil || !wk2.Alive() {
		t.Fatalf("expected clean worker re-acquisition after Reopen: %v", err)
	}
}
