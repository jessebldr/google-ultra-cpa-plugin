package main

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/piruntime"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
	"gopkg.in/yaml.v3"
)

type rawPluginSettings struct {
	EndpointBridge              *bool    `yaml:"endpoint_bridge"`
	AutoBootstrapPi             *bool    `yaml:"auto_bootstrap_pi"`
	PiNpmVersion                string   `yaml:"pi_npm_version"`
	PiPackageDir                string   `yaml:"pi_package_dir"`
	PiBinary                    string   `yaml:"pi_binary"`
	NodeBinary                  string   `yaml:"node_binary"`
	NpmBinary                   string   `yaml:"npm_binary"`
	VaultDir                    string   `yaml:"vault_dir"`
	PiAuthPath                  string   `yaml:"pi_auth_path"`
	PiSignedInPath              string   `yaml:"pi_signed_in_path"`
	PiModelsStorePath           string   `yaml:"pi_models_store_path"`
	PiSessionGlobs              []string `yaml:"pi_session_globs"`
	SyncNativePi                *bool    `yaml:"sync_native_pi"`
	AutoRotate                  *bool    `yaml:"auto_rotate"`
	MinTokenInterval            string   `yaml:"min_token_interval"`
	MaxTokenInterval            string   `yaml:"max_token_interval"`
	PilotEndDate                string   `yaml:"pilot_end_date"`
	LoginBaseURL                string   `yaml:"login_base_url"`
	ProxyURL                    string   `yaml:"proxy_url"`
	QuotaEndpointOverride       string   `yaml:"quota_endpoint_override"`
	InteractionsBaseURLOverride string   `yaml:"interactions_base_url_override"`
}

func (r rawPluginSettings) isZero() bool {
	return r.EndpointBridge == nil &&
		r.AutoBootstrapPi == nil &&
		r.PiNpmVersion == "" &&
		r.PiPackageDir == "" &&
		r.PiBinary == "" &&
		r.NodeBinary == "" &&
		r.NpmBinary == "" &&
		r.VaultDir == "" &&
		r.PiAuthPath == "" &&
		r.PiSignedInPath == "" &&
		r.PiModelsStorePath == "" &&
		len(r.PiSessionGlobs) == 0 &&
		r.SyncNativePi == nil &&
		r.AutoRotate == nil &&
		r.MinTokenInterval == "" &&
		r.MaxTokenInterval == "" &&
		r.PilotEndDate == "" &&
		r.LoginBaseURL == "" &&
		r.ProxyURL == "" &&
		r.QuotaEndpointOverride == "" &&
		r.InteractionsBaseURLOverride == ""
}

type pluginConfigSnapshot struct {
	Generation                  uint64
	HostAuthDir                 string
	HostProxyURL                string
	EndpointBridgeDefault       bool
	EndpointBridgeExplicit      *bool
	AutoBootstrapPi             bool
	PiNpmVersion                string
	PiPackageDir                string
	PiBinary                    string
	NodeBinary                  string
	NpmBinary                   string
	VaultDir                    string
	PiAuthPath                  string
	PiSignedInPath              string
	PiModelsStorePath           string
	PiSessionGlobs              []string
	SyncNativePi                *bool
	AutoRotate                  *bool
	MinTokenInterval            time.Duration
	MaxTokenInterval            time.Duration
	PilotEndDate                string
	LoginBaseURL                string
	ProxyURL                    string
	QuotaEndpointOverride       string
	InteractionsBaseURLOverride string
}

func defaultConfigSnapshot() pluginConfigSnapshot {
	return pluginConfigSnapshot{
		EndpointBridgeDefault: true,
		AutoBootstrapPi:       false,
		PiNpmVersion:          piruntime.DefaultTestedPiVersion,
		PilotEndDate:          ultravault.DefaultPilotEndDate,
	}
}

