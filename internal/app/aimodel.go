package app

import (
	"slices"

	"github.com/Licoy/sshyard/internal/icons"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/internal/theme"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

// unlistedModel returns the provider whose saved pane override needs a
// decision. Check its current list so edits also reach already open panes.
// The list can be incomplete, and the configured default is always usable.
func (a *App) unlistedModel(c *conn) *settings.AIProvider {
	s := c.ai
	if s.agent != "builtin" || s.model == "" {
		return nil
	}
	p := a.paneProvider(c)
	if p == nil || len(p.Models) == 0 || s.model == p.Model {
		return nil
	}
	if s.customModel && s.provider == p.ID || slices.Contains(p.Models, s.model) {
		return nil
	}
	return p
}

// submittedModel resolves Enter to an actual menu entry. Prefer an exact
// ID, breaking ties in favor of the pane's provider. An unmatched query
// only becomes a custom ID through the explicit "Use" menu entry.
func submittedModel(groups [][]modelChoice, current *settings.AIProvider, query string) modelChoice {
	var first, exact modelChoice
	for _, group := range groups {
		if len(group) == 0 {
			continue
		}
		if first.p == nil || group[0].p == current {
			first = group[0]
		}
		for _, mc := range group {
			if mc.model == query && (exact.p == nil || mc.p == current) {
				exact = mc
			}
		}
	}
	if exact.p != nil {
		return exact
	}
	return first
}

func (a *App) modelBanner(c *ui.Context, cn *conn, p *settings.AIProvider) {
	tok, m := currentTokens(c), locales.In(c.Locale())
	ui.Column(c.Key("modelbar")).FillWidth().Padding(theme.Space(2)).Gap(theme.Space(2)).
		Radius(theme.RadiusControl).Background(tok.Warning.Alpha(0.12)).Border(1, tok.Warning.Alpha(0.22)).Children(func() {
		ui.Row(c).FillWidth().Gap(theme.Space(2)).Children(func() {
			ui.Icon(c, icons.Warning.SVG).Size(14, 14).Shrink(0).TextColor(tok.Warning)
			ui.Text(c, m.AiUnlistedModel(cn.ai.model, p.Model)).FontSize(theme.Footnote).Wrap().Grow(1).Shrink(1)
		})
		ui.Row(c).FillWidth().Wrap().Gap(theme.Space(2)).Children(func() {
			if pill(c, m.AiUseDefaultModel(), true, false, false) {
				a.chooseModel(cn, p, p.Model)
			}
			if pill(c, m.AiKeepCustomModel(), false, false, false) {
				a.chooseModel(cn, p, cn.ai.model)
			}
		})
	})
}
