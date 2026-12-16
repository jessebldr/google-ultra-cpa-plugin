package main

import (
	"sort"
	"strings"

	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pistore"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
	"gopkg.in/yaml.v3"
)

type pluginSettingsData struct {
	ActiveAuthPath    string   `yaml:"active_auth_path"`
	ProfilesDir       string   `yaml:"profiles_dir"`
	SignedInPath      string   `yaml:"signed_in_path"`
	ModelsStorePath   string   `yaml:"models_store_path"`
	SessionGlobs      []string `yaml:"session_globs"`
	PiBinary          string   `yaml:"pi_binary"`
	ProxyURL          string   `yaml:"proxy_url"`
	AutoRotate        *bool    `yaml:"auto_rotate"`
	RateLimitCooldown string   `yaml:"rate_limit_cooldown"`
	AllowanceCooldown string   `yaml:"allowance_cooldown"`
	PilotEndDate      string   `yaml:"pilot_end_date"`
}

func (s pluginSettingsData) isZero() bool {
	return s.ActiveAuthPath == "" &&
		s.ProfilesDir == "" &&
		s.SignedInPath == "" &&
		s.ModelsStorePath == "" &&
		len(s.SessionGlobs) == 0 &&
		s.PiBinary == "" &&
		s.ProxyURL == "" &&
		s.AutoRotate == nil &&
		s.RateLimitCooldown == "" &&
		s.AllowanceCooldown == "" &&
		s.PilotEndDate == ""
}

func (s pluginSettingsData) toStoreOptions(globalProxy string) pistore.Options {
	proxy := strings.TrimSpace(s.ProxyURL)
	if proxy == "" {
		proxy = strings.TrimSpace(globalProxy)
	}
	return pistore.Options{
		ActiveAuthPath:    s.ActiveAuthPath,
		ProfilesDir:       s.ProfilesDir,
		SignedInPath:      s.SignedInPath,
		ModelsStorePath:   s.ModelsStorePath,
		SessionGlobs:      append([]string(nil), s.SessionGlobs...),
		PiBinary:          s.PiBinary,
		ProxyURL:          proxy,
		AutoRotate:        s.AutoRotate,
		RateLimitCooldown: s.RateLimitCooldown,
		AllowanceCooldown: s.AllowanceCooldown,
		PilotEndDate:      s.PilotEndDate,
	}
}

func mergePluginSettings(base, update pluginSettingsData) pluginSettingsData {
	if strings.TrimSpace(update.ActiveAuthPath) != "" {
		base.ActiveAuthPath = strings.TrimSpace(update.ActiveAuthPath)
	}
	if strings.TrimSpace(update.ProfilesDir) != "" {
		base.ProfilesDir = strings.TrimSpace(update.ProfilesDir)
	}
	if strings.TrimSpace(update.SignedInPath) != "" {
		base.SignedInPath = strings.TrimSpace(update.SignedInPath)
	}
	if strings.TrimSpace(update.ModelsStorePath) != "" {
		base.ModelsStorePath = strings.TrimSpace(update.ModelsStorePath)
	}
	if len(update.SessionGlobs) > 0 {
		cleaned := make([]string, 0, len(update.SessionGlobs))
		for _, g := range update.SessionGlobs {
			if trimmed := strings.TrimSpace(g); trimmed != "" {
				cleaned = append(cleaned, trimmed)
			}
		}
		if len(cleaned) > 0 {
			base.SessionGlobs = cleaned
		}
	}
	if strings.TrimSpace(update.PiBinary) != "" {
		base.PiBinary = strings.TrimSpace(update.PiBinary)
	}
	if strings.TrimSpace(update.ProxyURL) != "" {
		base.ProxyURL = strings.TrimSpace(update.ProxyURL)
	}
	if update.AutoRotate != nil {
		v := *update.AutoRotate
		base.AutoRotate = &v
	}
	if strings.TrimSpace(update.RateLimitCooldown) != "" {
		base.RateLimitCooldown = strings.TrimSpace(update.RateLimitCooldown)
	}
	if strings.TrimSpace(update.AllowanceCooldown) != "" {
		base.AllowanceCooldown = strings.TrimSpace(update.AllowanceCooldown)
	}
	if strings.TrimSpace(update.PilotEndDate) != "" {
		base.PilotEndDate = strings.TrimSpace(update.PilotEndDate)
	}
	return base
}

var settingsKeys = []string{pluginID, "pi-ultra", "pi_ultra"}

