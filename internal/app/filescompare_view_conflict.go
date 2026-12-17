package app

import (
	"path"
	"path/filepath"
	"strconv"

	"github.com/Licoy/sshyard/internal/icons"
	"github.com/Licoy/sshyard/internal/sftpsvc"
	"github.com/Licoy/sshyard/internal/theme"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

// Show exact bytes: two files of different sizes may round to the same KB.
func compareStampText(label string, stamp sftpsvc.Stamp) string {
	if !stamp.Exists {
		return label + "  —"
	}
	when := "—"
	if !stamp.ModTime.IsZero() {
		when = stamp.ModTime.Local().Format("2006-01-02 15:04:05")
	}
	return label + "  " + strconv.FormatInt(stamp.Size, 10) + " B  ·  " + when
}

func conflictDetails(c *ui.Context, ask *conflictAsk, m locales.Messages) {
	it := ask.items[ask.at]
	where := path.Dir(it.Dst)
	if ask.dir == sftpsvc.Download {
		where = filepath.Dir(it.Dst)
	}
	ui.Text(c, m.ConflictMessage(shownName(it.Rel), shownName(where))).Wrap()
	tok := currentTokens(c)
	ui.Column(c).Padding(theme.Space(3)).Gap(theme.Space(1)).FillWidth().Background(tok.Fill).Radius(theme.RadiusCard).Children(func() {
		status := m.CompareConflict()
		switch sftpsvc.CompareStamps(it.Source, it.Target) {
		case sftpsvc.DiffLeftNewer:
			status = m.CompareSourceNewer()
		case sftpsvc.DiffRightNewer:
			status = m.CompareTargetNewer()
		case sftpsvc.DiffSame:
			status = m.CompareSame()
		}
		ui.Text(c, status).FontWeight(600)
		ui.Text(c, compareStampText(m.CompareSource(), it.Source)).FontSize(theme.Footnote).Wrap()
		ui.Text(c, compareStampText(m.CompareTarget(), it.Target)).FontSize(theme.Footnote).Wrap()
	})
	if ask.smart {
		ui.Text(c, m.CompareManual()).FontSize(theme.Footnote).TextColor(tok.TextMuted).Wrap()
	} else if n := ask.left(); n > 1 {
		formCheckbox(c.Key("all"), &ask.all, m.ApplyToAll(strconv.Itoa(n-1)))
	}
}

func (a *App) conflictView(c *ui.Context, cn *conn, m locales.Messages) {
	fs := cn.fs
	ask := fs.conflict
	if ask == nil || ask.at >= len(ask.items) {
		fs.conflict = nil
		return
	}
	tok := currentTokens(c)
	w, h := c.Size()
	sheet(ui.Modal(c.Key("conflict"), &fs.conflictOpen, func() {
		ui.Column(c).Gap(theme.Space(3)).Width(min(float32(600), w-theme.Space(24))).Children(func() {
			ui.Row(c).Gap(theme.Space(2)).AlignItems(ui.Center).Children(func() {
				softTile(c, icons.Warning, tok.Warning, 30)
				ui.Text(c, m.ConflictTitle()).FontSize(theme.Title3).FontWeight(600)
			})
			gutterScroll(c, ui.Scroll(c).MaxHeight(max(float32(80), h-theme.Space(60)))).Children(func() {
				ui.Column(c).Gap(theme.Space(3)).FillWidth().Children(func() { conflictDetails(c, ask, m) })
			})
			a.conflictActions(c, cn, m)
		})
	}), tok)
	if !fs.conflictOpen && fs.conflict == ask {
		fs.conflict = nil
		fs.clearPlanSkips(ask)
	}
}

func (a *App) conflictActions(c *ui.Context, cn *conn, m locales.Messages) {
	fs := cn.fs
	ask := fs.conflict
	// An answer can advance past the last item while building this row.
	smart := ask.canUseOlder()
	canStart := smart || (ask.all && ask.left() > 1)
	ui.Row(c).Gap(theme.Space(2)).FillWidth().Wrap().Children(func() {
		if pill(c, m.Cancel(), false, false, false) {
			fs.conflictOpen = false
		}
		ui.Spacer(c)
		if pill(c, m.Skip(), false, false, false) {
			a.answerConflict(cn, ask, resSkip)
		}
		if pill(c, m.KeepBoth(), false, false, false) {
			a.answerConflict(cn, ask, resRename)
		}
		if ask.dir != sftpsvc.Relay && !ask.smart {
			if pill(c, m.OverwriteOlder(), false, false, !canStart) {
				if smart {
					a.answerConflict(cn, ask, resOlder)
				} else {
					ask.startOlder()
				}
			}
		}
		if pill(c, m.Overwrite(), true, false, false) {
			a.answerConflict(cn, ask, resOverwrite)
		}
	})
}
