package main

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

type shellPage struct {
	Body   []byte
	Policy string
	Header string
}

var shellIcons = map[string]string{
	"plus":     `<path d="M5 12h14"/><path d="M12 5v14"/>`,
	"refresh":  `<path d="M3 12a9 9 0 0 1 9-9 9.75 9.75 0 0 1 6.74 2.74L21 8"/><path d="M21 3v5h-5"/><path d="M21 12a9 9 0 0 1-9 9 9.75 9.75 0 0 1-6.74-2.74L3 16"/><path d="M8 16H3v5"/>`,
	"repeat":   `<path d="m17 2 4 4-4 4"/><path d="M3 11v-1a4 4 0 0 1 4-4h14"/><path d="m7 22-4-4 4-4"/><path d="M21 13v1a4 4 0 0 1-4 4H3"/>`,
	"external": `<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>`,
	"copy":     `<rect width="14" height="14" x="8" y="8" rx="2"/><path d="M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2"/>`,
	"eye":      `<path d="M2.062 12.348a1 1 0 0 1 0-.696 10.75 10.75 0 0 1 19.876 0 1 1 0 0 1 0 .696 10.75 10.75 0 0 1-19.876 0"/><circle cx="12" cy="12" r="3"/>`,
	"check":    `<circle cx="12" cy="12" r="10"/><path d="m9 12 2 2 4-4"/>`,
	"shield":   `<path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/>`,
	"search":   `<circle cx="11" cy="11" r="8"/><path d="m21 21-4.3-4.3"/>`,
	"x":        `<path d="M18 6 6 18"/><path d="m6 6 12 12"/>`,
	"chevron":  `<path d="m6 9 6 6 6-6"/>`,
	"info":     `<circle cx="12" cy="12" r="10"/><path d="M12 16v-4"/><path d="M12 8h.01"/>`,
}

func fillShellSlots(body string) string {
	pairs := []string{"{{logo}}", pluginLogoDataURI()}
	for name, paths := range shellIcons {
		pairs = append(pairs, "{{icon:"+name+"}}", `<svg class="i" viewBox="0 0 24 24" aria-hidden="true" focusable="false">`+paths+`</svg>`)
	}
	return strings.NewReplacer(pairs...).Replace(body)
}

func newShellPage(title, css, script, body string) shellPage {
	sum := sha256.Sum256([]byte(script))
	policy := "default-src 'none'; img-src data:; style-src 'unsafe-inline'; script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) +
		"'; connect-src 'self'; base-uri 'none'; form-action 'none'"
	page := `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">
<meta http-equiv="Content-Security-Policy" content="` + policy + `">
<meta name="referrer" content="no-referrer">
<title>` + title + `</title>
<style>
` + css + `</style>
<script>` + script + `</script>
</head>
<body>
` + body + `</body>
</html>
`
	return shellPage{Body: []byte(page), Policy: policy, Header: policy + "; frame-ancestors 'self'"}
}

func shellResponse(page shellPage) ([]byte, error) {
	return okEnvelope(pluginapi.ManagementResponse{
		StatusCode: http.StatusOK,
		Headers: http.Header{
			"Content-Type":            []string{"text/html; charset=utf-8"},
			"Cache-Control":           []string{"no-cache"},
			"Content-Security-Policy": []string{page.Header},
			"Referrer-Policy":         []string{"no-referrer"},
			"X-Content-Type-Options":  []string{"nosniff"},
		},
		Body: page.Body,
	})
}

