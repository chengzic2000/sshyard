// Package rdplaunch opens an RDP host in the remote desktop client that
// comes with Windows: it writes the connection file the client reads,
// lends it the password through the Windows credential store, reaches
// hosts behind a proxy or jump hosts through a local tunnel, and tidies
// all of them away when the client quits.
package rdplaunch

import (
	"fmt"
	"net"
	"strings"
	"unicode/utf16"
)

// Options are what the connection file asks of the client.
type Options struct {
	// Address is host:port, where the client connects.
	Address string
	// User and Domain log in; Domain empty is a local account.
	User   string
	Domain string
	// TLS turns network level authentication off, so the password is
	// typed on the server's own sign-in screen.
	TLS bool
	// Width and Height fix the desktop's size; both 0 fit the desktop
	// to the client's window as it is resized.
	Width, Height int
	Admin         bool
	Clipboard     bool
}

// File is the connection file of o, in the UTF-16 the client writes its
// own in, so that names in any script survive.
func File(o Options) []byte {
	var b strings.Builder
	line := func(key, typ string, v any) { fmt.Fprintf(&b, "%s:%s:%v\r\n", key, typ, v) }
	flag := func(on bool) int {
		if on {
			return 1
		}
		return 0
	}
	line("full address", "s", o.Address)
	if o.User != "" {
		user := o.User
		if o.Domain != "" && !strings.ContainsAny(user, `\@`) {
			user = o.Domain + `\` + user
		}
		line("username", "s", user)
	}
	if o.Domain != "" {
		line("domain", "s", o.Domain)
	}
	line("screen mode id", "i", 1)
	if o.Width > 0 && o.Height > 0 {
		line("desktopwidth", "i", o.Width)
		line("desktopheight", "i", o.Height)
		line("dynamic resolution", "i", 0)
		line("smart sizing", "i", 1)
	} else {
		line("dynamic resolution", "i", 1)
	}
	line("session bpp", "i", 32)
	line("enablecredsspsupport", "i", flag(!o.TLS))
	line("authentication level", "i", 2)
	line("prompt for credentials", "i", 0)
	line("administrative session", "i", flag(o.Admin))
	line("redirectclipboard", "i", flag(o.Clipboard))
	line("redirectprinters", "i", 0)
	line("redirectdrives", "i", 0)
	line("redirectcomports", "i", 0)
	line("redirectsmartcards", "i", 0)
	line("drivestoredirect", "s", "")
	line("autoreconnection enabled", "i", 1)
	u := utf16.Encode([]rune(b.String()))
	out := make([]byte, 2, 2+2*len(u))
	out[0], out[1] = 0xFF, 0xFE
	for _, r := range u {
		out = append(out, byte(r), byte(r>>8))
	}
	return out
}

// Target is the name the client looks up a saved password by for a
// connection to address (host:port): the host alone, the port left out.
func Target(address string) string {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	return "TERMSRV/" + host
}
