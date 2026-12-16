const $ = selector => document.querySelector(selector);
const params = new URLSearchParams(location.search);
const root = document.documentElement;
const apiBase = location.pathname.split('/v0/resource/')[0] + '/v0/management/plugins/google-ultra-cpa/';
let selectedWindow = '24h';
let memoryKey = '';
let account;
let session = '';
let pollTimer;
let loadID = 0;

function parentSetting(name) {
  try {
    return parent !== window && parent.document.documentElement.getAttribute(name);
  } catch { return ''; }
}

// Management Center stores plain preferences and either v1 or v2 encoded auth.
function preference(name, field) {
  try {
    let raw = localStorage.getItem('cli-proxy-' + name);
    if (!raw) return '';
    const prefix = raw.match(/^enc::v([12])::/);
    if (prefix) {
      const suffix = prefix[1] === '1' ? '|' + navigator.userAgent : '';
      const salt = new TextEncoder().encode('cli-proxy-api-webui::secure-storage|' + location.host + suffix);
      const bytes = Uint8Array.from(atob(raw.slice(prefix[0].length)), (ch, i) => ch.charCodeAt(0) ^ salt[i % salt.length]);
      raw = new TextDecoder().decode(bytes);
    }
    const data = JSON.parse(raw);
    return (data.state || data)[field] || '';
  } catch { return ''; }
}

