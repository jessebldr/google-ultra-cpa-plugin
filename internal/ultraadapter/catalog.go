package ultraadapter

import (
	"encoding/json"
	"strings"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/piruntime"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

const (
	ModelGemini4Hydrogen       = "gemini-4-hydrogen"
	ModelGemini4Neon           = "gemini-4-neon"
	ModelGemini4Carbon         = "gemini-4-carbon"
	ModelGemini35FlashLite     = "gemini-3.5-flash-lite"
	ModelGeminiFlashLiteLatest = "gemini-flash-lite-latest"
)

type modelDescriptor struct {
	PublicID        string
	PhysicalID      string
	DisplayName     string
	Description     string
	ContextWindow   int
	MaxOutputTokens int
	ThinkingLevels  []string
	IsPublicAlias   bool
}

var defaultDescriptors = []modelDescriptor{
	{
		PublicID:        ModelGemini4Carbon,
		PhysicalID:      ModelGemini4Carbon,
		DisplayName:     "Gemini 4 Carbon (Google AI Ultra)",
		Description:     "Google AI Ultra Gemini 4 Carbon via official Pi runtime bridge",
		ContextWindow:   1048576,
		MaxOutputTokens: 65536,
		ThinkingLevels:  []string{"low", "medium", "high"},
	},
	{
		PublicID:        ModelGemini4Neon,
		PhysicalID:      ModelGemini4Neon,
		DisplayName:     "Gemini 4 Neon (Google AI Ultra)",
		Description:     "Google AI Ultra Gemini 4 Neon via official Pi runtime bridge",
		ContextWindow:   1048576,
		MaxOutputTokens: 65536,
		ThinkingLevels:  []string{"low", "medium", "high", "xhigh"},
	},
	{
		PublicID:        ModelGemini4Hydrogen,
		PhysicalID:      ModelGemini4Hydrogen,
		DisplayName:     "Gemini 4 Hydrogen (Google AI Ultra)",
		Description:     "Google AI Ultra Gemini 4 Hydrogen via official Pi runtime bridge",
		ContextWindow:   1048576,
		MaxOutputTokens: 65536,
		ThinkingLevels:  []string{"low", "medium", "high", "xhigh"},
	},
	{
		PublicID:        ModelGemini35FlashLite,
		PhysicalID:      ModelGemini35FlashLite,
		DisplayName:     "Gemini 3.5 Flash-Lite (Google AI Ultra)",
		Description:     "Google AI Ultra Gemini 3.5 Flash-Lite via official Pi runtime bridge",
		ContextWindow:   1048576,
		MaxOutputTokens: 65536,
		ThinkingLevels:  []string{"minimal", "low", "medium", "high"},
	},
	{
		PublicID:        ModelGeminiFlashLiteLatest,
		PhysicalID:      ModelGemini35FlashLite,
		DisplayName:     "Gemini Flash-Lite Latest (Google AI Ultra)",
		Description:     "Public alias routing to Gemini 3.5 Flash-Lite on Google AI Ultra",
		ContextWindow:   1048576,
		MaxOutputTokens: 65536,
		ThinkingLevels:  []string{"minimal", "low", "medium", "high"},
		IsPublicAlias:   true,
	},
}

// ResolveModel maps a requested CPA model ID to its downstream public ID and physical Pi runtime model ID.
func ResolveModel(raw string) (publicID string, physicalID string, ok bool) {
	id := strings.TrimSpace(raw)
	for _, prefix := range []string{ultravault.CPAProviderName + "/", ultravault.PiProviderID + "/", "google-ultra/"} {
		if strings.HasPrefix(strings.ToLower(id), prefix) {
			id = id[len(prefix):]
			break
		}
	}
	lower := strings.ToLower(strings.TrimSpace(id))
	for _, d := range defaultDescriptors {
		if d.PublicID == lower {
			return d.PublicID, d.PhysicalID, true
		}
	}
	return "", "", false
}

// ClampReasoningLevel maps requested thinking levels onto each physical model's supported set.
func ClampReasoningLevel(physicalModelID, rawLevel string) string {
	lvl := strings.ToLower(strings.TrimSpace(rawLevel))
	if lvl == "" || lvl == "off" || lvl == "none" {
		return ""
	}
	switch physicalModelID {
	case ModelGemini4Hydrogen, ModelGemini4Neon:
		switch lvl {
		case "minimal", "low":
			return "low"
		case "medium":
			return "medium"
		case "high":
			return "high"
		case "xhigh", "max":
			return "xhigh"
		default:
			return "high"
		}
	case ModelGemini4Carbon:
		switch lvl {
		case "minimal", "low":
			return "low"
		case "medium":
			return "medium"
		case "high", "xhigh", "max":
			return "high"
		default:
			return "high"
		}
	case ModelGemini35FlashLite:
		switch lvl {
		case "minimal":
			return "minimal"
		case "low":
			return "low"
		case "medium":
			return "medium"
		case "high", "xhigh", "max":
			return "high"
		default:
			return "medium"
		}
	default:
		return "high"
	}
}

// BuildCPAModelList constructs the Mode B /v1/models catalog (4 physical models + gemini-flash-lite-latest alias).
func BuildCPAModelList(probed []piruntime.CatalogModel) []*pluginapi.ModelInfo {
	liveByID := make(map[string]piruntime.CatalogModel, len(probed))
	for _, m := range probed {
		liveByID[m.ID] = m
	}

	out := make([]*pluginapi.ModelInfo, 0, len(defaultDescriptors))
	for _, d := range defaultDescriptors {
		ctxWin := d.ContextWindow
		maxOut := d.MaxOutputTokens
		levels := append([]string(nil), d.ThinkingLevels...)
		if live, ok := liveByID[d.PhysicalID]; ok {
			if live.ContextWindow > 0 {
				ctxWin = int(live.ContextWindow)
			}
			if live.MaxTokens > 0 {
				maxOut = int(live.MaxTokens)
			}
			if len(live.ThinkingLevels) > 0 {
				levels = append([]string(nil), live.ThinkingLevels...)
			}
		}
		out = append(out, &pluginapi.ModelInfo{
			ID:                  d.PublicID,
			Object:              "model",
			OwnedBy:             ultravault.CPAProviderName,
			Type:                ultravault.CPAProviderName,
			DisplayName:         d.DisplayName,
			Name:                d.PublicID,
			Description:         d.Description,
			ContextLength:       int64(ctxWin),
			InputTokenLimit:     int64(ctxWin),
			MaxCompletionTokens: int64(maxOut),
			OutputTokenLimit:    int64(maxOut),
			Thinking: &pluginapi.ThinkingSupport{
				Min:            1024,
				Max:            32768,
				ZeroAllowed:    false,
				DynamicAllowed: true,
				Levels:         levels,
			},
		})
	}
	return out
}

// PiModelsStoreCatalogJSON returns the 4 physical models formatted for native Pi models-store.json["google-ai-ultra"].
func PiModelsStoreCatalogJSON(probed []piruntime.CatalogModel) json.RawMessage {
	type costInfo struct {
		Input      float64 `json:"input"`
		Output     float64 `json:"output"`
		CacheRead  float64 `json:"cacheRead"`
		CacheWrite float64 `json:"cacheWrite"`
	}
	type piStoreEntry struct {
		ID               string            `json:"id"`
		Name             string            `json:"name"`
		API              string            `json:"api"`
		Provider         string            `json:"provider"`
		BaseURL          string            `json:"baseUrl"`
		Reasoning        bool              `json:"reasoning"`
		ThinkingLevelMap map[string]string `json:"thinkingLevelMap"`
		Input            []string          `json:"input"`
		Cost             costInfo          `json:"cost"`
		ContextWindow    int               `json:"contextWindow"`
		MaxTokens        int               `json:"maxTokens"`
	}

	liveByID := make(map[string]piruntime.CatalogModel, len(probed))
	for _, m := range probed {
		liveByID[m.ID] = m
	}

	var entries []piStoreEntry
	for _, d := range defaultDescriptors {
		if d.IsPublicAlias {
			continue
		}
		levels := d.ThinkingLevels
		ctxWin := d.ContextWindow
		maxOut := d.MaxOutputTokens
		name := strings.TrimSuffix(d.DisplayName, " (Google AI Ultra)")
		if live, ok := liveByID[d.PhysicalID]; ok {
			if len(live.ThinkingLevels) > 0 {
				levels = live.ThinkingLevels
			}
			if live.ContextWindow > 0 {
				ctxWin = int(live.ContextWindow)
			}
			if live.MaxTokens > 0 {
				maxOut = int(live.MaxTokens)
			}
			if live.Name != "" {
				name = live.Name
			}
		}
		lvlMap := make(map[string]string, len(levels))
		for _, l := range levels {
			lvlMap[l] = l
		}
		entries = append(entries, piStoreEntry{
			ID:               d.PhysicalID,
			Name:             name,
			API:              "google-interactions",
			Provider:         ultravault.PiProviderID,
			BaseURL:          "https://generativelanguage.googleapis.com/v1beta",
			Reasoning:        true,
			ThinkingLevelMap: lvlMap,
			Input:            []string{"text", "image"},
			ContextWindow:    ctxWin,
			MaxTokens:        maxOut,
		})
	}
	raw, _ := json.Marshal(entries)
	return raw
}
