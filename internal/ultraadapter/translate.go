package ultraadapter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/pibridge"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// ConvertedPiRequest is the complete input bundle ready for pibridge.Worker.StreamChat.
type ConvertedPiRequest struct {
	PublicModelID    string
	PhysicalModelID  string
	Context          map[string]any
	Reasoning        string
	MaxTokens        int
	ToolChoice       string
	SessionScope     string
	TurnPrefixDigest string
}

// UsageMetrics captures original Google Interactions token counters before Pi's internal normalization.
type UsageMetrics struct {
	InputTokens   int64 `json:"total_input_tokens"`
	CachedTokens  int64 `json:"total_cached_tokens"`
	OutputTokens  int64 `json:"total_output_tokens"`
	ThoughtTokens int64 `json:"total_thought_tokens"`
	TotalTokens   int64 `json:"total_tokens"`
}

func zeroPiUsage() map[string]any {
	return map[string]any{
		"input":       0,
		"output":      0,
		"cacheRead":   0,
		"cacheWrite":  0,
		"totalTokens": 0,
		"cost": map[string]any{
			"input":      0,
			"output":     0,
			"cacheRead":  0,
			"cacheWrite": 0,
			"total":      0,
		},
	}
}

// InteractionsToPiRequest translates a CPA FormatInteractions request payload into a complete Pi Context.
func InteractionsToPiRequest(
	payload []byte,
	reqModel string,
	scope CacheScope,
	cache *ThoughtReplayCache,
	now time.Time,
) (ConvertedPiRequest, error) {
	root := gjson.ParseBytes(payload)
	modelCandidate := strings.TrimSpace(reqModel)
	if modelCandidate == "" {
		modelCandidate = strings.TrimSpace(root.Get("model").String())
	}
	publicID, physicalID, ok := ResolveModel(modelCandidate)
	if !ok {
		return ConvertedPiRequest{}, fmt.Errorf("unsupported Google AI Ultra model %q", modelCandidate)
	}
	scope.PhysicalModelID = physicalID
	if scope.SessionScope == "" {
		scope.SessionScope = firstNonEmptyStr(
			root.Get("previous_interaction_id").String(),
			root.Get("environment_id").String(),
		)
	}

	sysPrompt := extractSystemInstruction(root.Get("system_instruction"))
	tools := extractPiTools(root.Get("tools"))

	messages, err := extractPiMessages(root.Get("input"), sysPrompt, physicalID, scope, cache, now)
	if err != nil {
		return ConvertedPiRequest{}, err
	}
	if len(messages) == 0 {
		return ConvertedPiRequest{}, errors.New("interactions request contains no input messages")
	}

	genCfg := root.Get("generation_config")
	rawLevel := firstNonEmptyStr(
		genCfg.Get("thinking_level").String(),
		genCfg.Get("reasoning_effort").String(),
		root.Get("reasoning_effort").String(),
		root.Get("reasoning.effort").String(),
		budgetToThinkingLevel(genCfg.Get("thinking_budget"), root.Get("thinking.budget_tokens")),
	)
	reasoning := ClampReasoningLevel(physicalID, rawLevel)

	maxTokens := int(genCfg.Get("max_output_tokens").Int())
	if maxTokens <= 0 {
		maxTokens = int(root.Get("max_output_tokens").Int())
	}
	if maxTokens <= 0 {
		maxTokens = int(root.Get("max_tokens").Int())
	}

	toolChoice, err := parseToolChoice(genCfg.Get("tool_choice"), root.Get("tool_choice"))
	if err != nil {
		return ConvertedPiRequest{}, err
	}

	piCtx := map[string]any{
		"messages": messages,
	}
	if sysPrompt != "" {
		piCtx["systemPrompt"] = sysPrompt
	}
	if len(tools) > 0 {
		piCtx["tools"] = tools
	}

	return ConvertedPiRequest{
		PublicModelID:    publicID,
		PhysicalModelID:  physicalID,
		Context:          piCtx,
		Reasoning:        reasoning,
		MaxTokens:        maxTokens,
		ToolChoice:       toolChoice,
		SessionScope:     scope.SessionScope,
		TurnPrefixDigest: computeTurnPrefixDigest(sysPrompt, messages),
	}, nil
}