const language = params.get('lang') || parentSetting('lang') || preference('language', 'language') || navigator.language;
const locale = /^vi/i.test(language) ? 1 : /^zh/i.test(language) ? 2 : 0;
const lang = root.lang = ['en', 'vi', 'zh-CN'][locale];
const t = Object.fromEntries(Object.entries(messages).map(([key, values]) => [key, values[locale]]));
const compact = new Intl.NumberFormat(lang, {notation: 'compact', maximumFractionDigits: 1}).format;
const percent = new Intl.NumberFormat(lang, {style: 'percent', maximumFractionDigits: 1}).format;
const themes = ['light', 'white', 'dark'];
root.dataset.panelTheme = [params.get('theme'), parentSetting('data-theme'), preference('theme', 'theme')]
  .find(value => themes.includes(value)) || (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
window.addEventListener('message', ({origin, source, data}) => {
  if (origin === location.origin && source === parent && data?.type === 'cli-proxy-theme' && themes.includes(data.theme)) {
    root.dataset.panelTheme = data.theme;
  }
});
if (parent !== window) parent.postMessage({type: 'cli-proxy-theme-request'}, location.origin);

async function api(path, payload) {
  const key = memoryKey || preference('auth', 'managementKey').trim();
  const headers = {Authorization: 'Bearer ' + key};
  if (payload) headers['Content-Type'] = 'application/json';
  const response = key && await fetch(apiBase + path, {
    method: payload ? 'POST' : 'GET', headers, body: JSON.stringify(payload), cache: 'no-store', credentials: 'omit',
  });
  if (!key || response.status === 401) {
    memoryKey = '';
    $('#notice').hidden = true;
    $('dialog').close();
    $('#view').hidden = $('#retry').hidden = true;
    $('#gate').hidden = false;
    $('#key-error').hidden = !key;
    $('#key').focus();
    throw new Error('key');
  }
  if (!response.ok) throw new Error(String(response.status));
  return payload ? response.json() : response.text();
}

const action = (name, fields) => api('action', {action: name, ...fields});

async function load(refresh = '') {
  const id = ++loadID;
  const view = $('#view');
  try {
    const html = await api(`usage/view?lang=${lang}&refresh=${encodeURIComponent(refresh)}`);
    if (id !== loadID) return;
    view.innerHTML = html;
    formatDashboard();
    view.hidden = false;
    $('#gate').hidden = $('#retry').hidden = $('#notice').hidden = true;
    return true;
  } catch (err) {
    if (err.message !== 'key' && id === loadID) {
      view.hidden = true;
      $('#retry').hidden = false;
    }
    return false;
  }
}

function message(text) {
  const box = $('dialog').open ? $('#error') : $('#notice');
  box.textContent = text;
  box.hidden = false;
}

function openDialog(kind, row = {}) {
  account = row;
  const sync = $('header').dataset.sync === 'true';
  $('#title').textContent = {login: t.signIn, import: t.import, edit: t.edit}[kind];
  $('#label').value = row.label || '';
  $('#note').value = row.note || '';
  $('#error').hidden = $('#oauth').hidden = true;
  $('[data-act=start]').hidden = false;
  $('#use-pi').hidden = kind === 'edit' || !sync;
  $('#activate').checked = sync && (!row.id || row.active === 'true');
  const disable = $('[data-act=disable]');
  disable.hidden = row.active === 'true' && sync && row.disabled !== 'true';
  disable.textContent = row.disabled === 'true' ? t.enable : t.disable;
  for (const id of ['login', 'import', 'edit']) $('#' + id).hidden = kind !== id;
  $('dialog').showModal();
}

function loginFields() {
  return {
    target_account_id: account.id || '', label: $('#label').value, note: $('#note').value,
    activate_in_pi: $('#activate').checked,
  };
}

function stopLogin() {
  clearTimeout(pollTimer);
  if (session) action('cancel_login', {session_id: session}).catch(() => {});
  session = '';
  $('#credential').value = $('#callback').value = '';
  $('#open').removeAttribute('href');
}

async function loginStatus(result) {
  if (!session || result.session_id !== session) return;
  clearTimeout(pollTimer);
  if (result.status === 'completed') {
    session = '';
    $('dialog').close();
    if (params.has('state')) $('#done').hidden = false;
    return load('all');
  }
  if (['error', 'cancelled'].includes(result.status)) return loginError();
  if (result.auth_url && new URL(result.auth_url).protocol === 'https:') {
    $('#open').href = result.auth_url;
    $('#oauth').hidden = false;
  }
  const id = session;
  pollTimer = setTimeout(async () => {
    try {
      await loginStatus(await action('login_status', {session_id: id}));
    } catch {
      if (session === id) loginError();
    }
  }, 1600);
}

function loginError() {
  stopLogin();
  $('#oauth').hidden = true;
  $('[data-act=start]').hidden = false;
  message(t.loginFailed);
}

async function run(button, act, row) {
  const account_id = row?.id;
  switch (act) {
    case 'refresh': return load(account_id || 'all');
    case 'cancel': return $('dialog').close();
    case 'install':
      button.textContent = t.installing;
      try { await action('install_runtime'); } finally { button.textContent = t.install; }
      break;
    case 'direct': case 'bridge':
      if (button.getAttribute('aria-pressed') === 'true') return;
      await action('set_toggles', {endpoint_bridge: act === 'bridge'});
      break;
    case 'rotate':
      await action('set_toggles', {auto_rotate: button.getAttribute('aria-checked') !== 'true'});
      break;
    case 'activate': await action('activate_pi', {account_id}); break;
    case 'resume': await action('update_meta', {account_id, clear_cooldown: true}); break;
    case 'remove': {
      const active = row.active === 'true';
      if (!confirm((active ? t.removeActive : t.removeConfirm).replace('{name}', () => row.label))) return;
      await action('delete_account', {account_id, remove_active_from_pi: active});
      break;
    }
    case 'save':
      await action('update_meta', {account_id: account.id, label: $('#label').value, note: $('#note').value});
      break;
    case 'disable':
      await action('update_meta', {account_id: account.id, disabled: account.disabled !== 'true'});
      break;
    case 'start': {
      const form = account;
      const result = await action('start_login', {...loginFields(), cpa_state: params.get('state') || ''});
      if (form !== account || !$('dialog').open) {
        await action('cancel_login', {session_id: result.session_id});
        return;
      }
      session = result.session_id;
      button.hidden = true;
      return loginStatus(result);
    }
    case 'copy':
      await navigator.clipboard.writeText($('#open').href);
      return message(t.copied);
    case 'finish':
      return loginStatus(await action('submit_callback', {session_id: session, callback_url: $('#callback').value.trim()}));
    case 'submit':
      await action('import_credential', {...loginFields(), credential_json: $('#credential').value.trim()});
      break;
  }
  $('dialog').close();
  return load();
}

async function init() {
  if (await load() && (params.get('state') || location.pathname.endsWith('/login'))) openDialog('login');
}

document.addEventListener('DOMContentLoaded', () => {
  document.querySelectorAll('[data-msg]').forEach(el => { el.textContent = t[el.dataset.msg]; });
  $('dialog').onclose = stopLogin;
  $('#gate').onsubmit = event => {
    event.preventDefault();
    memoryKey = $('#key').value.trim();
    $('#key').value = '';
    init();
  };
  document.addEventListener('click', async event => {
    const button = event.target.closest('[data-act]');
    if (!button) return;
    const act = button.dataset.act;
    const row = button.closest('article')?.dataset;
    $('#error').hidden = $('#notice').hidden = true;
    if (['login', 'edit', 'import'].includes(act)) {
      openDialog(act, row);
      return;
    }
    button.disabled = true;
    try {
      await run(button, act, row);
    } catch (err) {
      if (err.message !== 'key') {
        message(({submit: t.importFailed, start: t.loginFailed, finish: t.callbackFailed})[act] || t.failed);
      }
    } finally {
      button.disabled = false;
    }
  });
  init();
});
