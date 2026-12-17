package app

import (
	"context"
	"errors"
	"log"
	"runtime"

	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"
)

// loginState is what the settings know of the system's login item: read
// once as the settings open, and again after a change. UI thread only.
type loginState struct {
	known, on bool
	// inTray says the system started this launch at login and its
	// windows wait hidden in the tray (StartInTray).
	inTray bool
}

// StartInTray tells the app, before Start, that the system started it as
// the user logged in and its windows wait hidden in the tray. If the
// saved secrets then stay locked, the device MCP cannot start, and a
// notification says so; if the app cannot start, its window shows.
func (a *App) StartInTray() { a.login.inTray = true }

// openAtLogin reports whether the system starts the app at login.
func (a *App) openAtLogin() bool {
	if !a.login.known {
		a.login.known = true
		a.login.on = a.p.OpenAtLogin != nil && a.p.OpenAtLogin()
	}
	return a.login.on
}

// errLoginUnsupported is returned where the system can't start the app at login.
var errLoginUnsupported = errors.New("open at login is unsupported")

// setOpenAtLogin asks the system to start the app at login, or not, then
// reads back what it did: on macOS the login item may wait for the
// user's approval in System Settings.
func (a *App) setOpenAtLogin(on bool) error {
	if a.p.SetOpenAtLogin == nil {
		return errLoginUnsupported
	}
	err := a.p.SetOpenAtLogin(on)
	a.login.known = false
	if a.openAtLogin() != on && err == nil {
		err = errLoginUnsupported
	}
	return err
}

// loginPreferences are the rows that start the app at login.
func (a *App) loginPreferences(c *ui.Context, m locales.Messages, g *settingsGroup, s *settings.Settings, changed *bool) {
	if a.p.SetOpenAtLogin == nil {
		return
	}
	on := a.openAtLogin()
	g.row(m.OpenAtLogin(), m.OpenAtLoginNote(), func() {
		if formSwitch(c.Key("openatlogin"), &on).Label(m.OpenAtLogin()).Changed() {
			if err := a.setOpenAtLogin(on); err != nil {
				log.Printf("open at login: %v", err)
				msg := m.OpenAtLoginFailed()
				if runtime.GOOS == "darwin" {
					msg = m.OpenAtLoginApprove()
				}
				a.toastError(msg)
			}
		}
	})
	if !a.openAtLogin() {
		return
	}
	g.row(m.LoginShowWindow(), m.LoginShowWindowNote(), func() {
		if formSwitch(c.Key("loginshowwindow"), &s.LoginShowWindow).Label(m.LoginShowWindow()).Changed() {
			*changed = true
		}
	})
}

// notifyLockedMCP says, after a start at login, that the device MCP waits
// for the saved secrets to unlock; a click shows the window and asks to
// unlock them. Nothing asks for authorization before that click.
func (a *App) notifyLockedMCP() {
	notify := a.p.Notify
	if notify == nil || !a.login.inTray || !a.settings.MCPEnabled || a.unlocked() {
		return
	}
	m := locales.In(i18n.Locale())
	note := Notification{ID: "sshyard.mcp-locked", Title: m.McpLockedTitle(), Body: m.McpLockedBody(), OnClick: func() {
		a.post(func() {
			a.activateMainWindow()
			a.withSecrets(nil)
		})
	}}
	go func() {
		if _, err := notify(context.Background(), note); err != nil {
			log.Printf("show MCP locked notification: %v", err)
		}
	}()
}
