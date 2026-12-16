package main

import "html/template"

var usagePageTemplate = template.Must(
	template.New("pi-ultra-usage").Funcs(usagePageFuncs(usagePageTextPacks[usageLangEN])).Parse(usageViewHTML),
)

var (
	usageShellScript = "\n(function () {\n  'use strict';\n" + usageShellText + shellCommonScript + "\n" + usageShellLogic + "})();\n"
	usageShell       = newShellPage("Pi Ultra", panelBaseCSS+usageShellCSS, usageShellScript, fillShellSlots(usageShellBody))
)

const usageShellBody = `<main id="ultra-page" class="page">
  <header class="page-head">
    <div class="head-copy">
      <div class="title-row">
        <span class="brand-mark"><img src="{{logo}}" alt="" width="24" height="24"></span>
        <h1 class="page-title" data-t="title">Pi Ultra</h1>
      </div>
      <p class="intro" data-t="intro"></p>
    </div>
    <div id="ultra-actions" class="head-actions" hidden>
      <button type="button" class="pill primary" data-signin="">{{icon:plus}}<span data-t="addAccount">Add account</span></button>
      <button type="button" id="ultra-autorotate" class="pill secondary" aria-pressed="false">{{icon:repeat}}<span id="ultra-autorotate-label" data-t="autoRotateOff">Auto-rotate: Off</span></button>
      <button type="button" class="pill secondary" data-refresh="all"><span class="spinner" aria-hidden="true"></span>{{icon:refresh}}<span data-t="refreshAll">Reload all</span></button>
    </div>
  </header>
  <section id="ultra-gate" class="gate">
    <p id="ultra-state" class="gate-text" role="status" aria-live="polite"></p>
    <noscript><p class="alert">This page requires JavaScript.</p></noscript>
    <form id="ultra-key-form" class="keyform" hidden>
      <label for="ultra-key" data-t="keyLabel">Management key</label>
      <span class="keyrow"><span class="secret"><input id="ultra-key" type="password" autocomplete="off" spellcheck="false"><button type="button" class="reveal" data-reveal="ultra-key" aria-pressed="false">{{icon:eye}}</button></span><button class="pill primary" type="submit" data-t="keySubmit">Continue</button></span>
      <p class="field-hint" data-t="keyHint"></p>
    </form>
  </section>
  <div id="ultra-skeleton" class="skeleton" aria-hidden="true" hidden>
    <div class="sk-cards"><span></span><span></span><span></span><span></span></div>
    <div class="sk-rows"><span></span><span></span><span></span></div>
  </div>
  <p id="ultra-flash" class="alert flash" role="alert" hidden></p>
  <div id="ultra-tools" class="tools" hidden>
    <div class="filters" role="group">
      <button type="button" class="filter" data-filter="all" aria-pressed="true"><span data-t="f_all">All</span><span class="count" data-count="all"></span></button>
      <button type="button" class="filter" data-filter="ready" aria-pressed="false"><span data-t="f_ready">Ready</span><span class="count" data-count="ready"></span></button>
      <button type="button" class="filter" data-filter="attention" aria-pressed="false"><span data-t="f_attention">Needs attention</span><span class="count" data-count="attention"></span></button>
      <button type="button" class="filter" data-filter="disabled" aria-pressed="false"><span data-t="f_disabled">Disabled</span><span class="count" data-count="disabled"></span></button>
    </div>
    <div class="finders">
      <span class="search">{{icon:search}}<input id="ultra-search" type="search" autocomplete="off" spellcheck="false"><button type="button" class="icon-btn clear" id="ultra-clear" hidden>{{icon:x}}</button></span>
      <label class="sort"><span data-t="sortLabel">Sort</span><span class="select"><select id="ultra-sort">
        <option value="default" data-t="s_default">Active first</option>
        <option value="rem_high" data-t="s_rem_high">Remaining %, highest first</option>
        <option value="rem_low" data-t="s_rem_low">Remaining %, lowest first</option>
        <option value="reauth" data-t="s_reauth">7-day re-auth soonest</option>
        <option value="tokens" data-t="s_tokens">Month tokens, highest first</option>
        <option value="name" data-t="s_name">Name</option>
      </select>{{icon:chevron}}</span></label>
    </div>
    <p class="shown"><span id="ultra-shown" role="status"></span> <button type="button" class="link" id="ultra-reset-filters" hidden data-t="clearFilters">Clear filters</button></p>
  </div>
  <div id="ultra-usage" aria-busy="false"></div>
</main>

<div id="ultra-login-modal" class="overlay" hidden>
  <section class="dialog" role="dialog" aria-modal="true" aria-labelledby="ultra-login-title">
    <header class="head">
      <span class="glyph"><img src="{{logo}}" alt="" width="22" height="22"></span>
      <span class="head-text"><h2 id="ultra-login-title" class="dialog-title" data-t="addTitle">Sign in to Google AI Ultra (Pi)</h2><span class="caption">pi auth login google-ai-ultra --no-browser</span></span>
      <button type="button" class="icon-btn close" id="ultra-login-close">{{icon:x}}</button>
    </header>
    <div class="body">
      <form id="ultra-start-form" class="stack">
        <p class="hint" data-t="loginIntro"></p>
        <div class="field">
          <label for="ultra-f-label" data-t="labelField">Account label</label>
          <input id="ultra-f-label" type="text" maxlength="120" autocomplete="off" spellcheck="false">
          <p class="field-hint" data-t="labelHint"></p>
        </div>
        <div class="field">
          <label for="ultra-f-note" data-t="noteField">Note (optional)</label>
          <input id="ultra-f-note" type="text" maxlength="280" autocomplete="off">
        </div>
        <label class="check-row"><input id="ultra-f-activate" type="checkbox" checked><span data-t="activateAfterLogin">Make active in Pi immediately after sign-in</span></label>
        <p id="ultra-login-error" class="alert" role="alert" hidden></p>
        <button id="ultra-start-btn" class="pill primary wide" type="submit"><span class="spinner" aria-hidden="true"></span><span data-t="startSignIn">Start Pi Google sign-in</span></button>
      </form>

      <div id="ultra-auth-step" class="stack" hidden>
        <ol class="steps">
          <li class="step"><span class="step-index" aria-hidden="true"></span><div class="step-body">
            <p class="step-title" data-t="step1Title">Approve Pi in your browser with Google</p>
            <p class="step-hint" data-t="step1Hint"></p>
            <div class="url-field"><span id="ultra-auth-url" class="url-text"></span><button type="button" class="icon-btn" id="ultra-copy-link">{{icon:copy}}</button></div>
            <div class="btn-row">
              <a id="ultra-open-google" class="pill primary" target="_blank" rel="noopener noreferrer"><span data-t="openGoogle">Open Google sign-in</span>{{icon:external}}</a>
              <button type="button" class="pill secondary" id="ultra-copy-btn">{{icon:copy}}<span data-t="copyLink">Copy link</span></button>
            </div>
            <p id="ultra-copy-status" class="copy-status" role="status"></p>
            <div class="notice-box">{{icon:info}}<div><span id="ultra-terms-text"></span> <a id="ultra-terms-link" href="https://ai.google.dev/gemini-api/terms#unpaid-services" target="_blank" rel="noopener noreferrer" data-t="unpaidTermsLink">Unpaid Services terms</a></div></div>
          </div></li>
          <li class="step"><span class="step-index" aria-hidden="true"></span><div class="step-body">
            <p class="step-title" data-t="step2Title">Paste the loopback callback URL (if signing in from another device)</p>
            <p class="step-hint" data-t="step2Hint"></p>
            <form id="ultra-callback-form" class="stack-tight">
              <label for="ultra-callback-input" class="sr" data-t="callbackLabel">Loopback callback URL</label>
              <input id="ultra-callback-input" type="text" autocomplete="off" spellcheck="false" placeholder="http://127.0.0.1:.../oauth2callback?code=...&amp;state=...">
              <p id="ultra-callback-error" class="alert" role="alert" hidden></p>
              <button id="ultra-callback-btn" class="pill primary wide" type="submit"><span class="spinner" aria-hidden="true"></span><span data-t="submitCallback">Complete sign-in</span></button>
            </form>
          </div></li>
        </ol>
      </div>

      <div id="ultra-done-step" class="stack" hidden>
        <div class="done">
          <span class="done-icon">{{icon:check}}</span>
          <div><p id="ultra-done-title" class="done-title" data-t="connectedTitle"></p><p id="ultra-done-detail" class="step-hint"></p></div>
        </div>
        <button type="button" id="ultra-done-btn" class="pill primary wide" data-t="finish">Done</button>
      </div>
    </div>
    <footer class="bar"><p class="status" role="status" aria-live="polite"><span id="ultra-tone" class="tone" data-tone="idle"></span><span id="ultra-status"></span></p></footer>
  </section>
</div>

<div id="ultra-edit-modal" class="overlay" hidden>
  <section class="dialog" role="dialog" aria-modal="true" aria-labelledby="ultra-edit-title">
    <header class="head">
      <span class="glyph"><img src="{{logo}}" alt="" width="22" height="22"></span>
      <span class="head-text"><h2 id="ultra-edit-title" class="dialog-title" data-t="editTitle">Edit Pi Ultra profile</h2><span id="ultra-edit-sub" class="caption"></span></span>
      <button type="button" class="icon-btn close" id="ultra-edit-close">{{icon:x}}</button>
    </header>
    <div class="body">
      <form id="ultra-edit-form" class="stack">
        <div class="field">
          <label for="ultra-e-label" data-t="labelField">Account label</label>
          <input id="ultra-e-label" type="text" maxlength="120" required autocomplete="off" spellcheck="false">
        </div>
        <div class="field">
          <label for="ultra-e-note" data-t="noteField">Note (optional)</label>
          <input id="ultra-e-note" type="text" maxlength="280" autocomplete="off">
        </div>
        <label id="ultra-e-disable-wrap" class="check-row"><input id="ultra-e-disabled" type="checkbox"><span data-t="disableAccount">Disable this standby profile (exclude from rotation)</span></label>
        <label id="ultra-e-clearcool-wrap" class="check-row" hidden><input id="ultra-e-clearcool" type="checkbox"><span data-t="clearCooldown">Clear active cooldown timer</span></label>
        <p id="ultra-edit-error" class="alert" role="alert" hidden></p>
        <div class="btn-row">
          <button id="ultra-edit-save" class="pill primary" type="submit"><span class="spinner" aria-hidden="true"></span><span data-t="saveChanges">Save changes</span></button>
          <button id="ultra-edit-delete" class="pill danger" type="button" data-t="deleteProfile">Delete profile</button>
        </div>
        <label id="ultra-e-remove-active-wrap" class="check-row" hidden><input id="ultra-e-remove-active" type="checkbox"><span data-t="confirmDeleteActive">Also sign out and remove this active account from Pi's auth.json</span></label>
      </form>
    </div>
  </section>
</div>
`