func parseToolChoice(nodes ...gjson.Result) (string, error) {
	for _, n := range nodes {
		if !n.Exists() || n.Type == gjson.Null {
			continue
		}
		if n.IsObject() {
			t := strings.ToLower(strings.TrimSpace(n.Get("type").String()))
			switch t {
			case "auto":
				return "auto", nil
			case "none":
				return "none", nil
			case "any", "required":
				return "any", nil
			default:
				return "", errors.New("named-function tool_choice objects are not supported by Google AI Ultra Interactions API; use auto, required, any, or none")
			}
		}
		val := strings.ToLower(strings.TrimSpace(n.String()))
		if val == "" {
			continue
		}
		switch val {
		case "none":
			return "none", nil
		case "auto":
			return "auto", nil
		case "required", "any":
			return "any", nil
		default:
			return "", fmt.Errorf("unsupported tool_choice %q; use auto, required, any, or none", n.String())
		}
	}
	return "", nil
}

func extractSystemInstruction(node gjson.Result) string {
	if !node.Exists() {
		return ""
	}
	if node.Type == gjson.String {
		return node.String()
	}
	if node.IsArray() {
		var parts []string
		node.ForEach(func(_, item gjson.Result) bool {
			if txt := extractStepText(item); txt != "" {
				parts = append(parts, txt)
			}
			return true
		})
		return strings.Join(parts, "\n")
	}
	return extractStepText(node)
}

func extractPiTools(node gjson.Result) []map[string]any {
	if !node.Exists() || !node.IsArray() {
		return nil
	}
	var out []map[string]any
	node.ForEach(func(_, t gjson.Result) bool {
		fn := t
		if nested := t.Get("function"); nested.Exists() && nested.IsObject() {
			fn = nested
		}
		name := strings.TrimSpace(fn.Get("name").String())
		if name == "" {
			return true
		}
		params := map[string]any{"type": "object", "properties": map[string]any{}}
		pNode := fn.Get("parameters")
		if !pNode.Exists() {
			pNode = fn.Get("input_schema")
		}
		if pNode.Exists() && pNode.IsObject() {
			var parsed map[string]any
			if json.Unmarshal([]byte(pNode.Raw), &parsed) == nil && len(parsed) > 0 {
				params = parsed
			}
		}
		out = append(out, map[string]any{
			"name":        name,
			"description": fn.Get("description").String(),
			"parameters":  params,
		})
		return true
	})
	return out
}

