package app

import (
	"slices"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

// exitCloseCodes are the setting's choices of what happens to a terminal
// pane whose shell exited, in the order the settings page shows them.
var exitCloseCodes = []string{settings.ExitCloseNever, settings.ExitCloseSuccess, settings.ExitCloseAlways}

// hostExitCloseModes are a host's choices, in the order its editor shows
// them: the setting's first.
var hostExitCloseModes = []assets.ExitCloseMode{assets.ExitCloseFollow, assets.ExitCloseNever, assets.ExitCloseSuccess, assets.ExitCloseAlways}

// exitCloseMode is what happens to h's terminal panes whose shell exited:
// an SSH host's own choice, else global (settings.ExitClose).
func exitCloseMode(global string, h assets.Host) string {
	if hasSSH(h) {
		switch h.ExitClose {
		case assets.ExitCloseNever:
			return settings.ExitCloseNever
		case assets.ExitCloseSuccess:
			return settings.ExitCloseSuccess
		case assets.ExitCloseAlways:
			return settings.ExitCloseAlways
		}
	}
	return global
}

// closesOnExit reports whether a pane whose session is at st closes as
// mode says: only once its shell exited, never on a lost connection, and
// on success only with a code of 0 the server or the system reported.
func closesOnExit(mode string, st session.Status) bool {
	if st.State != session.Exited {
		return false
	}
	switch mode {
	case settings.ExitCloseAlways:
		return true
	case settings.ExitCloseSuccess:
		return st.HasExitCode && st.ExitCode == 0
	}
	return false
}

// armExitClose has terminal pane c, on an SSH host or this computer's
// shell, close when its shell exits as the setting says (closeExited). A
// Telnet, serial or ADB terminal reports no exit and is kept.
func (a *App) armExitClose(c *conn) {
	if c.kind != layout.Terminal || c.s == nil || !hasSSH(c.host) && !isLocal(c.host.ID) {
		return
	}
	c.s.OnExit = func(st session.Status) {
		a.post(func() { a.closeExited(c, st.Connects) })
	}
}

// closeExited closes terminal pane c, whose shell exited on its connects-th
// connection, when its host's exit setting says so and the pane is as it
// was: still open, not connected again since, and no assistant working in
// it.
func (a *App) closeExited(c *conn, connects int) {
	if a.conns[c.id] != c || c.s == nil {
		return
	}
	st := c.s.Status()
	if st.Connects != connects || a.aiWorksIn(c) {
		return
	}
	if closesOnExit(exitCloseMode(a.settings.ExitClose, a.liveHost(c.host)), st) {
		a.CloseSession(c.id)
	}
}

// aiWorksIn reports whether an assistant linked to terminal pane c is
// running a turn or waiting on an approval, as one that may type into it.
func (a *App) aiWorksIn(c *conn) bool {
	for _, o := range a.conns {
		if o.ai != nil && o.ai.link == c.id && (o.ai.running || o.ai.pending != nil) {
			return true
		}
	}
	return false
}

// exitCloseRow is the setting's segmented choice.
func (a *App) exitCloseRow(c *ui.Context, m locales.Messages, s *settings.Settings, changed *bool) {
	choice := max(slices.Index(exitCloseCodes, s.ExitClose), 0)
	if formSegmented(c.Key("exitclose"), &choice, false, m.ExitCloseNever(), m.ExitCloseSuccess(), m.ExitCloseAlways()).Label(m.ExitClose()).Changed() {
		if choice >= 0 && choice < len(exitCloseCodes) {
			s.ExitClose, *changed = exitCloseCodes[choice], true
		}
	}
}

// exitCloseField is the host editor's override of the setting.
func exitCloseField(c *ui.Context, m locales.Messages, f *hostForm) {
	sideField(c, m.ExitClose(), func() {
		formSegmented(c.Key("f:exitclose"), &f.exitCloseIdx, false, m.ExitCloseFollow(), m.ExitCloseNever(), m.ExitCloseSuccess(), m.ExitCloseAlways()).Label(m.ExitClose())
	})
}

// exitCloseIndex is h's choice's place in hostExitCloseModes.
func exitCloseIndex(mode assets.ExitCloseMode) int {
	return max(slices.Index(hostExitCloseModes, mode), 0)
}

// exitCloseModeAt is the choice at i of hostExitCloseModes.
func exitCloseModeAt(i int) assets.ExitCloseMode {
	if i < 0 || i >= len(hostExitCloseModes) {
		return assets.ExitCloseFollow
	}
	return hostExitCloseModes[i]
}
