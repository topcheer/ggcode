// Package shareurl removes the credentials a tunnel share URL carries in its
// query (auth_ticket / renew_token / kx_pub) and fragment (#token). The full
// URL is what the phone opens; everything that leaves the seat for a model, a
// transcript, an export or a LAN peer gets the redacted form.
package shareurl

import (
	"net/url"
	"regexp"
	"strings"
)

// secretParams are the query parameters a share URL must not disclose.
var secretParams = []string{"auth_ticket", "renew_token", "kx_pub"}

// secretRe is the fallback for text that does not parse as a URL (same shape
// as the tui2 projection's redaction).
var secretRe = regexp.MustCompile(`[?&]?(?:auth_ticket|renew_token|kx_pub|#token)=[^\s&#]*`)

// Redact returns raw with the secret query parameters and the #token fragment
// removed; a URL without them is returned unchanged. Text that does not parse
// as a URL is cleaned with the pattern fallback.
func Redact(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return raw
	}
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
		q := u.Query()
		changed := false
		for _, k := range secretParams {
			if q.Has(k) {
				q.Del(k)
				changed = true
			}
		}
		if u.Fragment != "" {
			u.Fragment = ""
			changed = true
		}
		if !changed {
			return raw
		}
		u.RawQuery = q.Encode()
		return u.String()
	}
	return secretRe.ReplaceAllString(raw, "")
}
