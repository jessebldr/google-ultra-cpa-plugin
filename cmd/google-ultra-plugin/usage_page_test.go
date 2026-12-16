package main

import (
	"encoding/json"
	"html"
	"strings"
	"testing"
	"time"

	"github.com/jessebldr/google-ultra-cpa-plugin/internal/piruntime"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultratelemetry"
	"github.com/jessebldr/google-ultra-cpa-plugin/internal/ultravault"
)

func TestDashboardLocalesAndPrivateFields(t *testing.T) {
	now := time.Now()
	for lang, title := range map[string]string{"en": "Monthly Quota", "vi": "Hạn mức tháng", "zh-CN": "每月配额"} {
		t.Run(lang, func(t *testing.T) {
			for key, text := range messages[lang] {
				if text == "" {
					t.Errorf("missing %s", key)
				}
			}
			data := dashboardViewData{Lang: lang, Now: now}
			data.Telemetry = ultratelemetry.NewCollector(nil).Collect(data.Snapshot, now)
			empty, err := renderUsageDashboardHTML(data)
			if err != nil || !strings.Contains(empty, title) || strings.Contains(empty, `data-percent="0"`) {
				t.Fatalf("unknown quota must not be zero: %v %s", err, empty)
			}
			const label = `Tâm "<img src=x> & account`
			data.Runtime = piruntime.Status{Ready: true, PiVersion: "1.10.0"}
			data.Snapshot.Accounts = []ultravault.AccountSummary{
				{ID: "first", Label: "Standby"},
				{ID: "second", Label: label, ActiveInPi: true, DpopThumbprint: "private-thumbprint", Note: `"><script>bad()</script>`},
			}
			data.Quotas = map[string]ultratelemetry.AccountQuota{
				"first":  {Available: true, RemainingPercentage: 81},
				"second": {Available: true, RemainingPercentage: 26.2, Error: "private-error"},
			}
			body, err := renderUsageDashboardHTML(data)
			if err != nil {
				t.Fatal(err)
			}
			for _, forbidden := range []string{"<script>", "<img", "private-thumbprint", "private-error", "ZgotmplZ"} {
				if strings.Contains(body, forbidden) {
					t.Fatalf("dashboard leaked %q", forbidden)
				}
			}
			if !strings.Contains(body, html.EscapeString(label)) || !strings.Contains(body, `stroke-dasharray="26.2 100"`) {
				t.Fatalf("gauge does not identify the active account: %s", body)
			}
			_, attr, ok := strings.Cut(body, `data-activity="`)
			encoded, _, _ := strings.Cut(attr, `"`)
			if !ok || !json.Valid([]byte(html.UnescapeString(encoded))) {
				t.Fatal("invalid activity data")
			}
		})
	}
}
