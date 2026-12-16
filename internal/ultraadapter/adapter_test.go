package ultraadapter

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/pibridge"
)

func TestAliasResolutionThinkingClampThoughtReplayIsolationAndNonStreamAssembly(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)

	pub, phys, ok := ResolveModel("gemini-flash-lite-latest")
	if !ok || pub != "gemini-flash-lite-latest" || phys != "gemini-3.5-flash-lite" {
		t.Fatalf("unexpected alias resolution: pub=%q phys=%q ok=%v", pub, phys, ok)
	}
	if got := ClampReasoningLevel("gemini-4-carbon", "xhigh"); got != "high" {
		t.Fatalf("expected carbon xhigh clamped to high, got %q", got)
	}
	if got := ClampReasoningLevel("gemini-4-neon", "xhigh"); got != "xhigh" {
		t.Fatalf("expected neon xhigh preserved, got %q", got)
	}
	if got := ClampReasoningLevel("gemini-3.5-flash-lite", "minimal"); got != "minimal" {
		t.Fatalf("expected flash-lite minimal preserved, got %q", got)
	}

	// Simulate Turn 1 output with fragmented thought signature + tool call on gemini-flash-lite-latest.
	cache := NewThoughtReplayCache(30 * time.Minute)
	scopeCallerA := CacheScope{
		CallerScope:     "caller-A",
		SessionScope:    "sess-1",
		AccountID:       "acct-1",
		GrantGeneration: 2,
		PhysicalModelID: phys,
	}

	asm := NewStreamAssembler(pub)
	for _, ev := range []string{
		`{"event_type":"step.start","index":0,"step":{"type":"thought"}}`,
		`{"event_type":"step.delta","index":0,"delta":{"type":"thought_summary","content":{"type":"text","text":"Check city"}}}`,
		`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"SIG_A_"}}`,
		`{"event_type":"step.delta","index":0,"delta":{"type":"thought_signature","signature":"PART2"}}`,
		`{"event_type":"step.stop","index":0}`,
		`{"event_type":"step.start","index":1,"step":{"type":"function_call","id":"call_99","name":"weather"}}`,
		`{"event_type":"step.delta","index":1,"delta":{"type":"arguments_delta","arguments":"{\"city\":\"Hanoi\"}"}}`,
		`{"event_type":"step.stop","index":1}`,
		`{"event_type":"interaction.completed","interaction":{"id":"int_99","model":"gemini-3.5-flash-lite","status":"requires_action","usage":{"total_input_tokens":30,"total_cached_tokens":10,"total_output_tokens":15,"total_thought_tokens":7,"total_tokens":62}}}`,
	} {
		_ = asm.ProcessRawEvent(json.RawMessage(ev))
	}
	asm.CommitThoughtSignatures(scopeCallerA, cache, now)

	nonStream := asm.BuildNonStreamJSON(pibridge.StreamChatResult{StopReason: "toolUse", ResponseID: "int_99"})
	if !strings.Contains(string(nonStream), `"model":"gemini-flash-lite-latest"`) ||
		!strings.Contains(string(nonStream), `"SIG_A_PART2"`) ||
		!strings.Contains(string(nonStream), `"total_cached_tokens":10`) {
		t.Fatalf("unexpected non-stream interaction JSON: %s", string(nonStream))
	}

	// Turn 2: OpenAI-style client drops thought signature when sending tool result back.
	turn2Payload := []byte(`{
		"model": "gemini-flash-lite-latest",
		"system_instruction": "Answer concisely.",
		"generation_config": {"thinking_level": "xhigh", "max_output_tokens": 2048},
		"input": [
			{"type": "user_input", "content": [{"type": "text", "text": "Weather in Hanoi?"}]},
			{"type": "function_call", "id": "call_99", "name": "weather", "arguments": {"city": "Hanoi"}},
			{"type": "function_result", "call_id": "call_99", "name": "weather", "result": "26C sunny"}
		]
	}`)

	// Caller A (matching scope + generation=2) recovers SIG_A_PART2 AND complete assistant usage structure!
	convA, err := InteractionsToPiRequest(turn2Payload, "gemini-flash-lite-latest", scopeCallerA, cache, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	rawA, _ := json.Marshal(convA.Context)
	if !strings.Contains(string(rawA), `"thinkingSignature":"SIG_A_PART2"`) || !strings.Contains(string(rawA), `"totalTokens":0`) {
		t.Fatalf("expected Caller A to recover cached thought signature + complete usage object, got: %s", string(rawA))
	}

	// Caller B (different CallerScope sharing identical call_99 ID) MUST NOT receive Caller A's cached signature!
	scopeCallerB := scopeCallerA
	scopeCallerB.CallerScope = "caller-B"
	convB, err := InteractionsToPiRequest(turn2Payload, "gemini-flash-lite-latest", scopeCallerB, cache, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	rawB, _ := json.Marshal(convB.Context)
	if strings.Contains(string(rawB), "SIG_A_PART2") {
		t.Fatalf("cross-caller thought signature leak into Caller B: %s", string(rawB))
	}

	// Bumping GrantGeneration (re-login) also isolates stale cached signatures!
	scopeNewGen := scopeCallerA
	scopeNewGen.GrantGeneration = 3
	convGen3, err := InteractionsToPiRequest(turn2Payload, "gemini-flash-lite-latest", scopeNewGen, cache, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	rawGen3, _ := json.Marshal(convGen3.Context)
	if strings.Contains(string(rawGen3), "SIG_A_PART2") {
		t.Fatalf("stale grant generation thought signature leaked into generation 3: %s", string(rawGen3))
	}
}