func extractPiMessages(
	inputNode gjson.Result,
	sysPrompt string,
	physicalModelID string,
	scope CacheScope,
	cache *ThoughtReplayCache,
	now time.Time,
) ([]map[string]any, error) {
	if !inputNode.Exists() {
		return nil, nil
	}
	if inputNode.Type == gjson.String && strings.TrimSpace(inputNode.String()) != "" {
		return []map[string]any{
			{
				"role":      "user",
				"content":   inputNode.String(),
				"timestamp": now.UnixMilli(),
			},
		}, nil
	}
	if !inputNode.IsArray() {
		return nil, nil
	}

	tsBase := now.UnixMilli()
	var messages []map[string]any
	var pendingAssistant []map[string]any
	pendingHasSignedThought := false
	pendingHasToolCall := false
	toolNamesByID := make(map[string]string)

	flushAssistant := func() {
		if len(pendingAssistant) == 0 {
			return
		}
		blocks := pendingAssistant
		if pendingHasToolCall && !pendingHasSignedThought && cache != nil && strings.TrimSpace(scope.CallerScope) != "" {
			turnScope := scope
			turnScope.TurnPrefixDigest = computeTurnPrefixDigest(sysPrompt, messages)
			for _, b := range blocks {
				if b["type"] == "toolCall" {
					callID, _ := b["id"].(string)
					callName, _ := b["name"].(string)
					replayed := cache.Lookup(turnScope, callID, callName, b["arguments"], now)
					if len(replayed) > 0 {
						injected := make([]map[string]any, 0, len(replayed)+len(blocks))
						for _, tb := range replayed {
							injected = append(injected, map[string]any{
								"type":              "thinking",
								"thinking":          tb.Thinking,
								"thinkingSignature": tb.Signature,
							})
						}
						for _, orig := range blocks {
							if orig["type"] == "thinking" {
								if sig, _ := orig["thinkingSignature"].(string); sig == "" {
									continue
								}
							}
							injected = append(injected, orig)
						}
						blocks = injected
						break
					}
				}
			}
		}
		stopReason := "stop"
		if pendingHasToolCall {
			stopReason = "toolUse"
		}
		tsBase++
		messages = append(messages, map[string]any{
			"role":       "assistant",
			"content":    blocks,
			"api":        "google-interactions",
			"provider":   ultravault.PiProviderID,
			"model":      physicalModelID,
			"usage":      zeroPiUsage(),
			"stopReason": stopReason,
			"timestamp":  tsBase,
		})
		pendingAssistant = nil
		pendingHasSignedThought = false
		pendingHasToolCall = false
	}

	stepSeq := 0
	var convErr error
	inputNode.ForEach(func(_, step gjson.Result) bool {
		stepSeq++
		stepType := strings.ToLower(strings.TrimSpace(firstNonEmptyStr(step.Get("type").String(), step.Get("role").String())))

		switch stepType {
		case "user_input", "user":
			flushAssistant()
			content, err := extractUserOrToolContent(step.Get("content"))
			if err != nil {
				convErr = err
				return false
			}
			if len(content) == 0 {
				if txt := step.Get("text").String(); txt != "" {
					content = []map[string]any{{"type": "text", "text": txt}}
				}
			}
			if len(content) > 0 {
				tsBase++
				messages = append(messages, map[string]any{
					"role":      "user",
					"content":   content,
					"timestamp": tsBase,
				})
			}

		case "thought", "thinking":
			text := extractThoughtText(step)
			sig := strings.TrimSpace(firstNonEmptyStr(step.Get("signature").String(), step.Get("thinkingSignature").String()))
			if sig == "skip_thought_signature_validator" {
				sig = ""
			}
			if text == "" && sig == "" {
				return true
			}
			blk := map[string]any{
				"type":     "thinking",
				"thinking": text,
			}
			if sig != "" {
				blk["thinkingSignature"] = sig
				pendingHasSignedThought = true
			}
			pendingAssistant = append(pendingAssistant, blk)

		case "model_output", "assistant":
			parts, err := extractUserOrToolContent(step.Get("content"))
			if err != nil {
				convErr = err
				return false
			}
			for _, part := range parts {
				if part["type"] == "text" {
					if txt, _ := part["text"].(string); txt != "" {
						pendingAssistant = append(pendingAssistant, map[string]any{
							"type": "text",
							"text": txt,
						})
					}
				}
			}

		case "function_call", "tool_call", "tool_use":
			callID := strings.TrimSpace(firstNonEmptyStr(step.Get("id").String(), step.Get("call_id").String()))
			if callID == "" {
				callID = fmt.Sprintf("call_%d", stepSeq)
			}
			name := strings.TrimSpace(firstNonEmptyStr(step.Get("name").String(), step.Get("function.name").String()))
			args := parseToolArgsObject(firstExistingNode(step, "arguments", "args", "input", "function.arguments"))
			if name != "" {
				toolNamesByID[callID] = name
			}
			if sig := strings.TrimSpace(step.Get("signature").String()); sig != "" && sig != "skip_thought_signature_validator" && !pendingHasSignedThought {
				pendingAssistant = append(pendingAssistant, map[string]any{
					"type":              "thinking",
					"thinking":          "",
					"thinkingSignature": sig,
				})
				pendingHasSignedThought = true
			}
			pendingHasToolCall = true
			pendingAssistant = append(pendingAssistant, map[string]any{
				"type":      "toolCall",
				"id":        callID,
				"name":      name,
				"arguments": args,
			})

		case "function_result", "tool_result", "tool":
			flushAssistant()
			callID := strings.TrimSpace(firstNonEmptyStr(step.Get("call_id").String(), step.Get("tool_call_id").String(), step.Get("id").String()))
			name := strings.TrimSpace(step.Get("name").String())
			if name == "" {
				name = toolNamesByID[callID]
			}
			if name == "" {
				name = "tool"
			}
			resNode := firstExistingNode(step, "result", "output", "content")
			content, err := extractUserOrToolContent(resNode)
			if err != nil {
				convErr = err
				return false
			}
			if len(content) == 0 {
				content = []map[string]any{{"type": "text", "text": ""}}
			}
			tsBase++
			messages = append(messages, map[string]any{
				"role":       "toolResult",
				"toolCallId": callID,
				"toolName":   name,
				"content":    content,
				"isError":    step.Get("is_error").Bool(),
				"timestamp":  tsBase,
			})
		}
		return true
	})

	if convErr != nil {
		return nil, convErr
	}
	flushAssistant()
	return messages, nil
}

