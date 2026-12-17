package settings

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Licoy/sshyard/internal/highlight"
	"github.com/Licoy/sshyard/internal/theme"
)

func TestRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "settings.json")
	s, err := Load(p)
	if err != nil || !reflect.DeepEqual(s, Default()) {
		t.Fatalf("missing file: %+v %v", s, err)
	}
	s.Theme, s.Language, s.TerminalFontSize, s.LocalShell = theme.Dark, "zh-Hans", 15, "wsl:Ubuntu"
	if err := Save(p, s); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil || !reflect.DeepEqual(got, s) {
		t.Fatalf("got %+v %v, want %+v", got, err, s)
	}
}

func TestNormalize(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	os.WriteFile(p, []byte(`{"theme":"sepia","language":"fr","terminalFontSize":99,"terminalLineHeight":500,"transferConcurrency":0,"openConfirmMB":5000,"filesSplit":95,"editorTreeWidth":20}`), 0o600)
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.Theme != theme.Auto || s.Language != "" || s.TerminalFontSize != 13 || s.TerminalLineHeight != 100 || s.TerminalCharWidth != 100 || s.TransferConcurrency != 3 || s.OpenConfirmMB != 10 || s.FilesSplit != 50 || s.FilesDual || s.EditorTreeWidth != 240 {
		t.Errorf("not normalized: %+v", s)
	}
}

