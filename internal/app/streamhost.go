package app

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Licoy/sshyard/internal/adb"
	"github.com/Licoy/sshyard/internal/assets"
	"github.com/Licoy/sshyard/internal/layout"
	"github.com/Licoy/sshyard/internal/serial"
	"github.com/Licoy/sshyard/internal/session"
	"github.com/Licoy/sshyard/internal/theme"
	"github.com/Licoy/sshyard/locales"
	"github.com/egoist/mygo/ui"
)

// Telnet, serial and ADB hosts have a terminal only: there is no SSH
// connection under them, so no files, metrics, port forwards or jump
// hosts. Their assistant types into the terminal. A serial port opens
// once, so a host on it has one terminal pane.

// errTerminalOnly is opening anything but a terminal, or an assistant
// that types into it, on a Telnet, serial or ADB host.
var errTerminalOnly = errors.New("app: this host opens terminals only")

// serialInUseError is opening a serial port a pane has open already.
type serialInUseError struct{ pane *conn }

func (e *serialInUseError) Error() string {
	return "app: " + e.pane.host.Serial.Device + " is open in another pane"
}

// hasSSH reports whether h is reached over SSH: not this computer, nor a
// Telnet, serial or ADB host.
func hasSSH(h assets.Host) bool { return !isLocal(h.ID) && h.SSH() }

// isStream reports whether h is a Telnet, serial or ADB host.
func isStream(h assets.Host) bool { return !isLocal(h.ID) && !h.SSH() && !h.IsRDP() }

// isDesktop reports whether h is a remote desktop (RDP) host.
func isDesktop(h assets.Host) bool { return !isLocal(h.ID) && h.IsRDP() }

// serialPane is the terminal pane that has h's serial port open, nil for
// none.
func (a *App) serialPane(h assets.Host) *conn {
	if h.Protocol != assets.ProtoSerial || h.Serial == nil {
		return nil
	}
	for _, c := range a.conns {
		if c.kind == layout.Terminal && c.s != nil && c.host.Protocol == assets.ProtoSerial && c.host.Serial != nil &&
			strings.EqualFold(c.host.Serial.Device, h.Serial.Device) {
			return c
		}
	}
	return nil
}

// streamSession is the configuration and options of a Telnet, serial or
// ADB host's terminal, logging in with what is saved or typed for c.
func (a *App) streamSession(h assets.Host, c *conn, opts *session.Options) session.Config {
	cfg := session.Config{
		Name: h.Label(), ID: h.ID, Addr: h.Addr(), User: h.User, Dial: a.p.Dial,
		Timeout:     time.Duration(h.ConnectTimeout) * time.Second,
		Credentials: func(context.Context) (session.Credentials, error) { return a.credentials(c, h) },
	}
	switch h.Protocol {
	case assets.ProtoSerial:
		opts.Open = session.Serial(h.Serial.Config())
	case assets.ProtoADB:
		// The device's shell runs in a terminal of its own, which logs
		// in, echoes and reads Return by itself.
		opts.Open = session.ADB(h.Address)
	default:
		if px, ok := a.store.Proxy(h.ProxyID); ok {
			cfg.Proxy = a.proxyDialer(px)
		}
		opts.Open = session.Telnet(cfg)
	}
	opts.Login, opts.NewLine, opts.LocalEcho = h.LogsIn(), h.NewLine.Bytes(), h.LocalEcho
	opts.BackspaceBS = h.Backspace == assets.BackspaceBS
	return cfg
}

// serialErrText explains a serial port that would not open, "" for
// another error.
func serialErrText(m locales.Messages, h assets.Host, err error) string {
	device := ""
	if h.Serial != nil {
		device = h.Serial.Device
	}
	switch {
	case errors.Is(err, serial.ErrNotFound):
		return m.ErrSerialNotFound(device)
	case errors.Is(err, serial.ErrBusy):
		return m.ErrSerialBusy(device)
	case errors.Is(err, serial.ErrPermission):
		return m.ErrSerialPermission(device)
	case errors.Is(err, serial.ErrDisconnected):
		return m.ErrSerialDisconnected(device)
	case errors.Is(err, serial.ErrInvalidConfig):
		return m.ErrSerialSettings(device)
	}
	return ""
}

