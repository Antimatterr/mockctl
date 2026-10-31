package actions

import (
	"net/http"

	"github.com/Antimatterr/mockctl/internal/rules"
)

// RewriteRequest applies a request mock: headers are removed, then set, and
// the body is replaced when the mock has one. It returns the body to send.
func RewriteRequest(req *http.Request, body []byte, rw *rules.Rewrite) []byte {
	for _, k := range rw.RemoveHeaders {
		req.Header.Del(k)
	}
	for k, v := range rw.SetHeaders {
		req.Header.Set(k, v)
	}
	if rw.Body != nil {
		return []byte(*rw.Body)
	}
	return body
}
