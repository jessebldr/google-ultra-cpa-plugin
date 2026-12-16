package main

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"

	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

type shellPage struct {
	Body   []byte
	Policy string
	Header string
}

func newShellPage(title, css, script, body string) shellPage {
	sum := sha256.Sum256([]byte(script))
	policy := "default-src 'none'; img-src data:; style-src 'unsafe-inline'; script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) +
		"'; connect-src 'self'; base-uri 'none'; form-action 'none'"
	page := `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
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
  --bg-secondary:#faf9f5;--bg-primary:#f1efe9;--bg-tertiary:#e8e5dd;
  --surface:#ffffff;--surface-subtle:#f6f4ee;
  --text-primary:#26231f;--text-secondary:#645e57;--text-tertiary:#968f87;
  --border-color:#e2dfd8;--border-primary:#d3cfc7;--border-hover:#c2bdb4;
  --primary-color:#1a73e8;--ring:rgba(26,115,232,.18);
  --viz-success:#0d9468;--viz-failure:#c64f3e;--amber:#c97209;
  --badge-ok-bg:rgba(13,148,104,.11);--badge-ok-fg:#0b7a56;
  --badge-warn-bg:rgba(201,114,9,.12);--badge-warn-fg:#9a5404;
  --badge-err-bg:rgba(198,79,62,.12);--badge-err-fg:#b33d2d;
  --badge-info-bg:rgba(26,115,232,.11);--badge-info-fg:#1558b3;
  --shadow:0 1px 2px 0 rgb(0 0 0 / .06);--shadow-lg:0 14px 28px -6px rgb(0 0 0 / .14);
  --font-mono:ui-monospace,"SF Mono","Cascadia Mono","JetBrains Mono",Menlo,Consolas,monospace;
  --ease:cubic-bezier(.23,1,.32,1);
}
html[data-panel-theme="white"]{
  --bg-secondary:#ffffff;--bg-primary:#f7f7f8;--bg-tertiary:#efefef;
  --surface:#ffffff;--surface-subtle:#fafafa;
  --border-color:#e5e5e7;--border-primary:#d6d6da;--border-hover:#c4c4ca;
}
html[data-panel-theme="dark"]{
  color-scheme:dark;
  --bg-secondary:#151412;--bg-primary:#1c1a17;--bg-tertiary:#25221e;
  --surface:#1d1b18;--surface-subtle:#23201c;
  --text-primary:#f5f3ef;--text-secondary:#c4beb6;--text-tertiary:#8e887f;
  --border-color:#34302b;--border-primary:#454039;--border-hover:#595249;
  --primary-color:#68a3ff;--ring:rgba(104,163,255,.22);
  --viz-success:#20bd88;--viz-failure:#e56958;--amber:#f59e0b;
  --badge-ok-bg:rgba(32,189,136,.15);--badge-ok-fg:#5de2b3;
  --badge-warn-bg:rgba(245,158,11,.16);--badge-warn-fg:#fcd34d;
  --badge-err-bg:rgba(229,105,88,.16);--badge-err-fg:#f7a499;
  --badge-info-bg:rgba(104,163,255,.16);--badge-info-fg:#9bc2ff;
  --shadow:0 1px 3px 0 rgb(0 0 0 / .35);--shadow-lg:0 16px 32px -6px rgb(0 0 0 / .5);
}
*{box-sizing:border-box}
[hidden]{display:none!important}
body{
  margin:0;background:var(--bg-secondary);color:var(--text-primary);
  font-family:-apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,Helvetica,Arial,sans-serif;
  font-size:14px;line-height:1.5;-webkit-font-smoothing:antialiased;
  font-variant-numeric:tabular-nums;
}
.page{max-width:1180px;margin:0 auto;padding:24px 24px 48px}
.topbar{display:flex;align-items:flex-start;justify-content:space-between;gap:16px;flex-wrap:wrap;margin-bottom:18px}
.brand{display:flex;align-items:center;gap:12px}
.brand-logo{width:38px;height:38px;border-radius:11px;flex-shrink:0}
.title-row{display:flex;align-items:center;gap:10px;flex-wrap:wrap}
h1{margin:0;font-size:21px;font-weight:650;letter-spacing:-.015em}
.subtitle{margin:2px 0 0;color:var(--text-secondary);font-size:13px}
.actions{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.btn{
  display:inline-flex;align-items:center;justify-content:center;gap:6px;height:36px;padding:0 14px;
  border:1px solid var(--border-primary);border-radius:9px;background:var(--surface);color:var(--text-primary);
  font:inherit;font-size:13px;font-weight:600;cursor:pointer;text-decoration:none;white-space:nowrap;
  transition:background-color 150ms var(--ease),border-color 150ms var(--ease),transform 120ms var(--ease);
}
.btn:hover:not(:disabled){border-color:var(--border-hover);background:var(--bg-primary)}
.btn:active:not(:disabled){transform:scale(.98)}
.btn:focus-visible{outline:2px solid var(--primary-color);outline-offset:2px}
.btn:disabled{opacity:.55;cursor:not-allowed}
.btn-primary{background:var(--text-primary);color:var(--bg-secondary);border-color:transparent}
.btn-primary:hover:not(:disabled){background:color-mix(in srgb,var(--text-primary) 88%,var(--bg-secondary))}
.btn-accent{background:var(--primary-color);color:#fff;border-color:transparent}
.btn-accent:hover:not(:disabled){filter:brightness(1.06)}
.btn-danger{color:var(--badge-err-fg);border-color:color-mix(in srgb,var(--viz-failure) 35%,var(--border-color))}
.btn-sm{height:30px;padding:0 10px;font-size:12px;border-radius:7px}
.badge{
  display:inline-flex;align-items:center;gap:5px;padding:3px 9px;border-radius:999px;
  font-size:11.5px;font-weight:600;line-height:1.35;white-space:nowrap;
}
.badge-ok{background:var(--badge-ok-bg);color:var(--badge-ok-fg)}
.badge-warn{background:var(--badge-warn-bg);color:var(--badge-warn-fg)}
.badge-err{background:var(--badge-err-bg);color:var(--badge-err-fg)}
.badge-info{background:var(--badge-info-bg);color:var(--badge-info-fg)}
.badge-neutral{background:var(--bg-primary);color:var(--text-secondary);border:1px solid var(--border-color)}
.card{
  background:var(--surface);border:1px solid var(--border-color);border-radius:14px;
  padding:16px 18px;box-shadow:var(--shadow);margin-bottom:16px;
}
.runtime-card{display:flex;flex-direction:column;gap:12px}
.runtime-row{display:flex;align-items:center;justify-content:space-between;gap:14px;flex-wrap:wrap}
.runtime-meta{display:flex;align-items:center;gap:8px;flex-wrap:wrap;font-size:12.5px;color:var(--text-secondary)}
.mode-controls{display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.seg{display:inline-flex;padding:3px;border-radius:10px;background:var(--bg-primary);border:1px solid var(--border-color)}
.seg button{
  border:0;background:transparent;color:var(--text-secondary);padding:5px 11px;border-radius:7px;
  font:inherit;font-size:12px;font-weight:600;cursor:pointer;
}
.seg button.active{background:var(--surface);color:var(--text-primary);box-shadow:var(--shadow)}
.notice{
  padding:10px 13px;border-radius:10px;background:var(--surface-subtle);border:1px solid var(--border-color);
  color:var(--text-secondary);font-size:12.5px;line-height:1.5;
}
.notice strong{color:var(--text-primary)}
.bootstrap-banner{
  padding:16px 18px;border-radius:13px;border:1px solid color-mix(in srgb,var(--primary-color) 38%,var(--border-color));
  background:color-mix(in srgb,var(--primary-color) 6%,var(--surface));margin-bottom:16px;
  display:flex;align-items:center;justify-content:space-between;gap:16px;flex-wrap:wrap;
}
.kpi-grid{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:12px;margin-bottom:16px}
.kpi{background:var(--surface);border:1px solid var(--border-color);border-radius:13px;padding:14px 16px;box-shadow:var(--shadow)}
.kpi-label{font-size:12px;color:var(--text-secondary);font-weight:500}
.kpi-val{font-size:22px;font-weight:700;letter-spacing:-.02em;margin:4px 0 2px}
.kpi-sub{font-size:12px;color:var(--text-tertiary)}
.section-head{display:flex;align-items:center;justify-content:space-between;gap:12px;flex-wrap:wrap;margin-bottom:12px}
.section-title{margin:0;font-size:15px;font-weight:650}
.acct-list{display:flex;flex-direction:column;gap:12px;margin-bottom:18px}
.acct{background:var(--surface);border:1px solid var(--border-color);border-radius:14px;padding:16px 18px;box-shadow:var(--shadow)}
.acct.active-pi{border-color:color-mix(in srgb,var(--viz-success) 48%,var(--border-color))}
.acct-head{display:flex;align-items:flex-start;justify-content:space-between;gap:12px;flex-wrap:wrap;margin-bottom:12px}
.acct-name{font-size:15px;font-weight:650;display:flex;align-items:center;gap:8px;flex-wrap:wrap}
.acct-sub{font-size:12px;color:var(--text-secondary);margin-top:2px;font-family:var(--font-mono)}
.acct-note{font-size:12.5px;color:var(--text-secondary);margin-top:3px}
.quota-box{background:var(--surface-subtle);border:1px solid var(--border-color);border-radius:10px;padding:11px 13px;margin-bottom:10px}
.quota-top{display:flex;align-items:baseline;justify-content:space-between;gap:10px;flex-wrap:wrap;margin-bottom:7px}
.quota-pct{font-size:15px;font-weight:700}
.quota-reset{font-size:12px;color:var(--text-secondary)}
.bar{height:8px;border-radius:999px;background:var(--bg-tertiary);overflow:hidden}
.bar-fill{height:100%;border-radius:999px;background:var(--viz-success);transition:width 240ms var(--ease)}
.bar-fill.warn{background:var(--amber)}
.bar-fill.crit{background:var(--viz-failure)}
.chips{display:flex;align-items:center;gap:6px;flex-wrap:wrap;margin-top:8px}
.chip{
  font-size:11.5px;padding:2px 8px;border-radius:6px;background:var(--surface);
  border:1px solid var(--border-color);color:var(--text-secondary);font-family:var(--font-mono);
}
.acct-foot{display:flex;align-items:center;justify-content:space-between;gap:10px;flex-wrap:wrap;font-size:12px;color:var(--text-secondary)}
.table-wrap{overflow-x:auto}
table{width:100%;border-collapse:collapse;font-size:13px}
th{text-align:left;padding:9px 10px;border-bottom:1px solid var(--border-color);color:var(--text-secondary);font-weight:600;font-size:12px;white-space:nowrap}
td{padding:9px 10px;border-bottom:1px solid var(--border-color);white-space:nowrap}
tr:last-child td{border-bottom:0}
.num{text-align:right;font-family:var(--font-mono)}
.empty{text-align:center;padding:32px 18px;color:var(--text-secondary)}
.modal-backdrop{
  position:fixed;inset:0;background:rgba(0,0,0,.48);display:flex;align-items:center;justify-content:center;
  padding:16px;z-index:50;
}
.modal{
  width:100%;max-width:560px;max-height:calc(100% - 32px);overflow-y:auto;background:var(--surface);
  border:1px solid var(--border-primary);border-radius:16px;padding:20px 22px;box-shadow:var(--shadow-lg);
}
.modal h2{margin:0 0 6px;font-size:17px;font-weight:650}
.modal-desc{margin:0 0 14px;font-size:13px;color:var(--text-secondary)}
.field{margin-bottom:12px}
.field label{display:block;font-size:12.5px;font-weight:600;margin-bottom:5px;color:var(--text-primary)}
.field-hint{font-size:12px;color:var(--text-secondary);margin-top:4px}
input[type="text"],input[type="password"],textarea{
  width:100%;padding:9px 11px;border:1px solid var(--border-primary);border-radius:8px;
  background:var(--bg-secondary);color:var(--text-primary);font:inherit;font-size:13.5px;
}
textarea{font-family:var(--font-mono);font-size:12px;min-height:92px;resize:vertical}
input:focus,textarea:focus{outline:none;border-color:var(--primary-color);box-shadow:0 0 0 3px var(--ring)}
.check-row{display:flex;align-items:center;gap:8px;font-size:13px;margin-bottom:12px;cursor:pointer}
.url-box{
  padding:10px 12px;border-radius:8px;background:var(--bg-primary);border:1px solid var(--border-color);
  font-family:var(--font-mono);font-size:11.5px;word-break:break-all;max-height:84px;overflow-y:auto;margin-bottom:10px;
}
.alert{
  padding:10px 12px;border-radius:9px;background:var(--badge-err-bg);color:var(--badge-err-fg);
  font-size:12.5px;margin-bottom:12px;word-break:break-word;
}
.toast{
  position:fixed;bottom:18px;right:18px;padding:10px 14px;border-radius:10px;
  background:var(--text-primary);color:var(--bg-secondary);font-size:13px;font-weight:500;
  box-shadow:var(--shadow-lg);z-index:80;max-width:380px;
}
.spinner{display:inline-block;width:13px;height:13px;border:2px solid currentColor;border-right-color:transparent;border-radius:50%;animation:spin .75s linear infinite}
@keyframes spin{to{transform:rotate(360deg)}}
@media (max-width:900px){.kpi-grid{grid-template-columns:repeat(2,minmax(0,1fr))}}
@media (max-width:560px){
  .page{padding:16px 14px 40px}
  .kpi-grid{grid-template-columns:1fr}
}
@media (pointer:coarse){
  .btn,.btn-sm{min-height:44px}
  input[type="text"],input[type="password"]{min-height:44px;font-size:16px}
}
`

const shellClientScript = `
(function () {
  'use strict';
  var STORAGE_AUTH = 'cli-proxy-auth';
  var STORAGE_THEME = 'cli-proxy-theme';
  var STORAGE_LANGUAGE = 'cli-proxy-language';
  var OBFUSCATED = 'enc::v2::';
  var OBFUSCATED_LEGACY = 'enc::v1::';
  var SALT = 'cli-proxy-api-webui::secure-storage';
  var params = new URLSearchParams(window.location.search);
  var root = document.documentElement;
  var base = window.location.pathname.split('/v0/resource/')[0];
  var apiBase = base + '/v0/management/plugins/google-ultra-cpa/';
  var memoryKey = '';
  var activePollTimer = null;
  var currentSessionId = '';

  function panelRoot() {
    try {
      if (window.parent && window.parent !== window && window.parent.document) {
        return window.parent.document.documentElement;
      }
    } catch (e) {}
    return null;
  }

  function panelSetting(storageKey, field) {
    try {
      var parsed = JSON.parse(window.localStorage.getItem(storageKey) || 'null');
      var state = parsed && parsed.state ? parsed.state : parsed;
      return state && typeof state[field] === 'string' ? state[field] : '';
    } catch (e) {
      return '';
    }
  }

  function pickTheme() {
    var asked = (params.get('theme') || '').toLowerCase();
    if (asked === 'light' || asked === 'white' || asked === 'dark') return asked;
    var p = panelRoot();
    if (p) {
      var applied = p.getAttribute('data-theme');
      return applied === 'dark' || applied === 'white' ? applied : 'light';
    }
    var stored = panelSetting(STORAGE_THEME, 'theme');
    if (stored === 'light' || stored === 'white' || stored === 'dark') return stored;
    return window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light';
  }

  function pickLang() {
    var p = panelRoot();
    var v = params.get('lang') || (p && p.getAttribute('lang')) || panelSetting(STORAGE_LANGUAGE, 'language') || navigator.language || 'en';
    if (/^vi(-|$)/i.test(v)) return 'vi';
    return /^zh(-|$)/i.test(v) ? 'zh-CN' : 'en';
  }

  var lang = pickLang();
  root.setAttribute('data-panel-theme', pickTheme());
  root.setAttribute('lang', lang);

  window.addEventListener('message', function (ev) {
    if (ev && ev.data && ev.data.type === 'cli-proxy-theme' && ev.data.theme) {
      var th = String(ev.data.theme).toLowerCase();
      if (th === 'dark' || th === 'white' || th === 'light') {
        root.setAttribute('data-panel-theme', th);
      }
    }
  });
  try {
    if (window.parent && window.parent !== window) {
      window.parent.postMessage({ type: 'cli-proxy-theme-request' }, window.location.origin);
    }
  } catch (e) {}

  function storedKey() {
    try {
      var raw = window.localStorage.getItem(STORAGE_AUTH);
      if (!raw) return '';
      var text = raw;
      var legacy = raw.indexOf(OBFUSCATED_LEGACY) === 0;
      if (legacy || raw.indexOf(OBFUSCATED) === 0) {
        var prefixLen = legacy ? OBFUSCATED_LEGACY.length : OBFUSCATED.length;
        var binary = window.atob(raw.slice(prefixLen));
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
    } catch (e) {
      return '';
    }
  }

  function currentKey() {
    return memoryKey || storedKey();
  }

  function apiFetch(subpath, opts) {
    var key = currentKey();
    if (!key) return Promise.reject({ needKey: true });
    opts = opts || {};
    opts.headers = opts.headers || {};
    opts.headers.Authorization = 'Bearer ' + key;
    opts.cache = 'no-store';
    opts.credentials = 'omit';
    return window.fetch(apiBase + subpath, opts).then(function (resp) {
      if (resp.status === 401) {
        memoryKey = '';
        throw { needKey: true, rejected: true };
      }
      if (resp.ok) return resp;
      return resp.text().then(function (txt) {
        var msg = txt;
        try { msg = JSON.parse(txt).error || txt; } catch (e) {}
        throw { message: String(msg || ('HTTP ' + resp.status)).slice(0, 280) };
      });
    });
  }

  function apiAction(payload) {
    return apiFetch('action', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(payload)
    }).then(function (r) { return r.json(); });
  }

  function showToast(msg) {
    var el = document.getElementById('gu-toast');
    if (!el) return;
    el.textContent = msg;
    el.hidden = false;
    clearTimeout(el._timer);
    el._timer = setTimeout(function () { el.hidden = true; }, 4200);
  }

  function showKeyPrompt(rejected) {
    var box = document.getElementById('gu-key-gate');
    var rootView = document.getElementById('gu-view');
    if (rootView) rootView.hidden = true;
    if (box) {
      box.hidden = false;
      var errEl = document.getElementById('gu-key-err');
      if (errEl) errEl.hidden = !rejected;
    }
  }

  function loadDashboard(refreshTarget) {
    var q = 'usage/view?lang=' + encodeURIComponent(lang);
    if (refreshTarget) q += '&refresh=' + encodeURIComponent(refreshTarget);
    return apiFetch(q, { method: 'GET' })
      .then(function (r) { return r.text(); })
      .then(function (html) {
        var gate = document.getElementById('gu-key-gate');
        if (gate) gate.hidden = true;
        var v = document.getElementById('gu-view');
        if (v) {
          v.innerHTML = html;
          v.hidden = false;
        }
      })
      .catch(function (err) {
        if (err && err.needKey) {
          showKeyPrompt(Boolean(err.rejected));
          return;
        }
        showToast((err && err.message) || 'Failed to load Google Ultra Usage');
      });
  }

  function stopLoginPoll() {
    if (activePollTimer) {
      clearInterval(activePollTimer);
      activePollTimer = null;
    }
  }

  function openModal(id) {
    var m = document.getElementById(id);
    if (m) m.hidden = false;
  }

  function closeModal(id) {
    var m = document.getElementById(id);
    if (m) m.hidden = true;
  }

  function updateLoginModalState(sess) {
    var urlWrap = document.getElementById('gu-oauth-step');
    var urlBox = document.getElementById('gu-oauth-url');
    var openLink = document.getElementById('gu-oauth-open');
    var noticeBox = document.getElementById('gu-oauth-notices');
    var errBox = document.getElementById('gu-login-err');
    var startBtn = document.getElementById('gu-start-oauth-btn');

    if (sess.error) {
      if (errBox) { errBox.textContent = sess.error; errBox.hidden = false; }
    }
    if (sess.auth_url) {
      if (urlWrap) urlWrap.hidden = false;
      if (urlBox) urlBox.textContent = sess.auth_url;
      if (openLink) openLink.href = sess.auth_url;
      if (startBtn) startBtn.hidden = true;
    }
    if (noticeBox && Array.isArray(sess.notices) && sess.notices.length > 0) {
      noticeBox.textContent = sess.notices.join(' ');
      noticeBox.hidden = false;
    }
    if (sess.status === 'completed') {
      stopLoginPoll();
      closeModal('gu-login-modal');
      showToast('Google AI Ultra account connected');
      if (params.get('state')) {
        var doneBanner = document.getElementById('gu-standalone-done');
        if (doneBanner) doneBanner.hidden = false;
      }
      loadDashboard('all');
    } else if (sess.status === 'error') {
      stopLoginPoll();
      if (startBtn) { startBtn.disabled = false; startBtn.hidden = false; }
    }
  }

  function beginOAuthFlow() {
    var errBox = document.getElementById('gu-login-err');
    if (errBox) errBox.hidden = true;
    var startBtn = document.getElementById('gu-start-oauth-btn');
    if (startBtn) startBtn.disabled = true;

    var targetAcct = (document.getElementById('gu-login-target') || {}).value || '';
    var label = (document.getElementById('gu-login-label') || {}).value || '';
    var note = (document.getElementById('gu-login-note') || {}).value || '';
    var actPi = Boolean((document.getElementById('gu-login-active-pi') || {}).checked);

    apiAction({
      action: 'start_login',
      cpa_state: params.get('state') || '',
      target_account_id: targetAcct,
      label: label,
      note: note,
      activate_in_pi: actPi
    }).then(function (res) {
      currentSessionId = res.session_id || '';
      updateLoginModalState(res);
      stopLoginPoll();
      if (res.status !== 'completed' && res.status !== 'error' && currentSessionId) {
        activePollTimer = setInterval(function () {
          apiAction({ action: 'login_status', session_id: currentSessionId })
            .then(updateLoginModalState)
            .catch(function () {});
        }, 1600);
      }
    }).catch(function (err) {
      if (startBtn) startBtn.disabled = false;
      if (errBox) {
        errBox.textContent = (err && err.message) || 'Could not start Google AI Ultra OAuth';
        errBox.hidden = false;
      }
    });
  }

  function resetAndOpenLoginModal(mode, targetId, targetLabel) {
    stopLoginPoll();
    currentSessionId = '';
    var tInput = document.getElementById('gu-login-target');
    var lInput = document.getElementById('gu-login-label');
    var nInput = document.getElementById('gu-login-note');
    var cbInput = document.getElementById('gu-callback-input');
    var impInput = document.getElementById('gu-import-json');
    var errBox = document.getElementById('gu-login-err');
    var urlWrap = document.getElementById('gu-oauth-step');
    var startBtn = document.getElementById('gu-start-oauth-btn');
    var oauthPane = document.getElementById('gu-pane-oauth');
    var importPane = document.getElementById('gu-pane-import');

    if (tInput) tInput.value = targetId || '';
    if (lInput) lInput.value = targetLabel || '';
    if (nInput) nInput.value = '';
    if (cbInput) cbInput.value = '';
    if (impInput) impInput.value = '';
    if (errBox) errBox.hidden = true;
    if (urlWrap) urlWrap.hidden = true;
    if (startBtn) { startBtn.hidden = false; startBtn.disabled = false; }

    var showImport = mode === 'import';
    if (oauthPane) oauthPane.hidden = showImport;
    if (importPane) importPane.hidden = !showImport;
    var actPiChk = document.getElementById('gu-login-active-pi');
    var topbarEl = document.querySelector('.topbar[data-sync-pi]');
    if (actPiChk) {
      actPiChk.checked = topbarEl ? topbarEl.getAttribute('data-sync-pi') === 'true' : false;
    }
    var tOauth0 = document.querySelector('[data-act="tab-oauth"]');
    var tImport0 = document.querySelector('[data-act="tab-import"]');
    if (tOauth0) tOauth0.classList.toggle('active', !showImport);
    if (tImport0) tImport0.classList.toggle('active', showImport);
    openModal('gu-login-modal');
  }

  document.addEventListener('click', function (ev) {
    var btn = ev.target.closest('[data-act]');
    if (!btn) return;
    var act = btn.getAttribute('data-act');

    if (act === 'reload') {
      btn.disabled = true;
      loadDashboard(btn.getAttribute('data-target') || 'all').finally(function () { btn.disabled = false; });
      return;
    }
    if (act === 'open-login') {
      resetAndOpenLoginModal('oauth', btn.getAttribute('data-id') || '', btn.getAttribute('data-label') || '');
      return;
    }
    if (act === 'open-import') {
      resetAndOpenLoginModal('import', btn.getAttribute('data-id') || '', btn.getAttribute('data-label') || '');
      return;
    }
    if (act === 'tab-oauth' || act === 'tab-import') {
      var isImp = act === 'tab-import';
      var p1 = document.getElementById('gu-pane-oauth');
      var p2 = document.getElementById('gu-pane-import');
      if (p1) p1.hidden = isImp;
      if (p2) p2.hidden = !isImp;
      var tOauth = document.querySelector('[data-act="tab-oauth"]');
      var tImport = document.querySelector('[data-act="tab-import"]');
      if (tOauth) tOauth.classList.toggle('active', !isImp);
      if (tImport) tImport.classList.toggle('active', isImp);
      return;
    }
    if (act === 'close-login') {
      stopLoginPoll();
      if (currentSessionId) {
        apiAction({ action: 'cancel_login', session_id: currentSessionId }).catch(function () {});
        currentSessionId = '';
      }
      closeModal('gu-login-modal');
      return;
    }
    if (act === 'start-oauth') {
      beginOAuthFlow();
      return;
    }
    if (act === 'copy-url') {
      var u = (document.getElementById('gu-oauth-url') || {}).textContent || '';
      if (u && navigator.clipboard) {
        navigator.clipboard.writeText(u).then(function () { showToast('Authorization URL copied'); });
      }
      return;
    }
    if (act === 'submit-callback') {
      var cb = ((document.getElementById('gu-callback-input') || {}).value || '').trim();
      var errBox = document.getElementById('gu-login-err');
      if (!cb) return;
      btn.disabled = true;
      apiAction({ action: 'submit_callback', session_id: currentSessionId, callback_url: cb })
        .then(updateLoginModalState)
        .catch(function (err) {
          if (errBox) { errBox.textContent = (err && err.message) || 'Callback rejected'; errBox.hidden = false; }
        })
        .finally(function () { btn.disabled = false; });
      return;
    }
    if (act === 'submit-import') {
      var rawJson = ((document.getElementById('gu-import-json') || {}).value || '').trim();
      var errBox2 = document.getElementById('gu-login-err');
      if (!rawJson) return;
      btn.disabled = true;
      apiAction({
        action: 'import_credential',
        target_account_id: (document.getElementById('gu-login-target') || {}).value || '',
        label: (document.getElementById('gu-login-label') || {}).value || '',
        note: (document.getElementById('gu-login-note') || {}).value || '',
        activate_in_pi: Boolean((document.getElementById('gu-login-active-pi') || {}).checked),
        credential_json: rawJson
      }).then(function () {
        closeModal('gu-login-modal');
        showToast('Imported Google AI Ultra credential');
        loadDashboard('all');
      }).catch(function (err) {
        if (errBox2) { errBox2.textContent = (err && err.message) || 'Import failed'; errBox2.hidden = false; }
      }).finally(function () { btn.disabled = false; });
      return;
    }
    if (act === 'install-runtime') {
      btn.disabled = true;
      var origHTML = btn.innerHTML;
      btn.innerHTML = '<span class="spinner"></span> Installing Official Pi Runtime...';
      apiAction({ action: 'install_runtime' })
        .then(function (res) {
          showToast('Installed Official Pi Runtime v' + (res.pi_version || '1.10.0'));
          return loadDashboard('all');
        })
        .catch(function (err) {
          showToast((err && err.message) || 'Runtime installation failed');
          btn.disabled = false;
          btn.innerHTML = origHTML;
        });
      return;
    }
    if (act === 'set-mode') {
      var bridgeOn = btn.getAttribute('data-bridge') === 'true';
      btn.disabled = true;
      apiAction({ action: 'set_toggles', endpoint_bridge: bridgeOn })
        .then(function () { return loadDashboard(''); })
        .catch(function (err) { showToast((err && err.message) || 'Mode update failed'); })
        .finally(function () { btn.disabled = false; });
      return;
    }
    if (act === 'toggle-autorotate') {
      var nextRot = btn.getAttribute('data-next') === 'true';
      btn.disabled = true;
      apiAction({ action: 'set_toggles', auto_rotate: nextRot })
        .then(function () { return loadDashboard(''); })
        .catch(function (err) { showToast((err && err.message) || 'Auto-rotate update failed'); })
        .finally(function () { btn.disabled = false; });
      return;
    }
    if (act === 'activate-pi') {
      btn.disabled = true;
      apiAction({ action: 'activate_pi', account_id: btn.getAttribute('data-id') })
        .then(function () {
          showToast('Switched native Pi active account');
          return loadDashboard('');
        })
        .catch(function (err) { showToast((err && err.message) || 'Switch failed'); })
        .finally(function () { btn.disabled = false; });
      return;
    }
    if (act === 'toggle-disable') {
      var nextDis = btn.getAttribute('data-next') === 'true';
      btn.disabled = true;
      apiAction({ action: 'update_meta', account_id: btn.getAttribute('data-id'), disabled: nextDis })
        .then(function () { return loadDashboard(''); })
        .catch(function (err) { showToast((err && err.message) || 'Update failed'); })
        .finally(function () { btn.disabled = false; });
      return;
    }
    if (act === 'clear-cooldown') {
      btn.disabled = true;
      apiAction({ action: 'update_meta', account_id: btn.getAttribute('data-id'), clear_cooldown: true })
        .then(function () { return loadDashboard(''); })
        .catch(function (err) { showToast((err && err.message) || 'Update failed'); })
        .finally(function () { btn.disabled = false; });
      return;
    }
    if (act === 'open-edit') {
      var eid = btn.getAttribute('data-id') || '';
      document.getElementById('gu-edit-id').value = eid;
      document.getElementById('gu-edit-label').value = btn.getAttribute('data-label') || '';
      document.getElementById('gu-edit-note').value = btn.getAttribute('data-note') || '';
      openModal('gu-edit-modal');
      return;
    }
    if (act === 'close-edit') {
      closeModal('gu-edit-modal');
      return;
    }
    if (act === 'save-edit') {
      btn.disabled = true;
      apiAction({
        action: 'update_meta',
        account_id: document.getElementById('gu-edit-id').value,
        label: document.getElementById('gu-edit-label').value,
        note: document.getElementById('gu-edit-note').value
      }).then(function () {
        closeModal('gu-edit-modal');
        return loadDashboard('');
      }).catch(function (err) {
        showToast((err && err.message) || 'Save failed');
      }).finally(function () { btn.disabled = false; });
      return;
    }
    if (act === 'delete-account') {
      var did = btn.getAttribute('data-id') || '';
      var isAct = btn.getAttribute('data-active-pi') === 'true';
      if (!window.confirm(isAct ? 'Delete this account and sign it out of native Pi auth.json?' : 'Remove this Google AI Ultra account from the vault?')) {
        return;
      }
      btn.disabled = true;
      apiAction({ action: 'delete_account', account_id: did, remove_active_from_pi: isAct })
        .then(function () { return loadDashboard(''); })
        .catch(function (err) { showToast((err && err.message) || 'Delete failed'); })
        .finally(function () { btn.disabled = false; });
      return;
    }
  });

  document.addEventListener('submit', function (ev) {
    if (ev.target && ev.target.id === 'gu-key-form') {
      ev.preventDefault();
      var v = ((document.getElementById('gu-key-input') || {}).value || '').trim();
      if (!v) return;
      memoryKey = v;
      loadDashboard('').then(function () {
        if (params.get('state')) {
          resetAndOpenLoginModal('oauth', '', '');
        }
      });
    }
  });

  function init() {
    loadDashboard('').then(function () {
      if (params.get('state') && currentKey()) {
        resetAndOpenLoginModal('oauth', '', '');
      }
    });
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init);
  } else {
    init();
  }
})();
`

const shellBodyHTML = `
<div class="page">
  <div id="gu-standalone-done" class="notice" hidden style="margin-bottom:14px">
    <strong>Google AI Ultra account connected.</strong> You can close this tab and return to CLIProxyAPI Management Center.
  </div>
  <div id="gu-key-gate" class="card" hidden style="max-width:460px;margin:40px auto">
    <h2 style="margin:0 0 6px;font-size:17px">CLIProxyAPI Management Key</h2>
    <p style="margin:0 0 12px;color:var(--text-secondary);font-size:13px">Enter your CLIProxyAPI management key to view and manage Google Ultra accounts. Tick "Remember password" in Management Center to skip this prompt.</p>
    <div id="gu-key-err" class="alert" hidden>Management key rejected by CLIProxyAPI.</div>
    <form id="gu-key-form">
      <div class="field">
        <input id="gu-key-input" type="password" autocomplete="off" placeholder="Enter management key">
      </div>
      <button type="submit" class="btn btn-primary" style="width:100%">Continue</button>
    </form>
  </div>
  <div id="gu-view">
    <div class="card empty"><span class="spinner"></span> Loading Google Ultra Usage...</div>
  </div>
</div>

<div id="gu-login-modal" class="modal-backdrop" hidden>
  <div class="modal" role="dialog" aria-modal="true" aria-labelledby="gu-login-title">
    <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-bottom:8px">
      <div style="display:flex;align-items:center;gap:10px">
        <img class="brand-logo" src="` + logoPlaceholderToken + `" alt="" style="width:30px;height:30px">
        <h2 id="gu-login-title" style="margin:0">Sign in to Google AI Ultra</h2>
      </div>
      <button type="button" class="btn btn-sm" data-act="close-login">Close</button>
    </div>
    <p class="modal-desc">Authenticates through your official <code>@earendil-works/pi-coding-agent</code> runtime (PKCE + DPoP P-256). Zero OAuth client secrets are extracted into this plugin.</p>

    <div class="seg" style="margin-bottom:14px">
      <button type="button" class="active" data-act="tab-oauth">Google OAuth (Official Pi)</button>
      <button type="button" data-act="tab-import">Import Pi auth.json</button>
    </div>

    <div id="gu-login-err" class="alert" hidden></div>
    <input type="hidden" id="gu-login-target" value="">

    <div style="display:grid;grid-template-columns:1fr 1fr;gap:10px">
      <div class="field">
        <label for="gu-login-label">Account label (optional)</label>
        <input id="gu-login-label" type="text" placeholder="e.g. Ultra Primary">
      </div>
      <div class="field">
        <label for="gu-login-note">Note (optional)</label>
        <input id="gu-login-note" type="text" placeholder="e.g. Seat pool A">
      </div>
    </div>
    <label class="check-row">
      <input id="gu-login-active-pi" type="checkbox">
      <span>Set as active account in local Pi <code>auth.json</code></span>
    </label>

    <div id="gu-pane-oauth">
      <button type="button" id="gu-start-oauth-btn" class="btn btn-accent" style="width:100%" data-act="start-oauth">
        Generate Google AI Ultra Sign-In Link
      </button>
      <div id="gu-oauth-step" hidden>
        <div id="gu-oauth-notices" class="notice" style="margin-bottom:10px" hidden></div>
        <div class="field">
          <label>1. Open Google Authorization URL</label>
          <div id="gu-oauth-url" class="url-box"></div>
          <div style="display:flex;gap:8px;flex-wrap:wrap">
            <a id="gu-oauth-open" class="btn btn-primary btn-sm" href="#" target="_blank" rel="noopener noreferrer">Open Google Sign-In</a>
            <button type="button" class="btn btn-sm" data-act="copy-url">Copy URL</button>
          </div>
        </div>
        <div class="field" style="margin-top:12px">
          <label for="gu-callback-input">2. Remote / Docker / SSH host? Paste redirect URL</label>
          <input id="gu-callback-input" type="text" placeholder="http://127.0.0.1:.../oauth2callback?code=...&state=...">
          <div class="field-hint">On a local desktop browser, sign-in finishes automatically. On a remote server where 127.0.0.1 fails to connect after consenting, copy the full <code>http://127.0.0.1:...</code> URL from your browser bar and paste it here.</div>
        </div>
        <button type="button" class="btn btn-primary" style="width:100%" data-act="submit-callback">Complete Sign-In with Redirect URL</button>
      </div>
    </div>

    <div id="gu-pane-import" hidden>
      <div class="field">
        <label for="gu-import-json">Paste Pi <code>auth.json</code> or <code>google-ai-ultra</code> JSON object</label>
        <textarea id="gu-import-json" placeholder='{"type":"oauth","access":"...","refresh":"...","expires":1797400000000,"dpopKey":{"kty":"EC","crv":"P-256","x":"...","y":"...","d":"..."}}'></textarea>
        <div class="field-hint">Preserves the DPoP ECDSA P-256 key pair created by Pi.</div>
      </div>
      <button type="button" class="btn btn-primary" style="width:100%" data-act="submit-import">Import Credential</button>
    </div>
  </div>
</div>

<div id="gu-edit-modal" class="modal-backdrop" hidden>
  <div class="modal" role="dialog" aria-modal="true" style="max-width:440px">
    <h2>Edit Account</h2>
    <input type="hidden" id="gu-edit-id" value="">
    <div class="field">
      <label for="gu-edit-label">Label</label>
      <input id="gu-edit-label" type="text">
    </div>
    <div class="field">
      <label for="gu-edit-note">Note</label>
      <input id="gu-edit-note" type="text">
    </div>
    <div style="display:flex;justify-content:flex-end;gap:8px">
      <button type="button" class="btn" data-act="close-edit">Cancel</button>
      <button type="button" class="btn btn-primary" data-act="save-edit">Save</button>
    </div>
  </div>
</div>

<div id="gu-toast" class="toast" hidden></div>
`

const logoPlaceholderToken = "__GOOGLE_ULTRA_LOGO_DATA_URI__"
