package app

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/Licoy/sshyard/internal/ai/llm"
	"github.com/Licoy/sshyard/internal/icons"
	"github.com/Licoy/sshyard/internal/theme"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

func (a *App) commandSuggestFrame(c *ui.Context, cn *conn, tb ui.Rect, m locales.Messages) {
	v, t, w := cn.tv, cn.s.Term, a.winState
	s := &v.suggest
	if s.showsHistory() {
		a.commandHistoryView(c, cn, tb, m)
		return
	}
	if !a.commandTarget(w, cn) {
		s.cancelCommandSuggestion()
		return
	}
	r := s.command
	if r != nil && !a.sameCommandTarget(w, cn, r) {
		s.cancelCommandSuggestion()
		return
	}
	if r != nil && !r.clearBy.IsZero() {
		if v.insertAfterErase(r, c.Now(), r.eraseShell) {
			return
		}
		if !r.clearBy.IsZero() {
			wake := r.clearBy
			if !r.emptySince.IsZero() {
				if settled := r.emptySince.Add(commandEraseSettle); settled.Before(wake) {
					wake = settled
				}
			}
			c.After(wake.Sub(c.Now()))
		}
	}
	replacing := r != nil && (r.probeCancel != nil || !r.clearBy.IsZero())
	keepForRetry := r != nil && r.replaceFailed && s.sameCommandPrompt(t)
	if !s.offersCommand(t) && !replacing && !keepForRetry {
		s.cancelCommandSuggestion()
		return
	}
	if r != nil && (!replacing && !keepForRetry && s.input != r.input || r.waiting && a.unlock.after == nil) {
		s.cancelCommandSuggestion()
		r = nil
	}
	locale := c.Locale()
	start := func() { a.beginCommandSuggestion(w, cn, locale) }
	a.commandOverlay(c, cn, tb, "command-ai", m.CompletionAI(), func(tok theme.Tokens) {
		switch {
		case r == nil:
			if s.history.unavailable {
				ui.Text(c, m.CompletionHistoryUnavailable()).FontSize(theme.Caption).TextColor(tok.TextMuted)
			}
			commandAction(c, tok, "convert", icons.Robot, m.CompletionAI(), m.CompletionAI(), start)
		case r.waiting || r.cancel != nil:
			commandNotice(c, tok, m.CompletionAIWorking(), icons.Close, m.Cancel(), s.dismissCommand)
		case r.err != nil:
			a.commandErrorView(c, m, tok, r.err, start)
		default:
			ui.Text(c, r.result.Summary).FontSize(theme.Body).FillWidth()
			ui.Text(c, m.CompletionRisk(riskOf(m, r.risk))).FontSize(theme.Caption).TextColor(tok.TextMuted)
			replace := func() {
				a.replaceCommand(w, cn, r, c.Now())
				c.Invalidate()
			}
			row := ui.Row(c.Key("result")).AlignItems(ui.Center).FillWidth().Gap(theme.Space(2)).
				KeepFocus().Role(ui.RoleButton).Label(m.CompletionInsertCommand()).Disabled(replacing).
				Cursor(ui.CursorPointer).Padding(theme.Space(1)).Radius(theme.RadiusSmall)
			if row.Hovered() {
				row.Background(tok.Hover)
			}
			if row.Clicked() && !replacing {
				replace()
			}
			row.Children(func() {
				ui.Text(c, r.result.Command).Font("monospace").FontSize(theme.Body).Grow(1).Shrink(1).MinWidth(0)
				ui.Icon(c, icons.Terminal.SVG).Size(theme.Space(4), theme.Space(4)).TextColor(tok.Accent)
			})
			if replacing {
				ui.Text(c, m.CompletionReplacing()).FontSize(theme.Caption).TextColor(tok.TextMuted)
			} else if r.replaceFailed {
				commandNotice(c, tok, m.CompletionReplaceFailed(), icons.Refresh, m.AiRetry(), replace)
			}
			commandAction(c, tok, "original", icons.Close, r.input, m.CompletionKeepOriginal(), s.dismissCommand)
		}
	})
}

