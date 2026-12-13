package app

import (
	"strings"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/theme"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

// snippetVarsFor is where a snippet's filled-in body goes: the label of
// the sheet's button and, when the sheet takes the place of another, the
// owner of that one, leave hiding it and back showing it again.
type snippetVarsFor struct {
	submit func(locales.Messages) string
	owner  any
	leave  func()
	back   func()
}

// snippetVarForm is the sheet asking for the variables of a snippet's
// body. The body and the values stay in memory, for this one run.
type snippetVarForm struct {
	name, body string
	vars       []assets.SnippetVar
	vals       []string
	err        string
	to         snippetVarsFor
	// run takes the filled-in body; an error keeps the sheet open.
	run func(text string) error
}

// fillSnippet runs run with the body of the snippet name, its variables
// filled in: at once when it has none, else once the sheet asking for them
// is filled in. The error is run's, or why the body cannot be filled in.
func (a *App) fillSnippet(name, body string, to snippetVarsFor, run func(text string) error) error {
	vars := assets.SnippetVars(body)
	if len(vars) == 0 {
		text, err := assets.ExpandSnippet(body, nil)
		if err != nil {
			return err
		}
		return run(text)
	}
	a.closeSnippetVars()
	f := &snippetVarForm{name: name, body: body, vars: vars, vals: make([]string, len(vars)), to: to, run: run}
	for i, v := range vars {
		f.vals[i] = v.Default
	}
	if to.leave != nil {
		to.leave()
	}
	a.snippets.vars, a.snippets.varsShowing = f, true
	return nil
}

// values are the sheet's values by variable name.
func (f *snippetVarForm) values() map[string]string {
	out := make(map[string]string, len(f.vars))
	for i, v := range f.vars {
		out[v.Name] = f.vals[i]
	}
	return out
}

// submitSnippetVars runs the sheet's body as filled in, closing it unless
// that fails.
func (a *App) submitSnippetVars(m locales.Messages) {
	f := a.snippets.vars
	if f == nil {
		return
	}
	text, err := assets.ExpandSnippet(f.body, f.values())
	if err == nil {
		err = f.run(text)
	}
	if err != nil {
		f.err = snippetErrorText(m, err)
		return
	}
	a.closeSnippetVars()
}

// closeSnippetVars closes the sheet, forgetting what was typed in it, and
// shows the sheet it took the place of again.
func (a *App) closeSnippetVars() {
	f := a.snippets.vars
	if f == nil {
		return
	}
	a.snippets.vars, a.snippets.varsShowing = nil, false
	if f.to.back != nil {
		f.to.back()
	}
}

// snippetVarsKeep reports whether the variables sheet stands in for the
// sheet of owner, which is to stay.
func (a *App) snippetVarsKeep(owner any) bool {
	return a.snippets.vars != nil && a.snippets.vars.to.owner == owner
}

// snippetModeLabel names the action sending a snippet, as it sends.
func snippetModeLabel(enter bool) func(locales.Messages) string {
	if enter {
		return locales.Messages.SnippetSendEnter
	}
	return locales.Messages.SnippetInsert
}

// snippetVarsSheet asks for the variables of a snippet's body, one field
// each, showing the body as it will be.
func (a *App) snippetVarsSheet(c *ui.Context, m locales.Messages) {
	f := a.snippets.vars
	if f == nil {
		return
	}
	tok := currentTokens(c)
	sheet(ui.Modal(c, &a.snippets.varsShowing, func() {
		ui.Column(c).Width(440).Gap(theme.Space(3)).Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c).Gap(theme.Space(0.5)).Children(func() {
				sheetTitle(c, m.SnippetVarsTitle())
				ui.Text(c, f.name).FontSize(theme.Footnote).TextColor(tok.TextMuted).SingleLine()
			})
			sheetScroll(ui.Scroll(c.Key("snippet:vars")).Shrink(1).MinHeight(0)).Children(func() {
				ui.Form(c, func() {
					for i, v := range f.vars {
						ui.Field(c, v.Name, func() {
							in := formTextInput(c.Key("snippet:var:"+v.Name), &f.vals[i]).Label(v.Name).Font(a.termFamily())
							if !v.HasDefault {
								in.Placeholder(m.SnippetVarRequired())
							}
							if i == 0 {
								in.AutoFocus()
								a.snippets.varsHold.apply(c, f, in)
							}
							if in.Submitted() {
								a.submitSnippetVars(m)
							}
						})
					}
					ui.Field(c, m.SnippetVarsPreview(), func() {
						ui.Scroll(c.Key("snippet:vars:preview")).FillWidth().MaxHeight(theme.Space(30)).Radius(theme.RadiusSmall).
							Background(a.contentSurfaceFill(tok.Inset)).Border(1, tok.Line).Children(func() {
							ui.Column(c).FillWidth().Padding(theme.Space(2), theme.Space(2.5)).Children(func() {
								ui.Text(c, assets.PreviewSnippet(f.body, f.values())).Font(a.termFamily()).FontSize(theme.Footnote)
							})
						})
					})
				})
			})
			if f.err != "" {
				ui.Text(c, f.err).FontSize(theme.Footnote).TextColor(tok.Danger)
			}
			ui.Row(c).Gap(theme.Space(2)).Children(func() {
				ui.Spacer(c)
				if pill(c, m.Cancel(), false, false, false) {
					a.snippets.varsShowing = false
				}
				if pill(c, f.to.submit(m), true, false, false) {
					a.submitSnippetVars(m)
				}
			})
		})
	}), tok)
	if !a.snippets.varsShowing && a.snippets.vars == f {
		a.closeSnippetVars()
	}
}

// snippetVarsNote is the line under a snippet's body in its sheet: the
// variables it has, or how to write one.
func snippetVarsNote(m locales.Messages, body string) string {
	vars := assets.SnippetVars(body)
	if len(vars) == 0 {
		return m.SnippetVarsHint("{{host}}", "{{port:22}}", `\{{`)
	}
	names := make([]string, len(vars))
	for i, v := range vars {
		names[i] = v.Name
	}
	return m.SnippetVarsFound(strings.Join(names, ", "))
}