const panelBaseCSS = `:root{
  color-scheme:light;
  --bg-secondary:#faf9f5;--bg-primary:#f0eee8;--bg-tertiary:#e9e6df;
  --text-primary:#2d2a26;--text-secondary:#645e57;--text-tertiary:#8a837b;
  --border-color:#e3e1db;--border-primary:#d5d2cb;--border-hover:#cecac4;
  --primary-color:#6d6760;--ring:rgba(109,103,96,.22);
  --viz-success:#0e9f6e;--viz-failure:#c65746;
  --success-text:#065f46;--amber:#d97706;--amber-text:#92400e;--failure-text:#b84332;
  --shadow:0 1px 2px 0 rgb(0 0 0 / .08);--shadow-lg:0 12px 22px -4px rgb(0 0 0 / .12);
  --font-mono:ui-monospace,"SF Mono","Cascadia Mono","JetBrains Mono","Fira Code",Menlo,Consolas,"Liberation Mono",monospace;
  --ease:cubic-bezier(.23,1,.32,1);
}
html[data-panel-theme="white"]{
  --bg-secondary:#ffffff;--bg-primary:#ffffff;--bg-tertiary:#f5f5f5;
  --border-color:#e5e5e5;--border-primary:#d4d4d4;--border-hover:#bdbdbd;
}
html[data-panel-theme="dark"]{
  color-scheme:dark;
  --bg-secondary:#151412;--bg-primary:#1d1b18;--bg-tertiary:#262320;
  --text-primary:#f6f4f1;--text-secondary:#c9c3bb;--text-tertiary:#9c958d;
  --border-color:#3a3530;--border-primary:#4a453f;--border-hover:#5a544d;
  --primary-color:#a8a096;--ring:rgba(168,160,150,.25);
  --viz-success:#10b981;--viz-failure:#cf4b3a;
  --success-text:#6ee7b7;--amber:#f59e0b;--amber-text:#fcd34d;--failure-text:#f3b1a7;
  --shadow:0 1px 3px 0 rgb(0 0 0 / .32);--shadow-lg:0 14px 24px -4px rgb(0 0 0 / .42);
}
*{box-sizing:border-box}
[hidden]{display:none!important}
html,body{overflow-x:clip;-webkit-tap-highlight-color:transparent}
body{
  margin:0;background:var(--bg-secondary);color:var(--text-primary);
  font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,Oxygen,Ubuntu,Cantarell,"Fira Sans","Droid Sans","Helvetica Neue",sans-serif;
  font-size:14px;line-height:1.5;-webkit-font-smoothing:antialiased;text-rendering:optimizeLegibility;
}
.i{width:16px;height:16px;flex-shrink:0;fill:none;stroke:currentColor;stroke-width:1.8;stroke-linecap:round;stroke-linejoin:round}
.alert{
  margin:0;padding:10px 12px;border:1px solid color-mix(in srgb,var(--viz-failure) 30%,transparent);border-radius:10px;
  background:color-mix(in srgb,var(--viz-failure) 8%,transparent);color:color-mix(in srgb,var(--viz-failure) 85%,var(--text-primary));
  font-size:13px;line-height:1.55;overflow-wrap:anywhere;
}
.notice-box{
  display:flex;align-items:flex-start;gap:10px;margin:0;padding:11px 13px;
  border:1px solid color-mix(in srgb,var(--amber) 34%,transparent);border-radius:10px;
  background:color-mix(in srgb,var(--amber) 8%,transparent);color:var(--text-primary);
  font-size:12.5px;line-height:1.55;
}
.notice-box .i{margin-top:2px;color:var(--amber-text)}
.notice-box a{color:var(--text-primary);font-weight:600;text-underline-offset:2px}
.pill{
  display:inline-flex;align-items:center;justify-content:center;gap:7px;flex-shrink:0;min-height:38px;padding:0 15px;
  border:1px solid transparent;border-radius:999px;font:inherit;font-size:13px;font-weight:600;line-height:1;
  white-space:nowrap;text-decoration:none;cursor:pointer;user-select:none;touch-action:manipulation;
  transition:transform 160ms var(--ease),background-color 200ms var(--ease),border-color 200ms var(--ease),box-shadow 200ms var(--ease);
}
.pill:focus{outline:none}
.pill:focus-visible{outline:2px solid var(--primary-color);outline-offset:2px}
.pill:active:not(:disabled){transform:scale(.97)}
.pill:disabled{cursor:progress;opacity:.6}
.primary{background:var(--text-primary);color:var(--bg-secondary)}
.secondary{border-color:var(--border-primary);background:var(--bg-secondary);color:var(--text-primary)}
.danger{border-color:color-mix(in srgb,var(--viz-failure) 42%,transparent);background:color-mix(in srgb,var(--viz-failure) 9%,transparent);color:var(--failure-text)}
.pill.toggle-on{border-color:color-mix(in srgb,var(--viz-success) 45%,transparent);background:color-mix(in srgb,var(--viz-success) 11%,transparent);color:var(--success-text)}
.wide{width:100%}
.spinner{display:none;width:14px;height:14px;border:2px solid currentColor;border-right-color:transparent;border-radius:50%;animation:spin .8s linear infinite}
.busy .spinner{display:inline-block}
@keyframes spin{to{transform:rotate(360deg)}}
input[type="text"],input[type="url"],input[type="search"],input[type="password"],select,textarea{
  width:100%;min-width:0;min-height:40px;padding:8px 12px;
  border:1px solid var(--border-color);border-radius:8px;background:var(--bg-secondary);color:var(--text-primary);
  font:inherit;font-size:14px;transition:border-color 150ms ease,box-shadow 150ms ease;
}
input::placeholder,textarea::placeholder{color:var(--text-tertiary)}
input:focus,select:focus,textarea:focus{outline:none;border-color:var(--primary-color);box-shadow:0 0 0 3px var(--ring)}
textarea{font-family:var(--font-mono);font-size:12px;line-height:1.55;resize:vertical}
.check-row{display:flex;align-items:flex-start;gap:9px;font-size:13px;line-height:1.45;color:var(--text-primary);cursor:pointer}
.check-row input[type="checkbox"]{width:16px;height:16px;margin:2px 0 0;flex-shrink:0;accent-color:var(--text-primary)}
.sr{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0 0 0 0);white-space:nowrap}
@media (hover:hover) and (pointer:fine){
  .primary:hover:not(:disabled){background:color-mix(in srgb,var(--text-primary) 86%,var(--bg-secondary));box-shadow:0 8px 18px -8px color-mix(in srgb,var(--text-primary) 42%,transparent)}
  .secondary:hover:not(:disabled){border-color:var(--border-hover);background:var(--bg-tertiary)}
  .danger:hover:not(:disabled){border-color:var(--viz-failure);background:color-mix(in srgb,var(--viz-failure) 14%,transparent)}
}
@media (pointer:coarse){
  input[type="text"],input[type="url"],input[type="search"],input[type="password"],select{min-height:44px;font-size:16px}
  .pill{min-height:44px}
}
@media (prefers-reduced-motion:reduce){
  .spinner{animation:none}
  .pill:active:not(:disabled){transform:none}
}
`

