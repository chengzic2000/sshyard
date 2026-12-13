package app

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/keychain"
	"github.com/Licoy/sshyard/internal/keys"
	"github.com/Licoy/sshyard/internal/launch"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/sshconfig"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

func (a *App) queueLaunch(action func()) {
	a.post(func() {
		a.launchActions = append(a.launchActions, action)
		a.openLaunches()
	})
}

func (a *App) openLaunches() {
	if !a.launchReady || a.appLocked() {
		return
	}
	actions := a.launchActions
	a.launchActions = nil
	for _, action := range actions {
		action()
	}
}

// SetLaunchConnectError queues feedback for invalid SSH launch arguments.
func (a *App) SetLaunchConnectError() {
	a.queueLaunch(func() {
		a.toast(func(m locales.Messages) ui.Toast {
			return ui.Toast{Title: m.QuickLaunchInvalid(), Type: "error"}
		})
		if a.p.ActivateMainWindow != nil {
			a.p.ActivateMainWindow()
		}
	})
}

// SetLaunchConnect queues a new temporary SSH tab from any goroutine.
func (a *App) SetLaunchConnect(r launch.Request, wd string) {
	a.queueLaunch(func() {
		identity := r.IdentityPath(wd)
		auth := assets.AuthAsk
		if identity != "" {
			auth = assets.AuthKey
		}
		h := a.quickSSH(sshconfig.Hop{Host: r.Host, Port: r.Port, User: r.User}, authChoice{method: auth})
		h.Name = r.Title
		h.Normalize()
		if err := h.Validate(); err != nil {
			a.toast(func(m locales.Messages) ui.Toast {
				return ui.Toast{Title: fieldError(m, err), Type: "error"}
			})
			return
		}
		id, err := a.connectTemp(h, r.Password(), identity)
		if err != nil {
			a.toast(func(m locales.Messages) ui.Toast {
				return ui.Toast{Title: m.ErrGeneric(err.Error()), Type: "error"}
			})
			return
		}
		tab, _ := a.ws.Locate(id)
		tab.Title = h.Name
		if a.p.ActivateMainWindow != nil {
			a.p.ActivateMainWindow()
		}
	})
}

type quickIdentityError struct {
	err  error
	path string // set for a file I/O error
}

func (e *quickIdentityError) Error() string { return "unable to load SSH identity" }

func (e *quickIdentityError) message(m locales.Messages) string {
	var pe *os.PathError
	if errors.As(e.err, &pe) {
		return m.ErrReadFile(filepath.Base(e.path), pe.Err.Error())
	}
	return keyError(m, e.err)
}

// quickIdentityCredentials runs on the session's dial worker. The identity
// comes from the launching instance and its passphrase uses the normal prompt.
func (a *App) quickIdentityCredentials(id string, typed func(string) string) (session.Credentials, error) {
	a.mu.Lock()
	path := a.quickIdentities[id]
	a.mu.Unlock()
	data, err := readKeyFile(path)
	if err != nil {
		return session.Credentials{}, &quickIdentityError{err: err, path: path}
	}
	defer clear(data)

	pass := []byte(typed(keychain.Host(id, keychain.Passphrase)))
	key, err := keys.Import(data, pass)
	switch {
	case errors.Is(err, keys.ErrPassphraseNeeded):
		return session.Credentials{}, session.ErrPassphraseNeeded
	case errors.Is(err, keys.ErrPassphraseWrong):
		return session.Credentials{}, session.ErrPassphraseWrong
	case err != nil:
		return session.Credentials{}, &quickIdentityError{err: err}
	}
	return session.Credentials{
		PrivateKey: key.PEM, Passphrase: pass, Password: typed(keychain.Host(id, keychain.Password)),
	}, nil
}
