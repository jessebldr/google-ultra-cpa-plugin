package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"html/template"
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

//go:embed web/dashboard.html
var dashboardHTML string

//go:embed web/messages.json
var messagesJSON string

var dashboard = template.Must(template.New("dashboard").Option("missingkey=error").Funcs(template.FuncMap{
	"date": func(t time.Time) string { return t.Format(time.RFC3339) },
}).Parse(dashboardHTML))

var messages = func() map[string]map[string]string {
	var rows map[string][3]string
	if err := json.Unmarshal([]byte(messagesJSON), &rows); err != nil {
		panic(err)
	}
	out := make(map[string]map[string]string)
	for i, lang := range []string{"en", "vi", "zh-CN"} {
		out[lang] = make(map[string]string, len(rows))
		for key, row := range rows {
			out[lang][key] = row[i]
		}
	}
	return out
}()

type accountRow struct {
	ultravault.AccountSummary
	Quota  ultratelemetry.AccountQuota
	Limits int64
}

func renderUsageDashboardHTML(d dashboardViewData) (string, error) {
	activity, err := json.Marshal(d.Telemetry.Activity)
	if err != nil {
		return "", err
	}
	rows := make([]accountRow, 0, len(d.Snapshot.Accounts))
	// The gauge shows the enabled Pi account, else the first enabled one, else any account.
	var primary accountRow
	primaryRank := 0
	for _, a := range d.Snapshot.Accounts {
		month := d.Telemetry.ByAccount[a.ID].Windows["month"]
		row := accountRow{a, d.Quotas[a.ID], month.RateLimit429 + month.Allowance429}
		rows = append(rows, row)
		rank := 1
		if !a.Disabled {
			rank = 2
			if a.ActiveInPi {
				rank = 3
			}
		}
		if rank > primaryRank {
			primary, primaryRank = row, rank
		}
	}
	view := struct {
		Text                 map[string]string
		Runtime              piruntime.Status
		Bridge, Sync, Rotate bool
		Now                  time.Time
		Primary              accountRow
		Rows                 []accountRow
		Activity             string
	}{
		Text: messages[normalizeLang(d.Lang)], Runtime: d.Runtime, Now: d.Now,
		Bridge: d.Snapshot.EndpointBridge, Sync: d.Snapshot.SyncNativePi, Rotate: d.Snapshot.AutoRotate,
		Primary: primary, Rows: rows, Activity: string(activity),
	}
	var b bytes.Buffer
	err = dashboard.Execute(&b, view)
	return b.String(), err
}