const usageShellCSS = `.page{width:min(1560px,100%);margin:0 auto;padding:22px 24px 36px}
.page-head{display:flex;flex-wrap:wrap;align-items:flex-start;justify-content:space-between;gap:14px 20px;padding-right:clamp(150px,17vw,208px)}
.head-copy{min-width:0;max-width:70ch}
.title-row{display:flex;align-items:center;gap:10px}
.brand-mark{display:inline-flex;align-items:center;justify-content:center;width:32px;height:32px;border:1px solid var(--border-color);border-radius:9px;background:var(--bg-primary);flex-shrink:0}
.brand-mark img{display:block;width:22px;height:22px;border-radius:5px}
.page-title{margin:0;font-size:22px;font-weight:650;line-height:1.25;letter-spacing:-.02em}
.intro{margin:5px 0 0;color:var(--text-secondary);font-size:13px;line-height:1.55}
.head-actions{display:flex;flex-wrap:wrap;gap:8px}
.head-actions .busy .i{display:none}

.compliance-strip{display:flex;flex-wrap:wrap;align-items:center;gap:8px 12px;margin:14px 0 0}
.chip{
  display:inline-flex;align-items:center;gap:6px;padding:4px 10px;
  border:1px solid var(--border-color);border-radius:999px;background:var(--bg-primary);
  color:var(--text-secondary);font-size:12px;font-weight:500;font-variant-numeric:tabular-nums;
}
.chip.ok{border-color:color-mix(in srgb,var(--viz-success) 35%,transparent);color:var(--success-text);background:color-mix(in srgb,var(--viz-success) 8%,transparent)}
.chip b{color:var(--text-primary);font-weight:600}

.gate{margin:18px 0 0}
.gate-text{margin:0;color:var(--text-secondary);font-size:13px}
.gate-text:empty{display:none}
.keyform{
  display:grid;gap:8px;max-width:540px;margin:12px 0 0;padding:18px;
  border:1px solid var(--border-color);border-radius:14px;background:var(--bg-primary);box-shadow:var(--shadow);
}
.keyform label{font-size:13px;font-weight:600}
.keyrow{display:flex;flex-wrap:wrap;gap:8px}
.keyrow .secret{flex:1 1 220px;min-width:0}
.secret{position:relative;display:block}
.secret input{padding-right:44px}
.reveal{
  position:absolute;top:50%;right:4px;transform:translateY(-50%);
  display:flex;align-items:center;justify-content:center;width:36px;height:36px;padding:0;
  border:0;border-radius:8px;background:transparent;color:var(--text-tertiary);cursor:pointer;
}
.reveal[aria-pressed="true"]{color:var(--text-primary)}
.reveal:focus-visible,.icon-btn:focus-visible{outline:2px solid var(--primary-color);outline-offset:1px}
.icon-btn{
  display:flex;align-items:center;justify-content:center;flex-shrink:0;width:30px;height:30px;padding:0;
  border:1px solid transparent;border-radius:8px;background:transparent;color:var(--text-secondary);cursor:pointer;
}
.flash{margin:16px 0 0}
.skeleton{margin:18px 0 0}
.sk-cards{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,240px),1fr));gap:12px}
.sk-cards span,.sk-rows span{display:block;border-radius:14px;background:var(--bg-tertiary);animation:pulse 1.6s ease-in-out infinite}
.sk-cards span{height:118px}
.sk-rows{display:grid;gap:8px;margin:56px 0 0}
.sk-rows span{height:54px;border-radius:10px}

.totals{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,250px),1fr));gap:12px;margin:14px 0 0}
.total{
  display:flex;flex-direction:column;gap:7px;min-width:0;margin:0;padding:14px 16px;
  border:1px solid var(--border-color);border-radius:14px;background:var(--bg-primary);box-shadow:var(--shadow);
}
.total dt{display:flex;align-items:center;justify-content:space-between;gap:8px;margin:0;color:var(--text-secondary);font-size:12px;font-weight:500}
.total dd{margin:0;min-width:0}
.figure{color:var(--text-secondary);font-size:12.5px;font-variant-numeric:tabular-nums;overflow-wrap:anywhere}
.big{color:var(--text-primary);font-size:22px;font-weight:650;line-height:1.2;letter-spacing:-.02em}
.total .track{display:block;max-width:none;height:6px}
.extras{display:flex;flex-wrap:wrap;gap:3px 11px;color:var(--text-secondary);font-size:12px;font-variant-numeric:tabular-nums}
.extras b{color:var(--text-primary);font-weight:600}
.extras .attention b,.attention-text{color:var(--failure-text)}
.badge{
  display:inline-flex;align-items:center;gap:4px;padding:1px 8px;border:1px solid var(--border-color);border-radius:999px;
  background:var(--bg-secondary);color:var(--text-primary);font-size:11.5px;font-weight:600;font-variant-numeric:tabular-nums;white-space:nowrap;
}
.badge.active-pi{border-color:color-mix(in srgb,var(--viz-success) 42%,transparent);background:color-mix(in srgb,var(--viz-success) 11%,transparent);color:var(--success-text)}
.badge.high{border-color:color-mix(in srgb,var(--amber) 42%,transparent);background:color-mix(in srgb,var(--amber) 11%,transparent);color:var(--amber-text)}
.badge.full{border-color:color-mix(in srgb,var(--viz-failure) 42%,transparent);background:color-mix(in srgb,var(--viz-failure) 11%,transparent);color:var(--failure-text)}

.tools{display:flex;flex-wrap:wrap;align-items:center;justify-content:space-between;gap:10px 16px;margin:18px 0 0}
.filters{display:inline-flex;flex-wrap:wrap;gap:2px;max-width:100%;padding:3px;border:1px solid var(--border-color);border-radius:12px;background:var(--bg-primary)}
.filter{
  display:inline-flex;align-items:center;gap:7px;height:30px;padding:0 10px;border:0;border-radius:9px;
  background:transparent;color:var(--text-secondary);font:inherit;font-size:13px;font-weight:500;white-space:nowrap;cursor:pointer;
}
.filter[aria-pressed="true"]{background:var(--bg-secondary);color:var(--text-primary);font-weight:600;box-shadow:var(--shadow)}
.filter:focus-visible,.link:focus-visible{outline:2px solid var(--primary-color);outline-offset:1px}
.count{min-width:20px;padding:0 6px;border-radius:999px;background:var(--bg-tertiary);font-size:11px;font-weight:600;text-align:center;font-variant-numeric:tabular-nums}
.finders{display:flex;flex-wrap:wrap;justify-content:flex-end;gap:8px;flex:1 1 380px}
.search{position:relative;display:flex;align-items:center;flex:0 1 320px;min-width:200px}
.search>.i{position:absolute;left:11px;color:var(--text-tertiary);pointer-events:none}
.search input{min-height:36px;padding:0 38px 0 34px;border-radius:10px;font-size:13px}
.search input::-webkit-search-cancel-button{-webkit-appearance:none;appearance:none}
.search .clear{position:absolute;right:3px}
.sort{display:flex;align-items:center;gap:8px;color:var(--text-secondary);font-size:13px;white-space:nowrap}
.select{position:relative;display:flex;align-items:center}
.select select{min-height:36px;padding:0 34px 0 12px;border-radius:10px;font-size:13px;-webkit-appearance:none;appearance:none;cursor:pointer}
.select .i{position:absolute;right:11px;color:var(--text-secondary);pointer-events:none}
.shown{flex:1 1 100%;margin:0;color:var(--text-secondary);font-size:12px}
.link{padding:0;border:0;background:none;color:var(--text-primary);font:inherit;font-weight:600;text-decoration:underline;text-underline-offset:2px;cursor:pointer}

.table-wrap{margin:8px 0 0;overflow-x:auto;border:1px solid var(--border-color);border-radius:14px;background:var(--bg-primary);box-shadow:var(--shadow)}
table.main-table{width:100%;border-collapse:separate;border-spacing:0;font-size:13px;font-variant-numeric:tabular-nums}
table.main-table th,table.main-table td{padding:11px 12px;text-align:left;vertical-align:middle}
table.main-table th:first-child,table.main-table td:first-child{padding-left:16px}
table.main-table th:last-child,table.main-table td:last-child{padding-right:16px}
table.main-table thead th{background:var(--bg-tertiary);color:var(--text-secondary);font-size:12px;font-weight:500;line-height:1.35;white-space:nowrap}
th.num,td.num{text-align:right}
tbody.account>tr.row>td{border-top:1px solid var(--border-color)}
tr.row{cursor:pointer}
tbody.account:hover>tr.row>td,
tbody.account:focus-within>tr.row>td,
tr.row[aria-expanded="true"]>td{background:color-mix(in srgb,var(--bg-tertiary) 58%,transparent)}
tr.row:focus-visible{outline:2px solid var(--primary-color);outline-offset:-2px}

.name{display:flex;align-items:flex-start;gap:8px;min-width:0}
.name .chev{margin-top:2px}
.name .dot{margin-top:7px}
.who{display:flex;flex-direction:column;gap:2px;min-width:0}
.label-row{display:flex;flex-wrap:wrap;align-items:center;gap:6px}
.label{font-weight:600;overflow-wrap:break-word}
.note{color:var(--text-secondary);font-size:12px;overflow-wrap:anywhere}
.mono-sub{font-family:var(--font-mono);color:var(--text-secondary);font-size:11.5px}
.actions{display:flex;flex-wrap:wrap;gap:6px;margin:8px 0 0 30px}
.chev{flex:none;width:14px;color:var(--text-tertiary);font-size:12px;line-height:20px;text-align:center;transition:transform .15s var(--ease)}
tr.row[aria-expanded="true"] .chev{transform:rotate(90deg);color:var(--text-primary)}
td.account{min-width:230px}
.dot{flex:none;width:8px;height:8px;border-radius:50%;background:var(--viz-success);box-shadow:0 0 0 3px color-mix(in srgb,var(--viz-success) 18%,transparent)}
.dot.warn{background:var(--amber);box-shadow:0 0 0 3px color-mix(in srgb,var(--amber) 20%,transparent)}
.dot.error{background:var(--viz-failure);box-shadow:0 0 0 3px color-mix(in srgb,var(--viz-failure) 18%,transparent)}
.dot.muted{background:var(--text-tertiary);box-shadow:none}
.act{
  display:inline-flex;align-items:center;min-height:28px;padding:0 11px;border:1px solid var(--border-primary);border-radius:999px;
  background:var(--bg-secondary);color:var(--text-primary);font:inherit;font-size:12px;font-weight:600;line-height:1;white-space:nowrap;cursor:pointer;
}
.act:focus-visible{outline:2px solid var(--primary-color);outline-offset:2px}
.act:disabled{cursor:progress;opacity:.6}
.act.use-pi{border-color:var(--text-primary);background:var(--text-primary);color:var(--bg-secondary)}
.act.attention{border-color:color-mix(in srgb,var(--viz-failure) 40%,transparent);background:color-mix(in srgb,var(--viz-failure) 9%,transparent);color:var(--failure-text)}

.allowance-cell{display:flex;flex-direction:column;gap:4px;min-width:155px}
.gauge{display:flex;align-items:center;gap:9px}
.track{flex:1 1 auto;min-width:56px;max-width:96px;height:6px;border-radius:999px;background:var(--bg-tertiary);overflow:hidden}
.fill{display:block;height:100%;border-radius:inherit;background:var(--viz-success)}
.fill.high{background:var(--amber)}
.fill.full{background:var(--viz-failure)}
.pct.high{color:var(--amber-text)}
.pct.full{color:var(--failure-text)}
.model-pills{display:flex;flex-wrap:wrap;gap:4px}
.mpill{font-family:var(--font-mono);font-size:11px;color:var(--text-secondary);padding:1px 6px;border-radius:6px;background:var(--bg-secondary);border:1px solid var(--border-color);white-space:nowrap}

.strong{font-weight:600}
.nowrap,time[data-short]{white-space:nowrap}
.sub-num{color:var(--text-secondary);font-size:12px}
.none{color:var(--text-tertiary)}
.countdown{color:var(--text-secondary);font-size:12px;white-space:nowrap}
.countdown::before{content:"·";margin:0 5px;color:var(--text-tertiary)}
.countdown.soon{color:var(--amber-text);font-weight:600}
.countdown.expired{color:var(--failure-text);font-weight:600}
.err-pill{
  display:inline-flex;align-items:center;padding:1px 7px;border-radius:999px;
  border:1px solid color-mix(in srgb,var(--viz-failure) 40%,transparent);
  background:color-mix(in srgb,var(--viz-failure) 9%,transparent);color:var(--failure-text);
  font-size:11.5px;font-weight:600;white-space:nowrap;
}
tfoot td{border-top:1px solid var(--border-primary);background:var(--bg-tertiary);font-weight:600}
tfoot .sub{color:var(--text-secondary);font-size:12px;font-weight:400;margin-left:6px}

tr.meta>td{padding:0 16px 18px 44px;background:color-mix(in srgb,var(--bg-tertiary) 36%,transparent);border-top:0}
tr.meta[hidden]{display:none}
.meta-body{display:grid;gap:14px;padding:14px 0 0;border-top:1px dashed var(--border-primary)}
.meta-grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(min(100%,360px),1fr));gap:14px}
.sub-card{padding:12px 14px;border:1px solid var(--border-color);border-radius:10px;background:var(--bg-secondary);min-width:0}
.mini-scroll{overflow-x:auto}
.sub-title{margin:0 0 8px;font-size:12.5px;font-weight:600;color:var(--text-secondary)}
table.mini-table{width:100%;border-collapse:collapse;font-size:12px;font-variant-numeric:tabular-nums}
table.mini-table th,table.mini-table td{padding:5px 7px;border-bottom:1px solid var(--border-color);text-align:right}
table.mini-table th:first-child,table.mini-table td:first-child{text-align:left;padding-left:0}
table.mini-table th:last-child,table.mini-table td:last-child{padding-right:0}
table.mini-table tr:last-child td{border-bottom:0}
table.mini-table th{color:var(--text-secondary);font-weight:500}
.facts{display:grid;grid-template-columns:repeat(auto-fill,minmax(min(100%,210px),1fr));gap:10px 20px;margin:0}
.fact{display:flex;flex-direction:column;gap:2px;margin:0;min-width:0;font-size:12px;line-height:1.45}
.fact dt{color:var(--text-secondary)}
.fact dd{margin:0;min-width:0;color:var(--text-primary);font-weight:500;overflow-wrap:anywhere}
.empty{
  display:flex;flex-direction:column;align-items:center;gap:12px;margin:18px 0 0;padding:44px 20px;
  border:1px dashed var(--border-primary);border-radius:14px;background:var(--bg-primary);color:var(--text-secondary);text-align:center;
}
.empty p{margin:0;max-width:48ch}

/* Modals */
.overlay{
  position:fixed;inset:0;z-index:50;display:flex;padding:24px 16px;overflow-y:auto;overscroll-behavior:contain;
  background:color-mix(in srgb,#000 44%,transparent);
}
.dialog{
  width:min(560px,100%);margin:auto;overflow:hidden;
  border:1px solid var(--border-color);border-radius:18px;background:var(--bg-primary);box-shadow:var(--shadow-lg);
  animation:dialog-in 240ms var(--ease) both;
}
@keyframes dialog-in{from{opacity:0;transform:translate3d(0,8px,0) scale(.98)}}
.head{display:flex;align-items:center;gap:12px;min-width:0;padding:20px 22px 6px}
.head .close{margin-left:auto;align-self:flex-start}
.glyph{
  display:flex;align-items:center;justify-content:center;flex-shrink:0;width:42px;height:42px;
  border:1px solid var(--border-color);border-radius:12px;background:var(--bg-secondary);
}
.glyph img{display:block;width:22px;height:22px;border-radius:5px}
.head-text{display:flex;flex-direction:column;gap:2px;min-width:0}
.dialog-title{margin:0;font-size:17px;font-weight:650;line-height:1.25;letter-spacing:-.015em}
.caption{font-family:var(--font-mono);font-size:11.5px;color:var(--text-secondary);overflow-wrap:anywhere}
.body{display:flex;flex-direction:column;gap:16px;padding:14px 22px 22px}
.hint{margin:0;font-size:13px;line-height:1.6;color:var(--text-secondary)}
.stack{display:flex;flex-direction:column;gap:14px;margin:0}
.stack-tight{display:flex;flex-direction:column;gap:9px;margin:0}
.field{display:grid;gap:5px;min-width:0}
.field label{font-size:13px;font-weight:600;color:var(--text-primary)}
.field-hint{margin:0;font-size:12px;line-height:1.55;color:var(--text-secondary)}
.steps{counter-reset:step;display:flex;flex-direction:column;margin:0;padding:0;list-style:none}
.step{position:relative;counter-increment:step;display:grid;grid-template-columns:22px minmax(0,1fr);gap:13px;padding-bottom:20px}
.step:last-child{padding-bottom:0}
.step:not(:last-child)::before{content:'';position:absolute;left:10.5px;top:27px;bottom:5px;width:1px;background:var(--border-color)}
.step-index{
  display:flex;align-items:center;justify-content:center;width:22px;height:22px;border:1px solid var(--border-primary);
  border-radius:50%;background:var(--bg-primary);font-family:var(--font-mono);font-size:11px;font-weight:600;color:var(--text-secondary);
}
.step-index::before{content:counter(step)}
.step-body{display:flex;flex-direction:column;gap:9px;min-width:0}
.step-title{margin:0;font-size:13.5px;font-weight:600;line-height:1.4}
.step-hint{margin:0;font-size:12px;line-height:1.55;color:var(--text-secondary);overflow-wrap:anywhere}
.url-field{
  display:flex;align-items:center;gap:6px;min-width:0;min-height:38px;padding:0 4px 0 11px;
  border:1px solid var(--border-color);border-radius:10px;background:var(--bg-secondary);
}
.url-text{flex:1;min-width:0;overflow:hidden;font-family:var(--font-mono);font-size:12px;color:var(--text-secondary);text-overflow:ellipsis;white-space:nowrap}
.btn-row{display:flex;flex-wrap:wrap;gap:8px}
.copy-status{margin:0;font-size:12px;color:var(--success-text)}
.copy-status.bad{color:var(--failure-text)}
.copy-status:empty{display:none}
.done{display:flex;gap:12px;align-items:flex-start;padding:14px;border:1px solid color-mix(in srgb,var(--viz-success) 32%,transparent);border-radius:12px;background:color-mix(in srgb,var(--viz-success) 8%,transparent)}
.done-icon{display:flex;color:var(--viz-success)}
.done-icon .i{width:20px;height:20px}
.done-title{margin:0 0 4px;font-weight:600}
.bar{
  display:flex;align-items:center;min-height:48px;padding:8px 22px;border-top:1px solid var(--border-color);
  background:color-mix(in srgb,var(--bg-secondary) 60%,var(--bg-primary));
}
.status{display:flex;align-items:center;gap:9px;min-width:0;margin:0;font-family:var(--font-mono);font-size:12px;font-weight:500}
.tone{flex-shrink:0;width:7px;height:7px;border-radius:50%;background:var(--text-tertiary)}
.tone[data-tone="wait"]{background:var(--text-primary);animation:pulse 1.6s ease-in-out infinite}
.tone[data-tone="ok"]{background:var(--viz-success)}
.tone[data-tone="bad"]{background:var(--viz-failure)}
@keyframes pulse{50%{opacity:.35}}

@media (hover:hover) and (pointer:fine){
  .act:hover:not(:disabled){border-color:var(--border-hover);background:var(--bg-tertiary)}
  .act.use-pi:hover:not(:disabled){background:color-mix(in srgb,var(--text-primary) 85%,var(--bg-secondary))}
  .act.attention:hover:not(:disabled){border-color:var(--viz-failure);background:color-mix(in srgb,var(--viz-failure) 14%,transparent)}
  .icon-btn:hover{border-color:var(--border-hover);background:var(--bg-tertiary)}
  .filter:hover{color:var(--text-primary)}
}
@media (pointer:coarse){
  .act{min-height:40px}
  .filter{height:40px}
  .search input,.select select{min-height:44px}
  .icon-btn,.reveal{width:40px;height:40px}
}
@media (prefers-reduced-motion:reduce){
  .sk-cards span,.sk-rows span,.dialog,.tone{animation:none}
  .chev{transition:none}
}
@media (max-width:1120px){
  table.main-table th,table.main-table td{padding:10px 8px}
  td.account{min-width:185px}
  .countdown{display:block}
  .countdown::before{content:none}
}
@media (max-width:760px){
  .page{padding:16px 14px 28px}
  .page-head{padding-right:clamp(150px,44vw,196px)}
  .finders{flex-basis:100%;justify-content:stretch}
  .search{flex:1 1 200px}
}
@media (max-width:640px){
  .page-head{padding-right:0}
  .head-copy{padding-right:clamp(146px,42vw,192px)}
  .head-actions{width:100%}
  .head-actions .pill{flex:1 1 auto}
  table.main-table>thead{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0 0 0 0);white-space:nowrap}
  table.main-table,table.main-table>tbody.account,table.main-table>tfoot,table.main-table>tbody.account>tr,table.main-table>tfoot>tr,table.main-table>tbody.account>tr>td,table.main-table>tfoot>tr>td{display:block;width:auto}
  table.main-table>tbody.account,table.main-table>tfoot>tr{padding:10px 14px 12px}
  table.main-table>tbody.account>tr.row>td,table.main-table>tfoot>tr>td{border-top:0;background:transparent}
  table.main-table>tbody.account+tbody.account{border-top:1px solid var(--border-color)}
  table.main-table>tfoot>tr{border-top:1px solid var(--border-primary);background:var(--bg-tertiary)}
  table.main-table>tbody.account>tr.row>td,table.main-table>tfoot>tr>td{padding:4px 0}
  table.main-table>tbody.account>tr.row>td[data-label],table.main-table>tfoot>tr>td[data-label]{display:flex;flex-wrap:wrap;align-items:baseline;justify-content:flex-end;gap:2px 12px}
  table.main-table>tbody.account>tr.row>td[data-label]::before,table.main-table>tfoot>tr>td[data-label]::before{content:attr(data-label);flex:none;margin-right:auto;color:var(--text-secondary);font-weight:400}
  table.main-table>tfoot>tr>td:first-child::before,table.main-table>tbody.account>tr.row>td.account[data-label]::before{content:none}
  table.main-table>tfoot>tr>td:first-child{justify-content:flex-start}
  table.main-table>tbody.account>tr.row>td.account[data-label]{display:block;min-width:0}
  .actions{margin:8px 0 4px 30px}
  table.main-table>tbody.account>tr.meta>td{padding:8px 0 4px}
}
`

