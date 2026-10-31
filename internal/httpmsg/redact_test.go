package httpmsg

import (
	"net/http"
	"testing"
)

func TestWithoutCredentials(t *testing.T) {
	s := &Snap{Header: http.Header{
		"Authorization":       {"Bearer eyJhbGciOi.secret"},
		"Proxy-Authorization": {"opaque"},
		"Cookie":              {"sid=abc123; theme=dark"},
		"Set-Cookie":          {"sid=abc123; Path=/; HttpOnly", "plain"},
		"X-Csrf-Token":        {"t0k3n"},
		"X-Api-Key":           {"k3y"},
		"Content-Type":        {"application/json"},
	}, Body: []byte(`{"token":"in the body stays"}`)}
	got := s.WithoutCredentials()
	for name, want := range map[string][]string{
		"Authorization":       {"Bearer [hidden]"},
		"Proxy-Authorization": {"[hidden]"},
		"Cookie":              {"sid=[hidden]; theme=[hidden]"},
		"Set-Cookie":          {"sid=[hidden]; Path=/; HttpOnly", "plain"},
		"X-Csrf-Token":        {"[hidden]"},
		"X-Api-Key":           {"[hidden]"},
		"Content-Type":        {"application/json"},
	} {
		if g := got.Header[name]; len(g) != len(want) || (len(g) > 0 && g[0] != want[0]) || (len(g) > 1 && g[1] != want[1]) {
			t.Errorf("%s = %q, want %q", name, g, want)
		}
	}
	if s.Header.Get("Cookie") != "sid=abc123; theme=dark" {
		t.Error("the original snapshot was changed")
	}
	if string(got.Body) != string(s.Body) {
		t.Error("the body changed")
	}
	if (*Snap)(nil).WithoutCredentials() != nil {
		t.Error("nil snapshot")
	}
}
