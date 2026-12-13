package uploadfilter

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSystemFiles(t *testing.T) {
	root := t.TempDir()
	on := New(root, Options{IgnoreSystemFiles: true})
	off := New(root, Options{})
	for _, name := range []string{
		".DS_Store", "nested/.DS_Store", "nested/._picture", ".Spotlight-V100",
		"nested/.Trashes", ".fseventsd", "nested/THUMBS.DB", "Desktop.InI",
		"nested/.Trashes/child",
	} {
		checkSkip(t, on, name, false, true)
		checkSkip(t, off, name, false, false)
	}
	for _, name := range []string{".ds_store", "nested/.fseventsd.txt", "nested/ordinary", ".git"} {
		checkSkip(t, on, name, true, false)
	}
	checkSkip(t, New(filepath.Join(root, ".Trashes"), Options{IgnoreSystemFiles: true}), ".", true, false)
}

func TestGitignore(t *testing.T) {
	root := t.TempDir()
	writeRules(t, root, ".gitignore", "\ufeff# comment\r\n*.tmp\r\n!keep.tmp\n/root.txt\nbuild/out.txt\n"+
		"logs/**/trace?.[lo]og\n**/generated/data\nartifacts/**\ncache/\n!cache/keep.txt\n"+
		"!cache/.gitignore\n!visible/\n.gitignore\n!.git/\n")
	writeRules(t, root, "sub/.gitignore", "keep.tmp\n!save.tmp\n/local.txt\n")
	writeRules(t, root, "cache/.gitignore", "!keep.txt\n")

	f := New(root, Options{UseGitignore: true})
	for _, name := range []string{
		"discard.tmp", "sub/keep.tmp", "root.txt", "build/out.txt",
		"logs/trace1.log", "logs/one/two/trace2.oog", "one/generated/data",
		"generated/data", "artifacts/child/file", "cache/keep.txt", "cache/.gitignore",
		"sub/local.txt", ".gitignore",
	} {
		checkSkip(t, f, name, false, true)
	}
	for _, name := range []string{
		"keep.tmp", "sub/save.tmp", "sub/root.txt", "one/build/out.txt",
		"logs/trace10.log", "logs/sub/trace2.txt", "sub/deeper/local.txt", "cache", ".git",
	} {
		checkSkip(t, f, name, false, false)
	}
	for _, dir := range []string{"cache", "sub/cache", ".git", "sub/.git"} {
		checkSkip(t, f, dir, true, true)
	}
	for _, dir := range []string{".", "artifacts", "visible"} {
		checkSkip(t, f, dir, true, false)
	}
	checkSkip(t, New(filepath.Join(root, ".git"), Options{UseGitignore: true}), ".", true, false)
}

func TestGitignoreLoadsNestedRulesWhenVisited(t *testing.T) {
	root := t.TempDir()
	f := New(root, Options{UseGitignore: true})
	checkSkip(t, f, "nested/file.tmp", false, false)
	checkSkip(t, f, "standalone", false, false)
	checkSkip(t, f, "later", true, false)
	writeRules(t, root, "later/.gitignore", "*.tmp")
	checkSkip(t, f, "later/file.tmp", false, true)
	checkSkip(t, f, "other/file.tmp", false, false)
}

func TestGitignoreDoesNotReadSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks may require developer mode")
	}
	root := t.TempDir()
	target := writeRules(t, t.TempDir(), "outside", "*")
	if err := os.Symlink(target, filepath.Join(root, ".gitignore")); err != nil {
		t.Fatal(err)
	}
	checkSkip(t, New(root, Options{UseGitignore: true}), "kept", false, false)
}

func TestGitignoreWildcardSyntax(t *testing.T) {
	for _, tc := range []struct {
		glob, matches, misses string
	}{
		{"file\\ ", "file ", "file"},
		{"file\\   ", "file ", "file  "},
		{"file\\\\  ", "file\\", "file\\ "},
		{"\\!name", "!name", "name"},
		{"\\#name", "#name", "name"},
		{"literal\\*", "literal*", "literalX"},
		{"a**b", "aaab", "a/a/b"},
		{"[!0-9].txt", "x.txt", "8.txt"},
		{"[[:digit:]].txt", "8.txt", "x.txt"},
		{"[]-].txt", "].txt", "x.txt"},
		{"[.-0]", ".", "/"},
		{"[!a]/b", "x/b", "//b"},
		{"??.txt", "é.txt", "界.txt"},
		{"ré?.txt", "réa.txt", "ré界.txt"},
	} {
		t.Run(tc.glob, func(t *testing.T) {
			rule := parsePattern(tc.glob)
			if rule.re == nil || !rule.re.MatchString(matchBytes(tc.matches)) || rule.re.MatchString(matchBytes(tc.misses)) {
				t.Fatalf("pattern %q should match %q and miss %q", tc.glob, tc.matches, tc.misses)
			}
		})
	}
	for _, glob := range []string{"# comment", "   ", "!", "broken[", "broken\\"} {
		if parsePattern(glob).re != nil {
			t.Errorf("pattern %q should not match anything", glob)
		}
	}
}

func checkSkip(t *testing.T, f *Filter, rel string, dir, want bool) {
	t.Helper()
	got, err := f.Skip(rel, dir)
	if err != nil || got != want {
		t.Errorf("Skip(%q, %t) = %t, %v; want %t", rel, dir, got, err, want)
	}
}

func writeRules(t *testing.T, root, rel, rules string) string {
	t.Helper()
	name := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(rules), 0o600); err != nil {
		t.Fatal(err)
	}
	return name
}
