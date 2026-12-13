// Package uploadfilter decides what to leave out of a local folder upload.
package uploadfilter

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

type Options struct {
	IgnoreSystemFiles bool
	UseGitignore      bool
}

// Filter belongs to one upload root and caches rules as directories are visited.
type Filter struct {
	root string
	opts Options
	dirs map[string]*ruleSet
}

type ruleSet struct {
	parent *ruleSet
	prefix string
	rules  []pattern
}

func New(root string, opts Options) *Filter {
	return &Filter{root: root, opts: opts, dirs: make(map[string]*ruleSet)}
}

// Skip takes a slash-separated path relative to the selected folder, or "."
// for the selected folder itself, which is never skipped: what the user
// picked goes up. Callers prune a directory when Skip returns true.
func (f *Filter) Skip(rel string, isDir bool) (bool, error) {
	if rel == "." {
		return false, nil
	}
	if f.skipName(path.Base(rel), isDir) {
		return true, nil
	}
	if !f.opts.IgnoreSystemFiles && !f.opts.UseGitignore {
		return false, nil
	}
	if !filepath.IsLocal(filepath.FromSlash(rel)) || path.Clean(rel) != rel {
		return false, &fs.PathError{Op: "filter", Path: rel, Err: fs.ErrInvalid}
	}
	set, err := f.directory(path.Dir(rel))
	if err != nil {
		return false, err
	}
	return set == nil || set.ignored(rel, isDir), nil
}

func (f *Filter) skipName(name string, isDir bool) bool {
	if f.opts.UseGitignore && isDir && name == ".git" {
		return true
	}
	if !f.opts.IgnoreSystemFiles {
		return false
	}
	switch name {
	case ".DS_Store", ".Spotlight-V100", ".Trashes", ".fseventsd":
		return true
	}
	return strings.HasPrefix(name, "._") || strings.EqualFold(name, "Thumbs.db") || strings.EqualFold(name, "desktop.ini")
}

// A cached nil means the directory was excluded. Its own rules are never read.
func (f *Filter) directory(dir string) (*ruleSet, error) {
	if set, ok := f.dirs[dir]; ok {
		return set, nil
	}
	set := &ruleSet{}
	if dir != "." {
		parent, err := f.directory(path.Dir(dir))
		if err != nil {
			return nil, err
		}
		if parent == nil || f.skipName(path.Base(dir), true) || parent.ignored(dir, true) {
			f.dirs[dir] = nil
			return nil, nil
		}
		set.parent, set.prefix = parent, dir+"/"
	}
	if f.opts.UseGitignore {
		var err error
		set.rules, err = readPatterns(filepath.Join(f.root, filepath.FromSlash(dir), ".gitignore"))
		if err != nil {
			return nil, err
		}
	}
	f.dirs[dir] = set
	return set, nil
}

func (s *ruleSet) ignored(rel string, isDir bool) bool {
	name := matchBytes(path.Base(rel))
	for set := s; set != nil; set = set.parent {
		full := matchBytes(rel[len(set.prefix):])
		for i := len(set.rules) - 1; i >= 0; i-- {
			rule := set.rules[i]
			value := name
			if rule.anchored {
				value = full
			}
			if (!rule.dirOnly || isDir) && rule.re.MatchString(value) {
				return !rule.include
			}
		}
	}
	return false
}

func readPatterns(file string) ([]pattern, error) {
	info, err := os.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil // Git does not follow a symlinked .gitignore.
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var rules []pattern
	for line := range strings.SplitSeq(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		if rule := parsePattern(strings.TrimSuffix(line, "\r")); rule.re != nil {
			rules = append(rules, rule)
		}
	}
	return rules, nil
}
