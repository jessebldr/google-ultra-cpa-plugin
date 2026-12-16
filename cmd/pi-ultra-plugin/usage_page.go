package main

import (
	"context"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/piquota"
	"github.com/jessebldr/pi-ultra-cpa-plugin/internal/pitelemetry"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

const (
	usageLangEN = "en"
	usageLangVI = "vi"
	usageLangZH = "zh-CN"
)

type usagePageText map[string]string

func (text usagePageText) get(key string) string {
	if value, ok := text[key]; ok && strings.TrimSpace(value) != "" {
		return value
	}
	return "!" + key
}

var usagePageTextPacks = map[string]usagePageText{
	usageLangEN: {
		"empty":                  "No Google AI Ultra accounts are stored for Pi on this host yet.",
		"empty_hint":             "Sign in with Pi's official Google AI Ultra flow to save an account and make it active in Pi's auth.json.",
		"compliance_badge":       "100% direct Pi inference · Zero CPA model proxying",
		"pilot_badge":            "Google AI Ultra pilot ends {date}",
		"card_active":            "Active in Pi",
		"card_no_active":         "No active account",
		"card_allowance":         "Fleet monthly allowance",
		"card_burst":             "Burst (1m) & recent sessions",
		"card_monthly_local":     "Current month local telemetry",
		"stat_accounts":          "{n} accounts",
		"stat_ready":             "Ready",
		"stat_attention":         "Needs attention",
		"stat_disabled":          "Disabled",
		"stat_files":             "{n} session logs indexed",
		"stat_auto_rotated":      "Last auto-switch",
		"left_suffix":            "left",
		"used_suffix":            "used",
		"of_capacity":            "of {cap}% pool",
		"reauth_in":              "7d grant",
		"resets_label":           "Resets",
		"req_per_min":            "req/min",
		"tok_per_min":            "tok/min",
		"win_1m":                 "1m",
		"win_5h":                 "5h",
		"win_24h":                "24h",
		"win_7d":                 "7d",
		"win_month":              "Current month",
		"reqs_short":             "req",
		"toks_short":             "tok",
		"tok_in":                 "in",
		"tok_out":                "out",
		"tok_cached":             "cached",
		"tok_think":              "think",
		"errors_clean":           "0 rate-limit or auth errors in 7d",
		"errors_429":             "{n} × 429",
		"errors_auth":            "{n} auth",
		"errors_other":           "{n} other",
		"last_seen":              "last",
		"table_caption":          "Pi Google AI Ultra accounts, upstream allowance, and local usage",
		"col_account":            "Account",
		"col_grant":              "7-day sign-in",
		"col_allowance":          "Monthly allowance",
		"col_reset":              "Resets",
		"col_recent":             "1m · 5h · 24h",
		"col_month":              "Month tokens",
		"col_errors":             "429 / Auth",
		"badge_active_pi":        "Active in Pi",
		"state_active":           "Active in Pi",
		"state_standby":          "Standby",
		"state_warning":          "Re-auth < 48h",
		"state_reauth_due":       "7d expired",
		"state_cooling":          "Cooling down",
		"state_disabled":         "Disabled",
		"action_activate":        "Use in Pi",
		"action_relogin":         "Sign in again",
		"action_edit":            "Edit",
		"action_refresh":         "Reload",
		"action_add":             "Add account",
		"row_hint":               "Toggle account telemetry and credential details",
		"quota_unavailable":      "Quota unread",
		"total_row":              "Fleet total",
		"unattributed_note":      "Includes {req} historical requests ({tok} tok) recorded before profile tracking.",
		"detail_windows_heading": "Local Pi session telemetry by window",
		"detail_col_window":      "Window",
		"detail_col_requests":    "Requests",
		"detail_col_input":       "Input",
		"detail_col_output":      "Output",
		"detail_col_cached":      "Cached",
		"detail_col_thinking":    "Thinking",
		"detail_col_total":       "Total tokens",
		"detail_col_429":         "429 / Auth",
		"detail_models_heading":  "Model breakdown (upstream share & local monthly tokens)",
		"detail_cred_heading":    "Machine-bound Pi credential metadata",
		"fact_profile_id":        "Profile ID",
		"fact_dpop":              "DPoP P-256 public ID",
		"fact_email":             "Account",
		"fact_signed_in":         "Signed in",
		"fact_reauth_due":        "7-day re-auth deadline",
		"fact_access_token":      "1h Bearer token",
		"access_live_until":      "Live until",
		"access_lazy_refresh":    "Refreshes automatically on next Pi turn",
		"fact_cooldown":          "Cooldown until",
		"fact_last_error":        "Last observed error",
		"fact_quota_read":        "Upstream quota read",
		"countdown_in":           "in {duration}",
		"countdown_left":         "{duration} left",
		"countdown_due":          "due now",
		"err_token_expired":      "1h access token expired; run a Pi turn or set pi_binary so Pi renews it.",
		"err_rejected":           "Google rejected this 7-day session. Sign in again.",
		"err_rate_limited":       "Google rate-limited the quota check. Try again shortly.",
		"err_upstream":           "Google quota endpoint is temporarily unavailable.",
		"err_no_quota":           "Google returned an empty quota payload.",
		"err_generic":            "Upstream quota could not be loaded for this account.",
	},
	usageLangVI: {
		"empty":                  "Chưa có tài khoản Google AI Ultra nào được lưu cho Pi trên máy này.",
		"empty_hint":             "Đăng nhập bằng luồng Google AI Ultra chính thức của Pi để lưu tài khoản và kích hoạt vào auth.json của Pi.",
		"compliance_badge":       "100% Pi gọi thẳng Google · CPA không proxy suy luận",
		"pilot_badge":            "Pilot Google AI Ultra tới {date}",
		"card_active":            "Đang bật trong Pi",
		"card_no_active":         "Chưa chọn tài khoản",
		"card_allowance":         "Hạn mức tháng toàn đội",
		"card_burst":             "Tốc độ 1 phút & phiên gần đây",
		"card_monthly_local":     "Telemetry cục bộ tháng này",
		"stat_accounts":          "{n} tài khoản",
		"stat_ready":             "Sẵn sàng",
		"stat_attention":         "Cần chú ý",
		"stat_disabled":          "Đã tắt",
		"stat_files":             "Đã quét {n} file phiên Pi",
		"stat_auto_rotated":      "Tự đảo gần nhất",
		"left_suffix":            "còn lại",
		"used_suffix":            "đã dùng",
		"of_capacity":            "trên tổng {cap}%",
		"reauth_in":              "Phiên 7 ngày",
		"resets_label":           "Đặt lại",
		"req_per_min":            "req/phút",
		"tok_per_min":            "tok/phút",
		"win_1m":                 "1 phút",
		"win_5h":                 "5 giờ",
		"win_24h":                "24 giờ",
		"win_7d":                 "7 ngày",
		"win_month":              "Tháng hiện tại",
		"reqs_short":             "req",
		"toks_short":             "tok",
		"tok_in":                 "vào",
		"tok_out":                "ra",
		"tok_cached":             "đệm",
		"tok_think":              "suy nghĩ",
		"errors_clean":           "0 lỗi 429 hoặc xác thực trong 7 ngày",
		"errors_429":             "{n} × 429",
		"errors_auth":            "{n} lỗi auth",
		"errors_other":           "{n} lỗi khác",
		"last_seen":              "lần cuối",
		"table_caption":          "Danh sách tài khoản Google AI Ultra của Pi, hạn mức Google và mức dùng cục bộ",
		"col_account":            "Tài khoản",
		"col_grant":              "Hạn đăng nhập 7 ngày",
		"col_allowance":          "Hạn mức tháng",
		"col_reset":              "Đặt lại",
		"col_recent":             "1m · 5h · 24h",
		"col_month":              "Token tháng",
		"col_errors":             "429 / Auth",
		"badge_active_pi":        "Đang dùng trong Pi",
		"state_active":           "Đang dùng",
		"state_standby":          "Dự phòng",
		"state_warning":          "Còn < 48h",
		"state_reauth_due":       "Hết hạn 7 ngày",
		"state_cooling":          "Đang nghỉ cooldown",
		"state_disabled":         "Đã tắt",
		"action_activate":        "Dùng cho Pi",
		"action_relogin":         "Đăng nhập lại",
		"action_edit":            "Sửa",
		"action_refresh":         "Tải lại",
		"action_add":             "Thêm tài khoản",
		"row_hint":               "Mở bảng token chi tiết và thông tin định danh",
		"quota_unavailable":      "Chưa đọc được quota",
		"total_row":              "Tổng toàn đội",
		"unattributed_note":      "Gồm cả {req} request cũ ({tok} tok) trước khi bật quản lý nhiều tài khoản.",
		"detail_windows_heading": "Thống kê token cục bộ từ log phiên Pi",
		"detail_col_window":      "Khung giờ",
		"detail_col_requests":    "Request",
		"detail_col_input":       "Input",
		"detail_col_output":      "Output",
		"detail_col_cached":      "Cached",
		"detail_col_thinking":    "Thinking",
		"detail_col_total":       "Tổng token",
		"detail_col_429":         "429 / Auth",
		"detail_models_heading":  "Phân bổ theo model (tỷ lệ Google báo & token cục bộ tháng này)",
		"detail_cred_heading":    "Thông tin credential gắn theo máy của Pi",
		"fact_profile_id":        "Mã hồ sơ",
		"fact_dpop":              "Mã khóa công khai DPoP",
		"fact_email":             "Tài khoản",
		"fact_signed_in":         "Đăng nhập lúc",
		"fact_reauth_due":        "Hạn đăng nhập lại 7 ngày",
		"fact_access_token":      "Bearer token 1 giờ",
		"access_live_until":      "Còn hạn tới",
		"access_lazy_refresh":    "Pi tự làm mới ở lượt chạy kế tiếp",
		"fact_cooldown":          "Nghỉ tới",
		"fact_last_error":        "Lỗi ghi nhận gần nhất",
		"fact_quota_read":        "Đọc quota Google lúc",
		"countdown_in":           "sau {duration}",
		"countdown_left":         "còn {duration}",
		"countdown_due":          "đến hạn",
		"err_token_expired":      "Access token 1h đã hết hạn; chạy Pi hoặc cấu hình pi_binary để Pi tự gia hạn.",
		"err_rejected":           "Google đã từ chối phiên 7 ngày này. Hãy đăng nhập lại.",
		"err_rate_limited":       "Google giới hạn tần suất đọc quota. Thử lại sau ít giây.",
		"err_upstream":           "Điểm cuối quota của Google tạm thời gián đoạn.",
		"err_no_quota":           "Google trả về dữ liệu quota rỗng.",
		"err_generic":            "Không tải được quota từ Google cho tài khoản này.",
	},
	usageLangZH: {
		"empty":                  "此主机尚未为 Pi 保存任何 Google AI Ultra 账户。",
		"empty_hint":             "通过 Pi 官方 Google AI Ultra 登录流程添加账户，并将其激活到 Pi 的 auth.json。",
		"compliance_badge":       "100% Pi 直连推理 · CPA 零模型代理",
		"pilot_badge":            "Google AI Ultra 试点至 {date}",
		"card_active":            "Pi 当前使用中",
		"card_no_active":         "未激活账户",
		"card_allowance":         "机群月度额度",
		"card_burst":             "1 分钟突发与近期会话",
		"card_monthly_local":     "本月本地会话统计",
		"stat_accounts":          "{n} 个账户",
		"stat_ready":             "可用",
		"stat_attention":         "需处理",
		"stat_disabled":          "已停用",
		"stat_files":             "已索引 {n} 个会话日志",
		"stat_auto_rotated":      "最近自动切换",
		"left_suffix":            "剩余",
		"used_suffix":            "已用",
		"of_capacity":            "总池 {cap}%",
		"reauth_in":              "7 天授权",
		"resets_label":           "重置",
		"req_per_min":            "请求/分",
		"tok_per_min":            "令牌/分",
		"win_1m":                 "1 分钟",
		"win_5h":                 "5 小时",
		"win_24h":                "24 小时",
		"win_7d":                 "7 天",
		"win_month":              "当前月周期",
		"reqs_short":             "请求",
		"toks_short":             "令牌",
		"tok_in":                 "输入",
		"tok_out":                "输出",
		"tok_cached":             "缓存",
		"tok_think":              "思考",
		"errors_clean":           "近 7 天无 429 或认证错误",
		"errors_429":             "{n} 次 429",
		"errors_auth":            "{n} 次认证",
		"errors_other":           "{n} 次其他",
		"last_seen":              "最近",
		"table_caption":          "Pi Google AI Ultra 账户、上游月度额度与本地会话用量",
		"col_account":            "账户",
		"col_grant":              "7 天登录有效期",
		"col_allowance":          "月度额度",
		"col_reset":              "重置时间",
		"col_recent":             "1m · 5h · 24h",
		"col_month":              "本月令牌",
		"col_errors":             "429 / 认证",
		"badge_active_pi":        "Pi 当前激活",
		"state_active":           "当前激活",
		"state_standby":          "备用",
		"state_warning":          "不足 48 小时",
		"state_reauth_due":       "7 天已到期",
		"state_cooling":          "冷却中",
		"state_disabled":         "已停用",
		"action_activate":        "在 Pi 中启用",
		"action_relogin":         "重新登录",
		"action_edit":            "编辑",
		"action_refresh":         "刷新",
		"action_add":             "添加账户",
		"row_hint":               "展开查看各时间窗口令牌明细与凭证信息",
		"quota_unavailable":      "额度未读取",
		"total_row":              "机群合计",
		"unattributed_note":      "含多账户追踪前记录的 {req} 次历史请求（{tok} 令牌）。",
		"detail_windows_heading": "本地 Pi 会话各窗口令牌统计",
		"detail_col_window":      "时间窗口",
		"detail_col_requests":    "请求数",
		"detail_col_input":       "输入",
		"detail_col_output":      "输出",
		"detail_col_cached":      "缓存",
		"detail_col_thinking":    "思考",
		"detail_col_total":       "总令牌",
		"detail_col_429":         "429 / 认证",
		"detail_models_heading":  "模型分布（Google 上游占比与本月本地令牌）",
		"detail_cred_heading":    "主机绑定的 Pi 凭证元数据",
		"fact_profile_id":        "配置 ID",
		"fact_dpop":              "DPoP P-256 公钥指纹",
		"fact_email":             "账户",
		"fact_signed_in":         "登录时间",
		"fact_reauth_due":        "7 天重登截止",
		"fact_access_token":      "1 小时访问令牌",
		"access_live_until":      "有效至",
		"access_lazy_refresh":    "下次 Pi 请求时自动续期",
		"fact_cooldown":          "冷却至",
		"fact_last_error":        "最近错误记录",
		"fact_quota_read":        "上游额度读取于",
		"countdown_in":           "{duration}后",
		"countdown_left":         "剩余 {duration}",
		"countdown_due":          "已到期",
		"err_token_expired":      "1 小时访问令牌已过期；运行一次 Pi 或配置 pi_binary 即可续期。",
		"err_rejected":           "Google 拒绝了此 7 天会话，请重新登录。",
		"err_rate_limited":       "Google 限制了额度查询频率，请稍后重试。",
		"err_upstream":           "Google 额度接口暂时不可用。",
		"err_no_quota":           "Google 返回了空的额度响应。",
		"err_generic":            "无法加载该账户的上游额度。",
	},
}

func resolveUsageLang(value string) string {
	normalized := strings.ToLower(strings.TrimSpace(value))
	switch {
	case normalized == usageLangVI || strings.HasPrefix(normalized, usageLangVI+"-"):
		return usageLangVI
	case normalized == "zh" || strings.HasPrefix(normalized, "zh-"):
		return usageLangZH
	default:
		return usageLangEN
	}
}

func usageTexts(lang string) usagePageText {
	return usagePageTextPacks[resolveUsageLang(lang)]
}

type combinedModelRow struct {
	ModelID      string
	HasShare     bool
	UpstreamUsed float64
	Requests     int64
	TotalTokens  int64
	Thinking     int64
}

type usageAccountSummaryCounts struct {
	Total     int
	Ready     int
	Attention int
	Disabled  int
}

type usageTemplateView struct {
	Lang          string
	Data          dashboardData
	ActiveAccount *accountDashboardView
	Counts        usageAccountSummaryCounts
	GeneratedISO  string
	PilotEndISO   string
}

func newUsageTemplateView(data dashboardData, lang string) usageTemplateView {
	resolvedLang := resolveUsageLang(lang)
	var active *accountDashboardView
	var counts usageAccountSummaryCounts
	counts.Total = len(data.Accounts)

	for i := range data.Accounts {
		acc := &data.Accounts[i]
		if acc.Summary.Active {
			active = acc
		}
		switch {
		case acc.Summary.Disabled:
			counts.Disabled++
		case accountNeedsAttention(*acc):
			counts.Attention++
		default:
			counts.Ready++
		}
	}

	return usageTemplateView{
		Lang:          resolvedLang,
		Data:          data,
		ActiveAccount: active,
		Counts:        counts,
		GeneratedISO:  data.GeneratedAt.UTC().Format(time.RFC3339),
		PilotEndISO:   data.PilotEndAt.UTC().Format(time.RFC3339),
	}
}

func accountNeedsAttention(acc accountDashboardView) bool {
	if acc.Summary.Disabled {
		return false
	}
	if acc.Summary.ReauthExpired || acc.Summary.ReauthWarning || acc.Summary.CoolingDown {
		return true
	}
	if acc.Quota.AuthRejected || (acc.Quota.Available && acc.Quota.RemainingPercentage <= 5) {
		return true
	}
	return acc.Telemetry.Errors.AuthErrorCount > 0 || acc.Telemetry.Errors.Allowance429Count > 0
}

func accountFilterGroup(acc accountDashboardView) string {
	switch {
	case acc.Summary.Disabled:
		return "disabled"
	case accountNeedsAttention(acc):
		return "attention"
	default:
		return "ready"
	}
}

func accountDotClass(acc accountDashboardView) string {
	switch {
	case acc.Summary.Disabled:
		return "muted"
	case acc.Summary.ReauthExpired || acc.Quota.AuthRejected || (acc.Quota.Available && acc.Quota.RemainingPercentage <= 0):
		return "error"
	case accountNeedsAttention(acc):
		return "warn"
	default:
		return ""
	}
}

func mergeAccountModels(q piquota.Snapshot, tel pitelemetry.UsageRollup) []combinedModelRow {
	byID := make(map[string]*combinedModelRow)
	order := make([]string, 0, len(q.ModelUsages)+len(tel.Models))
	for _, s := range q.ModelUsages {
		row := &combinedModelRow{
			ModelID:      s.ModelID,
			HasShare:     true,
			UpstreamUsed: s.UsedPercentage,
		}
		byID[s.ModelID] = row
		order = append(order, s.ModelID)
	}
	for _, m := range tel.Models {
		row, exists := byID[m.ModelID]
		if !exists {
			row = &combinedModelRow{ModelID: m.ModelID}
			byID[m.ModelID] = row
			order = append(order, m.ModelID)
		}
		row.Requests = m.Requests
		row.TotalTokens = m.TotalTokens
		row.Thinking = m.ThinkingTokens
	}
	rows := make([]combinedModelRow, 0, len(order))
	for _, id := range order {
		rows = append(rows, *byID[id])
	}
	return rows
}

func formatCompactInt(n int64) string {
	if n < 0 {
		return "-" + formatCompactInt(-n)
	}
	if n < 1000 {
		return strconv.FormatInt(n, 10)
	}
	if n < 1_000_000 {
		v := float64(n) / 1000.0
		if v >= 100 {
			return fmt.Sprintf("%.0fk", v)
		}
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + "k"
	}
	if n < 1_000_000_000 {
		v := float64(n) / 1_000_000.0
		if v >= 100 {
			return fmt.Sprintf("%.0fM", v)
		}
		return strings.TrimSuffix(fmt.Sprintf("%.1f", v), ".0") + "M"
	}
	return fmt.Sprintf("%.2fB", float64(n)/1_000_000_000.0)
}

func formatExactInt(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	raw := strconv.FormatInt(n, 10)
	if len(raw) <= 3 {
		if neg {
			return "-" + raw
		}
		return raw
	}
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	rem := len(raw) % 3
	if rem > 0 {
		b.WriteString(raw[:rem])
		if len(raw) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(raw); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(raw[i : i+3])
	}
	return b.String()
}

func formatPercent(v float64) string {
	if math.Abs(v-math.Round(v)) < 0.05 {
		return fmt.Sprintf("%.0f%%", math.Round(v))
	}
	return fmt.Sprintf("%.1f%%", v)
}

func shortModelName(id string) string {
	id = strings.TrimSpace(id)
	id = strings.TrimPrefix(id, "gemini-4-")
	id = strings.TrimPrefix(id, "gemini-")
	return id
}

func usagePageFuncs(text usagePageText) template.FuncMap {
	return template.FuncMap{
		"text":          text.get,
		"compactInt":    formatCompactInt,
		"exactInt":      formatExactInt,
		"formatPercent": formatPercent,
		"shortModel":    shortModelName,
		"shortThumb": func(thumb string) string {
			if len(thumb) > 8 {
				return thumb[:8]
			}
			return thumb
		},
		"usedClass": func(usedPct float64) string {
			switch {
			case usedPct >= 100:
				return "full"
			case usedPct >= 80:
				return "high"
			default:
				return ""
			}
		},
		"stateLabel": func(state string) string {
			if strings.TrimSpace(state) == "" {
				return text.get("state_standby")
			}
			return text.get("state_" + state)
		},
		"quotaError": func(q piquota.Snapshot) string {
			if q.ErrorKey != "" {
				return text.get(q.ErrorKey)
			}
			if q.Error != "" {
				return q.Error
			}
			return text.get("quota_unavailable")
		},
		"pilotBadge": func(date string) string {
			return strings.ReplaceAll(text.get("pilot_badge"), "{date}", date)
		},
		"accountsCount": func(n int) string {
			return strings.ReplaceAll(text.get("stat_accounts"), "{n}", strconv.Itoa(n))
		},
		"filesCount": func(n int) string {
			return strings.ReplaceAll(text.get("stat_files"), "{n}", strconv.Itoa(n))
		},
		"ofCapacity": func(capPct float64) string {
			return strings.ReplaceAll(text.get("of_capacity"), "{cap}", fmt.Sprintf("%.0f", capPct))
		},
		"errors429": func(e pitelemetry.ErrorSummary) string {
			return strings.ReplaceAll(text.get("errors_429"), "{n}", strconv.FormatInt(e.Burst429Count+e.Allowance429Count, 10))
		},
		"errorsAuth": func(e pitelemetry.ErrorSummary) string {
			return strings.ReplaceAll(text.get("errors_auth"), "{n}", strconv.FormatInt(e.AuthErrorCount, 10))
		},
		"hasErrors": func(e pitelemetry.ErrorSummary) bool {
			return e.Burst429Count+e.Allowance429Count+e.AuthErrorCount+e.OtherErrorCount > 0
		},
		"total429": func(e pitelemetry.ErrorSummary) int64 {
			return e.Burst429Count + e.Allowance429Count
		},
		"unattributedNote": func(u pitelemetry.UsageRollup) string {
			s := strings.ReplaceAll(text.get("unattributed_note"), "{req}", formatExactInt(u.CurrentMonth.Requests))
			return strings.ReplaceAll(s, "{tok}", formatCompactInt(u.CurrentMonth.TotalTokens))
		},
		"filterGroup":    accountFilterGroup,
		"dotClass":       accountDotClass,
		"needsAttention": accountNeedsAttention,
		"mergeModels":    mergeAccountModels,
		"isoTime": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			return t.UTC().Format(time.RFC3339)
		},
		"searchKey": func(acc accountDashboardView) string {
			parts := []string{acc.Summary.Label, acc.Summary.Note, acc.Summary.Email, acc.Summary.ID, acc.Summary.DpopThumbprint}
			return strings.ToLower(strings.Join(parts, " "))
		},
		"remainingSort": func(acc accountDashboardView) string {
			if !acc.Quota.Available {
				return ""
			}
			return fmt.Sprintf("%.4f", acc.Quota.RemainingPercentage)
		},
		"activeRank": func(acc accountDashboardView) int {
			if acc.Summary.Active {
				return 0
			}
			if acc.Summary.Disabled {
				return 2
			}
			return 1
		},
		"emailOff": func() template.HTML { return "<!--email_off-->" },
		"emailOn":  func() template.HTML { return "<!--/email_off-->" },
	}
}