func parseConfigYAML(raw []byte, prev pluginSettingsData, prevGlobalProxy string) (pluginSettingsData, string) {
	if len(raw) == 0 {
		return prev, prevGlobalProxy
	}
	globalProxy := prevGlobalProxy
	var rootProxy struct {
		ProxyURL string `yaml:"proxy-url"`
	}
	if yaml.Unmarshal(raw, &rootProxy) == nil && strings.TrimSpace(rootProxy.ProxyURL) != "" {
		globalProxy = strings.TrimSpace(rootProxy.ProxyURL)
	}

	var direct pluginSettingsData
	if yaml.Unmarshal(raw, &direct) == nil && !direct.isZero() {
		return mergePluginSettings(prev, direct), globalProxy
	}

	var full struct {
		Plugins struct {
			Configs map[string]pluginSettingsData `yaml:"configs"`
		} `yaml:"plugins"`
	}
	if yaml.Unmarshal(raw, &full) == nil {
		for _, key := range settingsKeys {
			if configured, ok := full.Plugins.Configs[key]; ok && !configured.isZero() {
				return mergePluginSettings(prev, configured), globalProxy
			}
		}
	}

	var generic map[string]any
	if yaml.Unmarshal(raw, &generic) == nil {
		if found, ok := findPluginConfigMap(generic); ok {
			if encoded, err := yaml.Marshal(found); err == nil {
				var configured pluginSettingsData
				if yaml.Unmarshal(encoded, &configured) == nil && !configured.isZero() {
					return mergePluginSettings(prev, configured), globalProxy
				}
			}
		}
	}
	return prev, globalProxy
}

func findPluginConfigMap(value any) (map[string]any, bool) {
	if obj, ok := value.(map[string]any); ok {
		for _, key := range settingsKeys {
			if sub, ok := obj[key].(map[string]any); ok {
				return sub, true
			}
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if found, ok := findPluginConfigMap(obj[k]); ok {
				return found, true
			}
		}
	}
	if list, ok := value.([]any); ok {
		for _, child := range list {
			if found, ok := findPluginConfigMap(child); ok {
				return found, true
			}
		}
	}
	return nil, false
}

func pluginConfigFields() []pluginapi.ConfigField {
	return []pluginapi.ConfigField{
		{Name: "active_auth_path", Type: pluginapi.ConfigFieldTypeString, Description: "Path to Pi's active auth.json (follows symlinks). Defaults to ~/.room-seats/pi-accounts/auth.json when present, else ~/.pi/agent/auth.json."},
		{Name: "profiles_dir", Type: pluginapi.ConfigFieldTypeString, Description: "Directory storing named Google AI Ultra profiles and activation history. Defaults to <active_auth_dir>/ultra-profiles."},
		{Name: "signed_in_path", Type: pluginapi.ConfigFieldTypeString, Description: "Path to signed-in.json updated when switching the active Google AI Ultra profile. Defaults to <active_auth_dir>/signed-in.json."},
		{Name: "models_store_path", Type: pluginapi.ConfigFieldTypeString, Description: "Path to models-store.json updated after Pi sign-in. Defaults to <active_auth_dir>/models-store.json."},
		{Name: "session_globs", Type: pluginapi.ConfigFieldTypeArray, Description: "Glob patterns for Pi .jsonl session files indexed for local request, token, and 429 observability."},
		{Name: "pi_binary", Type: pluginapi.ConfigFieldTypeString, Description: "Executable path for Pi CLI (`pi auth login google-ai-ultra --no-browser`). Auto-discovered from PATH or pi-seat.json when omitted."},
		{Name: "proxy_url", Type: pluginapi.ConfigFieldTypeString, Description: "Optional HTTP/HTTPS proxy URL for upstream quota checks and Pi sign-in."},
		{Name: "auto_rotate", Type: pluginapi.ConfigFieldTypeBoolean, Description: "Automatically switch Pi's auth.json to the healthiest standby Google AI Ultra account on 7-day expiry, 0% quota, or 429 cooldown. Default: false."},
		{Name: "rate_limit_cooldown", Type: pluginapi.ConfigFieldTypeString, Description: "Cooldown duration applied to an account after a per-minute 429 rate limit during auto-rotation. Default: 5m."},
		{Name: "allowance_cooldown", Type: pluginapi.ConfigFieldTypeString, Description: "Fallback cooldown duration after monthly allowance exhaustion when resetTime is absent. Default: 1h."},
		{Name: "pilot_end_date", Type: pluginapi.ConfigFieldTypeString, Description: "Google AI Ultra third-party pilot end date (YYYY-MM-DD). Default: 2027-01-09."},
	}
}