func TestUploadFilterSettings(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	check := func(wantSystem, wantGitignore bool) {
		t.Helper()
		s, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		s.Normalize()
		if opts := s.UploadFilterOptions(); opts.IgnoreSystemFiles != wantSystem || opts.UseGitignore != wantGitignore {
			t.Fatalf("options = %+v, want system=%t gitignore=%t", opts, wantSystem, wantGitignore)
		}
	}
	check(true, false)
	if err := os.WriteFile(p, []byte("{\"transferConcurrency\":2}"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(true, false)

	s := Default()
	s.UploadSystemFiles, s.UseGitignore = true, true
	if err := Save(p, s); err != nil {
		t.Fatal(err)
	}
	check(false, true)
}

func TestExternalEditorSettingsDefaults(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(p, []byte(`{"theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []Settings{Default(), legacy} {
		if s.FileEditor != FileEditorBuiltin || len(s.ExternalEditors) != 0 || s.ExternalUpload != ExternalUploadAuto || !s.ExternalNotify || s.HideHiddenLocal || s.HideHiddenRemote || s.UploadFileMode != "" {
			t.Fatalf("unexpected file editing defaults: %+v", s)
		}
		if mode, ok := s.UploadMode(); mode != 0 || ok {
			t.Fatalf("default upload mode = %03o, %v", mode, ok)
		}
	}
}

func TestExternalEditorSettingsNormalize(t *testing.T) {
	s := Default()
	s.FileEditor, s.ExternalUpload, s.UploadFileMode = "unknown", "unknown", "888"
	s.ExternalEditors = []ExternalEditor{{Name: " one ", Program: " /usr/bin/one ", Args: " --file {file} ", Patterns: " *.txt "}, {Name: "invalid", Program: " "}, {Name: " two ", Program: " /usr/bin/two "}}
	original := s.ExternalEditors
	s.Normalize()
	if s.FileEditor != FileEditorBuiltin || s.ExternalUpload != ExternalUploadAuto || s.UploadFileMode != "" {
		t.Fatalf("invalid options were kept: %+v", s)
	}
	want := []ExternalEditor{{Name: "one", Program: "/usr/bin/one", Args: "--file {file}", Patterns: "*.txt"}, {Name: "two", Program: "/usr/bin/two"}}
	if !slices.Equal(s.ExternalEditors, want) || original[0].Name != " one " {
		t.Fatalf("normalized editors = %+v", s.ExternalEditors)
	}
	s.FileEditor, s.ExternalUpload, s.UploadFileMode = " system ", " ask ", " 0750 "
	s.Normalize()
	if s.FileEditor != FileEditorSystem || s.ExternalUpload != ExternalUploadAsk || s.UploadFileMode != "0750" {
		t.Fatalf("valid options changed: %+v", s)
	}
	for _, invalid := range []string{"1000", "-1", "0o755", "rwx"} {
		if mode, ok := ParseUploadFileMode(invalid); mode != 0 || ok {
			t.Fatalf("invalid upload mode %q parsed as %03o, %v", invalid, mode, ok)
		}
	}
}

func TestExternalEditorSettingsRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	s := Default()
	s.FileEditor, s.ExternalUpload, s.UploadFileMode = FileEditorExternal, ExternalUploadAsk, "000"
	s.ExternalNotify, s.HideHiddenRemote = false, true
	s.ExternalEditors = []ExternalEditor{{Name: "First", Program: "/usr/bin/first", Patterns: "*.txt"}, {Name: "Next", Program: "/usr/bin/next", Args: "--reuse {file}"}}
	if err := Save(p, s); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil || !reflect.DeepEqual(got, s) {
		t.Fatalf("got %+v %v, want %+v", got, err, s)
	}
	if mode, ok := got.UploadMode(); mode != 0 || !ok {
		t.Fatalf("explicit zero upload mode = %03o, %v", mode, ok)
	}
}

// The one hidden-files switch older files kept hides both sides; the
// sides are then switched on their own.
func TestHiddenFilesSettingsPerSide(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(p, []byte(`{"hideHiddenFiles":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	old, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !old.HideHiddenLocal || !old.HideHiddenRemote || old.HideHiddenFiles {
		t.Fatalf("old switch not moved to both sides: %+v", old)
	}
	old.HideHiddenRemote = false
	if err := Save(p, old); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil || !got.HideHiddenLocal || got.HideHiddenRemote || got.HideHiddenFiles {
		t.Fatalf("sides not kept apart: %+v %v", got, err)
	}
}

func TestUnsafeUploadDirPolicy(t *testing.T) {
	if got := (Settings{}).EffectiveUnsafeUploadDir(); got != UnsafeUploadAsk {
		t.Fatalf("zero settings effective policy = %q, want %q", got, UnsafeUploadAsk)
	}
	if got := Default().UnsafeUploadDir; got != UnsafeUploadAsk {
		t.Fatalf("default policy = %q, want %q", got, UnsafeUploadAsk)
	}
	p := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(p, []byte(`{"theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy, err := Load(p)
	if err != nil || legacy.UnsafeUploadDir != UnsafeUploadAsk {
		t.Fatalf("legacy load = %q, %v", legacy.UnsafeUploadDir, err)
	}
	s := Default()
	s.UnsafeUploadDir = "invalid"
	s.Normalize()
	if s.UnsafeUploadDir != UnsafeUploadAsk {
		t.Fatalf("invalid normalized to %q", s.UnsafeUploadDir)
	}
	for _, tc := range []struct {
		raw, want string
	}{
		{" allow ", UnsafeUploadAllow},
		{" deny ", UnsafeUploadDeny},
		{" ask ", UnsafeUploadAsk},
	} {
		s.UnsafeUploadDir = tc.raw
		s.Normalize()
		if s.UnsafeUploadDir != tc.want || s.EffectiveUnsafeUploadDir() != tc.want {
			t.Fatalf("%q normalized to %q (effective %q), want %q", tc.raw, s.UnsafeUploadDir, s.EffectiveUnsafeUploadDir(), tc.want)
		}
		if err := Save(p, s); err != nil {
			t.Fatal(err)
		}
		got, err := Load(p)
		if err != nil || got.UnsafeUploadDir != tc.want {
			t.Fatalf("round-trip %q => %q, %v", tc.want, got.UnsafeUploadDir, err)
		}
	}
}

func TestFontsPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	s := Default()
	if s.UIFont != "" || s.TerminalFont != "" || !s.MonospacedOnly {
		t.Fatalf("default fonts %+v", s)
	}
	s.UIFont, s.TerminalFont, s.TerminalFontSize, s.MonospacedOnly = "Noto Sans", "JetBrains Mono", 15, false
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil || !reflect.DeepEqual(got, s) {
		t.Fatalf("got %+v %v, want %+v", got, err, s)
	}
	// A file of before the font settings keeps the monospaced filter on.
	os.WriteFile(path, []byte(`{"theme":"dark","terminalFontSize":14}`), 0o600)
	if got, _ := Load(path); !got.MonospacedOnly || got.TerminalFont != "" {
		t.Errorf("old file %+v", got)
	}
}

func TestOSC52Policy(t *testing.T) {
	if g, h := ResolveOSC52Write(OSC52Ask, ""), ResolveOSC52Write(OSC52Deny, OSC52Allow); g != OSC52Ask || h != OSC52Allow {
		t.Fatalf("resolve %s %s", g, h)
	}
	if ResolveOSC52Write(OSC52Deny, "") != OSC52Deny {
		t.Fatal("empty host follows the global policy")
	}
	if ResolveOSC52Write("nope", "nope") != OSC52Ask {
		t.Fatal("invalid policy is ask")
	}
	s := Default()
	if s.OSC52Write != OSC52Ask || s.OSC52MaxBytes != OSC52MaxDefault {
		t.Fatalf("default %+v", s)
	}
	s.OSC52Write, s.OSC52MaxBytes = "nope", 10
	s.Normalize()
	if s.OSC52Write != OSC52Ask || s.OSC52MaxBytes != OSC52MaxDefault {
		t.Fatalf("normalized %+v", s)
	}
	s.OSC52Write, s.OSC52MaxBytes = OSC52Ask, OSC52MaxMin
	s.Normalize()
	if s.OSC52Write != OSC52Ask || s.OSC52MaxBytes != OSC52MaxMin {
		t.Fatalf("kept %+v", s)
	}
	s.OSC52MaxBytes = OSC52MaxMax + 1
	s.Normalize()
	if s.OSC52MaxBytes != OSC52MaxDefault {
		t.Fatalf("ceiling %+v", s)
	}
	p := filepath.Join(t.TempDir(), "s.json")
	os.WriteFile(p, []byte(`{"theme":"dark"}`), 0o600)
	got, err := Load(p)
	if err != nil || got.OSC52Write != OSC52Ask || got.OSC52MaxBytes != OSC52MaxDefault || !got.OSC52Notify {
		t.Fatalf("old file %+v %v", got, err)
	}
	os.WriteFile(p, []byte(`{"osc52Notify":false}`), 0o600)
	if got, err := Load(p); err != nil || got.OSC52Notify {
		t.Fatalf("notify off %+v %v", got, err)
	}
}

func TestMetricsDefaults(t *testing.T) {
	d := Default()
	if !d.MetricsEnabled || d.MetricsInterval != 2 || d.MetricsMount != "" {
		t.Fatalf("defaults %+v", d)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	// A file from before metrics keeps the bar on, at 2 seconds, with no extra mount.
	os.WriteFile(path, []byte(`{"theme":"dark","terminalFontSize":14}`), 0o600)
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !got.MetricsEnabled || got.MetricsInterval != 2 || got.MetricsMount != "" || got.TerminalFontSize != 14 {
		t.Fatalf("old file %+v", got)
	}
	os.WriteFile(path, []byte(`{"metricsEnabled":false,"metricsInterval":10,"metricsMount":"/mnt/my disk"}`), 0o600)
	got, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.MetricsEnabled || got.MetricsInterval != 10 || got.MetricsMount != "/mnt/my disk" {
		t.Fatalf("kept %+v", got)
	}
	os.WriteFile(path, []byte(`{"metricsEnabled":false,"metricsInterval":7,"metricsMount":"/data/$(reboot)"}`), 0o600)
	got, err = Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.MetricsEnabled || got.MetricsInterval != 2 || got.MetricsMount != "" {
		t.Fatalf("normalized %+v", got)
	}
}

func TestNormalizeFonts(t *testing.T) {
	for in, want := range map[string]string{
		"  Fira Code ":           "Fira Code",
		"Menlo, monospace":       "",
		"a\nb":                   "",
		strings.Repeat("x", 200): "",
		"思源黑体":                   "思源黑体",
	} {
		s := Default()
		s.UIFont, s.TerminalFont, s.TerminalFallbackFont = in, in, in
		s.Normalize()
		if s.UIFont != want || s.TerminalFont != want || s.TerminalFallbackFont != want {
			t.Errorf("%q: %q %q %q, want %q", in, s.UIFont, s.TerminalFont, s.TerminalFallbackFont, want)
		}
	}
}

// TestMaterials: the sidebar is translucent and the content opaque by
// default, as before the setting, and each keeps its own choice.
func TestMaterials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(`{"theme":"dark","contentMaterial":"frosted"}`), 0o600)
	s, err := Load(path)
	if err != nil || s.ChromeMaterial != MaterialTranslucent || s.ContentMaterial != MaterialOpaque {
		t.Fatalf("old file %+v %v", s, err)
	}
	s.ChromeMaterial, s.ContentMaterial = MaterialOpaque, MaterialTranslucent
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load(path); got.ChromeMaterial != MaterialOpaque || got.ContentMaterial != MaterialTranslucent {
		t.Errorf("got %+v", got)
	}
}

func TestOSC52ExplicitPoliciesPersist(t *testing.T) {
	for _, policy := range []string{OSC52Allow, OSC52Ask, OSC52Deny} {
		s := Default()
		s.OSC52Write = policy
		path := filepath.Join(t.TempDir(), "settings.json")
		if err := Save(path, s); err != nil {
			t.Fatal(err)
		}
		got, err := Load(path)
		if err != nil || got.OSC52Write != policy {
			t.Fatalf("policy %s became %s: %v", policy, got.OSC52Write, err)
		}
		if ResolveOSC52Write(policy, "") != policy {
			t.Fatalf("global %s changed", policy)
		}
		if ResolveOSC52Write("invalid", policy) != policy {
			t.Fatalf("host %s changed", policy)
		}
	}
}

func TestUpdateInterval(t *testing.T) {
	if d := Default(); d.UpdateIntervalHours != 1 || !d.CheckUpdates {
		t.Fatalf("default %d %v", d.UpdateIntervalHours, d.CheckUpdates)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	for in, want := range map[string]int{`{}`: 1, `{"updateIntervalHours":6}`: 6, `{"updateIntervalHours":24}`: 24, `{"updateIntervalHours":3}`: 1, `{"updateIntervalHours":0}`: 1} {
		os.WriteFile(path, []byte(in), 0o600)
		if s, err := Load(path); err != nil || s.UpdateIntervalHours != want {
			t.Errorf("%s: %d %v, want %d", in, s.UpdateIntervalHours, err, want)
		}
	}
}

func TestBackupTargets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	os.WriteFile(p, []byte(`{"backupTargets":[
		{"id":" nas ","name":" NAS ","kind":"webdav","url":" https://dav.example.com ","keep":5000,"autoHours":24},
		{"id":"nas","name":"twice","kind":"s3"},
		{"id":"ftp","name":"FTP","kind":"ftp"},
		{"id":"a/b","name":"bad ID","kind":"gist"},
		{"id":"s3","name":"S3","kind":"s3","bucket":"b","keep":-1,"autoHours":3,"omitSecrets":true}
	]}`), 0o600)
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	ts := s.BackupTargets
	if len(ts) != 2 {
		t.Fatalf("kept %+v", ts)
	}
	if n := ts[0]; n.ID != "nas" || n.Name != "NAS" || n.URL != "https://dav.example.com" || n.Keep != BackupKeepMax || n.AutoHours != 24 || n.OmitSecrets {
		t.Errorf("first %+v", n)
	}
	if b := ts[1]; b.ID != "s3" || b.Keep != 0 || b.AutoHours != 0 || !b.OmitSecrets {
		t.Errorf("second %+v", b)
	}
	if got, ok := s.BackupTarget("s3"); !ok || got.Bucket != "b" {
		t.Errorf("BackupTarget(s3) = %+v, %v", got, ok)
	}
	if _, ok := s.BackupTarget("ftp"); ok {
		t.Error("a target of no kind was kept")
	}
}

func TestLanguagesRoundTrip(t *testing.T) {
	for _, lang := range append([]string{""}, Languages...) {
		t.Run(lang, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			s := Default()
			s.Language = lang
			if err := Save(path, s); err != nil {
				t.Fatal(err)
			}
			got, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if got.Language != lang {
				t.Errorf("language = %q, want %q", got.Language, lang)
			}
		})
	}
}

func TestTerminalSchemes(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	s := Default()
	s.TerminalScheme = "nord"
	sc := theme.Schemes[0]
	sc.ID, sc.Name = theme.CustomPrefix+"Mine", "Mine"
	s.AddTerminalScheme(sc)
	if s.TerminalScheme != sc.ID || len(s.TerminalSchemes) != 1 {
		t.Fatalf("import not chosen: %+v", s.TerminalSchemes)
	}
	// Again, under the same name: replaced, not added.
	sc.Background = "#000000"
	s.AddTerminalScheme(sc)
	if len(s.TerminalSchemes) != 1 || s.TerminalSchemes[0].Background != "#000000" {
		t.Fatalf("reimport %+v", s.TerminalSchemes)
	}
	if err := Save(p, s); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(p); err != nil || !reflect.DeepEqual(got, s) {
		t.Fatalf("round trip %+v %v", got.TerminalSchemes, err)
	}
	s.RemoveTerminalScheme(sc.ID)
	if s.TerminalScheme != "" || len(s.TerminalSchemes) != 0 {
		t.Errorf("removed scheme still chosen: %q", s.TerminalScheme)
	}
	// A broken or built-in looking entry is dropped, an unknown choice
	// cleared.
	os.WriteFile(p, []byte(`{"terminalScheme":"gone","terminalSchemes":[{"id":"dracula","name":"x"},{"id":"custom:bad","name":"bad","foreground":"red"}]}`), 0o600)
	if got, _ := Load(p); got.TerminalScheme != "" || got.TerminalSchemes != nil {
		t.Errorf("not normalized: %q %+v", got.TerminalScheme, got.TerminalSchemes)
	}
	s = Default()
	for i := range MaxTerminalSchemes + 1 {
		sc.ID = theme.CustomPrefix + strings.Repeat("x", i+1)
		s.AddTerminalScheme(sc)
	}
	if len(s.TerminalSchemes) != MaxTerminalSchemes || s.TerminalScheme != sc.ID || s.TerminalSchemes[0].ID != theme.CustomPrefix+"xx" {
		t.Errorf("%d schemes, chosen %q", len(s.TerminalSchemes), s.TerminalScheme)
	}
}

func TestShortcutsNormalize(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	os.WriteFile(p, []byte(`{"shortcuts":{"newTab":"super+j","find":"super+enter","":"super+k","x":"nonsense"}}`), 0o600)
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Shortcuts) != 1 || s.Shortcuts["newTab"] != "super+j" {
		t.Errorf("shortcuts %v", s.Shortcuts)
	}
	os.WriteFile(p, []byte(`{"shortcuts":{"find":"bad"}}`), 0o600)
	if s, _ := Load(p); s.Shortcuts != nil {
		t.Errorf("shortcuts %v", s.Shortcuts)
	}
}

// TestUIZoom: the interface zoom follows the system by default, and
// keeps only a zoom the user can choose.
func TestUIZoom(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	for in, want := range map[string]int{`{}`: 0, `{"uiZoom":150}`: 150, `{"uiZoom":80}`: 80, `{"uiZoom":133}`: 0, `{"uiZoom":-5}`: 0, `{"uiZoom":500}`: 0} {
		os.WriteFile(path, []byte(in), 0o600)
		if s, err := Load(path); err != nil || s.UIZoom != want {
			t.Errorf("%s: %d %v, want %d", in, s.UIZoom, err, want)
		}
	}
}

func TestHighlight(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(`{}`), 0o600)
	s, err := Load(path)
	if err != nil || !s.Highlight.On || len(s.Highlight.PresetsOn()) != len(highlight.Presets) {
		t.Fatalf("defaults: %+v %v", s.Highlight, err)
	}
	os.WriteFile(path, []byte(`{"highlight":{"on":false,"presetsOff":["errors","gone"],"rules":[{"pattern":"x","color":40},{"pattern":""},{"pattern":"y","regex":true,"color":3,"bold":true}]}}`), 0o600)
	s, err = Load(path)
	h := s.Highlight
	if err != nil || h.On || !slices.Equal(h.PresetsOff, []string{"errors"}) || slices.Contains(h.PresetsOn(), "errors") {
		t.Fatalf("loaded: %+v %v", h, err)
	}
	if len(h.Rules) != 2 || h.Rules[0].Color != 1 || h.Rules[1].Pattern != "y" || !h.Rules[1].Bold || !h.Rules[1].Regex {
		t.Errorf("rules %+v", h.Rules)
	}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if again, _ := Load(path); !reflect.DeepEqual(again.Highlight, h) {
		t.Errorf("saved %+v, loaded %+v", h, again.Highlight)
	}
}

// TestFilesEdge: a files pane opens on the right by default and for any
// value but below, which is kept.
func TestFilesEdge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(`{"theme":"dark","filesEdge":"left"}`), 0o600)
	s, err := Load(path)
	if err != nil || s.FilesEdge != FilesRight || s.OpenLocalOnStart {
		t.Fatalf("old file %+v %v", s, err)
	}
	s.FilesEdge, s.OpenLocalOnStart = FilesBelow, true
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load(path); got.FilesEdge != FilesBelow || !got.OpenLocalOnStart {
		t.Errorf("saved %+v", got)
	}
}

// TestToolPanes: the rail replaces its pane by default and for any value
// but side by side, which is kept.
func TestToolPanes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(`{"theme":"dark","toolPanes":"tabs"}`), 0o600)
	s, err := Load(path)
	if err != nil || s.ToolPanes != "" {
		t.Fatalf("old file %+v %v", s, err)
	}
	s.ToolPanes = ToolPanesSplit
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load(path); got.ToolPanes != ToolPanesSplit {
		t.Errorf("saved %+v", got)
	}
}

// TestRailHidden: the rail shows every item by default; the items hidden
// are kept once each, trimmed, those this version does not know as well,
// and showing one again takes it off the list without touching the list
// it was copied from.
func TestRailHidden(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	os.WriteFile(path, []byte(`{"theme":"dark"}`), 0o600)
	s, err := Load(path)
	if err != nil || s.RailHidden != nil || !s.RailShown("docker") {
		t.Fatalf("old file %v %v", s.RailHidden, err)
	}
	os.WriteFile(path, []byte(`{"theme":"dark","railHidden":[" docker","tmux","","docker","later"]}`), 0o600)
	s, err = Load(path)
	if err != nil || !slices.Equal(s.RailHidden, []string{"docker", "tmux", "later"}) {
		t.Fatalf("loaded %q %v", s.RailHidden, err)
	}
	if s.RailShown("docker") || !s.RailShown("monitor") {
		t.Errorf("shown docker %v monitor %v", s.RailShown("docker"), s.RailShown("monitor"))
	}
	held := s
	s.SetRailShown("docker", true)
	s.SetRailShown("logs", false)
	s.SetRailShown("logs", false)
	if !slices.Equal(s.RailHidden, []string{"tmux", "later", "logs"}) || !slices.Equal(held.RailHidden, []string{"docker", "tmux", "later"}) {
		t.Fatalf("set %q, held %q", s.RailHidden, held.RailHidden)
	}
	if err := Save(path, s); err != nil {
		t.Fatal(err)
	}
	if got, _ := Load(path); !slices.Equal(got.RailHidden, s.RailHidden) {
		t.Errorf("saved %q", got.RailHidden)
	}
	for _, id := range []string{"tmux", "later", "logs"} {
		s.SetRailShown(id, true)
	}
	if s.RailHidden != nil {
		t.Errorf("all shown %q", s.RailHidden)
	}
}

func TestRenewalNotifyDefault(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	// A file from before the setting keeps the notifications on.
	os.WriteFile(p, []byte(`{"theme":"dark"}`), 0o600)
	s, err := Load(p)
	if err != nil || !s.RenewalNotify || s.RenewalNotified != nil {
		t.Fatalf("loaded %v %v %v", s.RenewalNotify, s.RenewalNotified, err)
	}
	s.RenewalNotify, s.RenewalNotified = false, map[string]string{"h1": "2026-11-01"}
	if err := Save(p, s); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil || got.RenewalNotify || got.RenewalNotified["h1"] != "2026-11-01" {
		t.Fatalf("reloaded %v %v %v", got.RenewalNotify, got.RenewalNotified, err)
	}
}

func TestTerminalTransfersDefault(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	// A file from before the setting takes transfers, each asked about.
	os.WriteFile(p, []byte(`{"theme":"dark"}`), 0o600)
	s, err := Load(p)
	if err != nil || !s.TerminalTransfers {
		t.Fatalf("loaded %v %v", s.TerminalTransfers, err)
	}
	s.TerminalTransfers = false
	if err := Save(p, s); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(p); err != nil || got.TerminalTransfers {
		t.Fatalf("reloaded %v %v", got.TerminalTransfers, err)
	}
}

func TestTerminalTransferSettings(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	// Legacy false disables both protocols while preserving the default rz flag.
	os.WriteFile(p, []byte(`{"terminalTransfers":false}`), 0o600)
	s, err := Load(p)
	if err != nil || s.ZmodemEnabled() || s.TrzszEnabled() || s.AnyTerminalTransferEnabled() || s.TerminalTransfer.RzArgs != DefaultRzArgs || s.EffectiveDropProtocol() != TermDropAsk {
		t.Fatalf("legacy false loaded %+v (%v)", s.TerminalTransfer, err)
	}
	if s.TerminalTransfer.DownloadAsk != TermDownloadAsk {
		t.Fatalf("download default %q", s.TerminalTransfer.DownloadAsk)
	}

	// Independent toggles and explicit empty rz flags survive save/load.
	s = Default()
	s.SetTrzszEnabled(false)
	s.TerminalTransfer.DropProtocol = TermDropZmodem
	s.TerminalTransfer.RzArgs = ""
	s.TerminalTransfer.TrzArgs = "-y"
	dir := filepath.Join(t.TempDir(), "sz")
	s.TerminalTransfer.DownloadDir = "  " + dir + "  "
	s.TerminalTransfer.DownloadAsk = TermDownloadDefault
	if err := Save(p, s); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !got.ZmodemEnabled() || got.TrzszEnabled() || !got.TerminalTransfers {
		t.Fatalf("toggles: z=%v t=%v legacy=%v", got.ZmodemEnabled(), got.TrzszEnabled(), got.TerminalTransfers)
	}
	if got.EffectiveDropProtocol() != TermDropZmodem || got.TerminalTransfer.RzArgs != "" || got.TerminalTransfer.TrzArgs != "-y" || got.TerminalTransfer.DownloadDir != dir || got.TerminalTransfer.DownloadAsk != TermDownloadDefault {
		t.Fatalf("reloaded %+v", got.TerminalTransfer)
	}

	// Disabling the active drop protocol resets it to ask.
	got.SetZmodemEnabled(false)
	if got.AnyTerminalTransferEnabled() || got.TerminalTransfers || got.EffectiveDropProtocol() != TermDropAsk {
		t.Fatalf("both disabled: z=%v t=%v legacy=%v drop=%q", got.ZmodemEnabled(), got.TrzszEnabled(), got.TerminalTransfers, got.EffectiveDropProtocol())
	}

	// Invalid on-disk values are sanitized on load.
	os.WriteFile(p, []byte(`{"terminalTransfer":{"dropProtocol":"unknown","rzArgs":"-E; rm -rf /","trzArgs":"-y && id","downloadDir":"relative/dir","downloadAsk":"never"}}`), 0o600)
	got, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.TerminalTransfer.DropProtocol != TermDropAsk || got.TerminalTransfer.RzArgs != DefaultRzArgs || got.TerminalTransfer.TrzArgs != "" || got.TerminalTransfer.DownloadDir != "" || got.TerminalTransfer.DownloadAsk != TermDownloadAsk {
		t.Fatalf("sanitized %+v", got.TerminalTransfer)
	}
}

func TestTransferArgsAndCommands(t *testing.T) {
	for _, tc := range []struct {
		cmd, in, want string
		ok            bool
	}{
		{"rz", "", "", true},
		{"rz", "   ", "", true},
		{"rz", "-E", "-E", true},
		{"rz", " -Ebe ", "-Ebe", true},
		{"rz", "rz -Ebe", "-Ebe", true},
		{"rz", "rz", "", true},
		{"rz", "-y -b -e", "-y -b -e", true},
		{"rz", "-w 4096 --rename --bufsize=8192", "-w 4096 --rename --bufsize=8192", true},
		{"trz", "trz -y -b", "-y -b", true},
		{"rz", "-E; rm -rf /", "", false},
		{"rz", "-E && id", "", false},
		{"rz", "-E | cat", "", false},
		{"rz", "-E $(whoami)", "", false},
		{"rz", "-E `id`", "", false},
		{"rz", "-E\nwhoami", "", false},
		{"rz", "-E\r", "", false},
		{"rz", "-", "", false},
		{"rz", "--", "", false},
		{"rz", "plainarg", "", false},
		{"rz", "-w 4096 extra", "", false},
		{"rz", "--bufsize=4096 extra", "", false},
		{"rz", "-" + string(make([]byte, maxTransferArgsLen)), "", false},
	} {
		got, ok := ParseTransferArgs(tc.cmd, tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ParseTransferArgs(%q, %q) = (%q, %v), want (%q, %v)", tc.cmd, tc.in, got, ok, tc.want, tc.ok)
		}
	}
	if got := BuildRzCommand(""); got != "rz" {
		t.Fatalf("BuildRzCommand empty = %q", got)
	}
	if got := BuildRzCommand("-Ebe"); got != "rz -Ebe" {
		t.Fatalf("BuildRzCommand -Ebe = %q", got)
	}
	if got := BuildRzCommand("-E; id"); got != "rz -E" {
		t.Fatalf("BuildRzCommand unsafe = %q", got)
	}
	for _, tc := range []struct {
		args string
		dirs bool
		want string
	}{
		{"", false, "trz"},
		{"", true, "trz -d"},
		{"-y", false, "trz -y"},
		{"-y", true, "trz -d -y"},
		{"-yd", true, "trz -yd"},
		{"--directory -y", true, "trz --directory -y"},
		{"--dragfile", true, "trz -d --dragfile"},
		{"-y; id", true, "trz -d"},
	} {
		if got := BuildTrzCommand(tc.args, tc.dirs); got != tc.want {
			t.Errorf("BuildTrzCommand(%q, %v) = %q, want %q", tc.args, tc.dirs, got, tc.want)
		}
	}
}

// TestTerminalCompletion: a file from before the setting, or with a value
// not known, shows inline suggestions; off and the automatic list stay.
func TestTerminalCompletion(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	for _, c := range []struct{ file, want string }{
		{`{"theme":"dark"}`, CompletionInline},
		{`{"terminalCompletion":"everything"}`, CompletionInline},
		{`{"terminalCompletion":"off"}`, CompletionOff},
		{`{"terminalCompletion":"auto"}`, CompletionAuto},
	} {
		os.WriteFile(p, []byte(c.file), 0o600)
		s, err := Load(p)
		if err != nil || s.TerminalCompletion != c.want {
			t.Fatalf("%s: loaded %q %v, want %q", c.file, s.TerminalCompletion, err, c.want)
		}
	}
	s := Default()
	s.TerminalCompletion = CompletionOff
	if err := Save(p, s); err != nil {
		t.Fatal(err)
	}
	if got, err := Load(p); err != nil || got.TerminalCompletion != CompletionOff {
		t.Fatalf("reloaded %q %v", got.TerminalCompletion, err)
	}
}

func TestSessionLogDir(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	dir := filepath.Join(t.TempDir(), "logs")
	for in, want := range map[string]string{"": "", "  " + dir + " ": dir, "relative/logs": "", "~/logs": ""} {
		s := Default()
		s.SessionLog.Dir = in
		if err := Save(p, s); err != nil {
			t.Fatal(err)
		}
		got, err := Load(p)
		if err != nil || got.SessionLog.Dir != want {
			t.Errorf("dir %q loaded as %q, want %q (%v)", in, got.SessionLog.Dir, want, err)
		}
	}
}

func TestNormalizeTerminalType(t *testing.T) {
	for in, want := range map[string]string{"": "", " linux ": "linux", "xterm-256color": "", "vt 100": "", "-x": ""} {
		s := Default()
		s.TerminalType = in
		s.Normalize()
		if s.TerminalType != want {
			t.Errorf("TerminalType %q normalized to %q, want %q", in, s.TerminalType, want)
		}
	}
}

func TestNormalizeRDPClient(t *testing.T) {
	for in, want := range map[string]string{"": "", RDPClientSystem: RDPClientSystem, "builtin": "", "bogus": ""} {
		s := Default()
		s.RDPClient = in
		s.Normalize()
		if s.RDPClient != want {
			t.Errorf("RDPClient %q normalized to %q, want %q", in, s.RDPClient, want)
		}
	}
}
