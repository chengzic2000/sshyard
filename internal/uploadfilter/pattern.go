package uploadfilter

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

type pattern struct {
	re       *regexp.Regexp
	include  bool
	dirOnly  bool
	anchored bool
}

func parsePattern(line string) pattern {
	line = trimSpaces(line)
	if line == "" || line[0] == '#' {
		return pattern{}
	}
	glob, include := strings.CutPrefix(line, "!")
	glob, dirOnly := strings.CutSuffix(glob, "/")
	glob, rooted := strings.CutPrefix(glob, "/")
	if glob == "" {
		return pattern{}
	}
	return pattern{
		re:       compileGlob(glob),
		include:  include,
		dirOnly:  dirOnly,
		anchored: rooted || strings.Contains(glob, "/"),
	}
}

func trimSpaces(line string) string {
	for len(line) > 0 && line[len(line)-1] == ' ' {
		i := len(line) - 1
		for i > 0 && line[i-1] == '\\' {
			i--
		}
		if (len(line)-1-i)%2 != 0 {
			break
		}
		line = line[:len(line)-1]
	}
	return line
}

func compileGlob(glob string) *regexp.Regexp {
	var re strings.Builder
	re.WriteString("(?s)^")
	for i := 0; i < len(glob); {
		switch glob[i] {
		case '\\':
			if i+1 == len(glob) {
				return nil
			}
			re.WriteString(regexp.QuoteMeta(string(rune(glob[i+1]))))
			i += 2
		case '*':
			expr, next := star(glob, i)
			re.WriteString(expr)
			i = next
		case '?':
			re.WriteString("[^/]")
			i++
		case '[':
			class, size := compileClass(glob[i:])
			if size == 0 {
				return nil
			}
			re.WriteString(class)
			i += size
		default:
			re.WriteString(regexp.QuoteMeta(string(rune(glob[i]))))
			i++
		}
	}
	re.WriteByte('$')
	compiled, _ := regexp.Compile(re.String()) // Invalid ignore patterns never match.
	return compiled
}

func star(glob string, start int) (string, int) {
	end := start + 1
	for end < len(glob) && glob[end] == '*' {
		end++
	}
	if end-start >= 2 && (start == 0 || glob[start-1] == '/') {
		switch {
		case end == len(glob):
			return ".*", end
		case glob[end] == '/':
			return "(?:[^/]+/)*", end + 1
		case strings.HasPrefix(glob[end:], "\\/"):
			return "(?:[^/]+/)*", end + 2
		}
	}
	return "[^/]*", end
}

func compileClass(glob string) (string, int) {
	var class strings.Builder
	class.WriteByte('[')
	i := 1
	if i < len(glob) && (glob[i] == '!' || glob[i] == '^') {
		class.WriteString("^/")
		i++
	}
	for first := i; i < len(glob); i++ {
		switch {
		case glob[i] == ']' && i > first:
			class.WriteByte(']')
			return withoutSlash(class.String(), i+1)
		case glob[i] == '\\':
			i++
			if i == len(glob) {
				return "", 0
			}
			fmt.Fprintf(&class, "\\x%02x", glob[i])
		case strings.HasPrefix(glob[i:], "[:") && strings.Contains(glob[i+2:], ":]"):
			end := i + 2 + strings.Index(glob[i+2:], ":]") + 2
			class.WriteString(glob[i:end])
			i = end - 1
		case glob[i] == '-' && i > first:
			class.WriteByte('-')
		default:
			fmt.Fprintf(&class, "\\x%02x", glob[i])
		}
	}
	return "", 0
}

// A positive character range may contain a slash, which wildcards cannot match.
func withoutSlash(class string, size int) (string, int) {
	re, err := regexp.Compile(class)
	if err != nil {
		return "", 0
	}
	if !re.MatchString("/") {
		return class, size
	}
	var allowed strings.Builder
	allowed.WriteByte('[')
	for c := 0; c <= 255; c++ {
		if c != '/' && re.MatchString(string(rune(c))) {
			fmt.Fprintf(&allowed, "\\x%02x", c)
		}
	}
	if allowed.Len() == 1 {
		return "[^\\x00-\\xff]", size
	}
	allowed.WriteByte(']')
	return allowed.String(), size
}

// Git matches bytes. Map each non-ASCII byte to its own rune for the regexp.
func matchBytes(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			var encoded strings.Builder
			encoded.WriteString(s[:i])
			for j := i; j < len(s); j++ {
				encoded.WriteRune(rune(s[j]))
			}
			return encoded.String()
		}
	}
	return s
}
