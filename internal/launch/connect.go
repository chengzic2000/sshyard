package launch

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"github.com/Licoy/sshyard/internal/sshconfig"
)

// Request describes a temporary SSH connection. Passwords arrive in argv:
// MyGo forwards arguments to the first instance, but not stdin or environment.
type Request struct {
	Host, User, Title, Identity string
	Port, IgnoredOptions        int
	password                    string
}

func (r Request) Password() string { return r.password }

func (r Request) String() string { return "SSH connection request (credentials redacted)" }

func (r Request) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, r.String()) }

// IdentityPath resolves a key relative to the launching instance's directory.
func (r Request) IdentityPath(wd string) string {
	if r.Identity == "" {
		return ""
	}
	return resolve(r.Identity, wd)
}

type connectMode int

const (
	noConnect connectMode = iota
	uriConnect
	explicitConnect
	puttyConnect
)

var (
	errDestination = errors.New("invalid SSH destination")
	errPort        = errors.New("SSH port must be between 1 and 65535")
)

func platformFlag(arg string) bool {
	return arg == RelaunchFlag || strings.HasPrefix(arg, "-psn_")
}

func connectSyntax(args []string) (connectMode, string) {
	var uri string
	var putty, path bool
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		option, _, assigned := strings.Cut(arg, "=")
		switch option {
		case "--connect":
			return explicitConnect, ""
		case "-ssh":
			putty = true
		case "-l", "-pw", "-P", "-i":
			putty = true
			if !assigned {
				i++
			}
		case "--port", "--user", "--password", "--title", "--identity":
			if !assigned {
				i++
			}
		case "--path", "-p":
			path = true
			if !assigned && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
			}
		default:
			if uri == "" && len(arg) >= len("ssh://") && strings.EqualFold(arg[:len("ssh://")], "ssh://") {
				uri = arg
			}
		}
	}
	if putty {
		return puttyConnect, ""
	}
	if uri != "" && !path {
		return uriConnect, uri
	}
	return noConnect, ""
}

// Connect reads SSH launch arguments. A recognized but invalid command still
// returns true so callers do not treat its arguments as a local folder.
func Connect(args []string) (Request, bool, error) {
	mode, uri := connectSyntax(args)
	switch mode {
	case noConnect:
		return Request{}, false, nil
	case uriConnect:
		r, err := connectURI(uri)
		return r, true, err
	default:
		r, err := connectOptions(args, mode)
		return r, true, err
	}
}

func connectURI(raw string) (Request, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Path != "" && u.Path != "/" ||
		u.ForceQuery || u.RawQuery != "" || strings.Contains(raw, "#") {
		// url.Parse errors can contain the raw URI, including credentials.
		return Request{}, errDestination
	}
	var r Request
	if u.User != nil {
		r.User = u.User.Username()
		r.password, _ = u.User.Password()
	}
	return completeConnect(r, u.Host)
}

func connectOptions(args []string, mode connectMode) (Request, error) {
	var r Request
	var target string
	positional := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case !positional && arg == "--":
			positional = true
			continue
		case !positional && platformFlag(arg):
			continue
		case !positional && mode == puttyConnect && arg == "-ssh":
			continue
		case positional || !strings.HasPrefix(arg, "-"):
			if mode != puttyConnect {
				return Request{}, errors.New("unexpected positional argument in SSH connection")
			}
			target = arg
			continue
		}

		option, value, assigned := strings.Cut(arg, "=")
		field := connectField(mode, option)
		if field == "" {
			if mode != puttyConnect {
				return Request{}, errors.New("unknown SSH connection option")
			}
			// Even a flag-shaped token can be a secret. Only report the count.
			r.IgnoredOptions++
			continue
		}
		if !assigned {
			i++
			if i == len(args) {
				return Request{}, fmt.Errorf("SSH connection option %s needs a value", option)
			}
			value = args[i]
		}
		switch field {
		case "host":
			target = value
		case "user":
			r.User = value
		case "port":
			r.Port, _ = strconv.Atoi(value)
			if r.Port < 1 || r.Port > 65535 {
				return Request{}, errPort
			}
		case "password":
			r.password = value
		case "title":
			r.Title = value
		case "identity":
			if value == "" {
				return Request{}, fmt.Errorf("SSH connection option %s needs a value", option)
			}
			r.Identity = value
		}
	}
	return completeConnect(r, target)
}

func connectField(mode connectMode, option string) string {
	if mode == puttyConnect {
		switch option {
		case "-l":
			return "user"
		case "-pw":
			return "password"
		case "-P":
			return "port"
		case "-i":
			return "identity"
		}
		return ""
	}
	switch option {
	case "--connect":
		return "host"
	case "--port", "--user", "--password", "--title", "--identity":
		return option[2:]
	case "-i":
		return "identity"
	}
	return ""
}

func completeConnect(r Request, target string) (Request, error) {
	hop, ok := sshconfig.ParseTarget(target)
	if !ok || strings.HasPrefix(hop.Host, "-") || strings.ContainsAny(hop.Host, `\[]?#@`) ||
		strings.ContainsFunc(hop.Host, invalidAddressRune) {
		return Request{}, errDestination
	}
	if strings.Contains(hop.Host, ":") {
		if _, err := netip.ParseAddr(hop.Host); err != nil {
			return Request{}, errDestination
		}
	}
	r.Host = hop.Host
	if r.User == "" {
		r.User = hop.User
	}
	if r.Port == 0 {
		r.Port = cmp.Or(hop.Port, 22)
	}
	if strings.ContainsFunc(r.User, invalidAddressRune) || strings.ContainsFunc(r.Title, unicode.IsControl) {
		return Request{}, errDestination
	}
	r.Title = strings.TrimSpace(r.Title)
	if r.Title == "" {
		r.Title = r.Host
	}
	return r, nil
}

func invalidAddressRune(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }
