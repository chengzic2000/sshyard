package app

import (
	"path/filepath"
	"testing"

	"github.com/Licoy/sshyard/internal/settings"
	"github.com/egoist/mygo/ui"
)

func TestZoomStep(t *testing.T) {
	zs := []int{80, 100, 125}
	for _, tc := range []struct {
		cur, dir, want int
		ok             bool
	}{
		{100, 1, 125, true}, {100, -1, 80, true}, {125, 1, 0, false}, {80, -1, 0, false},
		{110, 1, 125, true}, {110, -1, 100, true}, {200, -1, 125, true},
	} {
		if got, ok := zoomStep(zs, tc.cur, tc.dir); got != tc.want || ok != tc.ok {
			t.Errorf("zoomStep(%d, %d) = %d, %v; want %d, %v", tc.cur, tc.dir, got, ok, tc.want, tc.ok)
		}
	}
}

// The files zoom's actions step it through settings.FilesZooms, save it
// and leave the interface's zoom alone; 100% is saved as the default.
func TestStepFilesZoom(t *testing.T) {
	a, _ := newTestApp(t)
	a.runAction(actFilesZoomIn)
	if a.settings.FilesZoom != 110 || a.settings.UIZoom != 0 {
		t.Fatalf("zoomed in to %d (interface %d)", a.settings.FilesZoom, a.settings.UIZoom)
	}
	if saved, err := settings.Load(filepath.Join(a.p.DataDir, "settings.json")); err != nil || saved.FilesZoom != 110 {
		t.Fatalf("files zoom not saved: %d %v", saved.FilesZoom, err)
	}
	a.runAction(actFilesZoomOut)
	if a.settings.FilesZoom != 0 {
		t.Fatalf("back to 100%% saved as %d", a.settings.FilesZoom)
	}
	a.runAction(actFilesZoomOut)
	a.runAction(actFilesZoomOut)
	a.runAction(actFilesZoomOut)
	if a.settings.FilesZoom != 80 {
		t.Fatalf("zoomed out past the smallest to %d", a.settings.FilesZoom)
	}
	a.runAction(actFilesZoomReset)
	if a.settings.FilesZoom != 0 {
		t.Fatalf("reset to %d", a.settings.FilesZoom)
	}
}

// The wheel zooms only with fontMods held, a step a notch or each
// fontScrollStep a touchpad scrolls, not in its glide; a pinch zooms by
// fontPinchStep of its log scale.
func TestWheelZoomSteps(t *testing.T) {
	var w wheelZoom
	if n, took := w.steps(ui.InputEvent{Kind: ui.InputScroll, DY: -1}); n != 0 || took {
		t.Fatalf("plain wheel zoomed: %d, %v", n, took)
	}
	if n, took := w.steps(ui.InputEvent{Kind: ui.InputScroll, DY: -1, Mods: ui.Ctrl}); n != 1 || !took {
		t.Fatalf("a notch up = %d, %v", n, took)
	}
	if n, _ := w.steps(ui.InputEvent{Kind: ui.InputScroll, DY: 1, Mods: ui.Ctrl}); n != -1 {
		t.Fatalf("a notch down = %d", n)
	}
	if n, took := w.steps(ui.InputEvent{Kind: ui.InputScroll, DY: -fontScrollStep / 2, Mods: ui.Ctrl, Precise: true}); n != 0 || !took {
		t.Fatalf("half a step = %d, %v", n, took)
	}
	if n, _ := w.steps(ui.InputEvent{Kind: ui.InputScroll, DY: -fontScrollStep / 2, Mods: ui.Ctrl, Precise: true}); n != 1 {
		t.Fatalf("a whole step = %d", n)
	}
	if n, took := w.steps(ui.InputEvent{Kind: ui.InputScroll, DY: -10 * fontScrollStep, Mods: ui.Ctrl, Precise: true, Momentum: true}); n != 0 || !took {
		t.Fatalf("glide zoomed: %d, %v", n, took)
	}
	if n, took := w.steps(ui.InputEvent{Kind: ui.InputZoom, Scale: 1.2}); n != 2 || !took {
		t.Fatalf("pinch out = %d, %v", n, took)
	}
	if n, took := w.steps(ui.InputEvent{Kind: ui.InputPointerDown}); n != 0 || took {
		t.Fatalf("a press zoomed: %d, %v", n, took)
	}
}
