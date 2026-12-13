package assets

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

func snippetOrder(s *Store) []string {
	var out []string
	for _, n := range s.Snippets() {
		out = append(out, n.Group+"/"+n.Name)
	}
	return out
}

func checkSnippetOrder(t *testing.T, s *Store, want ...string) {
	t.Helper()
	if got := snippetOrder(s); !slices.Equal(got, want) {
		t.Fatalf("snippet order %q, want %q", got, want)
	}
}

func addSnippets(t *testing.T, s *Store, entries ...[2]string) map[string]string {
	t.Helper()
	ids := map[string]string{}
	for _, e := range entries {
		n, err := s.SaveSnippet(Snippet{Group: e[0], Name: e[1]})
		if err != nil {
			t.Fatal(err)
		}
		ids[e[1]] = n.ID
	}
	return ids
}

func TestSnippetOrderPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hosts.json")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ids := addSnippets(t, s, [2]string{"ops", "c"}, [2]string{"", "z"}, [2]string{"dev", "b"}, [2]string{"ops", "a"}, [2]string{"", "y"})
	// Until moved: the default group first, then groups and entries by name.
	checkSnippetOrder(t, s, "/y", "/z", "dev/b", "ops/a", "ops/c")

	for _, tc := range []struct {
		from, to string
		after    bool
		want     []string
	}{
		{"c", "a", false, []string{"/y", "/z", "dev/b", "ops/c", "ops/a"}},
		{"y", "z", true, []string{"/z", "/y", "dev/b", "ops/c", "ops/a"}},
		{"y", "y", false, []string{"/z", "/y", "dev/b", "ops/c", "ops/a"}},
		// Beside an entry of another group, it goes into that group.
		{"b", "c", true, []string{"/z", "/y", "ops/c", "ops/b", "ops/a"}},
	} {
		if err := s.MoveSnippet(ids[tc.from], ids[tc.to], tc.after); err != nil {
			t.Fatal(err)
		}
		checkSnippetOrder(t, s, tc.want...)
	}
	if err := s.MoveSnippetToGroup(ids["z"], "dev"); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveSnippetToGroup(ids["a"], "dev"); err != nil {
		t.Fatal(err)
	}
	checkSnippetOrder(t, s, "/y", "dev/z", "dev/a", "ops/c", "ops/b")
	if err := s.MoveSnippetGroup("ops", "dev", false); err != nil {
		t.Fatal(err)
	}
	checkSnippetOrder(t, s, "/y", "ops/c", "ops/b", "dev/z", "dev/a")

	// New entries go after the others of their group; one edited into
	// another group goes last in it; a deleted one leaves the order.
	more := addSnippets(t, s, [2]string{"ops", "0"}, [2]string{"aaa", "x"})
	for k, v := range more {
		ids[k] = v
	}
	checkSnippetOrder(t, s, "/y", "ops/c", "ops/b", "ops/0", "dev/z", "dev/a", "aaa/x")
	n, _ := s.Snippet(ids["c"])
	n.Group = "dev"
	if _, err := s.SaveSnippet(n); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSnippet(ids["b"]); err != nil {
		t.Fatal(err)
	}
	want := []string{"/y", "ops/0", "dev/z", "dev/a", "dev/c", "aaa/x"}
	checkSnippetOrder(t, s, want...)

	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	checkSnippetOrder(t, s, want...)
	if !slices.Equal(s.snippetGroupOrder, []string{"ops", "dev", "aaa"}) || len(s.snippetOrder) != len(want) || slices.Contains(s.snippetOrder, ids["b"]) {
		t.Fatalf("saved order %q %q", s.snippetOrder, s.snippetGroupOrder)
	}

	for _, err := range []error{
		s.MoveSnippet("missing", ids["y"], false),
		s.MoveSnippetGroup("", "dev", false),
		s.MoveSnippetGroup("ops", "missing", false),
		s.MoveSnippetToGroup("missing", "dev"),
	} {
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("missing entry or group: %v", err)
		}
	}
}

func TestSnippetOrderRollback(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(filepath.Join(dir, "hosts.json"))
	if err != nil {
		t.Fatal(err)
	}
	ids := addSnippets(t, s, [2]string{"g", "a"}, [2]string{"g", "b"}, [2]string{"h", "c"})
	s.path = dir // a directory: every save fails
	if err := s.MoveSnippet(ids["b"], ids["a"], false); err == nil {
		t.Fatal("failed save reported success")
	}
	if err := s.MoveSnippetGroup("h", "g", false); err == nil {
		t.Fatal("failed save reported success")
	}
	if err := s.MoveSnippet(ids["c"], ids["a"], false); err == nil {
		t.Fatal("failed save reported success")
	}
	checkSnippetOrder(t, s, "g/a", "g/b", "h/c")
	if len(s.snippetOrder) != 0 || len(s.snippetGroupOrder) != 0 {
		t.Fatal("failed save kept an order")
	}
}

func TestSnippetOrderRestore(t *testing.T) {
	src, _ := Open("")
	ids := addSnippets(t, src, [2]string{"g", "a"}, [2]string{"g", "b"}, [2]string{"h", "c"})
	if err := src.MoveSnippet(ids["b"], ids["a"], false); err != nil {
		t.Fatal(err)
	}
	if err := src.MoveSnippetGroup("h", "g", false); err != nil {
		t.Fatal(err)
	}
	snap := src.Snapshot()
	if len(snap.SnippetOrder) != 3 || !slices.Equal(snap.SnippetGroupOrder, []string{"h", "g"}) {
		t.Fatalf("snapshot order %q %q", snap.SnippetOrder, snap.SnippetGroupOrder)
	}

	// The backup's order leads; this device's other entries follow.
	dst, _ := Open("")
	local := addSnippets(t, dst, [2]string{"g", "0"}, [2]string{"k", "d"})
	if err := dst.MoveSnippetGroup("k", "g", false); err != nil {
		t.Fatal(err)
	}
	if err := dst.Restore(snap); err != nil {
		t.Fatal(err)
	}
	checkSnippetOrder(t, dst, "h/c", "g/b", "g/a", "g/0", "k/d")
	if _, ok := dst.Snippet(local["d"]); !ok {
		t.Fatal("restore removed a local entry")
	}

	// An old backup without an order keeps this device's.
	old := snap
	old.SnippetOrder, old.SnippetGroupOrder = nil, nil
	if err := dst.Restore(old); err != nil {
		t.Fatal(err)
	}
	checkSnippetOrder(t, dst, "h/c", "g/b", "g/a", "g/0", "k/d")

	// An order naming entries or groups not in the backup changes nothing.
	for _, bad := range []Snapshot{
		{Snippets: snap.Snippets, SnippetOrder: []string{local["d"]}},
		{Snippets: snap.Snippets, SnippetOrder: []string{ids["a"], ids["a"]}},
		{Snippets: snap.Snippets, SnippetGroupOrder: []string{"k"}},
	} {
		before := dst.Snapshot()
		var fe *FieldError
		if err := dst.Restore(bad); !errors.As(err, &fe) || fe.Reason != "invalid" {
			t.Fatalf("bad order accepted: %v", err)
		}
		if after := dst.Snapshot(); !slices.Equal(after.SnippetOrder, before.SnippetOrder) || !slices.Equal(after.SnippetGroupOrder, before.SnippetGroupOrder) {
			t.Fatal("rejected restore changed the order")
		}
	}
}
