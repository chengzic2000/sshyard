package app

import (
	"strconv"

	"github.com/Licoy/sshyard/internal/icons"
	"github.com/Licoy/sshyard/internal/sftpsvc"
	"github.com/Licoy/sshyard/internal/theme"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

func compareCategory(m locales.Messages, kind sftpsvc.DiffKind) string {
	switch kind {
	case compareAll:
		return m.CompareAll()
	case compareDifferent:
		return m.CompareDifferent()
	case sftpsvc.DiffLeftOnly:
		return m.CompareLocalOnly()
	case sftpsvc.DiffRightOnly:
		return m.CompareRemoteOnly()
	case sftpsvc.DiffLeftNewer:
		return m.CompareLocalNewer()
	case sftpsvc.DiffRightNewer:
		return m.CompareRemoteNewer()
	case sftpsvc.DiffSame:
		return m.CompareSame()
	case sftpsvc.DiffConflict:
		return m.CompareConflict()
	default:
		return m.CompareBlocked()
	}
}

func compareFilter(c *ui.Context, ask *compareAsk, m locales.Messages) {
	kinds := [...]sftpsvc.DiffKind{compareDifferent, compareAll, sftpsvc.DiffLeftNewer, sftpsvc.DiffRightNewer,
		sftpsvc.DiffLeftOnly, sftpsvc.DiffRightOnly, sftpsvc.DiffConflict, sftpsvc.DiffBlocked, sftpsvc.DiffSame}
	var current string
	options := make([]string, len(kinds))
	for i, k := range kinds {
		n := len(ask.rows)
		switch k {
		case compareDifferent:
			n -= ask.kinds[sftpsvc.DiffSame]
		case compareAll:
		default:
			n = ask.kinds[k]
		}
		options[i] = compareCategory(m, k) + "  ·  " + strconv.Itoa(n)
		if k == ask.filter {
			current = options[i]
		}
	}
	sel := formSelect(c.Key("filter"), &current, options).Label(current).Width(theme.Space(68)).Shrink(1)
	ui.Local(sel, "filterFocus", func() focusHold { return focusHold{} }).apply(c, ask, sel)
	if sel.Changed() {
		for i, option := range options {
			if option == current {
				ask.setFilter(kinds[i])
			}
		}
	}
}

func (ask *compareAsk) hasSuggestion(dir sftpsvc.Direction) bool {
	for kind, n := range ask.kinds {
		k := sftpsvc.DiffKind(kind)
		if n > 0 && (ask.filter == compareAll || ask.filter == compareDifferent || ask.filter == k) && suggestedDirection(k) == dir {
			return true
		}
	}
	return false
}

func compareActions(c *ui.Context, ask *compareAsk, m locales.Messages) {
	ui.Row(c).Gap(theme.Space(2)).AlignItems(ui.Center).FillWidth().Children(func() {
		compareFilter(c, ask, m)
		ui.Spacer(c)
		up, down, _ := ask.selectionCounts()
		empty := len(ask.visible) == 0 || up+down == 0
		if (IconButton{Icon: icons.Upload, Label: m.CompareUpload(), Disabled: !ask.hasSuggestion(sftpsvc.Upload)}).Clicked(c, "uploadVisible") {
			ask.selectVisible(sftpsvc.Upload)
		}
		if (IconButton{Icon: icons.Download, Label: m.CompareDownload(), Disabled: !ask.hasSuggestion(sftpsvc.Download)}).Clicked(c, "downloadVisible") {
			ask.selectVisible(sftpsvc.Download)
		}
		if (IconButton{Icon: icons.Clear, Label: m.CompareClear(), Disabled: empty}).Clicked(c, "clearVisible") {
			ask.clearVisible()
		}
	})
}

func (ask *compareAsk) compareDirections(c *ui.Context, idx int, m locales.Messages) {
	row := &ask.rows[idx]
	up, down := row.can(sftpsvc.Upload), row.can(sftpsvc.Download)
	if !up && !down {
		return
	}
	upload := IconButton{Icon: icons.Upload, Size: Small, Label: m.Upload(), Disabled: !up, Active: row.dir == sftpsvc.Upload}
	download := IconButton{Icon: icons.Download, Size: Small, Label: m.Download(), Disabled: !down, Active: row.dir == sftpsvc.Download}
	if upload.Clicked(c, "upload") {
		ask.choose(idx, sftpsvc.Upload)
	}
	if download.Clicked(c, "download") {
		ask.choose(idx, sftpsvc.Download)
	}
}

func (ask *compareAsk) compareFile(c *ui.Context, idx int, m locales.Messages) {
	row := &ask.rows[idx]
	tok := currentTokens(c)
	name := shownName(row.Rel)
	box := ui.Row(c).AlignItems(ui.Center).FillWidth().Gap(theme.Space(2)).
		Padding(theme.Space(2), scrollGutter, theme.Space(2), theme.Space(2)).Radius(theme.RadiusSmall)
	if row.selected {
		box.Background(tok.Accent.Alpha(.12))
	}
	box.Children(func() {
		selected := row.selected
		check := ui.Checkbox(c.Key("selected"), &selected, "").Label(name)
		formDisabled(check, !row.can(row.dir)).Shrink(0)
		if selected != row.selected {
			ask.setSelected(idx, selected)
		}
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(theme.Space(1)).Children(func() {
			ui.Row(c).AlignItems(ui.Center).FillWidth().Gap(theme.Space(2)).Children(func() {
				ui.Text(c, name).SingleLine().MinWidth(0).Shrink(1).Grow(1).FontWeight(500).Tooltip(name)
				ui.Text(c, compareCategory(m, row.Kind)).FontSize(theme.Footnote).TextColor(tok.TextMuted)
			})
			if row.Kind == sftpsvc.DiffBlocked {
				return
			}
			ui.Row(c).Wrap().FillWidth().Gap(theme.Space(2)).Children(func() {
				for _, text := range []string{compareStampText(m.Local(), row.Local), compareStampText(m.Remote(), row.Remote)} {
					ui.Text(c, text).FontSize(theme.Footnote).TextColor(tok.TextMuted).SingleLine().Tooltip(text)
				}
			})
			if row.selected && (row.Kind == sftpsvc.DiffLeftNewer && row.dir == sftpsvc.Download ||
				row.Kind == sftpsvc.DiffRightNewer && row.dir == sftpsvc.Upload) {
				ui.Text(c, m.CompareReplaceNewer()).FontSize(theme.Footnote).TextColor(tok.Danger)
			}
		})
		ask.compareDirections(c, idx, m)
	})
}

func compareResults(c *ui.Context, ask *compareAsk, m locales.Messages) {
	tok := currentTokens(c)
	ui.Row(c).Gap(theme.Space(2)).FillWidth().Wrap().Children(func() {
		for kind, n := range ask.kinds {
			label := compareCategory(m, sftpsvc.DiffKind(kind))
			ui.Text(c, label+" "+strconv.Itoa(n)).FontSize(theme.Footnote).TextColor(tok.TextMuted)
		}
	})
	compareActions(c, ask, m)
	ui.Column(c).Grow(1).MinHeight(0).FillWidth().Radius(theme.RadiusCard).Background(tok.Fill).Children(func() {
		if len(ask.visible) == 0 {
			ui.Column(c).Center().Grow(1).Children(func() {
				ui.Text(c, m.CompareEmpty()).FontSize(theme.Footnote).TextColor(tok.TextMuted)
			})
			return
		}
		ui.List(c.Key("results"), &ask.list, len(ask.visible), func(i int) {
			idx := ask.visible[i]
			ask.compareFile(c.Key("diff:"+strconv.Itoa(idx)), idx, m)
		}).Grow(1).FillWidth().MinHeight(0).Label(m.CompareDirs())
	})
	up, down, reverse := ask.selectionCounts()
	ui.Row(c).Gap(theme.Space(2)).FillWidth().Wrap().Children(func() {
		ui.Text(c, m.CompareSummary(strconv.Itoa(up), strconv.Itoa(down))).FontWeight(500)
		if reverse > 0 {
			ui.Text(c, m.CompareReverse(strconv.Itoa(reverse))).TextColor(tok.Danger).FontWeight(600)
		}
	})
}

func (a *App) compareView(c *ui.Context, cn *conn, m locales.Messages) {
	ask := cn.fs.compare
	if ask == nil {
		return
	}
	tok := currentTokens(c)
	w, h := c.Size()
	sheet(stickyModal(c.Key("compare"), &ask.open, func() {
		body := ui.Column(c).Gap(theme.Space(2)).Width(min(float32(840), w-theme.Space(24)))
		if !ask.busy {
			body.Height(min(float32(680), h-theme.Space(24)))
		}
		body.Children(func() {
			sheetTitle(c, m.CompareDirs())
			for _, text := range []string{m.Local() + "  " + shownName(ask.local), m.Remote() + "  " + shownName(ask.remote)} {
				ui.Text(c, text).FontSize(theme.Footnote).SingleLine().FillWidth().Tooltip(text)
			}
			if ask.busy {
				progress := m.ComparingDirs()
				if ask.preparing {
					progress = m.PlanningUpload()
				}
				ui.Text(c, progress).TextColor(tok.TextMuted)
			} else {
				ui.Text(c, m.CompareHint()).FontSize(theme.Footnote).TextColor(tok.TextMuted).Wrap()
				compareResults(c, ask, m)
			}
			ui.Row(c).Gap(theme.Space(2)).FillWidth().Children(func() {
				ui.Spacer(c)
				if pill(c, m.Cancel(), false, false, false) {
					ask.open = false
				}
				if !ask.busy {
					up, down, _ := ask.selectionCounts()
					if pill(c, m.CompareTransfer(), true, false, up+down == 0) {
						a.confirmCompare(cn)
					}
				}
			})
		})
	}), tok)
	if !ask.open && cn.fs.compare == ask {
		cn.fs.cancelCompare()
	}
}
