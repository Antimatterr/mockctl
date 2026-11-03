package uimocks

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// A Group is a named, ordered set of mocks: the dashboard shows it as a
// folder, and switches its mocks on and off together.
//
// The list order is the order mocks act in ("higher in the list wins"), and
// it always matches what the dashboard shows: the groups in their order, each
// with its mocks in order, then the mocks in no group. arrangeLocked keeps the
// list that way after every change.
type Group struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// LayoutItem places one mock: its group ("" for none), in list order.
type LayoutItem struct {
	ID    string `json:"id"`
	Group string `json:"group"`
}

const maxGroupName = 60

func (s *Store) Groups() []Group {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Group, 0, len(s.groups))
	for _, g := range s.groups {
		out = append(out, *g)
	}
	return out
}

func (s *Store) findGroup(id string) *Group {
	for _, g := range s.groups {
		if g.ID == id {
			return g
		}
	}
	return nil
}

// FindGroup finds a group by id or (case-insensitive) name.
func (s *Store) FindGroup(idOrName string) (Group, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.groups {
		if g.ID == idOrName || strings.EqualFold(g.Name, idOrName) {
			return *g, true
		}
	}
	return Group{}, false
}

func (s *Store) checkGroupName(name, except string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return "", invalid("a group needs a name")
	case len([]rune(name)) > maxGroupName:
		return "", invalid("a group name is at most %d characters", maxGroupName)
	}
	for _, g := range s.groups {
		if g.ID != except && strings.EqualFold(g.Name, name) {
			return "", invalid("there is a group named %q already", g.Name)
		}
	}
	return name, nil
}

// CreateGroup adds an empty group after the others.
func (s *Store) CreateGroup(name string) (Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	name, err := s.checkGroupName(name, "")
	if err != nil {
		return Group{}, err
	}
	s.groupSeq++
	g := &Group{ID: fmt.Sprintf("g%d", s.groupSeq), Name: name}
	s.groups = append(s.groups, g)
	if _, err := s.commitLocked(nil); err != nil {
		return Group{}, err
	}
	return *g, nil
}

func (s *Store) RenameGroup(id, name string) (Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g := s.findGroup(id)
	if g == nil {
		return Group{}, fmt.Errorf("%w: group %s", ErrNotFound, id)
	}
	name, err := s.checkGroupName(name, id)
	if err != nil {
		return Group{}, err
	}
	g.Name = name
	if _, err := s.commitLocked(nil); err != nil {
		return Group{}, err
	}
	return *g, nil
}

// DeleteGroup removes a group but keeps its mocks: they join the mocks in no
// group, at the front, so the order mocks act in does not change.
func (s *Store) DeleteGroup(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.groups, func(g *Group) bool { return g.ID == id })
	if i < 0 {
		return fmt.Errorf("%w: group %s", ErrNotFound, id)
	}
	s.groups = slices.Delete(s.groups, i, i+1)
	for _, m := range s.mocks {
		if m.Group == id {
			m.Group = ""
		}
	}
	s.arrangeLocked()
	_, err := s.commitLocked(nil)
	return err
}

// SetGroupEnabled switches a group's mocks off, or on, and returns the ones
// that changed. Switching on leaves off any mock that could never act next to
// the group's other switched-on mocks: one an earlier one covers (of V1 and
// V2, only V1 comes on), or one that would cover a later one already on (the
// version chosen before stays chosen). A broader mock after a specific one
// (/launch/* after /launch/slow) does come on: it handles the other requests.
func (s *Store) SetGroupEnabled(id string, on bool) ([]Mock, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.findGroup(id) == nil {
		return nil, fmt.Errorf("%w: group %s", ErrNotFound, id)
	}
	var members []*Mock
	for _, m := range s.mocks {
		if m.Group == id {
			members = append(members, m)
		}
	}
	idle := func(i int) bool { // would members[i] never act, beside the members that are on?
		for j, a := range members {
			if j != i && a.Enabled && ((j < i && covers(a, members[i])) || (j > i && covers(members[i], a))) {
				return true
			}
		}
		return false
	}
	var changed []*Mock
	now := time.Now().UTC()
	for i, m := range members {
		if m.Enabled == on || (on && idle(i)) {
			continue
		}
		m.Enabled, m.Updated = on, now
		changed = append(changed, m)
	}
	if _, err := s.commitLocked(nil); err != nil {
		return nil, err
	}
	out := make([]Mock, 0, len(changed))
	for _, m := range changed {
		out = append(out, s.withHits(m))
	}
	return out, nil
}

// Layout rearranges everything at once, as the dashboard does after a drag:
// groups is every group id in order, mocks every mock in list order with its
// group. Anything missing, repeated or unknown is refused.
func (s *Store) Layout(groups []string, mocks []LayoutItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(groups) != len(s.groups) || len(mocks) != len(s.mocks) {
		return invalid("the layout must list every group and every mock once (the list may have changed: reload)")
	}
	newGroups := make([]*Group, 0, len(groups))
	for _, id := range groups {
		g := s.findGroup(id)
		if g == nil || slices.Contains(newGroups, g) {
			return invalid("group %q is unknown or listed twice", id)
		}
		newGroups = append(newGroups, g)
	}
	newMocks := make([]*Mock, 0, len(mocks))
	for _, it := range mocks {
		m := s.find(it.ID)
		if m == nil || slices.Contains(newMocks, m) {
			return invalid("mock %q is unknown or listed twice", it.ID)
		}
		if it.Group != "" && s.findGroup(it.Group) == nil {
			return invalid("group %q is unknown", it.Group)
		}
		newMocks = append(newMocks, m)
	}
	for i, m := range newMocks {
		m.Group = mocks[i].Group
	}
	s.groups, s.mocks = newGroups, newMocks
	s.arrangeLocked()
	_, err := s.commitLocked(nil)
	return err
}

// arrangeLocked orders the list as shown: by group, in group order, then the
// mocks in no group; mocks keep their order otherwise. A mock whose group is
// gone joins the ones in no group.
func (s *Store) arrangeLocked() {
	rank := map[string]int{}
	for i, g := range s.groups {
		rank[g.ID] = i
	}
	for _, m := range s.mocks {
		if _, ok := rank[m.Group]; !ok {
			m.Group = ""
		}
	}
	none := len(s.groups)
	slices.SortStableFunc(s.mocks, func(a, b *Mock) int {
		ra, ok := rank[a.Group]
		if !ok {
			ra = none
		}
		rb, ok := rank[b.Group]
		if !ok {
			rb = none
		}
		return ra - rb
	})
}

// setGroupLocked puts m in group (or none, for ""), at the end of it.
func (s *Store) setGroupLocked(m *Mock, group string) error {
	if group != "" && s.findGroup(group) == nil {
		return invalid("group %q is unknown", group)
	}
	if m.Group == group {
		return nil
	}
	m.Group = group
	if i := slices.Index(s.mocks, m); i >= 0 { // to the end, then into place
		s.mocks = append(slices.Delete(s.mocks, i, i+1), m)
	}
	s.arrangeLocked()
	return nil
}
