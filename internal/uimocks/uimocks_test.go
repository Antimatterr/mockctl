package uimocks

import (
	"errors"
	"path/filepath"
	"strings"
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

// The first switched-on match acts; a later mock it fully covers never does,
// and says which one shadows it.
func TestShadowedMocks(t *testing.T) {
	s, _, _ := open(t)
	add := func(in Input) Mock {
		t.Helper()
		m, err := s.Create(in)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	v1 := add(Input{Label: "V1", Method: "POST", Host: "app.example.com", Path: "/api/List", Body: ptr("1")})
	v2 := add(Input{Label: "V2", Method: "post", Host: "App.example.com", Path: "/api/list", Body: ptr("2")})
	wild := add(Input{Host: "*.example.com", Path: "/api/**", Body: ptr("w")})
	exact := add(Input{Method: "GET", Host: "cdn.example.com", Path: "/api/x/y", Body: ptr("e")})     // covered by the wildcard one
	anyMethod := add(Input{Host: "app.example.com", Path: "/api/list", Body: ptr("a")})               // V1 is POST only
	pause := add(Input{Kind: "pause", Phase: "response", Host: "app.example.com", Path: "/api/list"}) // another kind
	shadow := func() map[string]string {
		out := map[string]string{}
		for _, m := range s.List() {
			out[m.ID] = m.ShadowedBy
		}
		return out
	}
	got := shadow()
	want := map[string]string{v1.ID: "", v2.ID: v1.ID, wild.ID: "", exact.ID: wild.ID, anyMethod.ID: wild.ID, pause.ID: ""}
	for id, w := range want {
		if got[id] != w {
			t.Errorf("%s shadowed by %q, want %q", id, got[id], w)
		}
	}
	// Switch V1 off: V2 answers now.
	if m, _ := s.SetEnabled(v1.ID, false); m.ShadowedBy != "" {
		t.Errorf("a switched-off mock shadowed: %q", m.ShadowedBy)
	}
	if got := shadow(); got[v2.ID] != "" {
		t.Errorf("V2 still shadowed by %q with V1 off", got[v2.ID])
	}
	// A pattern only partly covered is not called shadowed.
	part := add(Input{Host: "*.example.com", Path: "/api/*", Body: ptr("p")})
	s.SetEnabled(wild.ID, false)
	got = shadow()
	if got[part.ID] != "" {
		t.Errorf("a wildcard mock called shadowed by %q", got[part.ID])
	}
	if got[anyMethod.ID] != "" { // V2 is on, but answers POST only
		t.Errorf("an any-method mock shadowed by %q, a POST-only one", got[anyMethod.ID])
	}
}

// Groups: the list order is the order mocks act in, and stays what the
// dashboard shows: the groups in order, then the mocks in no group.
func TestGroups(t *testing.T) {
	s, h, path := open(t)
	ids := func() []string {
		var out []string
		for _, m := range s.List() {
			out = append(out, m.ID+":"+m.Group)
		}
		return out
	}
	str := func(v string) *string { return &v }
	m1, _ := s.Create(Input{Label: "V1", Method: "POST", Host: "h", Path: "/list", Body: ptr("1")})
	m2, _ := s.Create(Input{Label: "V2", Method: "POST", Host: "h", Path: "/list", Body: ptr("2")})
	m3, _ := s.Create(Input{Host: "h", Path: "/other", Body: ptr("3")})

	launch, err := s.CreateGroup("  Launch fails ")
	if err != nil || launch.Name != "Launch fails" {
		t.Fatalf("CreateGroup = %+v %v", launch, err)
	}
	if _, err := s.CreateGroup("launch FAILS"); !errors.Is(err, ErrInvalid) {
		t.Errorf("a second group with the same name: %v", err)
	}
	if _, err := s.CreateGroup(" "); !errors.Is(err, ErrInvalid) {
		t.Errorf("a group without a name: %v", err)
	}
	hib, _ := s.CreateGroup("Hibernate")

	// Moving V2 into the first group puts it in front of V1: V2 answers now.
	if _, err := s.Update(m2.ID, Input{Label: "V2", Method: "POST", Host: "h", Path: "/list", Body: ptr("2"), Group: str(launch.ID)}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ids(), " "); got != "m2:g1 m1: m3:" {
		t.Fatalf("after moving m2 into g1: %s", got)
	}
	if rs := h.Load().Rules(); rs[0].Key != "ui/m2" {
		t.Errorf("the first rule is %s; the list order must be the order mocks act in", rs[0].Key)
	}
	if l := s.List(); l[1].ShadowedBy != "m2" {
		t.Errorf("V1 should now be shadowed by V2: %+v", l[1])
	}
	// An update that leaves the group out keeps it.
	if m, _ := s.Update(m2.ID, Input{Label: "V2b", Method: "POST", Host: "h", Path: "/list", Body: ptr("2")}); m.Group != launch.ID {
		t.Errorf("an update without group moved the mock out: %+v", m)
	}
	// New mocks can go straight into a group, at its end.
	m4, err := s.Create(Input{Host: "h", Path: "/four", Body: ptr("4"), Group: str(hib.ID)})
	if err != nil || m4.Group != hib.ID {
		t.Fatalf("create in a group: %+v %v", m4, err)
	}
	if _, err := s.Create(Input{Host: "h", Path: "/x", Body: ptr("x"), Group: str("g99")}); !errors.Is(err, ErrInvalid) {
		t.Errorf("create in an unknown group: %v", err)
	}
	if got := strings.Join(ids(), " "); got != "m2:g1 m4:g2 m1: m3:" {
		t.Fatalf("after create in g2: %s", got)
	}

	// A drag: groups swapped, m3 into g1 in front of m2.
	err = s.Layout([]string{hib.ID, launch.ID}, []LayoutItem{{m4.ID, hib.ID}, {m3.ID, launch.ID}, {m2.ID, launch.ID}, {m1.ID, ""}})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ids(), " "); got != "m4:g2 m3:g1 m2:g1 m1:" {
		t.Fatalf("after Layout: %s", got)
	}
	for name, bad := range map[string][]LayoutItem{
		"a mock missing": {{m4.ID, hib.ID}, {m3.ID, ""}, {m2.ID, ""}},
		"a mock twice":   {{m4.ID, ""}, {m4.ID, ""}, {m2.ID, ""}, {m1.ID, ""}},
		"unknown group":  {{m4.ID, "g9"}, {m3.ID, ""}, {m2.ID, ""}, {m1.ID, ""}},
	} {
		if err := s.Layout([]string{hib.ID, launch.ID}, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// Switch a whole group off and on.
	if ch, _ := s.SetGroupEnabled(launch.ID, false); len(ch) != 2 {
		t.Errorf("switched off %d mocks, want 2", len(ch))
	}
	for _, m := range s.List() {
		if m.Group == launch.ID && m.Enabled {
			t.Errorf("%s still on", m.ID)
		}
	}
	s.SetGroupEnabled(launch.ID, true)

	// Deleting a group keeps its mocks, in the same order.
	if err := s.DeleteGroup(hib.ID); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(ids(), " "); got != "m3:g1 m2:g1 m4: m1:" {
		t.Fatalf("after deleting g2: %s", got)
	}
	if g, err := s.RenameGroup(launch.ID, "Launch errors"); err != nil || g.Name != "Launch errors" {
		t.Errorf("rename: %+v %v", g, err)
	}

	// Everything survives a reopen.
	s2, err := Open(path, rules.NewHolder(), events.NewBus())
	if err != nil {
		t.Fatal(err)
	}
	if g := s2.Groups(); len(g) != 1 || g[0].Name != "Launch errors" {
		t.Errorf("groups after reopen: %+v", g)
	}
	var got []string
	for _, m := range s2.List() {
		got = append(got, m.ID+":"+m.Group)
	}
	if strings.Join(got, " ") != "m3:g1 m2:g1 m4: m1:" {
		t.Errorf("order after reopen: %v", got)
	}
	if g, _ := s2.CreateGroup("Next"); g.ID != "g3" {
		t.Errorf("group ids must keep counting after reopen, got %s", g.ID)
	}
}

// Switching a group on brings on what can act: of two versions of one mock,
// only one; a broader mock after a specific one, both.
func TestGroupSwitchSkipsMocksThatCouldNotAct(t *testing.T) {
	s, _, _ := open(t)
	g, _ := s.CreateGroup("Resource list")
	str := func(v string) *string { return &v }
	add := func(label, path string, on bool) Mock {
		t.Helper()
		m, err := s.Create(Input{Label: label, Method: "POST", Host: "h", Path: path, Body: ptr(label), Group: str(g.ID), Enabled: &on})
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	enabled := func() string {
		var on []string
		for _, m := range s.List() {
			if m.Enabled {
				on = append(on, m.Label)
			}
		}
		return strings.Join(on, " ")
	}
	add("V1", "/list", false)
	add("V2", "/list", false)
	add("slow", "/launch/slow", false)
	add("any launch", "/launch/*", false)
	if _, err := s.SetGroupEnabled(g.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := enabled(); got != "V1 slow any launch" {
		t.Fatalf("group on = %q, want V1 (not V2), and both launch mocks", got)
	}

	// The version chosen before stays chosen.
	s.SetGroupEnabled(g.ID, false)
	l := s.List()
	s.SetEnabled(l[1].ID, true) // V2
	s.SetGroupEnabled(g.ID, true)
	if got := enabled(); got != "V2 slow any launch" {
		t.Fatalf("group on with V2 chosen = %q, want V2 kept and V1 left off", got)
	}
	if got := enabled(); strings.Contains(got, "V1") {
		t.Error("V1 came on and would hide V2")
	}
}
