package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/sdk/pluginapi"
)

//go:embed web/dashboard.css
var panelBaseCSS string

//go:embed web/shell.html
var shellBodyHTML string

//go:embed web/shell.js
var shellJS string

//go:embed web/activity.js
var activityJS string

// Browsers normalize CRLF before checking the CSP hash, including on Windows builds.
var shellClientScript = strings.ReplaceAll("'use strict';\nconst messages = "+messagesJSON+";\n"+activityJS+"\n"+shellJS, "\r\n", "\n")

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