func renderUsageFragment(data dashboardData, lang string) ([]byte, error) {
	view := newUsageTemplateView(data, lang)
	text := usageTexts(view.Lang)
	doc, err := usagePageTemplate.Clone()
	if err != nil {
		return nil, fmt.Errorf("clone Pi Ultra usage template: %w", err)
	}
	doc = doc.Funcs(usagePageFuncs(text))
	var out strings.Builder
	if err := doc.Execute(&out, view); err != nil {
		return nil, fmt.Errorf("render Pi Ultra usage view: %w", err)
	}
	return []byte(out.String()), nil
}

func (cp *controlPlane) handleUsageView(req pluginapi.ManagementRequest) ([]byte, error) {
	if !strings.EqualFold(req.Method, http.MethodGet) {
		return jsonErrorResponse(http.StatusMethodNotAllowed, "method not allowed")
	}
	data, err := cp.collectDashboard(context.Background(), strings.TrimSpace(req.Query.Get("refresh")))
	if err != nil {
		return jsonErrorResponse(http.StatusInternalServerError, err.Error())
	}
	fragment, err := renderUsageFragment(data, req.Query.Get("lang"))
	if err != nil {
		return nil, err
	}
	return okEnvelope(pluginapi.ManagementResponse{
		StatusCode: http.StatusOK,
		Headers: http.Header{
			"Content-Type":           []string{"text/html; charset=utf-8"},
			"Cache-Control":          []string{"no-store"},
			"X-Content-Type-Options": []string{"nosniff"},
		},
		Body: fragment,
	})
}

func handleUsageShell() ([]byte, error) {
	return shellResponse(usageShell)
}
