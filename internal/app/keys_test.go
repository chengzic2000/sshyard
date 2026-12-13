package app

import (
	"testing"

	"github.com/Licoy/sshyard/internal/vt"
	"github.com/egoist/mygo/ui"
)

func TestEncodeKeySuperArrowsAreHomeEnd(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  ui.Key
		mods ui.Modifiers
		app  bool
		want string
		ok   bool
	}{
		{"cmd left", ui.KeyLeft, ui.Super, false, "\x1b[H", true},
		{"cmd right", ui.KeyRight, ui.Super, false, "\x1b[F", true},
		{"cmd left app cursor", ui.KeyLeft, ui.Super, true, "\x1bOH", true},
		{"cmd right app cursor", ui.KeyRight, ui.Super, true, "\x1bOF", true},
		{"plain left", ui.KeyLeft, 0, false, "\x1b[D", true},
		{"cmd shift left", ui.KeyLeft, ui.Super | ui.Shift, false, "", false},
		{"cmd up", ui.KeyUp, ui.Super, false, "", false},
	} {
		got, ok := EncodeKey(tc.key, tc.mods, vt.Modes{AppCursorKeys: tc.app})
		if ok != tc.ok || string(got) != tc.want {
			t.Errorf("%s: EncodeKey = %q, %v; want %q, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}

func TestEncodeKeyLinuxKeys(t *testing.T) {
	linux := vt.Modes{LinuxKeys: true}
	for _, tc := range []struct {
		name string
		key  ui.Key
		mods ui.Modifiers
		m    vt.Modes
		want string
	}{
		{"F1", ui.KeyF1, 0, linux, "\x1b[[A"},
		{"F5", ui.KeyF5, 0, linux, "\x1b[[E"},
		{"F6 as xterm", ui.KeyF6, 0, linux, "\x1b[17~"},
		{"Home", ui.KeyHome, 0, linux, "\x1b[1~"},
		{"End", ui.KeyEnd, 0, linux, "\x1b[4~"},
		{"Home with app cursor keys", ui.KeyHome, 0, vt.Modes{LinuxKeys: true, AppCursorKeys: true}, "\x1b[1~"},
		{"cmd left is Home", ui.KeyLeft, ui.Super, linux, "\x1b[1~"},
		{"up as xterm", ui.KeyUp, 0, linux, "\x1b[A"},
		{"ctrl Home as xterm", ui.KeyHome, ui.Ctrl, linux, "\x1b[1;5H"},
		{"shift F1 as xterm", ui.KeyF1, ui.Shift, linux, "\x1b[1;2P"},
		{"xterm F1", ui.KeyF1, 0, vt.Modes{}, "\x1bOP"},
		{"xterm F5", ui.KeyF5, 0, vt.Modes{}, "\x1b[15~"},
		{"xterm Home", ui.KeyHome, 0, vt.Modes{}, "\x1b[H"},
	} {
		if got, ok := EncodeKey(tc.key, tc.mods, tc.m); !ok || string(got) != tc.want {
			t.Errorf("%s: EncodeKey = %q, %v; want %q", tc.name, got, ok, tc.want)
		}
	}
}

func TestEncodeKeyBackspaceBS(t *testing.T) {
	bs := vt.Modes{BackspaceBS: true}
	for _, tc := range []struct {
		name string
		mods ui.Modifiers
		m    vt.Modes
		want string
	}{
		{"xterm", 0, vt.Modes{}, "\x7f"},
		{"xterm ctrl", ui.Ctrl, vt.Modes{}, "\x08"},
		{"bs", 0, bs, "\x08"},
		{"bs ctrl", ui.Ctrl, bs, "\x7f"},
	} {
		if got, ok := EncodeKey(ui.KeyBackspace, tc.mods, tc.m); !ok || string(got) != tc.want {
			t.Errorf("%s: EncodeKey = %q, %v; want %q", tc.name, got, ok, tc.want)
		}
	}
}

func TestEncodeKeyEnhancedKeyboard(t *testing.T) {
	saved := altIsMeta
	defer func() { altIsMeta = saved }()
	legacy := vt.Modes{}
	kitty := vt.Modes{KittyKeys: vt.KittyDisambiguate}
	mok := vt.Modes{ModifyOtherKeys: 2}
	for _, tc := range []struct {
		name string
		key  ui.Key
		mods ui.Modifiers
		m    vt.Modes
		meta bool
		want string
		ok   bool
	}{
		{"legacy shift enter", ui.KeyEnter, ui.Shift, legacy, true, "\r", true},
		{"kitty enter", ui.KeyEnter, 0, kitty, true, "\r", true},
		{"kitty shift enter", ui.KeyEnter, ui.Shift, kitty, true, "\x1b[13;2u", true},
		{"kitty ctrl enter", ui.KeyEnter, ui.Ctrl, kitty, true, "\x1b[13;5u", true},
		{"kitty option enter on mac", ui.KeyEnter, ui.Alt, kitty, false, "\x1b[13;3u", true},
		{"kitty tab", ui.KeyTab, 0, kitty, true, "\t", true},
		{"kitty shift tab", ui.KeyTab, ui.Shift, kitty, true, "\x1b[Z", true},
		{"kitty ctrl tab", ui.KeyTab, ui.Ctrl, kitty, true, "\x1b[9;5u", true},
		{"kitty backspace", ui.KeyBackspace, 0, kitty, true, "\x7f", true},
		{"kitty alt backspace", ui.KeyBackspace, ui.Alt, kitty, true, "\x1b[127;3u", true},
		{"kitty esc", ui.KeyEscape, 0, kitty, true, "\x1b[27u", true},
		{"kitty shift esc", ui.KeyEscape, ui.Shift, kitty, true, "\x1b[27;2u", true},
		{"kitty ctrl c", ui.KeyC, ui.Ctrl, kitty, true, "\x1b[99;5u", true},
		{"kitty ctrl shift a", ui.KeyA, ui.Ctrl | ui.Shift, kitty, true, "\x1b[97;6u", true},
		{"kitty alt a", ui.KeyA, ui.Alt, kitty, true, "\x1b[97;3u", true},
		{"kitty option a on mac types text", ui.KeyA, ui.Alt, kitty, false, "", false},
		{"kitty ctrl option a on mac", ui.KeyA, ui.Ctrl | ui.Alt, kitty, false, "\x1b[97;5u", true},
		{"kitty ctrl space", ui.KeySpace, ui.Ctrl, kitty, true, "\x1b[32;5u", true},
		{"kitty shift a types text", ui.KeyA, ui.Shift, kitty, true, "", false},
		{"kitty plain a types text", ui.KeyA, 0, kitty, true, "", false},
		{"kitty arrows stay legacy", ui.KeyUp, ui.Shift, kitty, true, "\x1b[1;2A", true},
		{"modifyOtherKeys shift enter", ui.KeyEnter, ui.Shift, mok, true, "\x1b[27;2;13~", true},
		{"modifyOtherKeys enter", ui.KeyEnter, 0, mok, true, "\r", true},
		{"modifyOtherKeys esc", ui.KeyEscape, 0, mok, true, "\x1b", true},
		{"modifyOtherKeys ctrl c stays legacy", ui.KeyC, ui.Ctrl, mok, true, "\x03", true},
		{"modifyOtherKeys shift tab", ui.KeyTab, ui.Shift, mok, true, "\x1b[Z", true},
	} {
		altIsMeta = tc.meta
		got, ok := EncodeKey(tc.key, tc.mods, tc.m)
		if ok != tc.ok || string(got) != tc.want {
			t.Errorf("%s: EncodeKey = %q, %v; want %q, %v", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}