const usageShellText = `  var TEXT = {
    en: {
      title: 'Pi Ultra',
      intro: 'Multi-account control plane and usage observatory for Pi’s official Google AI Ultra sign-in. Model calls run directly from Pi.',
      loading: 'Loading Pi Ultra accounts and telemetry…',
      keyPrompt: 'Enter the CLIProxyAPI management key to manage Pi Google AI Ultra accounts.',
      loadFailed: 'Pi Ultra could not be loaded: {message}',
      actionFailed: 'Action failed: {message}',
      addAccount: 'Add account',
      refreshAll: 'Reload all',
      autoRotateOn: 'Auto-rotate: On',
      autoRotateOff: 'Auto-rotate: Off',
      f_all: 'All',
      f_ready: 'Ready',
      f_attention: 'Needs attention',
      f_disabled: 'Disabled',
      filters: 'Filter accounts',
      search: 'Search accounts',
      searchHint: 'Label, note, email or DPoP ID',
      clearSearch: 'Clear search',
      sortLabel: 'Sort',
      s_default: 'Active first',
      s_rem_high: 'Remaining %, highest first',
      s_rem_low: 'Remaining %, lowest first',
      s_reauth: '7-day re-auth soonest',
      s_tokens: 'Month tokens, highest first',
      s_name: 'Name',
      shown: 'Showing {n} of {total} accounts',
      noMatch: 'No account matches the current filter.',
      clearFilters: 'Clear filters',
      addTitle: 'Sign in to Google AI Ultra (Pi)',
      reloginTitle: 'Re-authenticate Google AI Ultra',
      loginIntro: 'Starts Pi’s installed CLI (pi auth login google-ai-ultra --no-browser) so DPoP ECDSA P-256 keys stay bound to this host.',
      labelField: 'Account label',
      labelHint: 'Shown in this dashboard to identify each Google AI Ultra subscription.',
      labelPlaceholder: 'e.g. Personal Ultra, Studio Ultra 2',
      noteField: 'Note (optional)',
      notePlaceholder: 'e.g. Renews on the 1st, backup pool',
      activateAfterLogin: 'Make active in Pi immediately after sign-in',
      startSignIn: 'Start Pi Google sign-in',
      step1Title: 'Approve Pi in your browser with Google',
      step1Hint: 'Open the official Google OAuth link below and allow access with the account that holds your Google AI Ultra plan.',
      openGoogle: 'Open Google sign-in',
      copyLink: 'Copy link',
      copied: 'Copied to clipboard.',
      copyFailed: 'Copy failed; select the URL text directly.',
      unpaidTermsNotice: 'Requests on the Google AI Ultra plan follow Google’s Unpaid Services terms: Google may log and review prompts and responses.',
      unpaidTermsLink: 'Unpaid Services terms',
      step2Title: 'Paste the loopback callback URL (if signing in from another device)',
      step2Hint: 'If your browser runs on this host, sign-in completes on its own. If your browser is on another machine and lands on a 127.0.0.1 error page, copy its full address bar URL and paste it here:',
      callbackLabel: 'Loopback callback URL',
      submitCallback: 'Complete sign-in',
      connectedTitle: 'Google AI Ultra account saved.',
      connectedActive: '{label} is now active in Pi’s auth.json (valid for 7 days).',
      connectedStandby: '{label} is stored on standby and ready for one-click activation.',
      finish: 'Done',
      close: 'Close',
      stIdle: 'Ready to start Pi sign-in',
      stStarting: 'Starting pi auth login…',
      stWaiting: 'Waiting for Google approval or pasted callback URL…',
      stExchanging: 'Exchanging authorization code inside Pi…',
      stDone: 'Sign-in completed',
      stFailed: 'Sign-in failed',
      editTitle: 'Edit Pi Ultra profile',
      disableAccount: 'Disable this standby profile (exclude from auto-rotation)',
      clearCooldown: 'Clear active cooldown timer',
      saveChanges: 'Save changes',
      deleteProfile: 'Delete profile',
      confirmDeleteActive: 'Also sign out and remove this active account from Pi’s auth.json',
      needDeleteConfirm: 'Tick the confirmation box below to remove the currently active account from Pi’s auth.json.'
    },
    vi: {
      title: 'Pi Ultra',
      intro: 'Bảng điều khiển đa tài khoản và quan sát hạn mức cho đăng nhập Google AI Ultra chính thức của Pi. Mọi lượt gọi model chạy thẳng từ Pi.',
      loading: 'Đang tải danh sách tài khoản Pi Ultra và telemetry…',
      keyPrompt: 'Nhập management key của CLIProxyAPI để quản lý tài khoản Google AI Ultra của Pi.',
      loadFailed: 'Không tải được Pi Ultra: {message}',
      actionFailed: 'Thao tác thất bại: {message}',
      addAccount: 'Thêm tài khoản',
      refreshAll: 'Tải lại tất cả',
      autoRotateOn: 'Tự đảo tài khoản: Bật',
      autoRotateOff: 'Tự đảo tài khoản: Tắt',
      f_all: 'Tất cả',
      f_ready: 'Sẵn sàng',
      f_attention: 'Cần chú ý',
      f_disabled: 'Đã tắt',
      filters: 'Lọc tài khoản',
      search: 'Tìm tài khoản',
      searchHint: 'Tên nhãn, ghi chú, email hoặc mã DPoP',
      clearSearch: 'Xoá ô tìm',
      sortLabel: 'Sắp xếp',
      s_default: 'Đang dùng lên đầu',
      s_rem_high: 'Còn lại %, cao nhất trước',
      s_rem_low: 'Còn lại %, thấp nhất trước',
      s_reauth: 'Sắp hết hạn 7 ngày nhất',
      s_tokens: 'Token tháng, nhiều nhất trước',
      s_name: 'Tên nhãn',
      shown: 'Đang hiện {n} trên {total} tài khoản',
      noMatch: 'Không có tài khoản nào khớp bộ lọc.',
      clearFilters: 'Bỏ lọc',
      addTitle: 'Đăng nhập Google AI Ultra (Pi)',
      reloginTitle: 'Đăng nhập lại Google AI Ultra',
      loginIntro: 'Khởi chạy trực tiếp CLI của Pi (pi auth login google-ai-ultra --no-browser) để khoá DPoP ECDSA P-256 luôn gắn chặt trên máy này.',
      labelField: 'Tên nhãn tài khoản',
      labelHint: 'Hiển thị trên bảng điều khiển để phân biệt từng gói Google AI Ultra.',
      labelPlaceholder: 'VD: Ultra chính, Studio Ultra 2',
      noteField: 'Ghi chú (tuỳ chọn)',
      notePlaceholder: 'VD: Reset đầu tháng, tài khoản dự phòng',
      activateAfterLogin: 'Kích hoạt dùng ngay cho Pi sau khi đăng nhập xong',
      startSignIn: 'Bắt đầu đăng nhập Google qua Pi',
      step1Title: 'Chấp thuận quyền cho Pi trên trình duyệt Google',
      step1Hint: 'Mở liên kết Google OAuth chính thức bên dưới và cấp quyền bằng tài khoản có gói Google AI Ultra.',
      openGoogle: 'Mở trang đăng nhập Google',
      copyLink: 'Sao chép liên kết',
      copied: 'Đã sao chép.',
      copyFailed: 'Không chép tự động được; hãy bôi đen URL để chép.',
      unpaidTermsNotice: 'Các lượt gọi trên gói Google AI Ultra tuân theo Điều khoản Dịch vụ Không trả phí của Google: Google có thể ghi nhật ký và xem xét nội dung hỏi đáp.',
      unpaidTermsLink: 'Điều khoản Dịch vụ Không trả phí',
      step2Title: 'Dán URL callback loopback (nếu mở trình duyệt trên máy khác)',
      step2Hint: 'Nếu trình duyệt chạy ngay trên máy này, phiên sẽ tự hoàn tất. Nếu mở trên máy/điện thoại khác và trình duyệt báo không kết nối được 127.0.0.1, hãy chép toàn bộ URL trên thanh địa chỉ và dán vào đây:',
      callbackLabel: 'URL callback loopback',
      submitCallback: 'Hoàn tất đăng nhập',
      connectedTitle: 'Đã lưu tài khoản Google AI Ultra.',
      connectedActive: '{label} đã được kích hoạt vào auth.json của Pi (hiệu lực 7 ngày).',
      connectedStandby: '{label} đã lưu ở chế độ dự phòng, sẵn sàng chuyển bằng 1 cú nhấp.',
      finish: 'Xong',
      close: 'Đóng',
      stIdle: 'Sẵn sàng mở phiên đăng nhập Pi',
      stStarting: 'Đang chạy pi auth login…',
      stWaiting: 'Đang chờ chấp thuận Google hoặc dán URL callback…',
      stExchanging: 'Pi đang đổi mã xác thực với Google…',
      stDone: 'Đăng nhập hoàn tất',
      stFailed: 'Đăng nhập thất bại',
      editTitle: 'Sửa hồ sơ Pi Ultra',
      disableAccount: 'Tắt hồ sơ dự phòng này (không đưa vào vòng tự đảo)',
      clearCooldown: 'Xoá thời gian chờ cooldown hiện tại',
      saveChanges: 'Lưu thay đổi',
      deleteProfile: 'Xoá hồ sơ',
      confirmDeleteActive: 'Đồng thời đăng xuất và gỡ tài khoản đang dùng này khỏi auth.json của Pi',
      needDeleteConfirm: 'Hãy tích ô xác nhận bên dưới nếu muốn gỡ tài khoản đang dùng khỏi auth.json của Pi.'
    },
    'zh-CN': {
      title: 'Pi Ultra',
      intro: 'Pi 官方 Google AI Ultra 登录的多账户控制面板与用量观测台。所有模型调用均由 Pi 直接发往 Google。',
      loading: '正在加载 Pi Ultra 账户与本地统计…',
      keyPrompt: '请输入 CLIProxyAPI 管理密钥以管理 Pi Google AI Ultra 账户。',
      loadFailed: '无法加载 Pi Ultra：{message}',
      actionFailed: '操作失败：{message}',
      addAccount: '添加账户',
      refreshAll: '全部刷新',
      autoRotateOn: '自动轮换：开启',
      autoRotateOff: '自动轮换：关闭',
      f_all: '全部',
      f_ready: '可用',
      f_attention: '需处理',
      f_disabled: '已停用',
      filters: '筛选账户',
      search: '搜索账户',
      searchHint: '名称、备注、邮箱或 DPoP 指纹',
      clearSearch: '清除搜索',
      sortLabel: '排序',
      s_default: '当前激活优先',
      s_rem_high: '剩余比例从高到低',
      s_rem_low: '剩余比例从低到高',
      s_reauth: '7 天到期最早',
      s_tokens: '本月令牌从多到少',
      s_name: '名称',
      shown: '显示 {n} / {total} 个账户',
      noMatch: '没有符合筛选条件的账户。',
      clearFilters: '清除筛选',
      addTitle: '登录 Google AI Ultra (Pi)',
      reloginTitle: '重新认证 Google AI Ultra',
      loginIntro: '调用本机安装的 Pi CLI (pi auth login google-ai-ultra --no-browser)，使 DPoP ECDSA P-256 密钥始终绑定在此主机。',
      labelField: '账户名称',
      labelHint: '显示在面板中，用于区分不同的 Google AI Ultra 订阅。',
      labelPlaceholder: '例如：个人 Ultra、工作室 Ultra 2',
      noteField: '备注（可选）',
      notePlaceholder: '例如：每月 1 日重置、备用池',
      activateAfterLogin: '登录完成后立即在 Pi 中激活使用',
      startSignIn: '启动 Pi Google 登录',
      step1Title: '在浏览器中通过 Google 授权 Pi',
      step1Hint: '打开下方的 Google 官方 OAuth 链接，使用拥有 Google AI Ultra 套餐的账户允许访问。',
      openGoogle: '打开 Google 登录页',
      copyLink: '复制链接',
      copied: '已复制到剪贴板。',
      copyFailed: '复制失败，请直接选中链接文本复制。',
      unpaidTermsNotice: 'Google AI Ultra 套餐上的请求适用 Google 免费服务条款：Google 可能会记录并审查提示词与回复。',
      unpaidTermsLink: '免费服务条款',
      step2Title: '粘贴本地回调 URL（若在其他设备上打开浏览器）',
      step2Hint: '如果浏览器运行在本机，授权后将自动完成。如果浏览器在另一台电脑或手机上并跳转到无法访问的 127.0.0.1 页面，请复制地址栏中的完整 URL 并粘贴到下方：',
      callbackLabel: '本地回环回调 URL',
      submitCallback: '完成登录',
      connectedTitle: 'Google AI Ultra 账户已保存。',
      connectedActive: '{label} 已在 Pi 的 auth.json 中激活（有效期 7 天）。',
      connectedStandby: '{label} 已作为备用配置保存，可随时一键切换。',
      finish: '完成',
      close: '关闭',
      stIdle: '准备启动 Pi 登录',
      stStarting: '正在启动 pi auth login…',
      stWaiting: '等待 Google 授权或粘贴回调 URL…',
      stExchanging: 'Pi 正在完成授权码交换…',
      stDone: '登录已完成',
      stFailed: '登录失败',
      editTitle: '编辑 Pi Ultra 配置',
      disableAccount: '停用此备用配置（不参与自动轮换）',
      clearCooldown: '清除当前冷却计时',
      saveChanges: '保存更改',
      deleteProfile: '删除配置',
      confirmDeleteActive: '同时退出登录并从 Pi 的 auth.json 中移除此当前激活账户',
      needDeleteConfirm: '请勾选下方确认框以从 Pi 的 auth.json 中移除当前激活账户。'
    }
  };
`