const shellCommonScript = `  var COMMON_TEXT = {
    en: {
      keyRejected: 'CLIProxyAPI rejected that management key. Enter it again.',
      keyLabel: 'Management key',
      keyHint: 'The key stays in this page memory and is cleared when the tab closes. Sign in to Management Center with “Remember password” ticked to skip this prompt.',
      keySubmit: 'Continue',
      show: 'Show',
      hide: 'Hide'
    },
    vi: {
      keyRejected: 'CLIProxyAPI từ chối management key này. Hãy nhập lại.',
      keyLabel: 'Management key',
      keyHint: 'Key chỉ giữ trong bộ nhớ của trang này và tự xoá khi đóng tab. Đăng nhập Management Center có tích “Ghi nhớ mật khẩu” để bỏ qua bước này.',
      keySubmit: 'Tiếp tục',
      show: 'Hiện',
      hide: 'Ẩn'
    },
    'zh-CN': {
      keyRejected: 'CLIProxyAPI 拒绝了该管理密钥，请重新输入。',
      keyLabel: '管理密钥',
      keyHint: '密钥仅保存在当前页面内存中，关闭标签页即清除。登录管理中心时勾选“记住密码”即可跳过此步骤。',
      keySubmit: '继续',
      show: '显示',
      hide: '隐藏'
    }
  };
  var STORAGE_AUTH = 'cli-proxy-auth';
  var STORAGE_THEME = 'cli-proxy-theme';
  var STORAGE_LANGUAGE = 'cli-proxy-language';
  var OBFUSCATED = 'enc::v2::';
  var OBFUSCATED_LEGACY = 'enc::v1::';
  var SALT = 'cli-proxy-api-webui::secure-storage';
  var params = new URLSearchParams(window.location.search);
  var root = document.documentElement;
  var base = window.location.pathname.split('/v0/resource/')[0];
  var apiPrefixes = [base + '/v0/management/plugins/pi-ultra/', base + '/v8/management/plugins/pi-ultra/'];
  var activeApiIndex = 0;
  var memoryKey = '';

  function panelRoot() {
    try {
      if (window.parent && window.parent !== window && window.parent.document) {
        return window.parent.document.documentElement;
      }
    } catch (error) {
      return null;
    }
    return null;
  }

  function panelSetting(storageKey, field) {
    try {
      var parsed = JSON.parse(window.localStorage.getItem(storageKey) || 'null');
      var state = parsed && parsed.state ? parsed.state : parsed;
      return state && typeof state[field] === 'string' ? state[field] : '';
    } catch (error) {
      return '';
    }
  }

  function pickPanelTheme() {
    var asked = (params.get('theme') || '').toLowerCase();
    if (asked === 'light' || asked === 'white' || asked === 'dark') {
      return asked;
    }
    var panel = panelRoot();
    if (panel) {
      var applied = panel.getAttribute('data-theme');
      return applied === 'dark' || applied === 'white' ? applied : 'light';
    }
    var stored = panelSetting(STORAGE_THEME, 'theme');
    if (stored === 'light' || stored === 'white' || stored === 'dark') {
      return stored;
    }
    return window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  }

  function pickLang() {
    var panel = panelRoot();
    var value = params.get('lang') || (panel && panel.getAttribute('lang')) ||
      panelSetting(STORAGE_LANGUAGE, 'language') || navigator.language || 'en';
    if (/^vi(-|$)/i.test(value)) {
      return 'vi';
    }
    return /^zh(-|$)/i.test(value) ? 'zh-CN' : 'en';
  }

  var lang = pickLang();
  function t(key) {
    var tables = [TEXT, COMMON_TEXT];
    for (var i = 0; i < tables.length; i += 1) {
      var found = (tables[i][lang] || tables[i].en)[key];
      if (found !== undefined) {
        return found;
      }
    }
    return key;
  }
  root.setAttribute('data-panel-theme', pickPanelTheme());
  root.setAttribute('lang', lang);

  function storedKey() {
    try {
      var raw = window.localStorage.getItem(STORAGE_AUTH);
      if (!raw) {
        return '';
      }
      var text = raw;
      var legacy = raw.indexOf(OBFUSCATED_LEGACY) === 0;
      if (legacy || raw.indexOf(OBFUSCATED) === 0) {
        var prefix = legacy ? OBFUSCATED_LEGACY : OBFUSCATED;
        var binary = window.atob(raw.slice(prefix.length));
        var salt = new TextEncoder().encode(SALT + '|' + window.location.host + (legacy ? '|' + navigator.userAgent : ''));
        var bytes = new Uint8Array(binary.length);
        for (var i = 0; i < binary.length; i += 1) {
          bytes[i] = binary.charCodeAt(i) ^ salt[i % salt.length];
        }
        text = new TextDecoder().decode(bytes);
      }
      var parsed = JSON.parse(text);
      var state = parsed && parsed.state ? parsed.state : parsed;
      return state && typeof state.managementKey === 'string' ? state.managementKey.trim() : '';
    } catch (error) {
      return '';
    }
  }

  function currentKey() {
    return memoryKey || storedKey();
  }

  function localise() {
    document.title = t('title');
    var labelled = document.querySelectorAll('[data-t]');
    for (var i = 0; i < labelled.length; i += 1) {
      labelled[i].textContent = t(labelled[i].getAttribute('data-t'));
    }
  }

  function fetchPluginRoute(path, options, tryIndex) {
    var prefix = apiPrefixes[tryIndex];
    return window.fetch(prefix + path, options).then(function (response) {
      if (response.status === 404 && tryIndex + 1 < apiPrefixes.length) {
        return fetchPluginRoute(path, options, tryIndex + 1).then(function (fallbackResp) {
          if (fallbackResp.ok) {
            activeApiIndex = tryIndex + 1;
          }
          return fallbackResp;
        });
      }
      if (response.ok) {
        activeApiIndex = tryIndex;
      }
      return response;
    });
  }

  function request(path, options) {
    var key = currentKey();
    if (!key) {
      return Promise.reject({ needKey: true });
    }
    var opts = options || {};
    opts.headers = opts.headers || {};
    opts.headers.Authorization = 'Bearer ' + key;
    opts.cache = 'no-store';
    opts.credentials = 'omit';
    var promise = path.charAt(0) === '/' ? window.fetch(base + path, opts) : fetchPluginRoute(path, opts, activeApiIndex);
    return promise.then(function (response) {
      if (response.status === 401) {
        memoryKey = '';
        throw { needKey: true, rejected: true };
      }
      if (response.ok) {
        return response;
      }
      return response.text().then(function (body) {
        var message = body;
        try {
          message = JSON.parse(body).error || body;
        } catch (error) {
          message = body;
        }
        throw { message: String(message || 'HTTP ' + response.status).slice(0, 320) };
      });
    });
  }

  function whenReady(fn) {
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', fn);
    } else {
      fn();
    }
  }
`