// parseAndValidateSettings rebuilds replaceable plugin fields from clean defaults on each configuration pass
// so removing a setting (such as proxy_url or min_token_interval) from config.yaml clears it immediately.
func parseAndValidateSettings(prev pluginConfigSnapshot, configYAML []byte) (pluginConfigSnapshot, error) {
	next := defaultConfigSnapshot()
	next.Generation = prev.Generation + 1
	// Do NOT carry prev.HostAuthDir across reconfigurations: CPA may have reloaded auth-dir to a new path,
	// so live host probing must re-verify HostAuthDir for the new generation unless full host YAML is supplied.
	next.HostProxyURL = prev.HostProxyURL

	if len(strings.TrimSpace(string(configYAML))) == 0 {
		return next, nil
	}

	var rootMap map[string]any
	if err := yaml.Unmarshal(configYAML, &rootMap); err != nil {
		return prev, fmt.Errorf("invalid plugin configuration YAML: %w", err)
	}

	var hostRoot struct {
		ProxyURL string `yaml:"proxy-url"`
		Requests struct {
			ProxyURL string `yaml:"proxy-url"`
		} `yaml:"requests"`
		Plugins struct {
			Configs map[string]rawPluginSettings `yaml:"configs"`
		} `yaml:"plugins"`
	}
	if err := yaml.Unmarshal(configYAML, &hostRoot); err != nil {
		return prev, fmt.Errorf("invalid plugin configuration YAML: %w", err)
	}

	// Never parse or trust auth-dir from YAML (preventing nested plugin-subsection spoofing);
	// authoritative HostAuthDir is established exclusively through live CPA host callbacks.
	_, hasPluginsBlock := rootMap["plugins"]
	var update rawPluginSettings
	foundNested := false
	for _, key := range []string{pluginID, "google_ultra_cpa", "google-ultra"} {
		if candidate, ok := hostRoot.Plugins.Configs[key]; ok {
			update = candidate
			foundNested = true
			break
		}
	}
	// If rootMap also contains direct plugin keys alongside a nested block, direct plugin keys take precedence.
	var direct rawPluginSettings
	if err := yaml.Unmarshal(configYAML, &direct); err != nil && !hasPluginsBlock {
		return prev, fmt.Errorf("invalid %s configuration YAML: %w", pluginID, err)
	}
	if !foundNested {
		update = direct
	} else if !direct.isZero() {
		update = overlayRawPluginSettings(update, direct)
	}

	if hasPluginsBlock && direct.isZero() {
		next.HostProxyURL = firstNonEmptyTrim(hostRoot.Requests.ProxyURL, hostRoot.ProxyURL)
	}

	if update.EndpointBridge != nil {
		b := *update.EndpointBridge
		next.EndpointBridgeDefault = b
		next.EndpointBridgeExplicit = &b
	}
	if update.AutoBootstrapPi != nil {
		next.AutoBootstrapPi = *update.AutoBootstrapPi
	}
	if strings.TrimSpace(update.PiNpmVersion) != "" {
		next.PiNpmVersion = strings.TrimSpace(update.PiNpmVersion)
	}
	next.PiPackageDir = strings.TrimSpace(update.PiPackageDir)
	next.PiBinary = strings.TrimSpace(update.PiBinary)
	next.NodeBinary = strings.TrimSpace(update.NodeBinary)
	next.NpmBinary = strings.TrimSpace(update.NpmBinary)
	next.VaultDir = strings.TrimSpace(update.VaultDir)
	next.PiAuthPath = strings.TrimSpace(update.PiAuthPath)
	next.PiSignedInPath = strings.TrimSpace(update.PiSignedInPath)
	next.PiModelsStorePath = strings.TrimSpace(update.PiModelsStorePath)
	if len(update.PiSessionGlobs) > 0 {
		next.PiSessionGlobs = append([]string(nil), update.PiSessionGlobs...)
	}
	if update.SyncNativePi != nil {
		b := *update.SyncNativePi
		next.SyncNativePi = &b
	}
	if update.AutoRotate != nil {
		b := *update.AutoRotate
		next.AutoRotate = &b
	}
	if strings.TrimSpace(update.MinTokenInterval) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(update.MinTokenInterval))
		if err != nil || d < 0 {
			return prev, fmt.Errorf("min_token_interval %q must be a non-negative Go duration", update.MinTokenInterval)
		}
		next.MinTokenInterval = d
	}
	if strings.TrimSpace(update.MaxTokenInterval) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(update.MaxTokenInterval))
		if err != nil || d < 0 {
			return prev, fmt.Errorf("max_token_interval %q must be a non-negative Go duration", update.MaxTokenInterval)
		}
		next.MaxTokenInterval = d
	}
	if next.MaxTokenInterval > 0 && next.MaxTokenInterval < next.MinTokenInterval {
		return prev, errors.New("max_token_interval cannot be smaller than min_token_interval")
	}
	if next.MaxTokenInterval == 0 && next.MinTokenInterval > 0 {
		next.MaxTokenInterval = next.MinTokenInterval
	}
	if strings.TrimSpace(update.PilotEndDate) != "" {
		if _, err := time.Parse("2006-01-02", strings.TrimSpace(update.PilotEndDate)); err != nil {
			return prev, fmt.Errorf("pilot_end_date %q must be YYYY-MM-DD", update.PilotEndDate)
		}
		next.PilotEndDate = strings.TrimSpace(update.PilotEndDate)
	}
	if strings.TrimSpace(update.LoginBaseURL) != "" {
		normalized, ok := normalizeOriginURL(update.LoginBaseURL)
		if !ok {
			return prev, fmt.Errorf("login_base_url %q must be an http:// or https:// origin", update.LoginBaseURL)
		}
		next.LoginBaseURL = normalized
	}
	if strings.TrimSpace(update.ProxyURL) != "" {
		parsed, err := url.Parse(strings.TrimSpace(update.ProxyURL))
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https" && parsed.Scheme != "socks5" && parsed.Scheme != "socks5h") || parsed.Host == "" {
			return prev, fmt.Errorf("proxy_url %q must be a valid http/https/socks5 proxy URL", update.ProxyURL)
		}
		next.ProxyURL = strings.TrimSpace(update.ProxyURL)
	}
	if qOverride := strings.TrimSpace(update.QuotaEndpointOverride); qOverride != "" {
		if !isLoopbackTestURL(qOverride) {
			return prev, fmt.Errorf("quota_endpoint_override %q is restricted to local loopback test servers (127.0.0.1 / localhost / ::1)", qOverride)
		}
		next.QuotaEndpointOverride = qOverride
	}
	if bOverride := strings.TrimSpace(update.InteractionsBaseURLOverride); bOverride != "" {
		if !isLoopbackTestURL(bOverride) {
			return prev, fmt.Errorf("interactions_base_url_override %q is restricted to local loopback test servers (127.0.0.1 / localhost / ::1)", bOverride)
		}
		next.InteractionsBaseURLOverride = bOverride
	}

	// Validate path non-overlap before accepting configuration!
	if err := buildVaultConfig(next).ValidateNonOverlappingPaths(); err != nil {
		return prev, err
	}
	return next, nil
}

