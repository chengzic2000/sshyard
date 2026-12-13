package app

import (
	"runtime"
	"testing"

	"github.com/Licoy/sshyard/internal/vt"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// formatClipboard is a clipboard that lists its formats, as ui.Services
// does.
type formatClipboard struct {
	text    string
	formats []transfer.Format
}

func (f formatClipboard) ReadClipboard() string               { return f.text }
func (f formatClipboard) WriteClipboard(string)               {}
func (f formatClipboard) ClipboardFormats() []transfer.Format { return f.formats }

// The window's clipboard lists its formats, as clipboardHasImage asks.
var _ interface{ ClipboardFormats() []transfer.Format } = ui.Services{}

// TestPasteClipboardImage: pasting text sends it as pasted; a clipboard
// with an image and no text sends Ctrl+V to a local terminal alone, for
// its program to read the image itself, and nothing to a remote one or
// to the terminals typed into with it.
func TestPasteClipboardImage(t *testing.T) {
	img := []transfer.Format{transfer.PNG}
	cases := []struct {
		name  string
		local bool
		cb    clipboard
		want  string
	}{
		{"local text", true, formatClipboard{text: "ls", formats: []transfer.Format{transfer.Text}}, "ls"},
		{"local text and image", true, formatClipboard{text: "ls", formats: append([]transfer.Format{transfer.Text}, img...)}, "ls"},
		{"local image", true, formatClipboard{formats: img}, "\x16"},
		{"remote image", false, formatClipboard{formats: img}, ""},
		{"remote text", false, formatClipboard{text: "ls", formats: []transfer.Format{transfer.Text}}, "ls"},
		{"local empty", true, formatClipboard{}, ""},
		{"local without formats", true, fakeClipboard{}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out []byte
			tv := newTermView(recordTarget{term: vt.New(20, 4), out: &out}, 13)
			tv.local = tc.local
			var fanned []byte
			tv.fanout = func(encode func(vt.Modes) []byte) { fanned = append(fanned, encode(vt.Modes{})...) }
			if !tv.input(ui.InputEvent{Kind: ui.InputCommand, Text: "paste"}, tc.cb) {
				t.Fatal("paste not taken")
			}
			if string(out) != tc.want {
				t.Errorf("sent %q, want %q", out, tc.want)
			}
			if tc.want == "\x16" && len(fanned) != 0 {
				t.Errorf("Ctrl+V went to the other terminals too: %q", fanned)
			}
		})
	}
}

func TestWindowsTerminalClipboardShortcuts(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows terminal shortcuts")
	}
	const selected = "remote output"
	const copied = "外部文本"
	for _, tc := range []struct {
		name          string
		mods          ui.Modifiers
		key           ui.Key
		selection     bool
		clipboard     string
		wantClipboard string
		wantInput     string
	}{
		{"paste text", ui.Ctrl, ui.KeyV, false, copied, copied, "\x1b[200~" + copied + "\x1b[201~"},
		{"paste empty clipboard", ui.Ctrl, ui.KeyV, false, "", "", ""},
		{"copy selection", ui.Ctrl, ui.KeyC, true, copied, selected, ""},
		{"interrupt without a selection", ui.Ctrl, ui.KeyC, false, copied, copied, "\x03"},
		{"shifted paste", ui.Ctrl | ui.Shift, ui.KeyV, false, copied, copied, "\x1b[200~" + copied + "\x1b[201~"},
		{"shifted copy without a selection", ui.Ctrl | ui.Shift, ui.KeyC, false, copied, copied, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent []byte
			term := vt.New(20, 4)
			term.Write([]byte("\x1b[?2004h" + selected))
			tv := newTermView(recordTarget{term: term, out: &sent}, 13)
			tv.selected, tv.selB = tc.selection, vt.Pos{Col: len(selected) - 1}
			cb := &keptClipboard{text: tc.clipboard}
			if !tv.input(ui.InputEvent{Kind: ui.InputKeyDown, Key: tc.key, Mods: tc.mods}, cb) {
				t.Fatal("terminal did not handle the shortcut")
			}
			if cb.text != tc.wantClipboard || string(sent) != tc.wantInput {
				t.Errorf("clipboard %q, sent %q; want clipboard %q, sent %q", cb.text, sent, tc.wantClipboard, tc.wantInput)
			}
		})
	}
}