const usageShellLogic = `  var POLL_MS = 2200;
  var busy = false;
  var filter = 'all';
  var autoRotateState = false;

  function byId(id) { return document.getElementById(id); }

  function setText(node, text) {
    if (node && node.textContent !== text) {
      node.textContent = text;
    }
  }

  function showAlert(node, message) {
    if (!node) { return; }
    node.textContent = message || '';
    node.hidden = !message;
  }

  function start() {
    var page = byId('ultra-page');
    var gate = byId('ultra-gate');
    var state = byId('ultra-state');
    var keyForm = byId('ultra-key-form');
    var keyInput = byId('ultra-key');
    var flash = byId('ultra-flash');
    var host = byId('ultra-usage');
    var actions = byId('ultra-actions');
    var autoBtn = byId('ultra-autorotate');
    var autoLabel = byId('ultra-autorotate-label');
    var skeleton = byId('ultra-skeleton');
    var tools = byId('ultra-tools');
    var search = byId('ultra-search');
    var clear = byId('ultra-clear');
    var sort = byId('ultra-sort');
    var loginModal = byId('ultra-login-modal');
    var editModal = byId('ultra-edit-modal');

    function syncAutoRotateButton(enabled) {
      autoRotateState = Boolean(enabled);
      autoBtn.setAttribute('aria-pressed', autoRotateState ? 'true' : 'false');
      autoBtn.classList.toggle('toggle-on', autoRotateState);
      setText(autoLabel, t(autoRotateState ? 'autoRotateOn' : 'autoRotateOff'));
    }

    function showGate(message, askKey, failed) {
      host.textContent = '';
      tools.hidden = true;
      skeleton.hidden = true;
      showAlert(flash, '');
      gate.hidden = false;
      state.className = failed ? 'alert' : 'gate-text';
      state.textContent = message;
      keyForm.hidden = !askKey;
      actions.hidden = askKey;
      if (askKey) {
        keyInput.focus();
      }
    }

    function failWith(template) {
      return function (error) {
        if (error && error.needKey) {
          showGate(error.rejected ? t('keyRejected') : t('keyPrompt'), true, false);
          return;
        }
        var message = template.replace('{message}', error && error.message ? error.message : String(error));
        if (host.firstChild) {
          showAlert(flash, message);
        } else {
          showGate(message, false, true);
        }
      };
    }

    function setBusy(flag) {
      busy = flag;
      host.setAttribute('aria-busy', flag ? 'true' : 'false');
      var controls = document.querySelectorAll('button[data-refresh]');
      for (var i = 0; i < controls.length; i += 1) {
        controls[i].disabled = flag;
        controls[i].classList.toggle('busy', flag && controls[i].getAttribute('data-refresh') === 'all');
      }
    }

    function toggleRow(row, force) {
      var id = row.getAttribute('data-target');
      var detail = document.getElementById(id);
      if (!detail) { return; }
      var open = typeof force === 'boolean' ? force : detail.hidden;
      row.setAttribute('aria-expanded', open ? 'true' : 'false');
      detail.hidden = !open;
    }

    function openDetailIds() {
      var open = [];
      var details = host.querySelectorAll('tr.meta[id]:not([hidden])');
      for (var i = 0; i < details.length; i += 1) {
        open.push(details[i].id);
      }
      return open;
    }

    function formatTimes() {
      var longFmt = null;
      var shortFmt = null;
      try {
        longFmt = new Intl.DateTimeFormat(lang, { dateStyle: 'medium', timeStyle: 'short' });
        shortFmt = new Intl.DateTimeFormat(lang, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' });
      } catch (error) {
        longFmt = null;
      }
      var stamps = host.querySelectorAll('time[datetime]');
      for (var i = 0; i < stamps.length; i += 1) {
        var node = stamps[i];
        var parsed = new Date(node.getAttribute('datetime'));
        if (isNaN(parsed.getTime())) { continue; }
        node.setAttribute('data-ms', String(parsed.getTime()));
        node.setAttribute('title', longFmt ? longFmt.format(parsed) : parsed.toISOString());
        var fmt = node.hasAttribute('data-short') ? shortFmt : longFmt;
        node.textContent = fmt ? fmt.format(parsed) : parsed.toLocaleString();
      }
    }

    function spellDuration(ms) {
      var total = Math.floor(ms / 1000);
      var days = Math.floor(total / 86400);
      var hours = Math.floor((total % 86400) / 3600);
      var minutes = Math.floor((total % 3600) / 60);
      if (days > 0) { return days + 'd ' + hours + 'h'; }
      if (hours > 0) { return hours + 'h ' + minutes + 'm'; }
      return Math.max(minutes, 1) + 'm';
    }

    function tickCountdowns() {
      var view = host.querySelector('.ultra-view');
      if (!view) { return; }
      var inPattern = view.getAttribute('data-text-in') || 'in {duration}';
      var leftPattern = view.getAttribute('data-text-left') || '{duration} left';
      var duePattern = view.getAttribute('data-text-due') || 'due now';
      var now = Date.now();
      var nodes = host.querySelectorAll('time[data-countdown][data-ms]');
      for (var i = 0; i < nodes.length; i += 1) {
        var node = nodes[i];
        var holder = node.parentNode;
        if (!holder) { continue; }
        var badge = holder.querySelector('.countdown');
        if (!badge) {
          badge = document.createElement('span');
          holder.appendChild(badge);
        }
        var kind = node.getAttribute('data-countdown');
        var left = Number(node.getAttribute('data-ms')) - now;
        if (left <= 0) {
          badge.textContent = duePattern;
          badge.className = 'countdown expired';
          continue;
        }
        var pattern = kind === 'left' ? leftPattern : inPattern;
        badge.textContent = pattern.replace('{duration}', spellDuration(left));
        var warnMs = kind === 'left' ? 48 * 3600 * 1000 : 3600 * 1000;
        badge.className = left < warnMs ? 'countdown soon' : 'countdown';
      }
    }

    function sortMetric(group, order) {
      if (order === 'reauth') {
        var rawDate = group.getAttribute('data-reauth');
        var parsed = rawDate ? Date.parse(rawDate) : NaN;
        return isNaN(parsed) ? Infinity : parsed;
      }
      if (order === 'tokens') {
        var tok = Number(group.getAttribute('data-tokens') || '0');
        return isNaN(tok) ? 0 : -tok;
      }
      var remRaw = group.getAttribute('data-remaining');
      var rem = remRaw === null || remRaw === '' ? NaN : Number(remRaw);
      if (isNaN(rem)) { return Infinity; }
      return order === 'rem_high' ? -rem : rem;
    }

    function compareGroups(order) {
      return function (a, b) {
        var byIndex = Number(a.getAttribute('data-index')) - Number(b.getAttribute('data-index'));
        if (order === 'name') {
          return (a.getAttribute('data-name') || '').localeCompare(b.getAttribute('data-name') || '', lang) || byIndex;
        }
        if (order === 'default') {
          var rankA = Number(a.getAttribute('data-rank') || '1');
          var rankB = Number(b.getAttribute('data-rank') || '1');
          return rankA !== rankB ? rankA - rankB : byIndex;
        }
        var ka = sortMetric(a, order);
        var kb = sortMetric(b, order);
        return ka === kb ? byIndex : (ka < kb ? -1 : 1);
      };
    }

    function applyView() {
      var table = host.querySelector('table.main-table');
      var groups = table ? Array.prototype.slice.call(table.querySelectorAll('tbody.account')) : [];
      var foot = table ? table.querySelector('tfoot') : null;
      groups.sort(compareGroups(sort.value));
      var query = search.value.trim().toLowerCase();
      var counts = { all: 0, ready: 0, attention: 0, disabled: 0 };
      var shown = 0;
      for (var i = 0; i < groups.length; i += 1) {
        var g = groups[i];
        table.insertBefore(g, foot);
        var kind = g.getAttribute('data-group') || 'ready';
        counts.all += 1;
        counts[kind] = (counts[kind] || 0) + 1;
        var visible = (filter === 'all' || filter === kind) &&
          (!query || (g.getAttribute('data-search') || '').indexOf(query) >= 0);
        g.hidden = !visible;
        if (visible) { shown += 1; }
      }
      var buttons = tools.querySelectorAll('[data-filter]');
      for (var b = 0; b < buttons.length; b += 1) {
        var name = buttons[b].getAttribute('data-filter');
        buttons[b].setAttribute('aria-pressed', name === filter ? 'true' : 'false');
        buttons[b].querySelector('.count').textContent = String(counts[name] || 0);
      }
      clear.hidden = !search.value;
      var narrowed = filter !== 'all' || query !== '';
      byId('ultra-shown').textContent = shown === 0 && groups.length > 0 ? t('noMatch') :
        t('shown').replace('{n}', String(shown)).replace('{total}', String(groups.length));
      byId('ultra-reset-filters').hidden = !narrowed;
    }

    function labelStaticControls() {
      tools.querySelector('.filters').setAttribute('aria-label', t('filters'));
      search.setAttribute('aria-label', t('search'));
      search.placeholder = t('searchHint');
      clear.setAttribute('aria-label', t('clearSearch'));
      clear.title = t('clearSearch');
      byId('ultra-login-close').setAttribute('aria-label', t('close'));
      byId('ultra-login-close').title = t('close');
      byId('ultra-edit-close').setAttribute('aria-label', t('close'));
      byId('ultra-edit-close').title = t('close');
      byId('ultra-copy-link').setAttribute('aria-label', t('copyLink'));
      byId('ultra-copy-link').title = t('copyLink');
      byId('ultra-f-label').placeholder = t('labelPlaceholder');
      byId('ultra-f-note').placeholder = t('notePlaceholder');
      syncAutoRotateButton(autoRotateState);
      var toggles = document.querySelectorAll('[data-reveal]');
      for (var i = 0; i < toggles.length; i += 1) {
        var shown = toggles[i].getAttribute('aria-pressed') === 'true';
        toggles[i].setAttribute('aria-label', t(shown ? 'hide' : 'show'));
      }
    }

    function load(refresh) {
      if (busy) { return; }
      var open = openDetailIds();
      if (!host.firstChild) {
        gate.hidden = false;
        keyForm.hidden = true;
        state.className = 'gate-text';
        state.textContent = t('loading');
        skeleton.hidden = false;
      }
      setBusy(true);
      var q = new URLSearchParams({ lang: lang });
      if (refresh) { q.set('refresh', refresh); }
      request('usage/view?' + q.toString(), { method: 'GET' })
        .then(function (resp) { return resp.text(); })
        .then(function (fragment) {
          host.innerHTML = fragment;
          gate.hidden = true;
          actions.hidden = false;
          showAlert(flash, '');
          var view = host.querySelector('.ultra-view');
          if (view) {
            syncAutoRotateButton(view.getAttribute('data-autorotate') === 'true');
          }
          var slot = host.querySelector('.tools-slot');
          if (slot) {
            slot.appendChild(tools);
          }
          tools.hidden = !slot;
          formatTimes();
          for (var i = 0; i < open.length; i += 1) {
            var row = host.querySelector('tr.row[data-target="' + open[i] + '"]');
            if (row) { toggleRow(row, true); }
          }
          applyView();
          tickCountdowns();
        })
        .catch(failWith(t('loadFailed')))
        .then(function () {
          skeleton.hidden = true;
          setBusy(false);
        });
    }

    // ---- Sign-in Dialog (pi auth login google-ai-ultra --no-browser) ----
    var activeSession = '';
    var loginRound = 0;
    var pollTimer = 0;
    var loginTargetId = '';
    var modalOpener = null;

    function setLoginStatus(tone, key) {
      byId('ultra-tone').setAttribute('data-tone', tone);
      setText(byId('ultra-status'), t(key));
    }

    function cancelRemoteSession(sid) {
      if (sid) {
        request('login/session?session_id=' + encodeURIComponent(sid), { method: 'DELETE' }).catch(function () {});
      }
    }

    function stopPollingAndCancel() {
      window.clearTimeout(pollTimer);
      cancelRemoteSession(activeSession);
      activeSession = '';
    }

    function openLoginModal(targetId, prefillLabel, prefillNote, isActive, opener) {
      if (!currentKey()) {
        showGate(t('keyPrompt'), true, false);
        return;
      }
      loginRound += 1;
      stopPollingAndCancel();
      loginTargetId = targetId || '';
      modalOpener = opener || null;

      setText(byId('ultra-login-title'), t(loginTargetId ? 'reloginTitle' : 'addTitle'));
      byId('ultra-f-label').value = prefillLabel || '';
      byId('ultra-f-note').value = prefillNote || '';
      byId('ultra-f-activate').checked = loginTargetId ? Boolean(isActive) : true;
      byId('ultra-callback-input').value = '';
      showAlert(byId('ultra-login-error'), '');
      showAlert(byId('ultra-callback-error'), '');
      setText(byId('ultra-copy-status'), '');

      byId('ultra-start-form').hidden = false;
      byId('ultra-auth-step').hidden = true;
      byId('ultra-done-step').hidden = true;
      byId('ultra-start-btn').disabled = false;
      byId('ultra-start-btn').classList.remove('busy');
      byId('ultra-callback-btn').disabled = false;
      byId('ultra-callback-btn').classList.remove('busy');
      setLoginStatus('idle', 'stIdle');

      loginModal.hidden = false;
      page.inert = true;
      byId('ultra-f-label').focus();
    }

    function closeLoginModal() {
      if (loginModal.hidden) { return; }
      loginRound += 1;
      stopPollingAndCancel();
      loginModal.hidden = true;
      page.inert = false;
      if (modalOpener && document.contains(modalOpener)) {
        modalOpener.focus();
      }
      modalOpener = null;
    }

    function renderConnectedAccount(account) {
      activeSession = '';
      window.clearTimeout(pollTimer);
      byId('ultra-start-form').hidden = true;
      byId('ultra-auth-step').hidden = true;
      byId('ultra-done-step').hidden = false;
      var label = (account && account.label) ? account.label : 'Google AI Ultra';
      var detailKey = (account && account.active) ? 'connectedActive' : 'connectedStandby';
      setText(byId('ultra-done-detail'), t(detailKey).replace('{label}', label));
      setLoginStatus('ok', 'stDone');
      byId('ultra-done-btn').focus();
      load('');
    }

    function pollLoginStatus(round) {
      pollTimer = window.setTimeout(function () {
        if (round !== loginRound || !activeSession) { return; }
        request('login/status?session_id=' + encodeURIComponent(activeSession), { method: 'GET' })
          .then(function (resp) { return resp.json(); })
          .then(function (view) {
            if (round !== loginRound) { return; }
            if (view && view.status === 'connected') {
              renderConnectedAccount(view.account);
              return;
            }
            if (view && view.status === 'error') {
              activeSession = '';
              showAlert(byId('ultra-callback-error'), view.error || 'Sign-in failed');
              setLoginStatus('bad', 'stFailed');
              return;
            }
            pollLoginStatus(round);
          })
          .catch(function () {
            if (round === loginRound && activeSession) {
              pollLoginStatus(round);
            }
          });
      }, POLL_MS);
    }

    byId('ultra-start-form').addEventListener('submit', function (event) {
      event.preventDefault();
      var round = loginRound;
      var btn = byId('ultra-start-btn');
      btn.disabled = true;
      btn.classList.add('busy');
      showAlert(byId('ultra-login-error'), '');
      setLoginStatus('wait', 'stStarting');

      var payload = {
        target_account_id: loginTargetId,
        label: byId('ultra-f-label').value.trim(),
        note: byId('ultra-f-note').value.trim(),
        activate: byId('ultra-f-activate').checked
      };
      request('login/start', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      })
        .then(function (resp) { return resp.json(); })
        .then(function (view) {
          btn.disabled = false;
          btn.classList.remove('busy');
          if (round !== loginRound) {
            cancelRemoteSession(view && view.session_id);
            return;
          }
          if (view && view.status === 'connected') {
            renderConnectedAccount(view.account);
            return;
          }
          activeSession = String(view.session_id || '');
          var url = String(view.auth_url || '');
          var linkNode = byId('ultra-open-google');
          var textNode = byId('ultra-auth-url');
          linkNode.removeAttribute('href');
          textNode.textContent = '';
          if (/^https:\/\//i.test(url)) {
            linkNode.href = url;
            textNode.textContent = url;
            textNode.title = url;
          }
          setText(byId('ultra-terms-text'), t('unpaidTermsNotice'));
          if (view.unpaid_terms_url && /^https:\/\//i.test(view.unpaid_terms_url)) {
            byId('ultra-terms-link').href = view.unpaid_terms_url;
          }
          if (view.redirect_uri) {
            byId('ultra-callback-input').placeholder = view.redirect_uri + '?code=...&state=...';
          }
          byId('ultra-start-form').hidden = true;
          byId('ultra-auth-step').hidden = false;
          setLoginStatus('wait', 'stWaiting');
          byId('ultra-callback-input').focus();
          pollLoginStatus(round);
        })
        .catch(function (error) {
          btn.disabled = false;
          btn.classList.remove('busy');
          if (round !== loginRound) { return; }
          if (error && error.needKey) {
            closeLoginModal();
            showGate(error.rejected ? t('keyRejected') : t('keyPrompt'), true, false);
            return;
          }
          showAlert(byId('ultra-login-error'), error && error.message ? error.message : String(error));
          setLoginStatus('bad', 'stFailed');
        });
    });

    byId('ultra-callback-form').addEventListener('submit', function (event) {
      event.preventDefault();
      if (!activeSession) { return; }
      var round = loginRound;
      var btn = byId('ultra-callback-btn');
      btn.disabled = true;
      btn.classList.add('busy');
      showAlert(byId('ultra-callback-error'), '');
      setLoginStatus('wait', 'stExchanging');

      request('login/callback', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          session_id: activeSession,
          callback_url: byId('ultra-callback-input').value.trim()
        })
      })
        .then(function (resp) { return resp.json(); })
        .then(function (view) {
          btn.disabled = false;
          btn.classList.remove('busy');
          if (round !== loginRound) { return; }
          if (view && view.status === 'connected') {
            byId('ultra-callback-input').value = '';
            renderConnectedAccount(view.account);
          }
        })
        .catch(function (error) {
          btn.disabled = false;
          btn.classList.remove('busy');
          if (round !== loginRound) { return; }
          showAlert(byId('ultra-callback-error'), error && error.message ? error.message : String(error));
          setLoginStatus('wait', 'stWaiting');
        });
    });

    function copyAuthURL() {
      var text = byId('ultra-auth-url').textContent || '';
      var note = byId('ultra-copy-status');
      var done = function (ok) {
        note.className = ok ? 'copy-status' : 'copy-status bad';
        note.textContent = t(ok ? 'copied' : 'copyFailed');
      };
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(function () { done(true); }, function () { done(false); });
      } else {
        done(false);
      }
    }
    byId('ultra-copy-link').addEventListener('click', copyAuthURL);
    byId('ultra-copy-btn').addEventListener('click', copyAuthURL);
    byId('ultra-login-close').addEventListener('click', closeLoginModal);
    byId('ultra-done-btn').addEventListener('click', closeLoginModal);

    // ---- Edit Profile Modal ----
    var editTargetId = '';
    var editIsActive = false;
    var editOpener = null;

    function openEditModal(btn) {
      editTargetId = btn.getAttribute('data-edit') || '';
      editIsActive = btn.getAttribute('data-active') === 'true';
      editOpener = btn;
      setText(byId('ultra-edit-sub'), editTargetId);
      byId('ultra-e-label').value = btn.getAttribute('data-label') || '';
      byId('ultra-e-note').value = btn.getAttribute('data-note') || '';
      byId('ultra-e-disabled').checked = btn.getAttribute('data-disabled') === 'true';
      byId('ultra-e-disable-wrap').hidden = editIsActive;
      byId('ultra-e-clearcool').checked = false;
      byId('ultra-e-clearcool-wrap').hidden = btn.getAttribute('data-cooling') !== 'true';
      byId('ultra-e-remove-active').checked = false;
      byId('ultra-e-remove-active-wrap').hidden = !editIsActive;
      showAlert(byId('ultra-edit-error'), '');

      editModal.hidden = false;
      page.inert = true;
      byId('ultra-e-label').focus();
    }

    function closeEditModal() {
      if (editModal.hidden) { return; }
      editModal.hidden = true;
      page.inert = false;
      if (editOpener && document.contains(editOpener)) {
        editOpener.focus();
      }
      editOpener = null;
    }

    byId('ultra-edit-close').addEventListener('click', closeEditModal);

    byId('ultra-edit-form').addEventListener('submit', function (event) {
      event.preventDefault();
      var saveBtn = byId('ultra-edit-save');
      saveBtn.disabled = true;
      saveBtn.classList.add('busy');
      showAlert(byId('ultra-edit-error'), '');
      var body = {
        account_id: editTargetId,
        label: byId('ultra-e-label').value.trim(),
        note: byId('ultra-e-note').value.trim(),
        clear_cooldown: byId('ultra-e-clearcool').checked
      };
      if (!editIsActive) {
        body.disabled = byId('ultra-e-disabled').checked;
      }
      request('accounts/update', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body)
      })
        .then(function () {
          saveBtn.disabled = false;
          saveBtn.classList.remove('busy');
          closeEditModal();
          load('');
        })
        .catch(function (error) {
          saveBtn.disabled = false;
          saveBtn.classList.remove('busy');
          showAlert(byId('ultra-edit-error'), error && error.message ? error.message : String(error));
        });
    });

    byId('ultra-edit-delete').addEventListener('click', function () {
      if (editIsActive && !byId('ultra-e-remove-active').checked) {
        showAlert(byId('ultra-edit-error'), t('needDeleteConfirm'));
        byId('ultra-e-remove-active').focus();
        return;
      }
      var delBtn = byId('ultra-edit-delete');
      delBtn.disabled = true;
      request('accounts/delete', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          account_id: editTargetId,
          remove_from_pi: editIsActive && byId('ultra-e-remove-active').checked
        })
      })
        .then(function () {
          delBtn.disabled = false;
          closeEditModal();
          load('');
        })
        .catch(function (error) {
          delBtn.disabled = false;
          showAlert(byId('ultra-edit-error'), error && error.message ? error.message : String(error));
        });
    });

    // ---- Global actions & event delegation ----
    autoBtn.addEventListener('click', function () {
      var next = !autoRotateState;
      autoBtn.disabled = true;
      request('settings', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ auto_rotate: next })
      })
        .then(function () {
          autoBtn.disabled = false;
          syncAutoRotateButton(next);
          load('');
        })
        .catch(function (error) {
          autoBtn.disabled = false;
          failWith(t('actionFailed'))(error);
        });
    });

    document.addEventListener('click', function (event) {
      var target = event.target;
      if (!target || !target.closest) { return; }

      var reveal = target.closest('[data-reveal]');
      if (reveal) {
        var inp = byId(reveal.getAttribute('data-reveal'));
        var show = inp.type === 'password';
        inp.type = show ? 'text' : 'password';
        reveal.setAttribute('aria-pressed', show ? 'true' : 'false');
        reveal.setAttribute('aria-label', t(show ? 'hide' : 'show'));
        return;
      }

      var refreshBtn = target.closest('button[data-refresh]');
      if (refreshBtn) {
        if (!busy) { load(refreshBtn.getAttribute('data-refresh')); }
        return;
      }

      var signInBtn = target.closest('button[data-signin]');
      if (signInBtn) {
        openLoginModal(
          signInBtn.getAttribute('data-signin'),
          signInBtn.getAttribute('data-label') || '',
          signInBtn.getAttribute('data-note') || '',
          signInBtn.getAttribute('data-active') === 'true',
          signInBtn
        );
        return;
      }

      var activateBtn = target.closest('button[data-activate]');
      if (activateBtn) {
        activateBtn.disabled = true;
        request('accounts/activate', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ account_id: activateBtn.getAttribute('data-activate') })
        })
          .then(function () { load(''); })
          .catch(function (error) {
            activateBtn.disabled = false;
            failWith(t('actionFailed'))(error);
          });
        return;
      }

      var editBtn = target.closest('button[data-edit]');
      if (editBtn) {
        openEditModal(editBtn);
        return;
      }

      var filterBtn = target.closest('button[data-filter]');
      if (filterBtn) {
        filter = filterBtn.getAttribute('data-filter');
        applyView();
        return;
      }

      if (!host.contains(target) || target.closest('a,button,input,select,textarea')) {
        return;
      }
      var row = target.closest('tr.row[data-target]');
      if (!row) { return; }
      var sel = window.getSelection && window.getSelection();
      if (sel && sel.type === 'Range' && String(sel).length > 0) {
        return;
      }
      toggleRow(row);
    });

    document.addEventListener('keydown', function (event) {
      if (event.key === 'Escape') {
        if (!loginModal.hidden) {
          event.preventDefault();
          closeLoginModal();
          return;
        }
        if (!editModal.hidden) {
          event.preventDefault();
          closeEditModal();
          return;
        }
      }
      var row = event.target;
      if (row && row.matches && row.matches('tr.row[data-target]')) {
        if (event.key === 'Enter' || event.key === ' ' || event.key === 'Spacebar') {
          event.preventDefault();
          toggleRow(row);
        }
      }
    });

    search.addEventListener('input', applyView);
    sort.addEventListener('change', applyView);
    clear.addEventListener('click', function () {
      search.value = '';
      applyView();
      search.focus();
    });
    byId('ultra-reset-filters').addEventListener('click', function () {
      filter = 'all';
      search.value = '';
      applyView();
    });

    keyForm.addEventListener('submit', function (event) {
      event.preventDefault();
      memoryKey = keyInput.value.trim();
      keyInput.value = '';
      if (memoryKey) { load(''); }
    });

    var panel = panelRoot();
    if (panel && window.MutationObserver) {
      new MutationObserver(function () {
        root.setAttribute('data-panel-theme', pickPanelTheme());
        var nextLang = pickLang();
        if (nextLang !== lang) {
          lang = nextLang;
          root.setAttribute('lang', lang);
          localise();
          labelStaticControls();
          load('');
        }
      }).observe(panel, { attributes: true, attributeFilter: ['data-theme', 'lang'] });
    }

    localise();
    labelStaticControls();
    load('');
    window.setInterval(tickCountdowns, 30000);
  }

  whenReady(start);
`

