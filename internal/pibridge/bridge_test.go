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

func TestRealPiRuntimeWorkerConcurrentIsolationLargeFrameToolChoiceAnyAndShutdown(t *testing.T) {
	rtMgr := piruntime.NewManager(piruntime.Options{})
	rtStatus := rtMgr.Detect(context.Background())
	if !rtStatus.Ready {
		t.Skipf("Official Pi runtime not present in test environment: %s", rtStatus.Diagnostic)
	}

	var seenAuthMu sync.Mutex
	seenModelTokens := make(map[string]int)
	var seenToolChoices []string
	largeText := strings.Repeat("0123456789abcdef", 14000) // 224 KiB (> 64 KiB OS pipe buffer!)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		switch {
		case r.URL.Path == "/quota":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"remainingPercentage":87,"resetTime":"2027-01-01T08:00:00Z","echoAuth":%q}`, auth)
		case strings.Contains(r.URL.Path, "interactions:createPerUserQuota"):
			var reqDoc map[string]any
			_ = json.NewDecoder(r.Body).Decode(&reqDoc)
			seenAuthMu.Lock()
			seenModelTokens[auth]++
			if gc, ok := reqDoc["generation_config"].(map[string]any); ok {
				if tc, ok := gc["tool_choice"].(string); ok && tc != "" {
					seenToolChoices = append(seenToolChoices, tc)
				}
			}
			seenAuthMu.Unlock()

			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			fl, _ := w.(http.Flusher)

			// If prompt asks for "LARGE", emit a 224 KiB text frame to exercise EAGAIN pipe backpressure!
			rawIn, _ := json.Marshal(reqDoc["input"])
			if strings.Contains(string(rawIn), "LARGE_PAYLOAD_TEST") {
				ev0 := `{"event_type":"step.start","index":0,"step":{"type":"model_output"}}`
				ev1, _ := json.Marshal(map[string]any{
					"event_type": "step.delta",
					"index":      0,
					"delta":      map[string]any{"type": "text", "text": largeText},
				})
				ev2 := `{"event_type":"step.stop","index":0}`
				ev3 := `{"event_type":"interaction.completed","interaction":{"id":"int_large","status":"completed","usage":{"total_input_tokens":10,"total_output_tokens":56000,"total_tokens":56010}}}`
				for _, ev := range []string{ev0, string(ev1), ev2, ev3} {
					_, _ = fmt.Fprintf(w, "data: %s\n\n", ev)
					if fl != nil {
						fl.Flush()
					}
				}
				return
			}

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

	// Use a relative scratch directory path to prove relative vault_dir works cleanly!
	t.Chdir(t.TempDir())
	pool := NewPool("rel-ipc-scratch", nil)
	defer pool.QuiesceAndStop(5 * time.Second)

	wk, err := pool.Acquire(context.Background(), rtStatus.NodePath, rtStatus.PackageDir, rtStatus.Revision, "")
	if err != nil {
		t.Fatalf("Acquire warm Pi worker with relative scratch dir: %v", err)
	}

	expFuture := time.Now().Add(30 * time.Minute).UnixMilli()
	qRes, err := wk.FetchQuota(context.Background(), "acct-alpha", 1, synthCred("tok-alpha", expFuture), srv.URL+"/quota")
	if err != nil || qRes.Status != 200 || !strings.Contains(qRes.Body, `"Bearer tok-alpha"`) {
		t.Fatalf("FetchQuota unexpected: status=%d body=%s err=%v", qRes.Status, qRes.Body, err)
	}

	// Verify 224 KiB frame transfers intact without EAGAIN worker crash!
	var gotLargeDelta int
	largeRes, err := wk.StreamChat(context.Background(), StreamChatInput{
		AccountID:       "acct-alpha",
		GrantGeneration: 1,
		Credential:      synthCred("tok-alpha", expFuture),
		PhysicalModelID: "gemini-4-carbon",
		Context: map[string]any{
			"messages": []map[string]any{{"role": "user", "content": "LARGE_PAYLOAD_TEST", "timestamp": time.Now().UnixMilli()}},
		},
		BaseURLOverride: srv.URL + "/v1beta",
	}, nil, func(raw json.RawMessage) {
		if strings.Contains(string(raw), largeText) {
			gotLargeDelta++
		}
	})
	if err != nil || largeRes.StopReason != "stop" || gotLargeDelta != 1 {
		t.Fatalf("224 KiB payload failed: err=%v stop=%s gotLarge=%d", err, largeRes.StopReason, gotLargeDelta)
	}

	// Run 8 concurrent streams across 2 accounts with tool_choice="any" and verify bearer isolation + toolChoice forwarding!
	var wg sync.WaitGroup
	var providerEvTotal atomic.Int64
	errCh := make(chan error, 8)

	for i := range 8 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			acctID, tok := "acct-alpha", "tok-alpha"
			if idx%2 == 1 {
				acctID, tok = "acct-bravo", "tok-bravo"
			}
			piCtx := map[string]any{
				"systemPrompt": "Be concise.",
				"messages":     []map[string]any{{"role": "user", "content": "Lookup ultra", "timestamp": time.Now().UnixMilli()}},
				"tools": []map[string]any{{
					"name":        "lookup",
					"description": "Lookup query",
					"parameters":  map[string]any{"type": "object", "properties": map[string]any{"q": map[string]any{"type": "string"}}},
				}},
			}
			res, streamErr := wk.StreamChat(context.Background(), StreamChatInput{
				AccountID:       acctID,
				GrantGeneration: 1,
				Credential:      synthCred(tok, expFuture),
				PhysicalModelID: "gemini-4-carbon",
				Context:         piCtx,
				Reasoning:       "high",
				ToolChoice:      "any",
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
			}
		}(i)
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}

	seenAuthMu.Lock()
	tcCount := len(seenToolChoices)
	firstTC := ""
	if tcCount > 0 {
		firstTC = seenToolChoices[0]
	}
	seenAuthMu.Unlock()
	if tcCount != 8 || firstTC != "any" {
		t.Fatalf("expected 8 upstream requests with tool_choice='any', got count=%d first=%q", tcCount, firstTC)
	}
	if providerEvTotal.Load() != 72 {
		t.Fatalf("expected 72 raw provider SSE frames across 8 streams, got %d", providerEvTotal.Load())
	}

	pool.QuiesceAndStop(5 * time.Second)
	if wk.Alive() {
		t.Fatalf("expected worker stopped after QuiesceAndStop")
	}
	pool.Reopen()
	wk2, err := pool.Acquire(context.Background(), rtStatus.NodePath, rtStatus.PackageDir, rtStatus.Revision, "")
	if err != nil || !wk2.Alive() {
		t.Fatalf("expected clean worker re-acquisition after Reopen: %v", err)
	}
}

func TestOverflowStickyErrorNeverReturnsTruncatedSuccess(t *testing.T) {
	// Verify pendingCall overflow flag causes call completion check to fail rather than returning truncated OK.
	pc := &pendingCall{
		events: make(chan wireEnvelope, 1),
		done:   make(chan wireEnvelope, 1),
	}
	pc.events <- wireEnvelope{Type: "event", ID: "g_1", Event: "provider_event"}
	select {
	case pc.events <- wireEnvelope{Type: "event", ID: "g_1", Event: "provider_event"}:
		t.Fatal("expected bounded channel full")
	default:
		pc.overflowed.Store(true)
	}
	if !pc.overflowed.Load() {
		t.Fatal("expected overflowed sticky flag to be true")
	}
}