// TestTerminalClipboardShortcuts verifies configurable terminal copy/paste
// shortcuts across Linux, Windows and macOS, including smart Ctrl+C
// interrupt fallback, uncustomized Windows Ctrl+Shift compatibility,
// releasing replaced keys to the shell, and text swallowing.
func TestTerminalClipboardShortcuts(t *testing.T) {
	const selected = "remote output"
	const copied = "pasted text"
	const bracketed = "\x1b[200~" + copied + "\x1b[201~"

	for _, tc := range []struct {
		name          string
		goos          string
		shortcuts     map[string]string
		mods          ui.Modifiers
		key           ui.Key
		selection     bool
		followText    string
		wantClipboard string
		wantInput     string
		wantSwallow   bool
	}{
		// Linux defaults: Ctrl+Shift+C/V copy and paste; plain Ctrl+C/V reach the shell.
		{"linux default copy", "linux", nil, ui.Ctrl | ui.Shift, ui.KeyC, true, "", selected, "", true},
		{"linux default copy no selection", "linux", nil, ui.Ctrl | ui.Shift, ui.KeyC, false, "", copied, "", true},
		{"linux default paste", "linux", nil, ui.Ctrl | ui.Shift, ui.KeyV, false, "", copied, bracketed, true},
		{"linux default ctrl+c interrupts even with selection", "linux", nil, ui.Ctrl, ui.KeyC, true, "", copied, "\x03", true},
		{"linux default ctrl+v reaches shell", "linux", nil, ui.Ctrl, ui.KeyV, false, "", copied, "\x16", true},
		{"linux default shift+insert pastes", "linux", nil, ui.Shift, ui.KeyInsert, false, "a", copied, bracketed + "a", false},
		{"linux default ctrl+insert copies selection", "linux", nil, ui.Ctrl, ui.KeyInsert, true, "", selected, "", false},
		{"linux default ctrl+insert reaches program without selection", "linux", nil, ui.Ctrl, ui.KeyInsert, false, "", copied, "\x1b[2;5~", false},
		{"linux custom ctrl+insert paste wins over fallback copy", "linux", map[string]string{actTermPaste: "ctrl+insert"}, ui.Ctrl, ui.KeyInsert, true, "", copied, bracketed, false},

		// Linux customized to Ctrl+C / Ctrl+V: smart Ctrl+C copies selection or interrupts.
		{"linux custom ctrl+c copies selection", "linux", map[string]string{actTermCopy: "ctrl+c", actTermPaste: "ctrl+v"}, ui.Ctrl, ui.KeyC, true, "", selected, "", true},
		{"linux custom ctrl+c interrupts without selection", "linux", map[string]string{actTermCopy: "ctrl+c", actTermPaste: "ctrl+v"}, ui.Ctrl, ui.KeyC, false, "", copied, "\x03", true},
		{"linux custom ctrl+v pastes", "linux", map[string]string{actTermCopy: "ctrl+c", actTermPaste: "ctrl+v"}, ui.Ctrl, ui.KeyV, false, "", copied, bracketed, true},
		{"linux custom ctrl+c/v releases ctrl+shift+v", "linux", map[string]string{actTermCopy: "ctrl+c", actTermPaste: "ctrl+v"}, ui.Ctrl | ui.Shift, ui.KeyV, false, "", copied, "\x16", true},

		// Linux customized to Alt / Super / Insert combinations.
		{"linux custom alt+v pastes and swallows text", "linux", map[string]string{actTermPaste: "alt+v"}, ui.Alt, ui.KeyV, false, "v", copied, bracketed, true},
		{"linux custom super+v pastes", "linux", map[string]string{actTermPaste: "super+v"}, ui.Super, ui.KeyV, false, "v", copied, bracketed, true},
		{"linux custom ctrl+insert copies without swallow", "linux", map[string]string{actTermCopy: "ctrl+insert"}, ui.Ctrl, ui.KeyInsert, true, "x", selected, "x", false},
		{"linux custom shift+insert copy overrides fallback paste", "linux", map[string]string{actTermCopy: "shift+insert"}, ui.Shift, ui.KeyInsert, true, "x", selected, "x", false},

		// Windows defaults keep Ctrl+C/V and Ctrl+Shift+C/V; customizing releases old keys.
		{"windows default ctrl+v pastes", "windows", nil, ui.Ctrl, ui.KeyV, false, "", copied, bracketed, true},
		{"windows default ctrl+shift+v pastes", "windows", nil, ui.Ctrl | ui.Shift, ui.KeyV, false, "", copied, bracketed, true},
		{"windows default ctrl+c copies selection", "windows", nil, ui.Ctrl, ui.KeyC, true, "", selected, "", true},
		{"windows default ctrl+c interrupts without selection", "windows", nil, ui.Ctrl, ui.KeyC, false, "", copied, "\x03", true},
		{"windows default ctrl+shift+c no selection consumes key", "windows", nil, ui.Ctrl | ui.Shift, ui.KeyC, false, "", copied, "", true},
		{"windows default ctrl+insert copies selection", "windows", nil, ui.Ctrl, ui.KeyInsert, true, "", selected, "", false},
		{"windows custom copy keeps ctrl+insert", "windows", map[string]string{actTermCopy: "ctrl+shift+c"}, ui.Ctrl, ui.KeyInsert, true, "", selected, "", false},
		{"windows custom ctrl+shift+v releases ctrl+v to shell", "windows", map[string]string{actTermPaste: "ctrl+shift+v"}, ui.Ctrl, ui.KeyV, false, "", copied, "\x16", true},
		{"windows custom ctrl+shift+v pastes", "windows", map[string]string{actTermPaste: "ctrl+shift+v"}, ui.Ctrl | ui.Shift, ui.KeyV, false, "", copied, bracketed, true},
		{"windows custom ctrl+shift+c releases ctrl+c even with selection", "windows", map[string]string{actTermCopy: "ctrl+shift+c"}, ui.Ctrl, ui.KeyC, true, "", copied, "\x03", true},
		{"windows custom paste on ctrl+shift+c wins over copy fallback", "windows", map[string]string{actTermPaste: "ctrl+shift+c"}, ui.Ctrl | ui.Shift, ui.KeyC, true, "", copied, bracketed, true},

		// macOS custom shortcuts also work and swallow Option-typed characters.
		{"darwin custom alt+v pastes and swallows option char", "darwin", map[string]string{actTermPaste: "alt+v"}, ui.Alt, ui.KeyV, false, "√", copied, bracketed, true},
		{"darwin custom ctrl+shift+c copies", "darwin", map[string]string{actTermCopy: "ctrl+shift+c"}, ui.Ctrl | ui.Shift, ui.KeyC, true, "", selected, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent []byte
			term := vt.New(20, 4)
			term.Write([]byte("\x1b[?2004h" + selected))
			tv := newTermView(recordTarget{term: term, out: &sent}, 13)
			tv.shortcuts = tc.shortcuts
			tv.selected, tv.selB = tc.selection, vt.Pos{Col: len(selected) - 1}
			cb := &keptClipboard{text: copied}
			if !tv.inputFor(tc.goos, ui.InputEvent{Kind: ui.InputKeyDown, Key: tc.key, Mods: tc.mods}, cb) {
				t.Fatal("terminal did not handle key")
			}
			if tv.swallow != tc.wantSwallow {
				t.Errorf("swallow = %v, want %v", tv.swallow, tc.wantSwallow)
			}
			if tc.followText != "" {
				tv.inputFor(tc.goos, ui.InputEvent{Kind: ui.InputText, Text: tc.followText}, cb)
			}
			if cb.text != tc.wantClipboard || string(sent) != tc.wantInput {
				t.Errorf("clipboard %q, sent %q; want clipboard %q, sent %q", cb.text, sent, tc.wantClipboard, tc.wantInput)
			}
		})
	}
}
