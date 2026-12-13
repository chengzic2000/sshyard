package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/keychain"
	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/rdplaunch"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/settings"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

// An RDP host can open in the remote desktop client that comes with
// Windows instead of a pane: on Windows, when the settings say so, or by
// its context menu. The app writes the client's connection file, lends
// it the password, and keeps a tunnel open while it runs for a host
// behind a proxy or jump hosts.

// systemProbeTimeout bounds the connection made through a host's proxy
// or jump hosts before the client starts.
const systemProbeTimeout = 30 * time.Second

// systemDesktop reports whether RDP hosts open in the Windows client.
func (a *App) systemDesktop() bool {
	return rdplaunch.Supported && a.settings.RDPClient == settings.RDPClientSystem
}

// OpenDesktop opens RDP host id in the Windows client when system, else
// in a pane of a new tab, whatever the settings say.
func (a *App) OpenDesktop(id string, system bool) error {
	if !system {
		_, err := a.open(id, layout.Desktop, openAt{}, nil)
		return err
	}
	h, ok := a.host(id)
	if !ok {
		return assets.ErrNotFound
	}
	return a.openSystemDesktop(h)
}

// launcher is the Windows client's launcher, made on first use.
func (a *App) launcher() *rdplaunch.Launcher {
	if a.rdpLauncher == nil {
		dir := filepath.Join(os.TempDir(), "sshyard-rdp")
		if a.p.CacheDir != "" {
			dir = filepath.Join(a.p.CacheDir, "rdp")
		} else if d, err := os.UserCacheDir(); err == nil {
			dir = filepath.Join(d, "sshyard", "rdp")
		}
		a.rdpLauncher = &rdplaunch.Launcher{Dir: dir, Creds: rdplaunch.NewCreds(rdplaunch.SystemStore())}
	}
	return a.rdpLauncher
}

// systemRequest is what the Windows client is asked for to open h, the
// password left to fill. c stands for the session in the dial of a host
// behind a proxy or jump hosts.
func (a *App) systemRequest(h assets.Host, c *conn) rdplaunch.Request {
	o := rdpOptions(h)
	r := rdplaunch.Request{Options: rdplaunch.Options{
		Address:   h.Addr(),
		User:      a.loginUser(h),
		Domain:    o.Domain,
		TLS:       o.Security == "tls" || o.Security == "rdp",
		Width:     o.Width,
		Height:    o.Height,
		Admin:     o.Admin,
		Clipboard: !o.NoClipboard,
	}}
	if _, proxied := a.store.Proxy(h.ProxyID); proxied || len(h.JumpChain) > 0 {
		r.Dial = a.desktopDial(h, c)
	}
	return r
}

// openSystemDesktop opens h in the Windows client, once the secrets it
// needs are unlocked. It counts as a session on h until the client quits.
func (a *App) openSystemDesktop(h assets.Host) error {
	if !rdplaunch.Supported {
		return rdplaunch.ErrUnsupported
	}
	if !a.ready() {
		return keychain.ErrLocked
	}
	if !isTemp(h.ID) {
		a.store.Touch(h.ID)
	}
	launch := func() { a.launchSystemDesktop(h) }
	if a.connectionNeedsSecrets(h) {
		a.withSecrets(launch)
	} else {
		launch()
	}
	return nil
}

func (a *App) launchSystemDesktop(h assets.Host) {
	// No pane answers a jump host's questions: those log in with what is
	// saved, and say what is missing.
	c := &conn{host: h, unattended: true}
	r := a.systemRequest(h, c)
	l := a.launcher()
	a.sysDesktops[h.ID]++
	ended := func() {
		if a.sysDesktops[h.ID]--; a.sysDesktops[h.ID] <= 0 {
			delete(a.sysDesktops, h.ID)
		}
		a.invalidate()
	}
	go func() {
		if h.Auth != assets.AuthNone {
			cr, err := a.credentials(c, h)
			switch {
			case err == nil:
				r.Password = cr.Password
			case !errors.Is(err, session.ErrNoCredentials):
				a.post(func() { ended(); a.systemDesktopFailed(h, err) })
				return
			}
			// None saved: the client asks.
		}
		ctx, cancel := context.WithTimeout(context.Background(), systemProbeTimeout)
		done, err := l.Open(ctx, r)
		cancel()
		if err != nil {
			a.post(func() { ended(); a.systemDesktopFailed(h, err) })
			return
		}
		a.post(func() {
			a.toast(func(m locales.Messages) ui.Toast {
				return ui.Toast{Title: m.RdpOpenedInSystem(a.pv(h.Label()))}
			})
		})
		<-done
		a.post(ended)
	}()
}

// systemDesktopFailed tells why h did not open in the Windows client:
// its proxy or jump hosts, else the client.
func (a *App) systemDesktopFailed(h assets.Host, err error) {
	var de *rdplaunch.DialError
	a.toast(func(m locales.Messages) ui.Toast {
		msg := m.RdpSystemFailed(err.Error())
		if errors.As(err, &de) {
			msg = a.desktopErrText(m, h, de.Err)
		}
		return ui.Toast{Title: msg, Type: "error"}
	})
}