// adbErrText explains an Android device's shell that would not open,
// "" for another error.
func adbErrText(m locales.Messages, h assets.Host, err error) string {
	var ce *adb.ConnectError
	switch {
	case errors.Is(err, adb.ErrNoADB):
		return m.ErrAdbMissing()
	case errors.Is(err, adb.ErrNoServer):
		return m.ErrAdbServer()
	case errors.As(err, &ce):
		return m.ErrAdbConnect(ce.Addr, ce.Msg)
	case h.Protocol != assets.ProtoADB:
		return ""
	case errors.Is(err, adb.ErrNoDevice):
		return m.ErrAdbNoDevice(h.Address)
	case errors.Is(err, adb.ErrUnauthorized):
		return m.ErrAdbUnauthorized(h.Address)
	case errors.Is(err, adb.ErrOffline):
		return m.ErrAdbOffline(h.Address)
	}
	return ""
}

// hasBreak reports whether h's terminal is a line that takes a Break: a
// Telnet or serial host's, not an Android device's shell.
func hasBreak(h assets.Host) bool { return isStream(h) && h.Protocol != assets.ProtoADB }

// canBreak reports whether the terminal of cn can send a Break now.
func canBreak(cn *conn) bool {
	return cn != nil && cn.kind == layout.Terminal && cn.s != nil && cn.s.CanBreak()
}

// sendBreak sends a Break on the terminal of cn; a serial port holds the
// line for a moment, so off the UI thread.
func (a *App) sendBreak(cn *conn) {
	if !canBreak(cn) {
		return
	}
	s := cn.s
	go s.Break()
}

// protocolName names how a host of p is reached.
func protocolName(m locales.Messages, p assets.Protocol) string {
	switch p {
	case assets.ProtoTelnet:
		return m.ProtocolTelnet()
	case assets.ProtoSerial:
		return m.ProtocolSerial()
	case assets.ProtoRDP:
		return m.ProtocolRdp()
	case assets.ProtoADB:
		return m.ProtocolAdb()
	}
	return m.ProtocolSSH()
}

// protocols are the editor's protocol choices, in its order.
var protocols = []assets.Protocol{assets.ProtoSSH, assets.ProtoTelnet, assets.ProtoSerial, assets.ProtoRDP, assets.ProtoADB}

// parityChoices are the parity settings and their labels, in order.
func parityChoices(m locales.Messages) ([]string, []serial.Parity) {
	return []string{m.ParityNone(), m.ParityOdd(), m.ParityEven(), m.ParityMark(), m.ParitySpace()},
		[]serial.Parity{serial.ParityNone, serial.ParityOdd, serial.ParityEven, serial.ParityMark, serial.ParitySpace}
}

// newLineChoices are what Return can send, as the editor offers them.
var newLineChoices = []assets.NewLine{assets.NewLineCR, assets.NewLineLF, assets.NewLineCRLF}

// newLineLabels name newLineChoices: control characters, the same in
// every language.
var newLineLabels = []string{"CR", "LF", "CR LF"}

// backspaceChoices are what Backspace can send, as the editor offers
// them.
var backspaceChoices = []assets.Backspace{assets.BackspaceDEL, assets.BackspaceBS}

// backspaceLabels name backspaceChoices: control characters, the same in
// every language.
var backspaceLabels = []string{"DEL (^?)", "BS (^H)"}

