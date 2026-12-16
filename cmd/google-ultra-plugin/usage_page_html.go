package main

import (
	"fmt"
	"html"
	"math"
	"strings"
	"time"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/piruntime"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultratelemetry"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
)

type dashboardViewData struct {
	Now       time.Time
	Lang      string
	Runtime   piruntime.Status
	Snapshot  ultravault.Snapshot
	Quotas    map[string]ultratelemetry.AccountQuota
	Telemetry ultratelemetry.Summary
}

type uiStrings struct {
	Title             string
	Subtitle          string
	AddAccount        string
	ImportJSON        string
	Reload            string
	InstallRuntime    string
	RuntimeReady      string
	RuntimeMissing    string
	ModeBridge        string
	ModeControl       string
	AutoRotateOn      string
	AutoRotateOff     string
	PilotNotice       string
	KpiAccounts       string
	KpiAllowance      string
	KpiThroughput     string
	KpiMonthlyTokens  string
	AccountsHeading   string
	EmptyAccounts     string
	UseInPi           string
	ActiveInPi        string
	ServingBridge     string
	Reauth            string
	Edit              string
	Disable           string
	Enable            string
	Delete            string
	ClearCooldown     string
	WindowsHeading    string
	ModelsHeading     string
	ColWindow         string
	ColRequests       string
	ColInputCached    string
	ColOutputThought  string
	ColTotal          string
	ColErrors429      string
	QuotaRemainingFmt string
	QuotaUnavailable  string
}

