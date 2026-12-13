package app

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/internal/theme"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

// idleSendFor is the anti-idle input of h's terminals: the host's own
// choice (assets.Host.AntiIdle), else the setting's; none for a host
// that is neither SSH nor Telnet, or a local terminal.
func idleSendFor(s settings.Settings, h assets.Host) session.IdleSend {
	if isLocal(h.ID) || !h.SSH() && h.Protocol != assets.ProtoTelnet {
		return session.IdleSend{}
	}
	on := s.AntiIdle
	switch h.AntiIdle {
	case assets.AntiIdleOn:
		on = true
	case assets.AntiIdleOff:
		on = false
	}
	if !on {
		return session.IdleSend{}
	}
	secs := cmp.Or(h.AntiIdleSeconds, s.AntiIdleSeconds)
	if !settings.IdleSecondsOK(secs) {
		secs = settings.AntiIdleDefault
	}
	p, err := settings.ParseIdleSend(cmp.Or(h.AntiIdleSend, s.AntiIdleSend))
	if err != nil {
		p = []byte{'\r'}
	}
	return session.IdleSend{Every: time.Duration(secs) * time.Second, Payload: p, Anytime: s.AntiIdleAnytime}
}

// idleSettingsChanged reports a change of the anti-idle settings.
func idleSettingsChanged(old, s settings.Settings) bool {
	return old.AntiIdle != s.AntiIdle || old.AntiIdleSeconds != s.AntiIdleSeconds ||
		old.AntiIdleSend != s.AntiIdleSend || old.AntiIdleAnytime != s.AntiIdleAnytime
}

// applyIdleSend gives terminal c the anti-idle input of its host as it
// is saved now.
func (a *App) applyIdleSend(c *conn) {
	if c == nil || c.kind != layout.Terminal || c.s == nil {
		return
	}
	c.s.SetIdleSend(idleSendFor(a.settings, a.liveHost(c.host)))
}

// syncIdleSend gives every terminal its anti-idle input, after the
// settings changed.
func (a *App) syncIdleSend() {
	for _, c := range a.conns {
		a.applyIdleSend(c)
	}
}

// idlePresets are the anti-idle inputs offered by name, in the order of
// idleSendLabels; anything else is custom.
var idlePresets = []string{settings.IdleSendEnter, settings.IdleSendSpaceEnter, settings.IdleSendNUL}

// isIdlePreset reports anti-idle input offered by name.
func isIdlePreset(send string) bool { return slices.Contains(idlePresets, send) }

// idleSendLabels name idlePresets, then a custom input.
func idleSendLabels(m locales.Messages) []string {
	return []string{m.AntiIdleSendEnter(), m.AntiIdleSendSpaceEnter(), m.AntiIdleSendNul(), m.AntiIdleSendCustom()}
}

// hostAntiIdleModes are the host editor's anti-idle choices, in order.
var hostAntiIdleModes = []assets.AntiIdleMode{assets.AntiIdleFollow, assets.AntiIdleOn, assets.AntiIdleOff}

// hasAntiIdle reports a protocol whose terminals take anti-idle input.
func hasAntiIdle(p assets.Protocol) bool { return p == assets.ProtoSSH || p == assets.ProtoTelnet }

// antiIdleRows are the anti-idle rows of the connection settings: the
// switch, then while it is on the interval, the input and when it goes.
func (a *App) antiIdleRows(c *ui.Context, m locales.Messages, g *settingsGroup, s *settings.Settings, changed *bool) {
	g.row(m.AntiIdle(), m.AntiIdleNote(), func() {
		a.idleOn = s.AntiIdle
		if formSwitch(c.Key("antiidle"), &a.idleOn).Label(m.AntiIdle()).Changed() {
			s.AntiIdle, *changed = a.idleOn, true
		}
	})
	if !s.AntiIdle {
		return
	}
	g.row(m.AntiIdleSeconds(), "", func() {
		if formNumberInput(c.Key("antiidlesecs"), &a.idleChoice, settings.AntiIdleMin, settings.AntiIdleMax, 30, m.AntiIdleSeconds(), false) {
			s.AntiIdleSeconds, *changed = int(a.idleChoice), true
		}
	})
	labels := idleSendLabels(m)
	custom := len(idlePresets)
	i := custom
	if j := slices.Index(idlePresets, s.AntiIdleSend); j >= 0 && !a.idleSendCustom {
		i = j
	}
	note := ""
	if i == custom {
		note = m.AntiIdleSendHint()
		if _, err := settings.ParseIdleSend(a.idleSendText); err != nil || a.idleSendText == "" {
			note = m.AntiIdleSendInvalid()
		}
	}
	g.row(m.AntiIdleSend(), note, func() {
		if i == custom {
			if formTextInput(c.Key("antiidletext"), &a.idleSendText).Label(m.AntiIdleSend()).Placeholder(`\r`).Width(140).Changed() {
				if _, err := settings.ParseIdleSend(a.idleSendText); err == nil && a.idleSendText != "" {
					s.AntiIdleSend, *changed = a.idleSendText, true
				}
			}
		}
		sel := labels[i]
		if formSelect(c.Key("antiidlesend"), &sel, labels).Label(m.AntiIdleSend()).Width(160).Changed() {
			switch j := slices.Index(labels, sel); {
			case j == custom:
				a.idleSendCustom = true
				if isIdlePreset(a.idleSendText) {
					a.idleSendText = cmp.Or(s.AntiIdleSend, `\r`)
				}
			case j >= 0:
				a.idleSendCustom = false
				s.AntiIdleSend, *changed = idlePresets[j], true
			}
		}
	})
	g.row(m.AntiIdleWhen(), m.AntiIdleWhenNote(), func() {
		when := 0
		if s.AntiIdleAnytime {
			when = 1
		}
		if formSegmented(c.Key("antiidlewhen"), &when, false, m.AntiIdlePromptOnly(), m.AntiIdleAnytime()).Label(m.AntiIdleWhen()).Changed() {
			s.AntiIdleAnytime, *changed = when == 1, true
		}
	})
}

