package httpmsg

import (
	"net/http"
	"regexp"
	"strings"
)

// Hidden replaces a credential in the traffic log.
const Hidden = "[hidden]"

// credentialName matches header names that usually carry a secret, besides
// the standard Authorization and Cookie headers.
var credentialName = regexp.MustCompile(`(?i)token|secret|password|passwd|api-?key|session|csrf|xsrf|signature`)

// WithoutCredentials returns a copy of s whose credentials are replaced by
// Hidden: cookie and authorization values, and headers named like a token or
// secret. Cookie names and the authorization scheme stay, so the log still
// shows what was sent. Bodies are not touched.
func (s *Snap) WithoutCredentials() *Snap {
	if s == nil {
		return nil
	}
	c := *s
	c.Header = make(http.Header, len(s.Header))
	for name, vals := range s.Header {
		out := make([]string, len(vals))
		for i, v := range vals {
			out[i] = hideCredential(name, v)
		}
		c.Header[name] = out
	}
	return &c
}

func hideCredential(name, v string) string {
	switch http.CanonicalHeaderKey(name) {
	case "Authorization", "Proxy-Authorization":
		if scheme, _, ok := strings.Cut(v, " "); ok {
			return scheme + " " + Hidden
		}
		return Hidden
	case "Cookie":
		pairs := strings.Split(v, ";")
		for i, p := range pairs {
			if k, _, ok := strings.Cut(strings.TrimSpace(p), "="); ok {
				pairs[i] = k + "=" + Hidden
			}
		}
		return strings.Join(pairs, "; ")
	case "Set-Cookie":
		first, attrs, _ := strings.Cut(v, ";")
		if k, _, ok := strings.Cut(first, "="); ok {
			first = k + "=" + Hidden
		}
		if attrs != "" {
			return first + ";" + attrs
		}
		return first
	}
	if credentialName.MatchString(name) {
		return Hidden
	}
	return v
}