var localizedUI = map[string]uiStrings{
	"en": {
		Title:             "Google Ultra Usage",
		Subtitle:          "Official Pi Runtime Bridge & Multi-Account Google AI Ultra Control Plane",
		AddAccount:        "+ Add Account",
		ImportJSON:        "Import auth.json",
		Reload:            "Reload",
		InstallRuntime:    "Install Official Pi Runtime",
		RuntimeReady:      "Official Pi Runtime Ready",
		RuntimeMissing:    "Official Pi Runtime Required",
		ModeBridge:        "Mode B: Endpoint Bridge (/v1/*)",
		ModeControl:       "Mode A: Native Pi Control Plane",
		AutoRotateOn:      "Auto-Rotate Pi: ON",
		AutoRotateOff:     "Auto-Rotate Pi: OFF",
		PilotNotice:       "Google AI Ultra Developer Pilot (Unpaid Services through %s): prompts and outputs are subject to Google's pilot terms. Mode B executes through your local official @earendil-works/pi-coding-agent runtime; Mode A keeps inference 100%% inside native Pi CLI.",
		KpiAccounts:       "Connected Accounts",
		KpiAllowance:      "Monthly Allowance",
		KpiThroughput:     "Live 1m Throughput",
		KpiMonthlyTokens:  "Current Month Tokens",
		AccountsHeading:   "Google AI Ultra Accounts",
		EmptyAccounts:     "No Google AI Ultra accounts connected yet. Click \"+ Add Account\" to sign in via the official Pi runtime or import an existing Pi auth.json.",
		UseInPi:           "Use in Pi",
		ActiveInPi:        "Active in Pi",
		ServingBridge:     "Serving /v1/*",
		Reauth:            "Re-auth",
		Edit:              "Edit",
		Disable:           "Disable",
		Enable:            "Enable",
		Delete:            "Remove",
		ClearCooldown:     "Clear Cooldown",
		WindowsHeading:    "Rolling & Monthly Traffic Windows",
		ModelsHeading:     "Current Month Token Usage by Model",
		ColWindow:         "Window",
		ColRequests:       "Requests (Bridge / Pi)",
		ColInputCached:    "Input (Cached)",
		ColOutputThought:  "Output (Thinking)",
		ColTotal:          "Total Tokens",
		ColErrors429:      "429 (Burst / Quota)",
		QuotaRemainingFmt: "%s%% remaining",
		QuotaUnavailable:  "Quota unknown",
	},
	"vi": {
		Title:             "Google Ultra Usage",
		Subtitle:          "Cầu nối Pi Runtime chính thức & Quản lý đa tài khoản Google AI Ultra",
		AddAccount:        "+ Thêm tài khoản",
		ImportJSON:        "Nhập auth.json",
		Reload:            "Tải lại",
		InstallRuntime:    "Cài đặt Official Pi Runtime",
		RuntimeReady:      "Official Pi Runtime sẵn sàng",
		RuntimeMissing:    "Cần cài Official Pi Runtime",
		ModeBridge:        "Mode B: Endpoint Bridge (/v1/*)",
		ModeControl:       "Mode A: Native Pi Control Plane",
		AutoRotateOn:      "Tự xoay vòng Pi: BẬT",
		AutoRotateOff:     "Tự xoay vòng Pi: TẮT",
		PilotNotice:       "Google AI Ultra Developer Pilot (Unpaid Services tới %s): dữ liệu tuân theo điều khoản pilot của Google. Mode B chạy qua @earendil-works/pi-coding-agent chính thức trên máy; Mode A giữ 100%% gọi model trực tiếp từ Pi CLI.",
		KpiAccounts:       "Tài khoản kết nối",
		KpiAllowance:      "Hạn mức tháng",
		KpiThroughput:     "Lưu lượng 1 phút",
		KpiMonthlyTokens:  "Token trong tháng",
		AccountsHeading:   "Danh sách tài khoản Google AI Ultra",
		EmptyAccounts:     "Chưa có tài khoản Google AI Ultra nào. Bấm \"+ Thêm tài khoản\" để đăng nhập qua Pi runtime hoặc nhập file auth.json.",
		UseInPi:           "Dùng cho Pi",
		ActiveInPi:        "Đang dùng ở Pi",
		ServingBridge:     "Đang mở /v1/*",
		Reauth:            "Đăng nhập lại",
		Edit:              "Sửa",
		Disable:           "Tắt",
		Enable:            "Bật",
		Delete:            "Xoá",
		ClearCooldown:     "Xoá Cooldown",
		WindowsHeading:    "Thống kê theo khung thời gian",
		ModelsHeading:     "Token trong tháng theo Model",
		ColWindow:         "Khung giờ",
		ColRequests:       "Request (Bridge / Pi)",
		ColInputCached:    "Input (Cached)",
		ColOutputThought:  "Output (Thinking)",
		ColTotal:          "Tổng Token",
		ColErrors429:      "429 (Burst / Hạn mức)",
		QuotaRemainingFmt: "Còn %s%%",
		QuotaUnavailable:  "Chưa rõ hạn mức",
	},
	"zh-CN": {
		Title:             "Google Ultra Usage",
		Subtitle:          "官方 Pi 运行时桥接与多账号 Google AI Ultra 控制面板",
		AddAccount:        "+ 添加账号",
		ImportJSON:        "导入 auth.json",
		Reload:            "刷新",
		InstallRuntime:    "一键安装官方 Pi 运行时",
		RuntimeReady:      "官方 Pi 运行时就绪",
		RuntimeMissing:    "需要官方 Pi 运行时",
		ModeBridge:        "模式 B：端点桥接 (/v1/*)",
		ModeControl:       "模式 A：原生 Pi 控制面",
		AutoRotateOn:      "Pi 自动轮换：开",
		AutoRotateOff:     "Pi 自动轮换：关",
		PilotNotice:       "Google AI Ultra 开发者试点（免费服务期至 %s）：请求受 Google 试点条款约束。模式 B 通过本地官方 @earendil-works/pi-coding-agent 运行时执行；模式 A 仅管理原生 Pi 账号与配额。",
		KpiAccounts:       "已连接账号",
		KpiAllowance:      "本月剩余配额",
		KpiThroughput:     "1 分钟实时吞吐",
		KpiMonthlyTokens:  "本月 Token 用量",
		AccountsHeading:   "Google AI Ultra 账号列表",
		EmptyAccounts:     "尚未连接 Google AI Ultra 账号。点击“+ 添加账号”通过官方 Pi 运行时登录或导入 auth.json。",
		UseInPi:           "在 Pi 中使用",
		ActiveInPi:        "Pi 当前激活",
		ServingBridge:     "提供 /v1/*",
		Reauth:            "重新授权",
		Edit:              "编辑",
		Disable:           "停用",
		Enable:            "启用",
		Delete:            "移除",
		ClearCooldown:     "清除冷却",
		WindowsHeading:    "时间窗口流量监控",
		ModelsHeading:     "本月模型 Token 明细",
		ColWindow:         "窗口",
		ColRequests:       "请求数 (桥接 / Pi)",
		ColInputCached:    "输入 (缓存)",
		ColOutputThought:  "输出 (思考)",
		ColTotal:          "总 Token",
		ColErrors429:      "429 (突发 / 月度)",
		QuotaRemainingFmt: "剩余 %s%%",
		QuotaUnavailable:  "配额未知",
	},
}

