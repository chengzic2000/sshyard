package settings

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestParseIdleSend: the escapes stand for their bytes, "" for an Enter,
// and an unknown or cut escape, nothing, or more than IdleSendMax bytes
// is refused.
func TestParseIdleSend(t *testing.T) {
	for in, want := range map[string]string{
		"":                                   "\r",
		`\r`:                                 "\r",
		` \r`:                                " \r",
		`\0`:                                 "\x00",
		`\n\t\e`:                             "\n\t\x1b",
		`\x7f\x1B`:                           "\x7f\x1b",
		`a\\b`:                               `a\b`,
		"plain":                              "plain",
		`date\r`:                             "date\r",
		"中\\r":                               "中\r",
		"0123456789012345678901234567890\\r": "0123456789012345678901234567890\r",
	} {
		got, err := ParseIdleSend(in)
		if err != nil || !bytes.Equal(got, []byte(want)) {
			t.Errorf("%q: %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{`\`, `\q`, `\x`, `\x1`, `\xg0`, `\x+1`, "012345678901234567890123456789012", `a\`} {
		if got, err := ParseIdleSend(in); err == nil {
			t.Errorf("%q: %q, want an error", in, got)
		}
	}
}

// TestAntiIdleSettings: anti-idle input is off by default, with the
// default interval; a saved choice loads back, and an interval out of
// range or input that does not parse falls back to the defaults.
func TestAntiIdleSettings(t *testing.T) {
	d := Default()
	if d.AntiIdle || d.AntiIdleSeconds != AntiIdleDefault || d.AntiIdleSend != "" || d.AntiIdleAnytime {
		t.Fatalf("default %v %d %q %v", d.AntiIdle, d.AntiIdleSeconds, d.AntiIdleSend, d.AntiIdleAnytime)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(`{"antiIdle":true,"antiIdleSeconds":5,"antiIdleSend":"\\q"}`), 0o600)
	s, err := Load(path)
	if err != nil || !s.AntiIdle || s.AntiIdleSeconds != AntiIdleDefault || s.AntiIdleSend != "" {
		t.Fatalf("out of range %v %d %q %v", s.AntiIdle, s.AntiIdleSeconds, s.AntiIdleSend, err)
	}
	os.WriteFile(path, []byte(`{"antiIdleSeconds":7200}`), 0o600)
	if s, _ := Load(path); s.AntiIdleSeconds != AntiIdleDefault {
		t.Fatalf("too long %d", s.AntiIdleSeconds)
	}
	s.AntiIdleSeconds, s.AntiIdleSend, s.AntiIdleAnytime = 600, `\0`, true
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load(path); got.AntiIdleSeconds != 600 || got.AntiIdleSend != `\0` || !got.AntiIdleAnytime || !got.AntiIdle {
		t.Fatalf("reloaded %v %d %q %v", got.AntiIdle, got.AntiIdleSeconds, got.AntiIdleSend, got.AntiIdleAnytime)
	}
}