// loadAntiIdle fills the editor's anti-idle fields from h.
func (f *hostForm) loadAntiIdle(h assets.Host) {
	f.antiIdleIdx = max(slices.Index(hostAntiIdleModes, h.AntiIdle), 0)
	f.antiIdleSecs, f.antiIdleSend = "", h.AntiIdleSend
	if h.AntiIdleSeconds > 0 {
		f.antiIdleSecs = strconv.Itoa(h.AntiIdleSeconds)
	}
}

// applyAntiIdle puts the editor's anti-idle fields into h, or says what
// is wrong with them; a host whose terminals take none keeps none.
func (f *hostForm) applyAntiIdle(m locales.Messages, h *assets.Host) string {
	h.AntiIdle, h.AntiIdleSeconds, h.AntiIdleSend = assets.AntiIdleFollow, 0, ""
	if !hasAntiIdle(h.Protocol) {
		return ""
	}
	h.AntiIdle = hostAntiIdleModes[min(max(f.antiIdleIdx, 0), len(hostAntiIdleModes)-1)]
	if t := strings.TrimSpace(f.antiIdleSecs); t != "" {
		n, err := strconv.Atoi(t)
		if err != nil || !settings.IdleSecondsOK(n) {
			return m.AntiIdleSecondsInvalid(strconv.Itoa(settings.AntiIdleMin), strconv.Itoa(settings.AntiIdleMax))
		}
		h.AntiIdleSeconds = n
	}
	if f.antiIdleSend != "" {
		if _, err := settings.ParseIdleSend(f.antiIdleSend); err != nil {
			return m.AntiIdleSendInvalid()
		}
		h.AntiIdleSend = f.antiIdleSend
	}
	return ""
}

// antiIdleField is the host editor's anti-idle choice, with the interval
// and input that override the setting's while it is not off.
func (a *App) antiIdleField(c *ui.Context, m locales.Messages, tok theme.Tokens, f *hostForm) {
	sideField(c, m.AntiIdle(), func() {
		ui.Column(c).Gap(6).FillWidth().Children(func() {
			formSegmented(c.Key("f:antiidle"), &f.antiIdleIdx, false, m.AntiIdleFollow(), m.AntiIdleHostOn(), m.AntiIdleHostOff()).Label(m.AntiIdle())
			if hostAntiIdleModes[min(max(f.antiIdleIdx, 0), len(hostAntiIdleModes)-1)] == assets.AntiIdleOff {
				return
			}
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, m.AntiIdleSeconds()).FontSize(theme.Caption).TextColor(tok.TextMuted)
					formTextInput(c.Key("f:antiidlesecs"), &f.antiIdleSecs).Label(m.AntiIdleSeconds()).
						Placeholder(strconv.Itoa(a.settings.AntiIdleSeconds)).FillWidth()
				})
				ui.Column(c).Gap(4).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Text(c, m.AntiIdleSend()).FontSize(theme.Caption).TextColor(tok.TextMuted)
					formTextInput(c.Key("f:antiidlesend"), &f.antiIdleSend).Label(m.AntiIdleSend()).
						Placeholder(cmp.Or(a.settings.AntiIdleSend, `\r`)).FillWidth()
				})
			})
			ui.Text(c, m.AntiIdleHostHint()).FontSize(theme.Caption).TextColor(tok.TextMuted)
			ui.Text(c, m.AntiIdleSendHint()).FontSize(theme.Caption).TextColor(tok.TextMuted)
		})
	})
}

// antiIdleFact is the host details' line on anti-idle input: off, or
// how often, and when the focused terminal of the host last sent it.
func (a *App) antiIdleFact(c *ui.Context, m locales.Messages, tok theme.Tokens, h assets.Host) {
	if isLocal(h.ID) || !hasAntiIdle(h.Protocol) {
		return
	}
	v := m.AntiIdleStateOff()
	if is := idleSendFor(a.settings, h); is.Every > 0 {
		v = m.AntiIdleEvery(strconv.Itoa(int(is.Every / time.Second)))
		if cn := a.focused(); cn != nil && cn.kind == layout.Terminal && cn.s != nil && cn.host.ID == h.ID {
			if at, n := cn.s.IdleSent(); n > 0 {
				v = m.AntiIdleLastSent(v, at.Format("15:04"))
			}
		}
	}
	ui.Column(c).Gap(2).FillWidth().Children(func() {
		ui.Text(c, m.AntiIdle()).FontSize(theme.Caption).TextColor(tok.TextMuted)
		ui.Text(c, v).FontSize(theme.Footnote)
	})
}