// streamFacts are the connection card of a Telnet, serial or ADB host;
// or stands in a dash for an empty value.
func (a *App) streamFacts(c *ui.Context, m locales.Messages, tok theme.Tokens, h assets.Host, proxy string, panes int, or func(string) string) {
	if h.Protocol == assets.ProtoADB {
		facts(c, tok, "",
			m.FieldProtocol(), protocolName(m, h.Protocol), m.FieldAdbDevice(), a.pv(h.Address),
			m.FieldGroup(), or(h.Group), m.OpenPanes(), strconv.Itoa(panes))
		return
	}
	nl := newLineLabels[max(0, slices.Index(newLineChoices, h.NewLine))]
	if h.Protocol == assets.ProtoSerial && h.Serial != nil {
		sc := h.Serial.Config().Normalized()
		facts(c, tok, "",
			m.FieldProtocol(), protocolName(m, h.Protocol), m.FieldDevice(), sc.Device,
			m.FieldBaud(), strconv.Itoa(sc.Baud), m.SerialSettings(), sc.Frame(),
			m.FieldNewLine(), nl, m.FieldGroup(), or(h.Group),
			m.OpenPanes(), strconv.Itoa(panes))
	} else {
		facts(c, tok, "",
			m.FieldProtocol(), protocolName(m, h.Protocol), m.SysAddress(), a.pv(h.Address),
			m.FieldPort(), strconv.Itoa(h.Port), m.FieldUser(), or(h.User),
			m.FieldProxy(), proxy, m.FieldNewLine(), nl,
			m.FieldGroup(), or(h.Group), m.OpenPanes(), strconv.Itoa(panes))
	}
	ui.Column(c).Gap(2).FillWidth().Children(func() {
		ui.Text(c, m.FieldAuth()).FontSize(theme.Caption).TextColor(tok.TextMuted)
		ui.Text(c, a.authText(m, h)).FontSize(theme.Footnote)
	})
}

// desktopFacts are the connection card of an RDP host; or stands in a
// dash for an empty value.
func (a *App) desktopFacts(c *ui.Context, m locales.Messages, tok theme.Tokens, h assets.Host, proxy, jumps string, panes int, or func(string) string) {
	o := rdpOptions(h)
	user := h.User
	if user != "" && o.Domain != "" {
		user = o.Domain + `\` + user
	}
	size := m.RdpResolutionFit()
	if o.Width > 0 && o.Height > 0 {
		size = strconv.Itoa(o.Width) + " × " + strconv.Itoa(o.Height)
	}
	facts(c, tok, "",
		m.FieldProtocol(), protocolName(m, h.Protocol), m.SysAddress(), a.pv(h.Address),
		m.FieldPort(), strconv.Itoa(h.Port), m.FieldUser(), or(user),
		m.FieldProxy(), proxy, m.FieldRdpResolution(), size,
		m.FieldGroup(), or(h.Group), m.OpenPanes(), strconv.Itoa(panes))
	for _, kv := range [][2]string{{m.FieldAuth(), a.authText(m, h)}, {m.JumpHosts(), or(jumps)}} {
		ui.Column(c).Gap(2).FillWidth().Children(func() {
			ui.Text(c, kv[0]).FontSize(theme.Caption).TextColor(tok.TextMuted)
			ui.Text(c, kv[1]).FontSize(theme.Footnote)
		})
	}
}

// streamAuthChoices are the logins of a Telnet or serial host: by hand,
// a saved or asked password, or a password credential.
func (a *App) streamAuthChoices(m locales.Messages) []authChoice {
	out := []authChoice{{m.AuthManual(), assets.AuthNone, ""}, {m.CredKindPassword(), assets.AuthPassword, ""}, {m.AuthAsk(), assets.AuthAsk, ""}}
	for _, cr := range a.store.Credentials() {
		if cr.Kind == assets.CredPassword {
			out = append(out, authChoice{cr.Name + " · " + m.CredKindPassword(), assets.AuthCredential, cr.ID})
		}
	}
	return out
}

// protoAuthChoices are the logins the editor offers a host of p. An
// Android device's shell asks for none.
func (a *App) protoAuthChoices(m locales.Messages, p assets.Protocol) []authChoice {
	switch p {
	case assets.ProtoSSH:
		return a.hostAuthChoices(m)
	case assets.ProtoADB:
		return []authChoice{{m.AuthManual(), assets.AuthNone, ""}}
	}
	return a.streamAuthChoices(m)
}