func (a *App) commandErrorView(c *ui.Context, m locales.Messages, tok theme.Tokens, err error, retry func()) {
	var api *llm.APIError
	switch {
	case errors.Is(err, errAIProvider):
		commandNotice(c, tok, m.AiNoProvider(), icons.Settings, m.AiSettings(), func() { a.openSettings(prefAI) })
	case errors.Is(err, errAIKey):
		commandNotice(c, tok, m.AiNoKey(), icons.Settings, m.AiSettings(), func() { a.openSettings(prefAI) })
	case errors.Is(err, errCommandSensitive):
		ui.Text(c, m.CompletionSensitive()).FontSize(theme.Body).FillWidth()
	case errors.Is(err, errCommandReply):
		commandNotice(c, tok, m.CompletionInvalidReply(), icons.Refresh, m.AiRetry(), retry)
	case errors.Is(err, llm.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		commandNotice(c, tok, m.AiFailureTimeout(), icons.Refresh, m.AiRetry(), retry)
	case errors.As(err, &api):
		switch api.Status {
		case http.StatusTooManyRequests:
			commandNotice(c, tok, m.CompletionRateLimited(), icons.Refresh, m.AiRetry(), retry)
		case http.StatusUnauthorized, http.StatusForbidden:
			commandNotice(c, tok, m.AiHTTPFailed(strconv.Itoa(api.Status)), icons.Settings, m.AiSettings(), func() { a.openSettings(prefAI) })
		default:
			commandNotice(c, tok, m.AiHTTPFailed(strconv.Itoa(api.Status)), icons.Refresh, m.AiRetry(), retry)
		}
	default:
		label := m.CompletionAIFailed()
		if kind := aiErrText(err); kind != "request" {
			label = aiErrLine(m, kind)
		}
		commandNotice(c, tok, label, icons.Refresh, m.AiRetry(), retry)
	}
}

func (a *App) commandOverlay(c *ui.Context, cn *conn, tb ui.Rect, key, label string, body func(theme.Tokens)) {
	tok := currentTokens(c)
	cr := cn.tv.caret()
	key += ":" + strconv.Itoa(cn.id)
	ui.Overlay(c, func() {
		at := ui.Box(c.Key(key+":at")).Absolute().Left(tb.X+cr.X).Top(tb.Y+cr.Y).Size(cr.W, cr.H).PassThrough()
		panel := ui.Column(c.Key(key)).AttachTo(at, ui.AnchorBottomStart, ui.AnchorTopStart).
			MinWidth(200).MaxWidth(420).Padding(theme.Space(1)).Gap(theme.Space(1)).
			Radius(theme.RadiusCard).Background(tok.Inset).Border(1, tok.GlassEdge).KeepFocus().Label(label)
		tok.Lift.On(panel)
		panel.Children(func() { body(tok) })
	})
}

func (a *App) commandHistoryView(c *ui.Context, cn *conn, tb ui.Rect, m locales.Messages) {
	s := &cn.tv.suggest
	input := s.input
	a.commandOverlay(c, cn, tb, "command-history", m.CommandHistory(), func(tok theme.Tokens) {
		for i, item := range s.history.items {
			row := ui.Row(c.Key("command:"+strconv.Itoa(i))).FillWidth().AlignItems(ui.Center).
				Gap(theme.Space(2)).Padding(theme.Space(1), theme.Space(2)).Radius(theme.RadiusSmall).
				Cursor(ui.CursorPointer).Role(ui.RoleListItem).Selected(i+1 == s.historySel)
			if i+1 == s.historySel || row.Hovered() {
				row.Background(tok.Hover)
			}
			if row.Clicked() && a.commandTarget(a.winState, cn) {
				s.refresh(cn.s.Term)
				if s.input == input {
					cn.tv.acceptCommandHistory(item.line)
				}
			}
			row.Children(func() {
				ui.Icon(c, icons.History.SVG).Size(theme.Space(4), theme.Space(4)).TextColor(tok.TextMuted)
				ui.Text(c, item.line).Font("monospace").FontSize(theme.Body).Grow(1).Shrink(1).MinWidth(0).SingleLine()
				if item.host != "" {
					label := m.CompletionOtherHost()
					if host, ok := a.store.Get(item.host); ok {
						label = host.Label()
					}
					ui.Text(c, label).FontSize(theme.Caption).TextColor(tok.TextMuted).MaxWidth(100).SingleLine()
				}
			})
		}
		if s.offersCommand(cn.s.Term) {
			w, language := a.winState, c.Locale()
			commandAction(c, tok, "convert", icons.Robot, m.CompletionAI(), m.CompletionAI(), func() {
				a.beginCommandSuggestion(w, cn, language)
			})
		}
	})
}

func commandAction(c *ui.Context, tok theme.Tokens, key string, icon *icons.Icon, text, label string, action func()) {
	row := ui.Row(c.Key(key)).FillWidth().AlignItems(ui.Center).KeepFocus().Cursor(ui.CursorPointer).
		Role(ui.RoleButton).Label(label).Gap(theme.Space(2)).Padding(theme.Space(1), theme.Space(2)).Radius(theme.RadiusSmall)
	if row.Hovered() {
		row.Background(tok.Hover)
	}
	if row.Clicked() {
		action()
	}
	row.Children(func() {
		ui.Icon(c, icon.SVG).Size(theme.Space(4), theme.Space(4)).TextColor(tok.Accent)
		ui.Text(c, text).FontSize(theme.Body).Grow(1).Shrink(1).MinWidth(0).SingleLine()
	})
}

func commandNotice(c *ui.Context, tok theme.Tokens, label string, icon *icons.Icon, actionLabel string, action func()) {
	ui.Row(c.Key("notice")).FillWidth().AlignItems(ui.Center).Gap(theme.Space(2)).Children(func() {
		ui.Text(c, label).FontSize(theme.Body).Grow(1).Shrink(1).MinWidth(0).TextColor(tok.TextMuted)
		if (IconButton{Icon: icon, Label: actionLabel, Size: Small}).Clicked(c, "action") {
			action()
		}
	})
}