func extractUserOrToolContent(node gjson.Result) ([]map[string]any, error) {
	if !node.Exists() {
		return nil, nil
	}
	if node.Type == gjson.String {
		return []map[string]any{{"type": "text", "text": node.String()}}, nil
	}
	var out []map[string]any
	var partErr error
	appendPart := func(p gjson.Result) {
		if p.Type == gjson.String {
			out = append(out, map[string]any{"type": "text", "text": p.String()})
			return
		}
		typ := strings.ToLower(strings.TrimSpace(p.Get("type").String()))
		switch typ {
		case "image", "input_image":
			mime := strings.TrimSpace(firstNonEmptyStr(p.Get("mime_type").String(), p.Get("media_type").String(), p.Get("source.media_type").String()))
			data := strings.TrimSpace(firstNonEmptyStr(p.Get("data").String(), p.Get("source.data").String()))
			urlStr := strings.TrimSpace(firstNonEmptyStr(p.Get("image_url.url").String(), p.Get("image_url").String(), p.Get("url").String(), p.Get("source.url").String()))
			if data == "" && urlStr != "" {
				m, d, ok := splitDataURL(urlStr)
				if !ok {
					partErr = errors.New("external image URLs are not supported by Google AI Ultra; supply base64 data: URIs")
					return
				}
				mime, data = m, d
			}
			if mime == "" || data == "" {
				partErr = errors.New("image content block is missing base64 data or mime_type")
				return
			}
			out = append(out, map[string]any{
				"type":     "image",
				"mimeType": mime,
				"data":     data,
			})
		case "image_url":
			urlStr := strings.TrimSpace(firstNonEmptyStr(p.Get("image_url.url").String(), p.Get("url").String()))
			m, d, ok := splitDataURL(urlStr)
			if !ok {
				partErr = errors.New("external image URLs are not supported by Google AI Ultra; supply base64 data: URIs")
				return
			}
			out = append(out, map[string]any{
				"type":     "image",
				"mimeType": m,
				"data":     d,
			})
		default:
			if txt := extractStepText(p); txt != "" {
				out = append(out, map[string]any{"type": "text", "text": txt})
			}
		}
	}
	if node.IsArray() {
		node.ForEach(func(_, item gjson.Result) bool {
			appendPart(item)
			return partErr == nil
		})
	} else if node.IsObject() {
		appendPart(node)
	} else {
		out = append(out, map[string]any{"type": "text", "text": node.Raw})
	}
	if partErr != nil {
		return nil, partErr
	}
	return out, nil
}

func splitDataURL(u string) (mime string, data string, ok bool) {
	if !strings.HasPrefix(u, "data:") {
		return "", "", false
	}
	rest := strings.TrimPrefix(u, "data:")
	meta, b64, found := strings.Cut(rest, ",")
	if !found || !strings.Contains(meta, ";base64") {
		return "", "", false
	}
	mime = strings.TrimSuffix(meta, ";base64")
	if mime == "" || b64 == "" {
		return "", "", false
	}
	return mime, b64, true
}

func extractThoughtText(step gjson.Result) string {
	for _, key := range []string{"summary", "content"} {
		n := step.Get(key)
		if !n.Exists() {
			continue
		}
		if n.Type == gjson.String && n.String() != "" {
			return n.String()
		}
		if n.IsArray() {
			var b strings.Builder
			n.ForEach(func(_, item gjson.Result) bool {
				b.WriteString(extractStepText(item))
				return true
			})
			if b.Len() > 0 {
				return b.String()
			}
		}
	}
	return step.Get("thinking").String()
}

func extractStepText(n gjson.Result) string {
	if n.Type == gjson.String {
		return n.String()
	}
	if txt := n.Get("text"); txt.Exists() && txt.Type == gjson.String {
		return txt.String()
	}
	return ""
}

func parseToolArgsObject(n gjson.Result) map[string]any {
	if !n.Exists() {
		return map[string]any{}
	}
	if n.IsObject() {
		var out map[string]any
		if json.Unmarshal([]byte(n.Raw), &out) == nil && out != nil {
			return out
		}
	}
	if n.Type == gjson.String {
		raw := strings.TrimSpace(n.String())
		if raw != "" {
			var out map[string]any
			if json.Unmarshal([]byte(raw), &out) == nil && out != nil {
				return out
			}
		}
	}
	return map[string]any{}
}

func firstExistingNode(parent gjson.Result, paths ...string) gjson.Result {
	for _, p := range paths {
		if r := parent.Get(p); r.Exists() {
			return r
		}
	}
	return gjson.Result{}
}

