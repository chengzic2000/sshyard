package app

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/Licoy/sshyard/internal/cmdline"
	"github.com/Licoy/sshyard/internal/keymap"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/internal/vt"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

func TestRecordSuggestionShortcut(t *testing.T) {
	const id = "terminalAcceptSuggestion"
	a, _ := newTestApp(t)
	m := locales.In("en")
	for _, tc := range []struct {
		key  ui.Key
		mods ui.Modifiers
		want string
	}{
		{ui.KeyTab, 0, "tab"}, {ui.KeyEnd, 0, "end"}, {ui.KeyRight, 0, "right"},
		{ui.KeyF5, 0, "f5"}, {ui.KeyE, ui.Ctrl, "ctrl+e"}, {ui.KeyF, ui.Alt, "alt+f"},
	} {
		a.recording = id
		a.recordKey(m, ui.InputEvent{Kind: ui.InputKeyDown, Key: tc.key, Mods: tc.mods})
		if a.recording != "" || a.recordErr != "" {
			t.Fatalf("record %s: %q, %q", tc.want, a.recording, a.recordErr)
		}
		s, err := settings.Load(filepath.Join(a.p.DataDir, "settings.json"))
		if err != nil {
			t.Fatal(err)
		}
		if s.Shortcuts[id] != tc.want || isAppShortcut(s.Shortcuts, tc.key, tc.mods) {
			t.Fatalf("want terminal-only %q, got %v on %s", tc.want, s.Shortcuts, runtime.GOOS)
		}
	}
	a.recording = id
	a.recordKey(m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyEscape})
	if a.recording != "" || a.Settings().Shortcuts[id] != "alt+f" {
		t.Fatal("cancelling the recording lost the previous shortcut")
	}
	if err := a.setShortcut(m, id, keymap.Combo{}); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.Settings().Shortcuts[id]; ok {
		t.Fatal("reset kept the override")
	}
}

func TestSuggestionShortcutDispatch(t *testing.T) {
	for _, tc := range []struct {
		binding string
		key     ui.Key
		mods    ui.Modifiers
		want    string
	}{
		{"", ui.KeyRight, ui.Super, "tatus"},
		{"tab", ui.KeyTab, 0, "tatus"},
		{"tab", ui.KeyRight, 0, "\x1b[C"},
		{"tab", ui.KeyEnd, 0, "\x1b[F"},
		{"tab", ui.KeyRight, ui.Super, "\x1b[F"},
		{"right", ui.KeyRight, 0, "tatus"},
		{"right", ui.KeyEnd, 0, "\x1b[F"},
		{"end", ui.KeyEnd, 0, "tatus"},
		{"end", ui.KeyRight, 0, "\x1b[C"},
		{"f5", ui.KeyF5, 0, "tatus"},
		{"ctrl+e", ui.KeyE, ui.Ctrl, "tatus"},
		{"alt+f", ui.KeyF, ui.Alt, "tatus"},
		{"super+f1", ui.KeyF1, ui.Super, "tatus"},
	} {
		r := newSuggestRig(settings.CompletionInline)
		if tc.binding != "" {
			r.tv.shortcuts = map[string]string{actTermSuggest: tc.binding}
		}
		r.src.cmds = []string{"git status"}
		r.text("git s")
		r.frame(false)
		n := len(r.out)
		r.key(tc.key, tc.mods)
		if tc.binding == "alt+f" {
			r.text("ƒ") // Option+F can produce a text event after key down.
		}
		if got := r.sentSince(n); got != tc.want || len(r.src.runs) != 0 {
			t.Errorf("binding %q, key %v/%v: sent %q, want %q without execution", tc.binding, tc.key, tc.mods, got, tc.want)
		}
	}
}

func TestSuggestionTabPriority(t *testing.T) {
	r := newSuggestRig(settings.CompletionAuto)
	r.tv.shortcuts = map[string]string{actTermSuggest: "tab"}
	r.src.cmds = []string{"cat Manual"}
	r.src.es = []cmdline.Entry{{Name: "Makefile"}}
	r.text("cat M")
	r.frame(true) // open path list explicitly; history list takes precedence over auto path list in this fork
	n := len(r.out)
	r.key(ui.KeyTab, 0)
	if got := r.sentSince(n); got != "akefile" {
		t.Fatalf("Tab with both path and history suggestions sent %q", got)
	}
	r.frame(false)
	n = len(r.out)
	r.key(ui.KeyTab, 0)
	if got := r.sentSince(n); got != "\t" {
		t.Fatalf("Tab without a suggestion sent %q", got)
	}
}

