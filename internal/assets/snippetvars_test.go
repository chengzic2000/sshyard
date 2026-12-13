package assets

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestSnippetVars(t *testing.T) {
	body := "ssh {{user:root}}@{{host}} -p {{port:22}} # {{host:ignored}} {{empty:}}\n" +
		`docker ps --format '{{.ID}}' {{ spaced }} {{a b}} {{9x}} \{{host}} {{unclosed`
	want := []SnippetVar{
		{Name: "user", Default: "root", HasDefault: true},
		{Name: "host"},
		{Name: "port", Default: "22", HasDefault: true},
		{Name: "empty", HasDefault: true},
	}
	if got := SnippetVars(body); !reflect.DeepEqual(got, want) {
		t.Fatalf("vars %+v, want %+v", got, want)
	}
	for _, s := range []string{"echo {{x\ny}}", "{{bad name}}", "{{x:{y}}}", "{{" + strings.Repeat("a", 65) + "}}", "no variables"} {
		if v := SnippetVars(s); len(v) != 0 {
			t.Fatalf("%q: %+v", s, v)
		}
	}
	if v := SnippetVars("{{" + strings.Repeat("a", 64) + "}} {{_a-1}} {{{{b}}"); len(v) != 3 || v[2].Name != "b" {
		t.Fatalf("valid names: %+v", v)
	}
}

func TestExpandSnippet(t *testing.T) {
	body := "ssh {{user:root}}@{{host}} {{host}} {{opt:}}" + ` '{{.ID}}' \{{host}}`
	got, err := ExpandSnippet(body, map[string]string{"host": "web 中", "opt": ""})
	if want := `ssh root@web 中 web 中  '{{.ID}}' {{host}}`; err != nil || got != want {
		t.Fatalf("got %q, %v; want %q", got, err, want)
	}
	// Without variables, only the escape changes.
	if got, err := ExpandSnippet(`echo \{{x}} {{.Y}}`, nil); err != nil || got != "echo {{x}} {{.Y}}" {
		t.Fatalf("plain body: %q, %v", got, err)
	}
	for _, tc := range []struct {
		vals         map[string]string
		name, reason string
	}{
		{map[string]string{}, "host", "required"},
		{map[string]string{"host": ""}, "host", "required"},
		{map[string]string{"host": "a\nrm -rf /"}, "host", "invalid"},
		{map[string]string{"host": "a", "user": "x\ty"}, "user", "invalid"},
		{map[string]string{"host": "a\x1b[201~"}, "host", "invalid"},
		{map[string]string{"host": string([]byte{0xff})}, "host", "invalid"},
	} {
		var ve *SnippetVarError
		got, err := ExpandSnippet(body, tc.vals)
		if !errors.As(err, &ve) || ve.Name != tc.name || ve.Reason != tc.reason || got != "" {
			t.Fatalf("%v: %q, %v", tc.vals, got, err)
		}
		if strings.Contains(err.Error(), "rm -rf") {
			t.Fatal("error holds the value")
		}
	}
	if got := PreviewSnippet(body, map[string]string{"host": "a\nb", "opt": "-v"}); got != `ssh root@{{host}} {{host}} -v '{{.ID}}' {{host}}` {
		t.Fatalf("preview %q", got)
	}
}
