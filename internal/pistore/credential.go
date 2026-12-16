package pistore

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// DpopJWK mirrors the ECDSA P-256 JWK that Pi stores under auth.json["google-ai-ultra"].dpopKey.
type DpopJWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
	D   string `json:"d"`
}

func (k DpopJWK) Valid() bool {
	return strings.TrimSpace(k.Kty) != "" &&
		strings.TrimSpace(k.Crv) != "" &&
		strings.TrimSpace(k.X) != "" &&
		strings.TrimSpace(k.Y) != "" &&
		strings.TrimSpace(k.D) != ""
}

// PublicThumbprint computes a 16-hex-char RFC 7638 JWK SHA-256 thumbprint prefix over the
// public coordinates (crv, kty, x, y). It never includes the private scalar d.
func (k DpopJWK) PublicThumbprint() string {
	if strings.TrimSpace(k.Kty) == "" || strings.TrimSpace(k.Crv) == "" ||
		strings.TrimSpace(k.X) == "" || strings.TrimSpace(k.Y) == "" {
		return ""
	}
	type canonicalECPublicJWK struct {
		Crv string `json:"crv"`
		Kty string `json:"kty"`
		X   string `json:"x"`
		Y   string `json:"y"`
	}
	raw, err := json.Marshal(canonicalECPublicJWK{
		Crv: strings.TrimSpace(k.Crv),
		Kty: strings.TrimSpace(k.Kty),
		X:   strings.TrimSpace(k.X),
		Y:   strings.TrimSpace(k.Y),
	})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:16]
}

// OAuthCredential represents Pi's machine-bound google-ai-ultra entry in auth.json.
// Extra preserves any additional fields Pi may store without losing them on round-trip.
type OAuthCredential struct {
	Type      string                     `json:"type"`
	Access    string                     `json:"access"`
	Refresh   string                     `json:"refresh"`
	Expires   int64                      `json:"expires"`
	DpopKey   DpopJWK                    `json:"dpopKey"`
	DpopNonce string                     `json:"dpopNonce,omitempty"`
	Extra     map[string]json.RawMessage `json:"-"`
}

func (c *OAuthCredential) UnmarshalJSON(data []byte) error {
	type plain struct {
		Type      string  `json:"type"`
		Access    string  `json:"access"`
		Refresh   string  `json:"refresh"`
		Expires   float64 `json:"expires"`
		DpopKey   DpopJWK `json:"dpopKey"`
		DpopNonce string  `json:"dpopNonce"`
	}
	var p plain
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(data, &all); err != nil {
		return err
	}
	for _, known := range []string{"type", "access", "refresh", "expires", "dpopKey", "dpopNonce"} {
		delete(all, known)
	}
	if len(all) == 0 {
		all = nil
	}
	expiresMs := int64(p.Expires)
	if expiresMs > 0 && expiresMs < 100_000_000_000 {
		expiresMs *= 1000
	}
	*c = OAuthCredential{
		Type:      strings.TrimSpace(p.Type),
		Access:    strings.TrimSpace(p.Access),
		Refresh:   strings.TrimSpace(p.Refresh),
		Expires:   expiresMs,
		DpopKey:   p.DpopKey,
		DpopNonce: strings.TrimSpace(p.DpopNonce),
		Extra:     all,
	}
	return nil
}

func (c OAuthCredential) MarshalJSON() ([]byte, error) {
	out := make(map[string]any, len(c.Extra)+6)
	for k, v := range c.Extra {
		out[k] = v
	}
	typ := strings.TrimSpace(c.Type)
	if typ == "" {
		typ = "oauth"
	}
	out["type"] = typ
	out["access"] = c.Access
	out["refresh"] = c.Refresh
	out["expires"] = c.Expires
	out["dpopKey"] = c.DpopKey
	if strings.TrimSpace(c.DpopNonce) != "" {
		out["dpopNonce"] = c.DpopNonce
	} else {
		delete(out, "dpopNonce")
	}
	return json.Marshal(out)
}

func (c OAuthCredential) Validate() error {
	if !strings.EqualFold(strings.TrimSpace(c.Type), "oauth") {
		return errors.New("credential type must be oauth")
	}
	if strings.TrimSpace(c.Access) == "" {
		return errors.New("credential access token is missing")
	}
	if strings.TrimSpace(c.Refresh) == "" {
		return errors.New("credential refresh token is missing")
	}
	if c.Expires <= 0 {
		return errors.New("credential expiry is missing")
	}
	if !c.DpopKey.Valid() {
		return errors.New("credential DPoP ECDSA P-256 key is incomplete")
	}
	return nil
}

// Fingerprint returns a stable non-secret key identifying this credential grant:
// the DPoP public key thumbprint when valid, else a truncated SHA-256 of the refresh token.
func (c OAuthCredential) Fingerprint() string {
	if thumb := c.DpopKey.PublicThumbprint(); thumb != "" {
		return thumb
	}
	if strings.TrimSpace(c.Refresh) != "" {
		sum := sha256.Sum256([]byte(strings.TrimSpace(c.Refresh)))
		return hex.EncodeToString(sum[:])[:16]
	}
	return ""
}

func (c OAuthCredential) ExpiresTime() time.Time {
	if c.Expires <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(c.Expires).UTC()
}

func (c OAuthCredential) AccessTokenValid(now time.Time, minLead time.Duration) bool {
	exp := c.ExpiresTime()
	return !exp.IsZero() && exp.After(now.Add(minLead))
}

// OfflineIdentity extracts email and subject strictly from local JSON fields or local JWT claims
// without making any network calls or reusing OAuth tokens outside Pi.
func OfflineIdentity(cred OAuthCredential) (email, subject string) {
	readExtraString := func(keys ...string) string {
		for _, k := range keys {
			raw, ok := cred.Extra[k]
			if !ok {
				continue
			}
			var s string
			if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
		return ""
	}
	email = readExtraString("email", "account_email", "user_email")
	subject = readExtraString("sub", "subject", "account_id", "user_id")
	if rawIDToken := readExtraString("id_token", "idToken"); rawIDToken != "" {
		e, sub := parseJWTClaimsOffline(rawIDToken)
		if email == "" && looksLikeEmail(e) {
			email = e
		}
		if subject == "" && sub != "" {
			subject = sub
		}
	}
	if email != "" && !looksLikeEmail(email) {
		email = ""
	}
	return email, subject
}

func parseJWTClaimsOffline(token string) (email, sub string) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return "", ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", ""
	}
	var claims struct {
		Email string `json:"email"`
		Sub   string `json:"sub"`
	}
	if json.Unmarshal(payload, &claims) != nil {
		return "", ""
	}
	return strings.TrimSpace(claims.Email), strings.TrimSpace(claims.Sub)
}

func looksLikeEmail(value string) bool {
	value = strings.TrimSpace(value)
	at := strings.IndexByte(value, '@')
	if at <= 0 || at != strings.LastIndexByte(value, '@') {
		return false
	}
	domain := value[at+1:]
	dot := strings.LastIndexByte(domain, '.')
	return dot > 0 && dot < len(domain)-1 && !strings.ContainsAny(value, " \t\r\n")
}

// FormatProfileID builds a safe filename-compatible identifier from a fingerprint.
func FormatProfileID(fingerprint string) string {
	clean := strings.ToLower(strings.TrimSpace(fingerprint))
	var b strings.Builder
	for _, r := range clean {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	short := b.String()
	if len(short) > 12 {
		short = short[:12]
	}
	if short == "" {
		short = fmt.Sprintf("%d", time.Now().UTC().UnixNano()%1_000_000_000)
	}
	return "ultra-" + short
}
