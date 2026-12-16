package ultraadapter

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/pibridge"
)

func TestAliasThinkingClampToolChoiceImageValidationAllowanceAndThoughtReplay(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	pub, phys, ok := ResolveModel("gemini-flash-lite-latest")
	if !ok || pub != "gemini-flash-lite-latest" || phys != "gemini-3.5-flash-lite" {
		t.Fatalf("unexpected alias resolution: pub=%q phys=%q ok=%v", pub, phys, ok)
	}

	// 1. Verify exact Pi monthly allowance error wording classifies as monthly_quota until Pacific midnight Jan 1, 2027!
	cl := ClassifyFailure(http.StatusTooManyRequests, nil, "429 You've reached your monthly Google AI Ultra allowance in third-party apps. Your allowance resets on January 1, 2027.", now)
	if cl.Kind != "monthly_quota" || cl.ParkAccountUntil.Before(time.Date(2027, 1, 1, 7, 0, 0, 0, time.UTC)) {
		t.Fatalf("expected monthly_quota parked until Jan 1 2027 Pacific midnight, got %+v", cl)
	}
	// Per-minute 429 must stay rate_limit (short RetryAfter), not monthly_quota!
	burst := ClassifyFailure(http.StatusTooManyRequests, map[string]string{"Retry-After": "12"}, "429 quota exceeded for quota metric per minute", now)
	if burst.Kind != "rate_limit" || burst.RetryAfter != 12*time.Second {
		t.Fatalf("expected per-minute rate_limit with 12s RetryAfter, got %+v", burst)
	}

	// 2. Verify tool_choice="required" -> "any" and external HTTP image URLs are rejected explicitly!
	reqRequired := []byte(`{"model":"gemini-4-carbon","generation_config":{"tool_choice":"required"},"input":[{"type":"user_input","content":[{"type":"text","text":"Call tool"}]}]}`)
	convReq, err := InteractionsToPiRequest(reqRequired, "", CacheScope{}, nil, now)
	if err != nil || convReq.ToolChoice != "any" {
		t.Fatalf("expected tool_choice='required' -> 'any', got %q err=%v", convReq.ToolChoice, err)
	}

	reqExtImg := []byte(`{"model":"gemini-4-carbon","input":[{"type":"user_input","content":[{"type":"text","text":"See image"},{"type":"image_url","image_url":{"url":"https://example.com/pic.png"}}]}]}`)
	if _, err := InteractionsToPiRequest(reqExtImg, "", CacheScope{}, nil, now); err == nil {
		t.Fatal("expected external HTTP image URL to be rejected with validation error")
	}

	// 3. Turn 1: Compute TurnPrefixDigest from Turn 1 request, then emit parallel tool calls + fragmented thought signature.
	cache := NewThoughtReplayCache(30 * time.Minute)
	turn1Payload := []byte(`{
		"model": "gemini-flash-lite-latest",
		"system_instruction": "Answer concisely.",
		"input": [{"type": "user_input", "content": [{"type": "text", "text": "Weather in Hanoi and Saigon?"}]}]
	}`)
	baseScopeA := CacheScope{
		CallerScope:     "caller-A",
		SessionScope:    "sess-1",
		AccountID:       "acct-1",
		GrantGeneration: 2,
		PhysicalModelID: phys,
	}
	conv1, err := InteractionsToPiRequest(turn1Payload, "gemini-flash-lite-latest", baseScopeA, cache, now)
	if err != nil {
		t.Fatal(err)
	}
	commitScopeA := baseScopeA
	commitScopeA.TurnPrefixDigest = conv1.TurnPrefixDigest

	asm := NewStreamAssembler(pub)
	for _, ev := range []string{
		`{"event_type":"step.start","index":0,"step":{"type":"thought"}}`,
		`{"event_type":"step.delta","index":0,"delta":{"type":"thought_summary","content":{"type":"text","text":"Check both cities"}}}`,
		`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"SIG_A_"}}`,
		`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"PART2"}}`,
		`{"event_type":"step.stop","index":0}`,
		`{"event_type":"step.start","index":1,"step":{"type":"function_call","id":"call_1","name":"weather"}}`,
		`{"event_type":"step.delta","index":1,"delta":{"type":"arguments_delta","arguments":"{\"city\":\"Hanoi\"}"}}`,
		`{"event_type":"step.stop","index":1}`,
		`{"event_type":"step.start","index":2,"step":{"type":"function_call","id":"call_2","name":"weather"}}`,
		`{"event_type":"step.delta","index":2,"delta":{"type":"arguments_delta","arguments":"{\"city\":\"Saigon\"}"}}`,
		`{"event_type":"step.stop","index":2}`,
		`{"event_type":"interaction.completed","interaction":{"id":"int_99","model":"gemini-3.5-flash-lite","status":"requires_action","usage":{"total_input_tokens":30,"total_cached_tokens":10,"total_output_tokens":15,"total_thought_tokens":7,"total_tokens":62}}}`,
	} {
		_ = asm.ProcessRawEvent(json.RawMessage(ev))
	}
	asm.CommitThoughtSignatures(commitScopeA, cache, now)

	nonStream := asm.BuildNonStreamJSON(pibridge.StreamChatResult{StopReason: "toolUse", ResponseID: "int_99"})
	if !strings.Contains(string(nonStream), `"model":"gemini-flash-lite-latest"`) || !strings.Contains(string(nonStream), `"SIG_A_PART2"`) {
		t.Fatalf("unexpected non-stream interaction JSON: %s", string(nonStream))
	}

	// Turn 2: Parallel tool results with matching conversation prefix -> recovers SIG_A_PART2!
	turn2Payload := []byte(`{
		"model": "gemini-flash-lite-latest",
		"system_instruction": "Answer concisely.",
		"input": [
			{"type": "user_input", "content": [{"type": "text", "text": "Weather in Hanoi and Saigon?"}]},
			{"type": "function_call", "id": "call_1", "name": "weather", "arguments": {"city": "Hanoi"}},
			{"type": "function_call", "id": "call_2", "name": "weather", "arguments": {"city": "Saigon"}},
			{"type": "function_result", "call_id": "call_1", "name": "weather", "result": "26C"},
			{"type": "function_result", "call_id": "call_2", "name": "weather", "result": "31C"}
		]
	}`)
	conv2A, err := InteractionsToPiRequest(turn2Payload, "gemini-flash-lite-latest", baseScopeA, cache, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	raw2A, _ := json.Marshal(conv2A.Context)
	if !strings.Contains(string(raw2A), `"thinkingSignature":"SIG_A_PART2"`) {
		t.Fatalf("expected Caller A with matching prefix to recover SIG_A_PART2, got %s", string(raw2A))
	}

	// Empty CallerScope (untrusted caller) MUST NOT replay cached signatures!
	untrustedScope := baseScopeA
	untrustedScope.CallerScope = ""
	convUntrusted, err := InteractionsToPiRequest(turn2Payload, "gemini-flash-lite-latest", untrustedScope, cache, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	rawUntrusted, _ := json.Marshal(convUntrusted.Context)
	if strings.Contains(string(rawUntrusted), "SIG_A_PART2") {
		t.Fatalf("untrusted empty CallerScope leaked cached signature: %s", string(rawUntrusted))
	}

	// Conflicting signature under same key MUST tombstone the entry so ambiguous signatures are never replayed!
	cache.Store(commitScopeA, "call_1", "weather", map[string]any{"city": "Hanoi"}, []SignedThoughtBlock{{Thinking: "Other", Signature: "CONFLICT_SIG"}}, now.Add(2*time.Second))
	if got := cache.Lookup(commitScopeA, "call_1", "weather", map[string]any{"city": "Hanoi"}, now.Add(3*time.Second)); len(got) != 0 {
		t.Fatalf("expected tombstoned collision entry to return nil, got %+v", got)
	}
}