const usageViewHTML = `<div class="ultra-view" lang="{{.Lang}}" data-autorotate="{{if .Data.AutoRotate}}true{{else}}false{{end}}" data-text-in="{{text "countdown_in"}}" data-text-left="{{text "countdown_left"}}" data-text-due="{{text "countdown_due"}}">
{{emailOff}}
  <div class="compliance-strip">
    <span class="chip ok">{{text "compliance_badge"}}</span>
    <span class="chip">{{pilotBadge .Data.PilotEndDate}} <time datetime="{{.PilotEndISO}}" data-countdown="left" class="sr">{{.Data.PilotEndDate}}</time></span>
    <span class="chip">{{filesCount .Data.IndexedFiles}}</span>
  </div>

  {{if eq (len .Data.Accounts) 0}}
  <div class="empty" role="status">
    <p class="strong">{{text "empty"}}</p>
    <p>{{text "empty_hint"}}</p>
    <button type="button" class="pill primary" data-signin="">{{text "action_add"}}</button>
  </div>
  {{else}}
  {{$fq := .Data.FleetQuota}}
  {{$ft := .Data.FleetTelemetry}}
  <dl class="totals">
    <div class="total">
      {{with .ActiveAccount}}
      <dt><span>{{text "card_active"}}</span>{{if .Quota.Available}}<span class="badge {{usedClass .Quota.UsedPercentage}}">{{formatPercent .Quota.RemainingPercentage}} {{text "left_suffix"}}</span>{{else}}<span class="badge active-pi">{{stateLabel .Summary.HealthState}}</span>{{end}}</dt>
      <dd class="figure"><span class="big">{{.Summary.Label}}</span></dd>
      {{if .Quota.Available}}
      <dd><span class="track" role="meter" aria-label="{{.Summary.Label}}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="{{printf "%.1f" .Quota.UsedPercentage}}"><span class="fill {{usedClass .Quota.UsedPercentage}}" style="width:{{printf "%.2f" .Quota.UsedPercentage}}%"></span></span></dd>
      {{end}}
      <dd class="extras">
        {{if not .Summary.ReauthDueAt.IsZero}}<span>{{text "reauth_in"}} <time datetime="{{isoTime .Summary.ReauthDueAt}}" data-countdown="left" data-short>{{isoTime .Summary.ReauthDueAt}}</time></span>{{end}}
        {{if .Quota.ResetTime}}<span>{{text "resets_label"}} <time datetime="{{.Quota.ResetTime}}" data-short>{{.Quota.ResetTime}}</time></span>{{end}}
      </dd>
      {{else}}
      <dt>{{text "card_active"}}</dt>
      <dd class="figure"><span class="big">{{text "card_no_active"}}</span></dd>
      {{end}}
    </div>

    <div class="total">
      <dt><span>{{text "card_allowance"}}</span>{{if gt $fq.ReportingAccounts 0}}<span class="badge {{usedClass $fq.AverageUsed}}">{{formatPercent $fq.AverageRemaining}} {{text "left_suffix"}}</span>{{end}}</dt>
      {{if gt $fq.ReportingAccounts 0}}
      <dd class="figure"><span class="big">{{formatPercent $fq.RemainingPercent}}</span> {{ofCapacity $fq.CapacityPercent}}</dd>
      <dd><span class="track" role="meter" aria-label="{{text "card_allowance"}}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="{{printf "%.1f" $fq.AverageUsed}}"><span class="fill {{usedClass $fq.AverageUsed}}" style="width:{{printf "%.2f" $fq.AverageUsed}}%"></span></span></dd>
      {{else}}
      <dd class="figure"><span class="big">{{accountsCount .Counts.Total}}</span></dd>
      {{end}}
      <dd class="extras">
        <span>{{text "stat_ready"}} <b>{{.Counts.Ready}}</b></span>
        {{if gt .Counts.Attention 0}}<span class="attention">{{text "stat_attention"}} <b>{{.Counts.Attention}}</b></span>{{end}}
        {{if gt .Counts.Disabled 0}}<span>{{text "stat_disabled"}} <b>{{.Counts.Disabled}}</b></span>{{end}}
        {{if .Data.LastRotationReason}}<span>{{text "stat_auto_rotated"}}: <b>{{.Data.LastRotationReason}}</b></span>{{end}}
      </dd>
    </div>

    <div class="total">
      <dt><span>{{text "card_burst"}}</span><span class="badge">{{exactInt $ft.Last1m.Requests}} {{text "req_per_min"}}</span></dt>
      <dd class="figure"><span class="big">{{compactInt $ft.Last1m.TotalTokens}}</span> {{text "tok_per_min"}}</dd>
      <dd class="extras">
        <span>{{text "win_5h"}} <b>{{exactInt $ft.Last5h.Requests}}</b> {{text "reqs_short"}} · <b>{{compactInt $ft.Last5h.TotalTokens}}</b> {{text "toks_short"}}</span>
        <span>{{text "win_24h"}} <b>{{exactInt $ft.Last24h.Requests}}</b> {{text "reqs_short"}} · <b>{{compactInt $ft.Last24h.TotalTokens}}</b> {{text "toks_short"}}</span>
      </dd>
    </div>

    <div class="total">
      <dt><span>{{text "card_monthly_local"}}</span><span class="badge">{{exactInt $ft.CurrentMonth.Requests}} {{text "reqs_short"}}</span></dt>
      <dd class="figure"><span class="big">{{compactInt $ft.CurrentMonth.TotalTokens}}</span> {{text "toks_short"}}</dd>
      <dd class="extras">
        <span>{{text "tok_in"}} <b>{{compactInt $ft.CurrentMonth.InputTokens}}</b></span>
        <span>{{text "tok_out"}} <b>{{compactInt $ft.CurrentMonth.OutputTokens}}</b></span>
        <span>{{text "tok_cached"}} <b>{{compactInt $ft.CurrentMonth.CachedTokens}}</b></span>
        <span>{{text "tok_think"}} <b>{{compactInt $ft.CurrentMonth.ThinkingTokens}}</b></span>
        {{if hasErrors $ft.Errors}}
        <span class="attention">{{if gt (total429 $ft.Errors) 0}}<b>{{errors429 $ft.Errors}}</b> {{end}}{{if gt $ft.Errors.AuthErrorCount 0}}<b>{{errorsAuth $ft.Errors}}</b>{{end}}</span>
        {{else}}
        <span>{{text "errors_clean"}}</span>
        {{end}}
      </dd>
    </div>
  </dl>

  <div class="tools-slot"></div>

  <div class="table-wrap">
    <table class="main-table" aria-label="{{text "table_caption"}}">
      <thead>
        <tr>
          <th scope="col">{{text "col_account"}}</th>
          <th scope="col">{{text "col_grant"}}</th>
          <th scope="col">{{text "col_allowance"}}</th>
          <th scope="col">{{text "col_reset"}}</th>
          <th scope="col" class="num">{{text "col_recent"}}</th>
          <th scope="col" class="num">{{text "col_month"}}</th>
          <th scope="col" class="num">{{text "col_errors"}}</th>
        </tr>
      </thead>
      {{range $idx, $acc := .Data.Accounts}}
      {{$metaID := printf "ultra-detail-%d" $idx}}
      <tbody class="account"
        data-index="{{$idx}}"
        data-rank="{{activeRank $acc}}"
        data-group="{{filterGroup $acc}}"
        data-name="{{$acc.Summary.Label}}"
        data-search="{{searchKey $acc}}"
        data-remaining="{{remainingSort $acc}}"
        data-reauth="{{isoTime $acc.Summary.ReauthDueAt}}"
        data-tokens="{{$acc.Telemetry.CurrentMonth.TotalTokens}}">
        <tr class="row" tabindex="0" role="button" aria-expanded="false" aria-controls="{{$metaID}}" data-target="{{$metaID}}">
          <td class="account" data-label="{{text "col_account"}}">
            <span class="name">
              <span class="chev" aria-hidden="true">&#9656;</span>
              <span class="dot {{dotClass $acc}}" aria-hidden="true"></span>
              <span class="who">
                <span class="label-row">
                  <span class="label">{{$acc.Summary.Label}}</span>
                  {{if $acc.Summary.Active}}<span class="badge active-pi">{{text "badge_active_pi"}}</span>{{end}}
                </span>
                {{if $acc.Summary.Email}}<span class="note">{{$acc.Summary.Email}}</span>{{end}}
                {{if $acc.Summary.Note}}<span class="note">{{$acc.Summary.Note}}</span>{{end}}
                {{if $acc.Summary.DpopThumbprint}}<span class="mono-sub">dpop:{{shortThumb $acc.Summary.DpopThumbprint}}</span>{{end}}
              </span>
              <span class="sr">{{stateLabel $acc.Summary.HealthState}}. {{text "row_hint"}}</span>
            </span>
            <span class="actions">
              {{if and (not $acc.Summary.Active) (not $acc.Summary.Disabled)}}<button type="button" class="act use-pi" data-activate="{{$acc.Summary.ID}}">{{text "action_activate"}}</button>{{end}}
              <button type="button" class="act{{if or $acc.Summary.ReauthExpired $acc.Quota.AuthRejected}} attention{{end}}" data-signin="{{$acc.Summary.ID}}" data-label="{{$acc.Summary.Label}}" data-note="{{$acc.Summary.Note}}" data-active="{{if $acc.Summary.Active}}true{{else}}false{{end}}">{{text "action_relogin"}}</button>
              <button type="button" class="act" data-edit="{{$acc.Summary.ID}}" data-label="{{$acc.Summary.Label}}" data-note="{{$acc.Summary.Note}}" data-active="{{if $acc.Summary.Active}}true{{else}}false{{end}}" data-disabled="{{if $acc.Summary.Disabled}}true{{else}}false{{end}}" data-cooling="{{if $acc.Summary.CoolingDown}}true{{else}}false{{end}}">{{text "action_edit"}}</button>
              {{if not $acc.Summary.Disabled}}<button type="button" class="act" data-refresh="{{$acc.Summary.ID}}">{{text "action_refresh"}}</button>{{end}}
            </span>
          </td>

          <td data-label="{{text "col_grant"}}">
            <span class="strong">{{stateLabel $acc.Summary.HealthState}}</span>
            {{if not $acc.Summary.ReauthDueAt.IsZero}}
            <div><time datetime="{{isoTime $acc.Summary.ReauthDueAt}}" data-countdown="left" data-short>{{isoTime $acc.Summary.ReauthDueAt}}</time></div>
            {{end}}
          </td>

          <td data-label="{{text "col_allowance"}}">
            {{if $acc.Summary.Disabled}}
            <span class="none">&mdash;</span>
            {{else if $acc.Quota.Available}}
            <div class="allowance-cell">
              <div class="gauge">
                <span class="track" role="meter" aria-label="{{$acc.Summary.Label}}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="{{printf "%.1f" $acc.Quota.UsedPercentage}}"><span class="fill {{usedClass $acc.Quota.UsedPercentage}}" style="width:{{printf "%.2f" $acc.Quota.UsedPercentage}}%"></span></span>
                <span class="strong pct {{usedClass $acc.Quota.UsedPercentage}}">{{formatPercent $acc.Quota.RemainingPercentage}} {{text "left_suffix"}}</span>
              </div>
              {{if gt (len $acc.Quota.ModelUsages) 0}}
              <div class="model-pills">
                {{range $m := $acc.Quota.ModelUsages}}<span class="mpill">{{shortModel $m.ModelID}} {{formatPercent $m.UsedPercentage}}</span>{{end}}
              </div>
              {{end}}
            </div>
            {{else}}
            <span class="attention-text">{{quotaError $acc.Quota}}</span>
            {{end}}
          </td>

          <td data-label="{{text "col_reset"}}">
            {{if $acc.Quota.ResetTime}}
            <span><time datetime="{{$acc.Quota.ResetTime}}" data-countdown="in" data-short>{{$acc.Quota.ResetTime}}</time></span>
            {{else}}
            <span class="none">&mdash;</span>
            {{end}}
          </td>

          <td class="num" data-label="{{text "col_recent"}}">
            <div><span class="nowrap"><span class="strong">{{exactInt $acc.Telemetry.Last1m.Requests}}</span> <span class="sub-num">/1m</span></span> · <span class="nowrap"><span class="strong">{{compactInt $acc.Telemetry.Last5h.TotalTokens}}</span> <span class="sub-num">/5h</span></span></div>
            <div class="sub-num"><span class="nowrap">{{exactInt $acc.Telemetry.Last24h.Requests}} {{text "reqs_short"}}</span> · <span class="nowrap">{{compactInt $acc.Telemetry.Last24h.TotalTokens}} /24h</span></div>
          </td>

          <td class="num" data-label="{{text "col_month"}}">
            <div><span class="strong" title="{{exactInt $acc.Telemetry.CurrentMonth.TotalTokens}}">{{compactInt $acc.Telemetry.CurrentMonth.TotalTokens}}</span></div>
            <div class="sub-num">{{exactInt $acc.Telemetry.CurrentMonth.Requests}} {{text "reqs_short"}}</div>
          </td>

          <td class="num" data-label="{{text "col_errors"}}">
            {{if hasErrors $acc.Telemetry.Errors}}
              {{if gt (total429 $acc.Telemetry.Errors) 0}}<span class="err-pill">{{errors429 $acc.Telemetry.Errors}}</span> {{end}}
              {{if gt $acc.Telemetry.Errors.AuthErrorCount 0}}<span class="err-pill">{{errorsAuth $acc.Telemetry.Errors}}</span>{{end}}
              {{if not $acc.Telemetry.Errors.LastErrorAt.IsZero}}<div class="sub-num">{{text "last_seen"}} <time datetime="{{isoTime $acc.Telemetry.Errors.LastErrorAt}}" data-short>{{isoTime $acc.Telemetry.Errors.LastErrorAt}}</time></div>{{end}}
            {{else}}
              <span class="none">0</span>
            {{end}}
          </td>
        </tr>

        <tr class="meta" id="{{$metaID}}" hidden>
          <td colspan="7">
            <div class="meta-body">
              {{if and (not $acc.Quota.Available) (not $acc.Summary.Disabled)}}
              <p class="alert" role="status">{{quotaError $acc.Quota}}</p>
              {{end}}
              <div class="meta-grid">
                <div class="sub-card">
                  <p class="sub-title">{{text "detail_windows_heading"}}</p>
                  <div class="mini-scroll"><table class="mini-table">
                    <thead>
                      <tr>
                        <th>{{text "detail_col_window"}}</th>
                        <th>{{text "detail_col_requests"}}</th>
                        <th>{{text "detail_col_input"}}</th>
                        <th>{{text "detail_col_output"}}</th>
                        <th>{{text "detail_col_cached"}}</th>
                        <th>{{text "detail_col_thinking"}}</th>
                        <th>{{text "detail_col_total"}}</th>
                        <th>{{text "detail_col_429"}}</th>
                      </tr>
                    </thead>
                    <tbody>
                      <tr><td>{{text "win_1m"}}</td><td>{{exactInt $acc.Telemetry.Last1m.Requests}}</td><td>{{compactInt $acc.Telemetry.Last1m.InputTokens}}</td><td>{{compactInt $acc.Telemetry.Last1m.OutputTokens}}</td><td>{{compactInt $acc.Telemetry.Last1m.CachedTokens}}</td><td>{{compactInt $acc.Telemetry.Last1m.ThinkingTokens}}</td><td class="strong">{{exactInt $acc.Telemetry.Last1m.TotalTokens}}</td><td>{{exactInt $acc.Telemetry.Last1m.RateLimit429}} / {{exactInt $acc.Telemetry.Last1m.AuthErrors}}</td></tr>
                      <tr><td>{{text "win_5h"}}</td><td>{{exactInt $acc.Telemetry.Last5h.Requests}}</td><td>{{compactInt $acc.Telemetry.Last5h.InputTokens}}</td><td>{{compactInt $acc.Telemetry.Last5h.OutputTokens}}</td><td>{{compactInt $acc.Telemetry.Last5h.CachedTokens}}</td><td>{{compactInt $acc.Telemetry.Last5h.ThinkingTokens}}</td><td class="strong">{{exactInt $acc.Telemetry.Last5h.TotalTokens}}</td><td>{{exactInt $acc.Telemetry.Last5h.RateLimit429}} / {{exactInt $acc.Telemetry.Last5h.AuthErrors}}</td></tr>
                      <tr><td>{{text "win_24h"}}</td><td>{{exactInt $acc.Telemetry.Last24h.Requests}}</td><td>{{compactInt $acc.Telemetry.Last24h.InputTokens}}</td><td>{{compactInt $acc.Telemetry.Last24h.OutputTokens}}</td><td>{{compactInt $acc.Telemetry.Last24h.CachedTokens}}</td><td>{{compactInt $acc.Telemetry.Last24h.ThinkingTokens}}</td><td class="strong">{{exactInt $acc.Telemetry.Last24h.TotalTokens}}</td><td>{{exactInt $acc.Telemetry.Last24h.RateLimit429}} / {{exactInt $acc.Telemetry.Last24h.AuthErrors}}</td></tr>
                      <tr><td>{{text "win_7d"}}</td><td>{{exactInt $acc.Telemetry.Last7d.Requests}}</td><td>{{compactInt $acc.Telemetry.Last7d.InputTokens}}</td><td>{{compactInt $acc.Telemetry.Last7d.OutputTokens}}</td><td>{{compactInt $acc.Telemetry.Last7d.CachedTokens}}</td><td>{{compactInt $acc.Telemetry.Last7d.ThinkingTokens}}</td><td class="strong">{{exactInt $acc.Telemetry.Last7d.TotalTokens}}</td><td>{{exactInt $acc.Telemetry.Last7d.RateLimit429}} / {{exactInt $acc.Telemetry.Last7d.AuthErrors}}</td></tr>
                      <tr><td>{{text "win_month"}}</td><td>{{exactInt $acc.Telemetry.CurrentMonth.Requests}}</td><td>{{compactInt $acc.Telemetry.CurrentMonth.InputTokens}}</td><td>{{compactInt $acc.Telemetry.CurrentMonth.OutputTokens}}</td><td>{{compactInt $acc.Telemetry.CurrentMonth.CachedTokens}}</td><td>{{compactInt $acc.Telemetry.CurrentMonth.ThinkingTokens}}</td><td class="strong">{{exactInt $acc.Telemetry.CurrentMonth.TotalTokens}}</td><td>{{exactInt $acc.Telemetry.CurrentMonth.RateLimit429}} / {{exactInt $acc.Telemetry.CurrentMonth.AuthErrors}}</td></tr>
                    </tbody>
                  </table></div>
                </div>

                {{$models := mergeModels $acc.Quota $acc.Telemetry}}
                {{if gt (len $models) 0}}
                <div class="sub-card">
                  <p class="sub-title">{{text "detail_models_heading"}}</p>
                  <div class="mini-scroll"><table class="mini-table">
                    <thead>
                      <tr>
                        <th>Model</th>
                        <th>Google share</th>
                        <th>{{text "detail_col_requests"}}</th>
                        <th>{{text "detail_col_thinking"}}</th>
                        <th>{{text "detail_col_total"}}</th>
                      </tr>
                    </thead>
                    <tbody>
                      {{range $m := $models}}
                      <tr>
                        <td>{{$m.ModelID}}</td>
                        <td>{{if $m.HasShare}}{{formatPercent $m.UpstreamUsed}}{{else}}&mdash;{{end}}</td>
                        <td>{{exactInt $m.Requests}}</td>
                        <td>{{compactInt $m.Thinking}}</td>
                        <td class="strong">{{exactInt $m.TotalTokens}}</td>
                      </tr>
                      {{end}}
                    </tbody>
                  </table></div>
                </div>
                {{end}}
              </div>

              <div class="sub-card">
                <p class="sub-title">{{text "detail_cred_heading"}}</p>
                <dl class="facts">
                  <div class="fact"><dt>{{text "fact_profile_id"}}</dt><dd>{{$acc.Summary.ID}}</dd></div>
                  {{if $acc.Summary.DpopThumbprint}}<div class="fact"><dt>{{text "fact_dpop"}}</dt><dd>{{$acc.Summary.DpopThumbprint}}</dd></div>{{end}}
                  {{if $acc.Summary.Email}}<div class="fact"><dt>{{text "fact_email"}}</dt><dd>{{$acc.Summary.Email}}</dd></div>{{end}}
                  {{if not $acc.Summary.SignedInAt.IsZero}}<div class="fact"><dt>{{text "fact_signed_in"}}</dt><dd><time datetime="{{isoTime $acc.Summary.SignedInAt}}">{{isoTime $acc.Summary.SignedInAt}}</time></dd></div>{{end}}
                  {{if not $acc.Summary.ReauthDueAt.IsZero}}<div class="fact"><dt>{{text "fact_reauth_due"}}</dt><dd><time datetime="{{isoTime $acc.Summary.ReauthDueAt}}" data-countdown="left">{{isoTime $acc.Summary.ReauthDueAt}}</time></dd></div>{{end}}
                  <div class="fact"><dt>{{text "fact_access_token"}}</dt><dd>{{if $acc.Summary.AccessTokenLive}}{{text "access_live_until"}} <time datetime="{{isoTime $acc.Summary.AccessExpiresAt}}">{{isoTime $acc.Summary.AccessExpiresAt}}</time>{{else}}{{text "access_lazy_refresh"}}{{end}}</dd></div>
                  {{if $acc.Summary.CoolingDown}}<div class="fact"><dt>{{text "fact_cooldown"}}</dt><dd><time datetime="{{isoTime $acc.Summary.CooldownUntil}}" data-countdown="in">{{isoTime $acc.Summary.CooldownUntil}}</time> ({{$acc.Summary.CooldownReason}})</dd></div>{{end}}
                  {{if $acc.Telemetry.Errors.LastErrorMessage}}<div class="fact"><dt>{{text "fact_last_error"}}</dt><dd>{{$acc.Telemetry.Errors.LastErrorMessage}}</dd></div>{{end}}
                  {{if not $acc.Quota.FetchedAt.IsZero}}<div class="fact"><dt>{{text "fact_quota_read"}}</dt><dd><time datetime="{{isoTime $acc.Quota.FetchedAt}}">{{isoTime $acc.Quota.FetchedAt}}</time></dd></div>{{end}}
                </dl>
              </div>
            </div>
          </td>
        </tr>
      </tbody>
      {{end}}
      <tfoot>
        <tr>
          <td data-label="{{text "total_row"}}">{{text "total_row"}}<span class="sub">{{accountsCount .Counts.Total}}</span></td>
          <td data-label="{{text "col_grant"}}"><span class="none">&mdash;</span></td>
          <td data-label="{{text "col_allowance"}}">{{if gt $fq.ReportingAccounts 0}}{{formatPercent $fq.RemainingPercent}} {{ofCapacity $fq.CapacityPercent}}{{else}}<span class="none">&mdash;</span>{{end}}</td>
          <td data-label="{{text "col_reset"}}">{{if $fq.SoonestReset}}<time datetime="{{$fq.SoonestReset}}" data-short>{{$fq.SoonestReset}}</time>{{else}}<span class="none">&mdash;</span>{{end}}</td>
          <td class="num" data-label="{{text "col_recent"}}"><span class="nowrap">{{exactInt $ft.Last1m.Requests}} /1m</span> · <span class="nowrap">{{compactInt $ft.Last24h.TotalTokens}} /24h</span></td>
          <td class="num" data-label="{{text "col_month"}}"><span class="nowrap">{{compactInt $ft.CurrentMonth.TotalTokens}}</span> <span class="nowrap">({{exactInt $ft.CurrentMonth.Requests}} {{text "reqs_short"}})</span></td>
          <td class="num" data-label="{{text "col_errors"}}">{{exactInt (total429 $ft.Errors)}} × 429</td>
        </tr>
      </tfoot>
    </table>
  </div>
  {{if gt .Data.Unattributed.CurrentMonth.Requests 0}}
  <p class="shown">{{unattributedNote .Data.Unattributed}}</p>
  {{end}}
  {{end}}
{{emailOn}}
</div>`
