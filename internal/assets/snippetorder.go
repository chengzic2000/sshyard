package assets

import (
	"slices"
	"strings"
)

// rankOf maps each name in order to its place, from 1; a name not in
// order has none (0).
func rankOf(order []string) map[string]int {
	rank := make(map[string]int, len(order))
	for i, x := range order {
		rank[x] = i + 1
	}
	return rank
}

// byRank orders what has a rank before what has none, by rank; 0 when
// that leaves them equal.
func byRank(i, j int) int {
	switch {
	case i == j:
		return 0
	case i == 0:
		return 1
	case j == 0:
		return -1
	}
	return i - j
}

// sortedSnippets are the entries in display order: the default group
// first, then the named groups by snippetGroupOrder, then those not in it
// by name; within a group by snippetOrder, then by name. The entries of a
// group are always together.
func (s *Store) sortedSnippets() []Snippet {
	out := slices.Clone(s.snippets)
	groups, ids := rankOf(s.snippetGroupOrder), rankOf(s.snippetOrder)
	slices.SortStableFunc(out, func(a, b Snippet) int {
		if a.Group != b.Group {
			switch {
			case a.Group == "":
				return -1
			case b.Group == "":
				return 1
			}
			if c := byRank(groups[a.Group], groups[b.Group]); c != 0 {
				return c
			}
			if c := strings.Compare(strings.ToLower(a.Group), strings.ToLower(b.Group)); c != 0 {
				return c
			}
			return strings.Compare(a.Group, b.Group)
		}
		if c := byRank(ids[a.ID], ids[b.ID]); c != 0 {
			return c
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

// snippetIDs are the IDs of entries, in their order.
func snippetIDs(ns []Snippet) []string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = n.ID
	}
	return out
}

// snippetGroupNames are the named groups of entries, in their order.
func snippetGroupNames(ns []Snippet) []string {
	var out []string
	for _, n := range ns {
		if n.Group != "" && !slices.Contains(out, n.Group) {
			out = append(out, n.Group)
		}
	}
	return out
}

// tidySnippetOrder writes a manual order down again in full once there is
// one, dropping entries and groups gone and placing new ones after the
// others of their group.
func (s *Store) tidySnippetOrder() {
	if len(s.snippetOrder) == 0 && len(s.snippetGroupOrder) == 0 {
		return
	}
	sorted := s.sortedSnippets()
	if len(s.snippetOrder) > 0 {
		s.snippetOrder = snippetIDs(sorted)
	}
	if len(s.snippetGroupOrder) > 0 {
		s.snippetGroupOrder = snippetGroupNames(sorted)
	}
}

// MoveSnippet places the entry id immediately before or after target,
// saving the full display order. Placed beside an entry of another group,
// it goes into that group.
func (s *Store) MoveSnippet(id, target string, after bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, j := s.snippetIndex(id), s.snippetIndex(target)
	if i < 0 || j < 0 {
		return ErrNotFound
	}
	if id == target {
		return nil
	}
	sorted := s.sortedSnippets()
	order := slices.DeleteFunc(snippetIDs(sorted), func(x string) bool { return x == id })
	to := slices.Index(order, target)
	if after {
		to++
	}
	order = slices.Insert(order, to, id)
	group := s.snippets[j].Group
	if s.snippets[i].Group == group && slices.Equal(order, snippetIDs(sorted)) {
		return nil
	}
	return s.commit(func() {
		s.snippets[i].Group = group
		s.snippetOrder = order
	})
}

// MoveSnippetToGroup puts the entry id last in group, "" the default one.
func (s *Store) MoveSnippetToGroup(id, group string) error {
	group = strings.TrimSpace(group)
	if err := ValidateSnippetGroup(group); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.snippetIndex(id)
	if i < 0 {
		return ErrNotFound
	}
	if s.snippets[i].Group == group {
		return nil
	}
	return s.commit(func() {
		s.snippets[i].Group = group
		if len(s.snippetOrder) > 0 {
			// Unranked, it goes after the others of its new group.
			s.snippetOrder = slices.DeleteFunc(slices.Clone(s.snippetOrder), func(x string) bool { return x == id })
		}
	})
}

// MoveSnippetGroup places the named group name immediately before or
// after target, saving the full order of the named groups. The default
// group always comes first and does not move.
func (s *Store) MoveSnippetGroup(name, target string, after bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	groups := snippetGroupNames(s.sortedSnippets())
	if name == "" || target == "" || !slices.Contains(groups, name) || !slices.Contains(groups, target) {
		return ErrNotFound
	}
	if name == target {
		return nil
	}
	order := slices.DeleteFunc(slices.Clone(groups), func(g string) bool { return g == name })
	to := slices.Index(order, target)
	if after {
		to++
	}
	order = slices.Insert(order, to, name)
	if slices.Equal(order, groups) {
		return nil
	}
	return s.commit(func() { s.snippetGroupOrder = order })
}

// restoreSnippetOrder takes a backup's manual order of its entries and
// groups: only distinct entries and groups of that backup. They lead,
// followed by this device's others in their current order. A backup
// without an order keeps this device's.
func (s *Store) restoreSnippetOrder(in Snapshot) error {
	ids, groups := map[string]bool{}, map[string]bool{}
	for _, n := range in.Snippets {
		ids[n.ID] = true
		if g := strings.TrimSpace(n.Group); g != "" {
			groups[g] = true
		}
	}
	current := s.sortedSnippets()
	if len(in.SnippetOrder) > 0 {
		order, err := leading(in.SnippetOrder, ids, snippetIDs(current), "snippetOrder")
		if err != nil {
			return err
		}
		s.snippetOrder = order
	}
	if len(in.SnippetGroupOrder) > 0 {
		order, err := leading(in.SnippetGroupOrder, groups, snippetGroupNames(current), "snippetGroupOrder")
		if err != nil {
			return err
		}
		s.snippetGroupOrder = order
	}
	s.tidySnippetOrder()
	return nil
}

// leading is first, distinct names all in known, followed by the rest of
// current; a name repeated or unknown is a FieldError of field.
func leading(first []string, known map[string]bool, current []string, field string) ([]string, error) {
	seen := make(map[string]bool, len(first))
	for _, x := range first {
		if seen[x] || !known[x] {
			return nil, &FieldError{Field: field, Reason: "invalid"}
		}
		seen[x] = true
	}
	out := slices.Clone(first)
	for _, x := range current {
		if !seen[x] {
			out = append(out, x)
		}
	}
	return out, nil
}