func renderUsageDashboardHTML(d dashboardViewData) string {
	tr, ok := localizedUI[d.Lang]
	if !ok {
		tr = localizedUI["en"]
	}

	var b strings.Builder

	// 1. Topbar (carry data-sync-pi so client modal sets native Pi checkbox default accurately)
	fmt.Fprintf(&b, `<div class="topbar" data-sync-pi="%t">`, d.Snapshot.SyncNativePi)
	b.WriteString(`<div class="brand">`)
	fmt.Fprintf(&b, `<img class="brand-logo" src="%s" alt="Google Ultra">`, html.EscapeString(pluginLogoDataURI()))
	b.WriteString(`<div><div class="title-row">`)
	fmt.Fprintf(&b, `<h1>%s</h1>`, html.EscapeString(tr.Title))
	if d.Snapshot.EndpointBridge {
		fmt.Fprintf(&b, `<span class="badge badge-info">%s</span>`, html.EscapeString(tr.ModeBridge))
	} else {
		fmt.Fprintf(&b, `<span class="badge badge-ok">%s</span>`, html.EscapeString(tr.ModeControl))
	}
	pilotDays := max(0, int(d.Snapshot.PilotEndAt.Sub(d.Now).Hours()/24))
	fmt.Fprintf(&b, `<span class="badge badge-neutral">Pilot %s (%dd)</span>`, html.EscapeString(d.Snapshot.PilotEndDate), pilotDays)
	b.WriteString(`</div>`)
	fmt.Fprintf(&b, `<p class="subtitle">%s</p></div></div>`, html.EscapeString(tr.Subtitle))

	b.WriteString(`<div class="actions">`)
	if d.Runtime.Ready {
		fmt.Fprintf(&b, `<button type="button" class="btn btn-primary" data-act="open-login">%s</button>`, html.EscapeString(tr.AddAccount))
	}
	fmt.Fprintf(&b, `<button type="button" class="btn" data-act="open-import">%s</button>`, html.EscapeString(tr.ImportJSON))
	fmt.Fprintf(&b, `<button type="button" class="btn" data-act="reload" data-target="all">%s</button>`, html.EscapeString(tr.Reload))
	b.WriteString(`</div></div>`)

	// 2. 1-Click Runtime Bootstrap Banner when Pi npm package is missing
	if !d.Runtime.Ready {
		b.WriteString(`<div class="bootstrap-banner"><div>`)
		fmt.Fprintf(&b, `<div style="font-weight:700;font-size:15px;margin-bottom:4px">%s</div>`, html.EscapeString(tr.RuntimeMissing))
		fmt.Fprintf(&b, `<div style="font-size:13px;color:var(--text-secondary)">%s</div>`, html.EscapeString(d.Runtime.Diagnostic))
		if d.Runtime.NodeVersion != "" {
			fmt.Fprintf(&b, `<div style="font-size:12px;color:var(--text-tertiary);margin-top:4px;font-family:var(--font-mono)">Node %s (%s)</div>`,
				html.EscapeString(d.Runtime.NodeVersion), html.EscapeString(d.Runtime.NodePath))
		}
		b.WriteString(`</div>`)
		if d.Runtime.NodeSupported && d.Runtime.NpmPath != "" {
			fmt.Fprintf(&b, `<button type="button" class="btn btn-accent" data-act="install-runtime">%s</button>`, html.EscapeString(tr.InstallRuntime))
		}
		b.WriteString(`</div>`)
	}

	// 3. Runtime & Mode Control Bar + Pilot Notice
	b.WriteString(`<div class="card runtime-card"><div class="runtime-row"><div class="runtime-meta">`)
	if d.Runtime.Ready {
		fmt.Fprintf(&b, `<span class="badge badge-ok">%s v%s</span>`, html.EscapeString(tr.RuntimeReady), html.EscapeString(d.Runtime.PiVersion))
		fmt.Fprintf(&b, `<span>Node %s</span><span>•</span><span>source: %s</span>`,
			html.EscapeString(d.Runtime.NodeVersion), html.EscapeString(d.Runtime.Source))
	} else {
		fmt.Fprintf(&b, `<span class="badge badge-warn">%s</span>`, html.EscapeString(tr.RuntimeMissing))
	}
	b.WriteString(`</div><div class="mode-controls"><div class="seg">`)
	bridgeClass, ctrlClass := "", "active"
	if d.Snapshot.EndpointBridge {
		bridgeClass, ctrlClass = "active", ""
	}
	fmt.Fprintf(&b, `<button type="button" class="%s" data-act="set-mode" data-bridge="true">%s</button>`, bridgeClass, html.EscapeString(tr.ModeBridge))
	fmt.Fprintf(&b, `<button type="button" class="%s" data-act="set-mode" data-bridge="false">%s</button>`, ctrlClass, html.EscapeString(tr.ModeControl))
	b.WriteString(`</div>`)
	if d.Snapshot.SyncNativePi {
		rotLabel := tr.AutoRotateOff
		nextRot := "true"
		if d.Snapshot.AutoRotate {
			rotLabel = tr.AutoRotateOn
			nextRot = "false"
		}
		fmt.Fprintf(&b, `<button type="button" class="btn btn-sm" data-act="toggle-autorotate" data-next="%s">%s</button>`, nextRot, html.EscapeString(rotLabel))
	}
	b.WriteString(`</div></div>`)
	fmt.Fprintf(&b, `<div class="notice">%s</div>`, html.EscapeString(fmt.Sprintf(tr.PilotNotice, d.Snapshot.PilotEndDate)))
	if d.Snapshot.LastRotationReason != "" {
		fmt.Fprintf(&b, `<div style="font-size:12px;color:var(--text-secondary)">Last Pi rotation: <code>%s</code> (%s)</div>`,
			html.EscapeString(d.Snapshot.LastRotationReason), formatRelAge(d.Now, d.Snapshot.LastRotationAt))
	}
	b.WriteString(`</div>`)

	// 4. 4-KPI Summary Strip
	readyCount := 0
	quotaKnown := 0
	sumRem := 0.0
	minRem := 100.0
	var nextReset time.Time
	for _, acc := range d.Snapshot.Accounts {
		if !acc.Disabled && !acc.ReauthExpired && !acc.CoolingDown {
			readyCount++
		}
		if q, ok := d.Quotas[acc.ID]; ok && q.Available {
			quotaKnown++
			sumRem += q.RemainingPercentage
			if q.RemainingPercentage < minRem {
				minRem = q.RemainingPercentage
			}
			if !q.ResetTime.IsZero() && (nextReset.IsZero() || q.ResetTime.Before(nextReset)) {
				nextReset = q.ResetTime
			}
		}
	}

	w1m := d.Telemetry.Fleet["1m"]
	wMonth := d.Telemetry.Fleet["month"]

	b.WriteString(`<div class="kpi-grid">`)
	fmt.Fprintf(&b, `<div class="kpi"><div class="kpi-label">%s</div><div class="kpi-val">%d / %d</div><div class="kpi-sub">%d indexed Pi logs</div></div>`,
		html.EscapeString(tr.KpiAccounts), readyCount, len(d.Snapshot.Accounts), d.Telemetry.IndexedPiFiles)

	allowanceVal := "—"
	allowanceSub := tr.QuotaUnavailable
	if quotaKnown > 0 {
		avg := sumRem / float64(quotaKnown)
		allowanceVal = fmt.Sprintf("%s%%", fmtPct(avg))
		allowanceSub = fmt.Sprintf("Lowest %s%%", fmtPct(minRem))
		if !nextReset.IsZero() {
			allowanceSub += " • resets " + nextReset.Format("2006-01-02")
		}
	}
	fmt.Fprintf(&b, `<div class="kpi"><div class="kpi-label">%s</div><div class="kpi-val">%s</div><div class="kpi-sub">%s</div></div>`,
		html.EscapeString(tr.KpiAllowance), html.EscapeString(allowanceVal), html.EscapeString(allowanceSub))

	fmt.Fprintf(&b, `<div class="kpi"><div class="kpi-label">%s</div><div class="kpi-val">%d RPM</div><div class="kpi-sub">Bridge %d • Pi %d</div></div>`,
		html.EscapeString(tr.KpiThroughput), w1m.Requests, w1m.BridgeCalls, w1m.PiDirectCalls)

	fmt.Fprintf(&b, `<div class="kpi"><div class="kpi-label">%s</div><div class="kpi-val">%s</div><div class="kpi-sub">Think %s • 429s: %d</div></div>`,
		html.EscapeString(tr.KpiMonthlyTokens), fmtCompactInt(wMonth.TotalTokens), fmtCompactInt(wMonth.ThoughtTokens), wMonth.RateLimit429+wMonth.Allowance429)
	b.WriteString(`</div>`)

	// 5. Connected Accounts Cards
	fmt.Fprintf(&b, `<div class="section-head"><h2 class="section-title">%s</h2></div>`, html.EscapeString(tr.AccountsHeading))
	if len(d.Snapshot.Accounts) == 0 {
		fmt.Fprintf(&b, `<div class="card empty">%s</div>`, html.EscapeString(tr.EmptyAccounts))
	} else {
		b.WriteString(`<div class="acct-list">`)
		for _, acc := range d.Snapshot.Accounts {
			cardCls := "acct"
			if acc.ActiveInPi {
				cardCls += " active-pi"
			}
			fmt.Fprintf(&b, `<div class="%s"><div class="acct-head"><div><div class="acct-name">%s`, cardCls, html.EscapeString(acc.Label))
			if acc.ActiveInPi && d.Snapshot.SyncNativePi {
				fmt.Fprintf(&b, `<span class="badge badge-ok">%s</span>`, html.EscapeString(tr.ActiveInPi))
			}
			if d.Snapshot.EndpointBridge && !acc.Disabled && !acc.ReauthExpired && !acc.CoolingDown {
				fmt.Fprintf(&b, `<span class="badge badge-info">%s</span>`, html.EscapeString(tr.ServingBridge))
			}
			switch {
			case acc.Disabled:
				b.WriteString(`<span class="badge badge-neutral">Disabled</span>`)
			case acc.ReauthExpired:
				b.WriteString(`<span class="badge badge-err">7d Re-auth Expired</span>`)
			case acc.CoolingDown:
				fmt.Fprintf(&b, `<span class="badge badge-warn">Cooling (%s)</span>`, html.EscapeString(acc.CooldownReason))
			case acc.ReauthWarning:
				b.WriteString(`<span class="badge badge-warn">Re-auth Soon</span>`)
			}
			b.WriteString(`</div>`)

			subParts := []string{acc.ID, fmt.Sprintf("gen:%d", acc.GrantGeneration)}
			if acc.DpopThumbprint != "" {
				subParts = append(subParts, "dpop:"+acc.DpopThumbprint[:min(10, len(acc.DpopThumbprint))])
			}
			if acc.Email != "" {
				subParts = append([]string{acc.Email}, subParts...)
			}
			fmt.Fprintf(&b, `<div class="acct-sub">%s</div>`, html.EscapeString(strings.Join(subParts, " • ")))
			if acc.Note != "" {
				fmt.Fprintf(&b, `<div class="acct-note">%s</div>`, html.EscapeString(acc.Note))
			}
			b.WriteString(`</div><div class="actions">`)

			if d.Snapshot.SyncNativePi && !acc.ActiveInPi && !acc.Disabled {
				fmt.Fprintf(&b, `<button type="button" class="btn btn-sm btn-primary" data-act="activate-pi" data-id="%s">%s</button>`,
					html.EscapeString(acc.ID), html.EscapeString(tr.UseInPi))
			}
			if acc.CoolingDown {
				fmt.Fprintf(&b, `<button type="button" class="btn btn-sm" data-act="clear-cooldown" data-id="%s">%s</button>`,
					html.EscapeString(acc.ID), html.EscapeString(tr.ClearCooldown))
			}
			if d.Runtime.Ready {
				fmt.Fprintf(&b, `<button type="button" class="btn btn-sm" data-act="open-login" data-id="%s" data-label="%s">%s</button>`,
					html.EscapeString(acc.ID), html.EscapeString(acc.Label), html.EscapeString(tr.Reauth))
			}
			fmt.Fprintf(&b, `<button type="button" class="btn btn-sm" data-act="reload" data-target="%s">↻</button>`, html.EscapeString(acc.ID))
			fmt.Fprintf(&b, `<button type="button" class="btn btn-sm" data-act="open-edit" data-id="%s" data-label="%s" data-note="%s">%s</button>`,
				html.EscapeString(acc.ID), html.EscapeString(acc.Label), html.EscapeString(acc.Note), html.EscapeString(tr.Edit))
			if acc.Disabled {
				fmt.Fprintf(&b, `<button type="button" class="btn btn-sm" data-act="toggle-disable" data-id="%s" data-next="false">%s</button>`,
					html.EscapeString(acc.ID), html.EscapeString(tr.Enable))
			} else if !acc.ActiveInPi || !d.Snapshot.SyncNativePi {
				fmt.Fprintf(&b, `<button type="button" class="btn btn-sm" data-act="toggle-disable" data-id="%s" data-next="true">%s</button>`,
					html.EscapeString(acc.ID), html.EscapeString(tr.Disable))
			}
			fmt.Fprintf(&b, `<button type="button" class="btn btn-sm btn-danger" data-act="delete-account" data-id="%s" data-active-pi="%t">%s</button>`,
				html.EscapeString(acc.ID), acc.ActiveInPi, html.EscapeString(tr.Delete))
			b.WriteString(`</div></div>`)

			// Quota meter box
			q := d.Quotas[acc.ID]
			b.WriteString(`<div class="quota-box"><div class="quota-top">`)
			if q.Available {
				fmt.Fprintf(&b, `<span class="quota-pct">%s</span>`, html.EscapeString(fmt.Sprintf(tr.QuotaRemainingFmt, fmtPct(q.RemainingPercentage))))
				resetTxt := fmt.Sprintf("Used %s%%", fmtPct(q.UsedPercentage))
				if !q.ResetTime.IsZero() {
					resetTxt += " • Resets " + q.ResetTime.Format("2006-01-02 15:04 UTC")
				}
				fmt.Fprintf(&b, `<span class="quota-reset">%s</span>`, html.EscapeString(resetTxt))
				b.WriteString(`</div>`)
				barCls := "bar-fill"
				if q.RemainingPercentage <= 10 {
					barCls += " crit"
				} else if q.RemainingPercentage <= 25 {
					barCls += " warn"
				}
				fmt.Fprintf(&b, `<div class="bar"><div class="%s" style="width:%.1f%%"></div></div>`, barCls, max(0, min(100, q.RemainingPercentage)))
				if len(q.ModelUsages) > 0 {
					b.WriteString(`<div class="chips">`)
					for _, mu := range q.ModelUsages {
						fmt.Fprintf(&b, `<span class="chip">%s: %s%% share</span>`, html.EscapeString(mu.ModelID), fmtPct(mu.UsedPercentage))
					}
					b.WriteString(`</div>`)
				}
			} else {
				errNote := q.Error
				if errNote == "" {
					errNote = tr.QuotaUnavailable
				}
				fmt.Fprintf(&b, `<span class="quota-pct" style="font-size:13px;font-weight:600;color:var(--text-secondary)">%s</span>`, html.EscapeString(tr.QuotaUnavailable))
				fmt.Fprintf(&b, `<span class="quota-reset">%s</span></div>`, html.EscapeString(errNote))
			}
			b.WriteString(`</div>`)

			// Account footer: 7-day re-auth countdown + account monthly requests/tokens
			at := d.Telemetry.ByAccount[acc.ID]
			am := at.Windows["month"]
			a1 := at.Windows["1m"]
			b.WriteString(`<div class="acct-foot"><div>`)
			if !acc.ReauthDueAt.IsZero() {
				fmt.Fprintf(&b, `7-day sign-in window: <strong>%s</strong> (signed in %s)`,
					html.EscapeString(formatCountdown(d.Now, acc.ReauthDueAt)), acc.SignedInAt.Format("2006-01-02"))
			}
			b.WriteString(`</div><div>`)
			fmt.Fprintf(&b, `1m: <strong>%d req</strong> • Month: <strong>%d req</strong> / <strong>%s tok</strong> (429s: %d)`,
				a1.Requests, am.Requests, fmtCompactInt(am.TotalTokens), am.RateLimit429+am.Allowance429)
			b.WriteString(`</div></div></div>`)
		}
		b.WriteString(`</div>`)
	}

	// 6. 5-Window Traffic Table
	fmt.Fprintf(&b, `<div class="card"><div class="section-head"><h2 class="section-title">%s</h2></div><div class="table-wrap"><table><thead><tr>`,
		html.EscapeString(tr.WindowsHeading))
	fmt.Fprintf(&b, `<th>%s</th><th class="num">%s</th><th class="num">%s</th><th class="num">%s</th><th class="num">%s</th><th class="num">%s</th></tr></thead><tbody>`,
		html.EscapeString(tr.ColWindow), html.EscapeString(tr.ColRequests), html.EscapeString(tr.ColInputCached),
		html.EscapeString(tr.ColOutputThought), html.EscapeString(tr.ColTotal), html.EscapeString(tr.ColErrors429))

	windowLabels := []struct{ id, label string }{
		{"1m", "1m (Burst RPM)"},
		{"5h", "5h"},
		{"24h", "24h"},
		{"7d", "7d (Sign-in cycle)"},
		{"month", "Current month"},
	}
	for _, wl := range windowLabels {
		wb := d.Telemetry.Fleet[wl.id]
		fmt.Fprintf(&b, `<tr><td><strong>%s</strong></td><td class="num">%d (%d / %d)</td><td class="num">%s (%s)</td><td class="num">%s (%s)</td><td class="num"><strong>%s</strong></td><td class="num">%d / %d</td></tr>`,
			html.EscapeString(wl.label),
			wb.Requests, wb.BridgeCalls, wb.PiDirectCalls,
			fmtCompactInt(wb.InputTokens), fmtCompactInt(wb.CachedTokens),
			fmtCompactInt(wb.OutputTokens), fmtCompactInt(wb.ThoughtTokens),
			fmtCompactInt(wb.TotalTokens),
			wb.RateLimit429, wb.Allowance429)
	}
	b.WriteString(`</tbody></table></div></div>`)

	// 7. Per-Model Breakdown (when any traffic observed this month)
	if len(d.Telemetry.ModelsMonth) > 0 {
		fmt.Fprintf(&b, `<div class="card"><div class="section-head"><h2 class="section-title">%s</h2></div><div class="table-wrap"><table><thead><tr>`,
			html.EscapeString(tr.ModelsHeading))
		b.WriteString(`<th>Model</th><th class="num">Requests</th><th class="num">Input (Cached)</th><th class="num">Output (Thinking)</th><th class="num">Total Tokens</th><th class="num">429s</th></tr></thead><tbody>`)
		for _, mm := range d.Telemetry.ModelsMonth {
			fmt.Fprintf(&b, `<tr><td><code>%s</code></td><td class="num">%d</td><td class="num">%s (%s)</td><td class="num">%s (%s)</td><td class="num"><strong>%s</strong></td><td class="num">%d</td></tr>`,
				html.EscapeString(mm.Model),
				mm.Requests,
				fmtCompactInt(mm.InputTokens), fmtCompactInt(mm.CachedTokens),
				fmtCompactInt(mm.OutputTokens), fmtCompactInt(mm.ThoughtTokens),
				fmtCompactInt(mm.TotalTokens),
				mm.Errors429)
		}
		b.WriteString(`</tbody></table></div></div>`)
	}

	return b.String()
}

func fmtPct(v float64) string {
	if math.Abs(v-math.Round(v)) < 0.05 {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.1f", v)
}

func fmtCompactInt(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func formatCountdown(now, due time.Time) string {
	rem := due.Sub(now)
	if rem <= 0 {
		return "expired"
	}
	days := int(rem.Hours()) / 24
	hours := int(rem.Hours()) % 24
	if days > 0 {
		return fmt.Sprintf("%dd %dh left", days, hours)
	}
	mins := int(rem.Minutes()) % 60
	return fmt.Sprintf("%dh %dm left", hours, mins)
}

func formatRelAge(now, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	if d < time.Minute {
		return "just now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh ago", int(d.Hours()))
}