func budgetToThinkingLevel(nodes ...gjson.Result) string {
	for _, n := range nodes {
		if !n.Exists() {
			continue
		}
		b := n.Int()
		switch {
		case b <= 0:
			continue
		case b <= 1024:
			return "minimal"
		case b <= 4096:
			return "low"
		case b <= 12288:
			return "medium"
		case b <= 24576:
			return "high"
		default:
			return "xhigh"
		}
	}
	return ""
}

// ---- Outbound Interactions SSE & Non-Stream Assembler ----

type assembledStep struct {
	index     int
	stepType  string
	id        string
	name      string
	text      strings.Builder
	signature strings.Builder
	argsText  strings.Builder
	argsObj   map[string]any
}

type StreamAssembler struct {
	publicModelID string
	sentCreated   bool
	interactionID string
	status        string
	usageRaw      json.RawMessage
	usage         UsageMetrics
	steps         map[int]*assembledStep
}

func NewStreamAssembler(publicModelID string) *StreamAssembler {
	return &StreamAssembler{
		publicModelID: publicModelID,
		interactionID: fmt.Sprintf("interaction_%d", time.Now().UnixNano()),
		steps:         make(map[int]*assembledStep),
	}
}

func (a *StreamAssembler) ProcessRawEvent(raw json.RawMessage) [][]byte {
	root := gjson.ParseBytes(raw)
	if !root.Exists() {
		return nil
	}
	evType := root.Get("event_type").String()
	var frames [][]byte

	if !a.sentCreated && evType != "interaction.created" {
		a.sentCreated = true
		created, _ := json.Marshal(map[string]any{
			"event_type": "interaction.created",
			"interaction": map[string]any{
				"id":     a.interactionID,
				"object": "interaction",
				"model":  a.publicModelID,
				"status": "in_progress",
			},
		})
		frames = append(frames, formatSSEData(created))
	}

	patched := []byte(raw)
	switch evType {
	case "interaction.created":
		a.sentCreated = true
		if id := root.Get("interaction.id").String(); id != "" {
			a.interactionID = id
		}
		patched, _ = sjson.SetBytes(patched, "interaction.model", a.publicModelID)

	case "step.start":
		idx := int(root.Get("index").Int())
		step := root.Get("step")
		st := a.ensureStep(idx, step.Get("type").String())
		if id := firstNonEmptyStr(step.Get("id").String(), step.Get("call_id").String()); id != "" {
			st.id = id
		}
		if name := step.Get("name").String(); name != "" {
			st.name = name
		}
		if sig := step.Get("signature").String(); sig != "" {
			st.signature.WriteString(sig)
		}
		if args := step.Get("arguments"); args.Exists() && args.IsObject() && strings.TrimSpace(args.Raw) != "{}" {
			_ = json.Unmarshal([]byte(args.Raw), &st.argsObj)
		}

	case "step.delta":
		idx := int(root.Get("index").Int())
		delta := root.Get("delta")
		dType := delta.Get("type").String()
		switch dType {
		case "thought_summary":
			st := a.ensureStep(idx, "thought")
			st.text.WriteString(firstNonEmptyStr(delta.Get("content.text").String(), delta.Get("text").String()))
		case "thought_signature":
			st := a.ensureStep(idx, "thought")
			st.signature.WriteString(delta.Get("signature").String())
		case "arguments_delta":
			st := a.ensureStep(idx, "function_call")
			st.argsText.WriteString(delta.Get("arguments").String())
		default:
			st := a.ensureStep(idx, "model_output")
			st.text.WriteString(delta.Get("text").String())
		}

	case "interaction.completed":
		if id := root.Get("interaction.id").String(); id != "" {
			a.interactionID = id
		}
		if st := root.Get("interaction.status").String(); st != "" {
			a.status = st
		}
		if u := root.Get("interaction.usage"); u.Exists() && u.IsObject() {
			a.usageRaw = json.RawMessage(u.Raw)
			_ = json.Unmarshal(a.usageRaw, &a.usage)
		}
		patched, _ = sjson.SetBytes(patched, "interaction.model", a.publicModelID)
	}

	frames = append(frames, formatSSEData(patched))
	return frames
}

func (a *StreamAssembler) DoneFrame() []byte {
	return []byte("data: [DONE]\n\n")
}

func (a *StreamAssembler) Usage() UsageMetrics {
	return a.usage
}

