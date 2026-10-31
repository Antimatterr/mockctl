package uimocks

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/Antimatterr/mockctl/internal/events"
	"github.com/Antimatterr/mockctl/internal/rules"
)

func open(t *testing.T) (*Store, *rules.Holder, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mocks.json")
	h := rules.NewHolder()
	s, err := Open(path, h, events.NewBus())
	if err != nil {
		t.Fatal(err)
	}
	return s, h, path
}

func ptr(s string) *string { return &s }

func TestValidation(t *testing.T) {
	s, _, _ := open(t)
	bad := map[string]Input{
		"no host":           {Path: "/x"},
		"relative path":     {Host: "h", Path: "x"},
		"bad kind":          {Kind: "both", Host: "h", Path: "/x"},
		"bad status":        {Host: "h", Path: "/x", Status: 42},
		"request no change": {Kind: "request", Host: "h", Path: "/x"},
		"request status":    {Kind: "request", Host: "h", Path: "/x", Status: 500, Body: ptr("")},
		"resp rm-header":    {Host: "h", Path: "/x", RemoveHeaders: []string{"A"}},
		"pause with body":   {Kind: "pause", Host: "h", Path: "/x", Body: ptr("x")},
		"bad phase":         {Kind: "pause", Host: "h", Path: "/x", Phase: "sometimes"},
		"phase on response": {Host: "h", Path: "/x", Phase: "request"},
	}
	for name, in := range bad {
		if _, err := s.Create(in); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", name, err)
		}
	}
}

func TestCreateNormalizesAndInstalls(t *testing.T) {
	s, h, path := open(t)
	m, err := s.Create(Input{
		Method: "any", Host: " Api.Example.com ", Path: "/App/Api/Items/List?x=1",
		Headers: map[string]string{"content-length": "99", "x-test": "1"}, Body: ptr(`{"a":1}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "m1" || !m.Enabled || m.Kind != KindResponse || m.Status != 200 || m.Method != "" ||
		m.Host != "api.example.com" || m.Path != "/App/Api/Items/List" {
		t.Fatalf("normalized = %+v", m)
	}
	if _, ok := m.Headers["Content-Length"]; ok || m.Headers["X-Test"] != "1" {
		t.Errorf("headers = %v", m.Headers)
	}
	if rs := h.Load().Rules(); len(rs) != 1 || rs[0].Key != "ui/m1" || rs[0].Respond == nil {
		t.Fatalf("rules not installed: %+v", rs)
	}
	p, err := s.Create(Input{Kind: "pause", Host: "h", Path: "/hold"})
	if err != nil || p.Phase != "request" {
		t.Fatalf("pause mock: %+v %v", p, err)
	}

	if _, err := s.SetEnabled("m1", false); err != nil {
		t.Fatal(err)
	}
	if rs := h.Load().Rules(); len(rs) != 1 || rs[0].Key != "ui/m2" {
		t.Errorf("disabled mock still installed: %+v", rs)
	}
	s2, err := Open(path, rules.NewHolder(), events.NewBus())
	if err != nil {
		t.Fatal(err)
	}
	if l := s2.List(); len(l) != 2 || l[0].Enabled || l[1].Phase != "request" {
		t.Errorf("after reopen = %+v", l)
	}
	if m3, _ := s2.Create(Input{Host: "h", Path: "/y"}); m3.ID != "m3" {
		t.Errorf("ids must keep counting after reopen, got %s", m3.ID)
	}
}

func TestUpdateAndDelete(t *testing.T) {
	s, h, _ := open(t)
	m, _ := s.Create(Input{Host: "h", Path: "/x", Body: ptr("one")})
	h.Hits.Hit("ui/" + m.ID)
	u, err := s.Update(m.ID, Input{Kind: "request", Host: "h", Path: "/x", Headers: map[string]string{"X-A": "1"}})
	if err != nil {
		t.Fatal(err)
	}
	if u.Kind != KindRequest || u.Hits != 0 || !u.Enabled || !u.Created.Equal(m.Created) {
		t.Errorf("updated = %+v", u)
	}
	if _, err := s.Update("m9", Input{Host: "h", Path: "/x"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("update unknown: %v", err)
	}
	if err := s.Delete(m.ID); err != nil {
		t.Fatal(err)
	}
	if len(s.List()) != 0 || len(h.Load().Rules()) != 0 {
		t.Error("delete left the mock behind")
	}
}
