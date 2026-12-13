package assets

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// A snippet's body may hold variables, filled in each time it is sent:
//
//	{{name}}          required, asked for with an empty field
//	{{name:default}}  asked for with default filled in, which may be empty
//	\{{               a literal "{{"
//
// A name is a letter or "_", then letters, digits, "_" or "-", at most
// snippetVarNameMax long, without spaces, so that "{{.ID}}" (docker,
// Go templates) and "{{ x }}" stay as they are. A default holds no
// braces and no line break.

// SnippetVar is a variable of a snippet's body, once, in the order it
// first appears; the first default given to a name is its default.
type SnippetVar struct {
	Name, Default string
	HasDefault    bool
}

// SnippetVarError is a value a variable cannot take, naming the variable
// but never the value or the body.
type SnippetVarError struct {
	Name   string
	Reason string // "required" or "invalid"
}

func (e *SnippetVarError) Error() string {
	return "assets: snippet variable " + e.Name + ": " + e.Reason
}

const snippetVarNameMax = 64

// snippetPart is a piece of a body: text, or a variable.
type snippetPart struct {
	text string
	v    *SnippetVar
}

// parseSnippet splits body into text and variables, with "\{{" made "{{".
func parseSnippet(body string) []snippetPart {
	var out []snippetPart
	var text strings.Builder
	for i := 0; i < len(body); {
		switch {
		case strings.HasPrefix(body[i:], `\{{`):
			text.WriteString("{{")
			i += 3
			continue
		case strings.HasPrefix(body[i:], "{{"):
			if end := strings.Index(body[i+2:], "}}"); end >= 0 {
				if v, ok := snippetVar(body[i+2 : i+2+end]); ok {
					if text.Len() > 0 {
						out = append(out, snippetPart{text: text.String()})
						text.Reset()
					}
					out = append(out, snippetPart{v: &v})
					i += end + 4
					continue
				}
			}
			text.WriteString("{{")
			i += 2
			continue
		}
		text.WriteByte(body[i])
		i++
	}
	if text.Len() > 0 {
		out = append(out, snippetPart{text: text.String()})
	}
	return out
}

// snippetVar reads what is between "{{" and "}}" as a variable.
func snippetVar(inner string) (SnippetVar, bool) {
	name, def, hasDef := strings.Cut(inner, ":")
	if !snippetVarName(name) || strings.ContainsAny(def, "{}\r\n") {
		return SnippetVar{}, false
	}
	return SnippetVar{Name: name, Default: def, HasDefault: hasDef}, true
}

func snippetVarName(name string) bool {
	if name == "" || len(name) > snippetVarNameMax {
		return false
	}
	for i, r := range name {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '_'
		if !letter && (i == 0 || !(r >= '0' && r <= '9' || r == '-')) {
			return false
		}
	}
	return true
}

// SnippetVars are the variables of body, each once, in the order they
// first appear.
func SnippetVars(body string) []SnippetVar {
	var out []SnippetVar
	seen := map[string]bool{}
	for _, p := range parseSnippet(body) {
		if p.v != nil && !seen[p.v.Name] {
			seen[p.v.Name] = true
			out = append(out, *p.v)
		}
	}
	return out
}

// ExpandSnippet fills body's variables with vals, by name; a variable
// without a value takes its default. A required variable left empty, or
// a value holding a line break or another control character, is a
// *SnippetVarError. The result still has to pass ValidateSnippetContent
// and the checks of the terminal it goes to.
func ExpandSnippet(body string, vals map[string]string) (string, error) {
	var b strings.Builder
	for _, p := range parseSnippet(body) {
		if p.v == nil {
			b.WriteString(p.text)
			continue
		}
		val, ok := vals[p.v.Name]
		if !ok {
			val = p.v.Default
		}
		if err := CheckSnippetValue(*p.v, val); err != nil {
			return "", err
		}
		b.WriteString(val)
	}
	return b.String(), nil
}

// CheckSnippetValue reports whether v can take val: one line of UTF-8
// text without control characters, not empty unless v has a default.
func CheckSnippetValue(v SnippetVar, val string) error {
	switch {
	case !utf8.ValidString(val) || strings.ContainsFunc(val, unicode.IsControl):
		return &SnippetVarError{Name: v.Name, Reason: "invalid"}
	case val == "" && !v.HasDefault:
		return &SnippetVarError{Name: v.Name, Reason: "required"}
	}
	return nil
}

// PreviewSnippet is body with vals filled in as ExpandSnippet does, a
// variable whose value is missing or not accepted shown as written.
func PreviewSnippet(body string, vals map[string]string) string {
	var b strings.Builder
	for _, p := range parseSnippet(body) {
		if p.v == nil {
			b.WriteString(p.text)
			continue
		}
		val, ok := vals[p.v.Name]
		if !ok {
			val = p.v.Default
		}
		if CheckSnippetValue(*p.v, val) != nil {
			b.WriteString("{{" + p.v.Name + "}}")
			continue
		}
		b.WriteString(val)
	}
	return b.String()
}