// CommitThoughtSignatures stores ordered signed thought groups preceding parallel or successive function_call steps.
func (a *StreamAssembler) CommitThoughtSignatures(scope CacheScope, cache *ThoughtReplayCache, now time.Time) {
	if cache == nil || strings.TrimSpace(scope.CallerScope) == "" || len(a.steps) == 0 {
		return
	}
	ordered := a.orderedSteps()
	var currentThoughts []SignedThoughtBlock
	sawCallAfterThoughts := false
	for _, st := range ordered {
		switch st.stepType {
		case "thought":
			if sawCallAfterThoughts {
				currentThoughts = nil
				sawCallAfterThoughts = false
			}
			if sig := st.signature.String(); sig != "" {
				currentThoughts = append(currentThoughts, SignedThoughtBlock{
					Thinking:  st.text.String(),
					Signature: sig,
				})
			}
		case "function_call":
			if len(currentThoughts) > 0 && st.id != "" {
				sawCallAfterThoughts = true
				cache.Store(scope, st.id, st.name, st.resolvedArguments(), currentThoughts, now)
			}
		}
	}
}

func (a *StreamAssembler) BuildNonStreamJSON(piRes pibridge.StreamChatResult) []byte {
	id := a.interactionID
	if piRes.ResponseID != "" {
		id = piRes.ResponseID
	}
	status := a.status
	if status == "" {
		switch piRes.StopReason {
		case "toolUse":
			status = "requires_action"
		case "length":
			status = "incomplete"
		default:
			status = "completed"
		}
	}

	ordered := a.orderedSteps()
	stepsJSON := make([]map[string]any, 0, len(ordered))
	for _, st := range ordered {
		switch st.stepType {
		case "thought":
			txt := st.text.String()
			sig := st.signature.String()
			if txt == "" && sig == "" {
				continue
			}
			stepMap := map[string]any{"type": "thought"}
			if txt != "" {
				textParts := []map[string]any{{"type": "text", "text": txt}}
				stepMap["content"] = textParts
				stepMap["summary"] = textParts
			}
			if sig != "" {
				stepMap["signature"] = sig
			}
			stepsJSON = append(stepsJSON, stepMap)

		case "function_call":
			stepsJSON = append(stepsJSON, map[string]any{
				"type":      "function_call",
				"id":        st.id,
				"call_id":   st.id,
				"name":      st.name,
				"arguments": st.resolvedArguments(),
			})

		case "model_output":
			if txt := st.text.String(); txt != "" {
				stepsJSON = append(stepsJSON, map[string]any{
					"type":    "model_output",
					"content": []map[string]any{{"type": "text", "text": txt}},
				})
			}
		}
	}

	doc := map[string]any{
		"id":     id,
		"object": "interaction",
		"model":  a.publicModelID,
		"status": status,
		"steps":  stepsJSON,
	}
	if len(bytes.TrimSpace(a.usageRaw)) > 0 {
		doc["usage"] = a.usageRaw
	} else {
		doc["usage"] = map[string]any{
			"total_input_tokens":   a.usage.InputTokens,
			"total_cached_tokens":  a.usage.CachedTokens,
			"total_output_tokens":  a.usage.OutputTokens,
			"total_thought_tokens": a.usage.ThoughtTokens,
			"total_tokens":         a.usage.TotalTokens,
		}
	}
	raw, _ := json.Marshal(doc)
	return raw
}

func (a *StreamAssembler) ensureStep(idx int, stepType string) *assembledStep {
	st, ok := a.steps[idx]
	if !ok {
		st = &assembledStep{index: idx, stepType: stepType}
		a.steps[idx] = st
	} else if st.stepType == "" && stepType != "" {
		st.stepType = stepType
	}
	return st
}

func (a *StreamAssembler) orderedSteps() []*assembledStep {
	indices := make([]int, 0, len(a.steps))
	for idx := range a.steps {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	out := make([]*assembledStep, 0, len(indices))
	for _, idx := range indices {
		out = append(out, a.steps[idx])
	}
	return out
}

func (st *assembledStep) resolvedArguments() map[string]any {
	if st.argsObj != nil {
		return st.argsObj
	}
	raw := strings.TrimSpace(st.argsText.String())
	if raw != "" {
		var parsed map[string]any
		if json.Unmarshal([]byte(raw), &parsed) == nil && parsed != nil {
			return parsed
		}
	}
	return map[string]any{}
}

func formatSSEData(payload []byte) []byte {
	var buf bytes.Buffer
	buf.WriteString("data: ")
	buf.Write(bytes.TrimSpace(payload))
	buf.WriteString("\n\n")
	return buf.Bytes()
}
