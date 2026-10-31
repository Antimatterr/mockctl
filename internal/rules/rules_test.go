package rules

import (
	"net/http/httptest"
	"testing"
)

func TestGlob(t *testing.T) {
	cases := []struct {
		pattern, in string
		want        bool
	}{
		{"*.example.com", "api.example.com", true},
		{"*.example.com", "example.com", false},
		{"*.example*.com", "staging.examplecorp.com", true},
		{"/files/downloads/*", "/files/downloads/abc.zip", true},
		{"/files/downloads/*", "/files/downloads/a/b", false},
		{"/files/**", "/files/downloads/a/b", true},
		{"/a?c", "/abc", true},
		{"/a.c", "/abc", false}, // dots are literal
	}
	for _, c := range cases {
		g, err := compileGlob(c.pattern, globPath, true)
		if err != nil {
			t.Fatal(err)
		}
		if got := g.Match(c.in); got != c.want {
			t.Errorf("%q ~ %q = %v, want %v", c.pattern, c.in, got, c.want)
		}
	}
}

func TestCompileAndMatch(t *testing.T) {
	bad := [][]*Rule{
		{{Key: "a", Host: "h", Path: "/x"}},                                        // no action
		{{Key: "a", Host: "h", Path: "/x", Pause: "request", Respond: &Respond{}}}, // two actions
		{{Key: "a", Host: "h", Path: "/x", Pause: "sometimes"}},
		{{Key: "a", Host: "", Path: "/x", Pause: "request"}},
		{{Key: "a", Host: "h", Path: "x", Pause: "request"}},
	}
	for i, rs := range bad {
		if _, err := Compile(rs); err == nil {
			t.Errorf("case %d: expected an error", i)
		}
	}

	set, err := Compile([]*Rule{
		{Key: "ui/m1", Method: "POST", Host: "*.example.com", Path: "/app/api/items/list", Respond: &Respond{}},
		{Key: "ui/m2", Host: "staging.examplecorp.com", Path: "/**", Pause: "both"},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := set.Rules()[0]
	req := httptest.NewRequest("POST", "https://Api.Example.com/App/Api/Items/List?x=1", nil)
	if !r.Matches(req) {
		t.Error("method/host/path (case-insensitive, query ignored) should match")
	}
	if r.Matches(httptest.NewRequest("GET", "https://api.example.com/App/Api/Items/List", nil)) {
		t.Error("method filter ignored")
	}
	if !set.InterceptsHost("api.example.com") || !set.InterceptsHost("staging.examplecorp.com") || set.InterceptsHost("example.org") {
		t.Error("InterceptsHost is off")
	}
	if p := set.Rules()[1]; !p.PausesRequest() || !p.PausesResponse() {
		t.Error("pause both should pause both phases")
	}
}

func TestHolderAndCounters(t *testing.T) {
	h := NewHolder()
	if len(h.Load().Rules()) != 0 || h.Load().InterceptsHost("x") {
		t.Fatal("a new holder must be empty")
	}
	h.Hits.Hit("ui/m1")
	h.Hits.Hit("ui/m1")
	if h.Hits.Get("ui/m1") != 2 {
		t.Error("hits not counted")
	}
	h.Hits.Reset("ui/m1")
	if h.Hits.Get("ui/m1") != 0 {
		t.Error("reset did not clear")
	}
}