func overlayRawPluginSettings(base, over rawPluginSettings) rawPluginSettings {
	if over.EndpointBridge != nil {
		base.EndpointBridge = over.EndpointBridge
	}
	if over.AutoBootstrapPi != nil {
		base.AutoBootstrapPi = over.AutoBootstrapPi
	}
	if over.PiNpmVersion != "" {
		base.PiNpmVersion = over.PiNpmVersion
	}
	if over.PiPackageDir != "" {
		base.PiPackageDir = over.PiPackageDir
	}
	if over.PiBinary != "" {
		base.PiBinary = over.PiBinary
	}
	if over.NodeBinary != "" {
		base.NodeBinary = over.NodeBinary
	}
	if over.NpmBinary != "" {
		base.NpmBinary = over.NpmBinary
	}
	if over.VaultDir != "" {
		base.VaultDir = over.VaultDir
	}
	if over.PiAuthPath != "" {
		base.PiAuthPath = over.PiAuthPath
	}
	if over.PiSignedInPath != "" {
		base.PiSignedInPath = over.PiSignedInPath
	}
	if over.PiModelsStorePath != "" {
		base.PiModelsStorePath = over.PiModelsStorePath
	}
	if len(over.PiSessionGlobs) > 0 {
		base.PiSessionGlobs = over.PiSessionGlobs
	}
	if over.SyncNativePi != nil {
		base.SyncNativePi = over.SyncNativePi
	}
	if over.AutoRotate != nil {
		base.AutoRotate = over.AutoRotate
	}
	if over.MinTokenInterval != "" {
		base.MinTokenInterval = over.MinTokenInterval
	}
	if over.MaxTokenInterval != "" {
		base.MaxTokenInterval = over.MaxTokenInterval
	}
	if over.PilotEndDate != "" {
		base.PilotEndDate = over.PilotEndDate
	}
	if over.LoginBaseURL != "" {
		base.LoginBaseURL = over.LoginBaseURL
	}
	if over.ProxyURL != "" {
		base.ProxyURL = over.ProxyURL
	}
	if over.QuotaEndpointOverride != "" {
		base.QuotaEndpointOverride = over.QuotaEndpointOverride
	}
	if over.InteractionsBaseURLOverride != "" {
		base.InteractionsBaseURLOverride = over.InteractionsBaseURLOverride
	}
	return base
}

func isLoopbackTestURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
		return false
	}
	host := parsed.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func firstNonEmptyTrim(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func normalizeOriginURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil {
		return "", false
	}
	if (parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	return parsed.Scheme + "://" + parsed.Host, true
}

func pluginConfigFields() []pluginapi.ConfigField {
	return []pluginapi.ConfigField{
		{
			Name:        "endpoint_bridge",
			Type:        pluginapi.ConfigFieldTypeBoolean,
			Description: "Enable Mode B (/v1/models, /v1/chat/completions, /v1/responses, /v1/messages via the official Pi runtime sidecar). Set false for Mode A (Native Pi Control Plane only).",
		},
		{
			Name:        "auto_bootstrap_pi",
			Type:        pluginapi.ConfigFieldTypeBoolean,
			Description: "Automatically bootstrap @earendil-works/pi-coding-agent from npm into an isolated 0700 directory when Pi is not installed.",
		},
		{
			Name:        "pi_npm_version",
			Type:        pluginapi.ConfigFieldTypeString,
			Description: "Exact npm version of @earendil-works/pi-coding-agent installed by 1-click bootstrap (default: 1.10.0).",
		},
		{
			Name:        "pi_package_dir",
			Type:        pluginapi.ConfigFieldTypeString,
			Description: "Optional path to an installed @earendil-works/pi-coding-agent package root.",
		},
		{
			Name:        "pi_auth_path",
			Type:        pluginapi.ConfigFieldTypeString,
			Description: "Optional path to native Pi auth.json for symlink- and proper-lockfile-safe account switching.",
		},
		{
			Name:        "sync_native_pi",
			Type:        pluginapi.ConfigFieldTypeBoolean,
			Description: "Synchronize the selected account into native Pi auth.json, signed-in.json, and models-store.json.",
		},
		{
			Name:        "auto_rotate",
			Type:        pluginapi.ConfigFieldTypeBoolean,
			Description: "Automatically switch native Pi auth.json to the healthiest standby account on 0% quota, 429 cooldown, or 7-day re-auth expiry.",
		},
		{
			Name:        "min_token_interval",
			Type:        pluginapi.ConfigFieldTypeString,
			Description: "Minimum per-account spacing between Mode B requests (for example 250ms).",
		},
		{
			Name:        "max_token_interval",
			Type:        pluginapi.ConfigFieldTypeString,
			Description: "Maximum jittered per-account spacing between Mode B requests (for example 750ms).",
		},
		{
			Name:        "proxy_url",
			Type:        pluginapi.ConfigFieldTypeString,
			Description: "Optional outbound HTTP/HTTPS/SOCKS5 proxy URL passed to the official Pi runtime dispatcher.",
		},
	}
}
