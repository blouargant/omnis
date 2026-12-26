package secrets

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

const redacted = "[hidden]"

var (
	ansiRE = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)
	b64RE  = regexp.MustCompile(`[A-Za-z0-9+/_-]{4,}={0,2}`)
	hexRE  = regexp.MustCompile(`(?:[0-9A-Fa-f]{2}[\s:]*){3,}`)
)

// redact removes a password from a command's output, in clear and in the
// encodings programs commonly print (URL, JSON, base64 — including inside a
// longer value such as a Basic header — and hexadecimal). It catches accidents;
// what stops a command made to leak the password is the user's approval.
func redact(out, secret string) string {
	out = ansiRE.ReplaceAllString(out, "")
	if secret == "" {
		return out
	}
	js, _ := json.Marshal(secret)
	forms := []string{secret, url.QueryEscape(secret), url.PathEscape(secret), strings.Trim(string(js), `"`)}
	sort.Slice(forms, func(i, j int) bool { return len(forms[i]) > len(forms[j]) })
	for _, f := range forms {
		out = strings.ReplaceAll(out, f, redacted)
	}
	out = b64RE.ReplaceAllStringFunc(out, func(tok string) string {
		std := strings.TrimRight(strings.NewReplacer("-", "+", "_", "/").Replace(tok), "=")
		// The token may start in the middle of a group: try the four offsets.
		for off := 0; off < 4 && off < len(std); off++ {
			part := std[off:]
			if len(part)%4 == 1 {
				part = part[:len(part)-1]
			}
			if b, err := base64.RawStdEncoding.DecodeString(part); err == nil && strings.Contains(string(b), secret) {
				return redacted
			}
		}
		return tok
	})
	return hexRE.ReplaceAllStringFunc(out, func(tok string) string {
		b, err := hex.DecodeString(strings.NewReplacer(" ", "", ":", "", "\n", "", "\t", "").Replace(tok))
		if err == nil && strings.Contains(string(b), secret) {
			return redacted
		}
		return tok
	})
}