func TestSuggestionShortcutPassThrough(t *testing.T) {
	for name, prepare := range map[string]func(*suggestRig){
		"no match":         func(r *suggestRig) { r.text("x") },
		"echo pending":     func(r *suggestRig) { r.echo = false; r.text("t") },
		"off":              func(r *suggestRig) { r.tv.suggest.mode = settings.CompletionOff },
		"alternate screen": func(r *suggestRig) { r.term.WriteString("\x1b[?1049h") },
		"IME":              func(r *suggestRig) { r.tv.input(ui.InputEvent{Kind: ui.InputCompose, Text: "中"}, nil) },
		"broadcast": func(r *suggestRig) {
			r.tv.fanout = func(encode func(vt.Modes) []byte) {
				if got := string(encode(vt.Modes{})); got != "\x05" {
					t.Errorf("broadcast sent %q", got)
				}
			}
		},
	} {
		r := newSuggestRig(settings.CompletionInline)
		r.tv.shortcuts = map[string]string{actTermSuggest: "ctrl+e"}
		r.src.cmds = []string{"git status"}
		r.text("git s")
		r.frame(false)
		prepare(r)
		n := len(r.out)
		r.key(ui.KeyE, ui.Ctrl)
		if got := r.sentSince(n); got != "\x05" {
			t.Errorf("%s: sent %q, want Ctrl+E", name, got)
		}
	}
}

func TestSuggestionShortcutConflicts(t *testing.T) {
	a, _ := newTestApp(t)
	m := locales.In("en")
	a.recording = actTermSuggest
	for _, k := range []keymap.Combo{
		{Key: ui.KeyA}, {Key: ui.Key7}, {Key: ui.KeySpace}, {Key: ui.KeyEnter},
		{Key: ui.KeyA, Mods: ui.Shift}, {Key: ui.KeyEscape, Mods: ui.Ctrl},
		{Key: ui.KeyJ, Mods: appMods}, a.keyOf(actTermPaste),
		{Key: ui.KeyInsert, Mods: ui.Shift}, {Key: ui.KeyInsert, Mods: ui.Ctrl},
		{Key: ui.KeyC, Mods: ui.Ctrl},
	} {
		a.recordKey(m, ui.InputEvent{Kind: ui.InputKeyDown, Key: k.Key, Mods: k.Mods})
		if a.recording != actTermSuggest || a.recordErr == "" || len(a.Settings().Shortcuts) != 0 {
			t.Fatalf("accepted key %v with modifiers %v", k.Key, k.Mods)
		}
	}
	for _, id := range []string{actQuickConnect, actSaveFile, actTermPaste} {
		for _, k := range []ui.Key{ui.KeyTab, ui.KeyEnd, ui.KeyRight} {
			if a.shortcutProblem(m, id, keymap.Combo{Key: k, Mods: appMods}) == "" {
				t.Errorf("%s unexpectedly permits key %v", id, k)
			}
		}
	}
}

func TestSuggestionClipboardAliases(t *testing.T) {
	for _, raw := range []string{"ctrl+shift+c", "ctrl+shift+v"} {
		shortcuts := map[string]string{actTermSuggest: raw}
		if _, custom := shortcutFor("windows", shortcuts, actTermSuggest); custom {
			t.Errorf("Windows accepted %s while it is a clipboard shortcut", raw)
		}
		shortcuts[actTermCopy], shortcuts[actTermPaste] = "alt+c", "alt+v"
		if _, custom := shortcutFor("windows", shortcuts, actTermSuggest); !custom {
			t.Errorf("Windows refused %s after the clipboard shortcuts changed", raw)
		}
	}
}

func TestSuggestionConflictingReset(t *testing.T) {
	a, _ := newTestApp(t)
	m := locales.In("en")
	pathKey := a.keyOf(actCompletePath)
	a.recording = actCompletePath
	a.recordKey(m, ui.InputEvent{Kind: ui.InputKeyDown, Key: ui.KeyF5, Mods: appMods})
	a.recording = actTermSuggest
	a.recordKey(m, ui.InputEvent{Kind: ui.InputKeyDown, Key: pathKey.Key, Mods: pathKey.Mods})
	if a.keyOf(actTermSuggest) != pathKey {
		t.Fatalf("could not reuse the previous path shortcut: %s", a.recordErr)
	}
	if err := a.setShortcut(m, actCompletePath, keymap.Combo{}); err == nil {
		t.Fatal("reset took the shortcut assigned to command suggestions")
	}
	if a.keyOf(actCompletePath).Key != ui.KeyF5 || a.keyOf(actTermSuggest) != pathKey {
		t.Fatal("refusing a reset must preserve both bindings")
	}
}

func TestSuggestionSettingsSearch(t *testing.T) {
	m := locales.In("en")
	for _, tc := range []struct {
		query string
		page  prefPage
		label string
	}{
		{"shell history", prefTerminal, m.TerminalCompletion()},
		{"accept command suggestion", prefShortcuts, m.ShortcutAcceptSuggestion()},
	} {
		found := false
		for _, h := range flatHits(settingsMatches(m, tc.query)) {
			if h.page == tc.page && h.label == tc.label {
				found = true
			}
		}
		if !found {
			t.Errorf("search for %q missed %q", tc.query, tc.label)
		}
	}
}
