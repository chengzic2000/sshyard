package scpfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// ErrContainerNoShell is returned when Docker cannot find sh in the image.
var ErrContainerNoShell = fmt.Errorf("%w: container has no sh", ErrNoShell)

// ErrContainerShellEncoding means the host and container did not preserve a script.
var ErrContainerShellEncoding = errors.New("scp: Docker shell script failed its round-trip check")

// Each replacement ends the single-quoted word, adds a double-quoted
// character and resumes the single-quoted word. Fish reads both like sh.
var dockerRefEscapes = strings.NewReplacer("'", "'\"'\"'", "\\", "'\"\\\\\"'")

// Container is a probed filesystem inside a Docker container. Its clients
// share the probe and each owns its command channels on the SSH connection.
type Container struct {
	prefix string
	remote remote
}

func OpenContainer(ctx context.Context, conn *ssh.Client, docker, ref string) (*Container, error) {
	switch docker {
	case "docker", "sudo docker", "sudo -n docker":
	default:
		return nil, errors.New("scp: invalid Docker command")
	}
	if ref == "" || strings.HasPrefix(ref, "-") || strings.ContainsRune(ref, 0) {
		return nil, errors.New("scp: invalid container reference")
	}
	c := &Container{prefix: docker + " exec -i '" + dockerRefEscapes.Replace(ref) + "' sh -c "}
	r := remote{conn: conn, container: c, ctx: ctx}
	if err := probeRemote(&r); err != nil {
		return nil, err
	}
	const sample = "quote ' backslash \\ dollar $ backtick `\n"
	out, err := r.output("printf %s " + quote(sample))
	if err != nil {
		return nil, err
	}
	if string(out) != sample {
		return nil, ErrContainerShellEncoding
	}
	// Most images provide cat but no scp. Use the same stream on every image.
	r.ctx, r.scp = nil, false
	c.remote = r
	return c, nil
}

// NewClient opens an SFTP adapter for this container.
func (c *Container) NewClient() (*sftp.Client, error) {
	r := c.remote
	return r.newClient()
}

// Command gives the host shell an encoded argument. Its single quotes
// contain no literal quotes or backslashes that fish would unescape.
func (c *Container) Command(script string) string {
	var encoded strings.Builder
	for i := range len(script) {
		b := script[i]
		if b == '\'' || b == '\\' || b < ' ' || b == 0x7f {
			fmt.Fprintf(&encoded, "\\0%03o", b)
		} else {
			encoded.WriteByte(b)
		}
	}
	// The sentinel protects trailing newlines from command substitution.
	return c.prefix + `'src=$(printf %b_ "$1"); exec sh -c "${src%_}"' sh '` + encoded.String() + "'"
}

func (r *remote) command(script string) string {
	if r.container != nil {
		return r.container.Command(script)
	}
	return script
}

func (r *remote) commandError(err error, stderr string) error {
	msg := strings.TrimSpace(stderr)
	if r.container != nil && err != nil {
		if strings.Contains(msg, `exec: "sh":`) &&
			(strings.Contains(msg, "executable file not found") || strings.Contains(msg, "no such file or directory")) {
			return fmt.Errorf("%w: %s", ErrContainerNoShell, msg)
		}
		if strings.HasPrefix(msg, "Error response from daemon:") || strings.HasPrefix(msg, "OCI runtime exec failed:") {
			return errors.New(msg)
		}
	}
	return scriptError(err, stderr)
}

type cancelOnClose struct {
	io.WriteCloser
	cancel context.CancelFunc
}

func (c cancelOnClose) Close() error {
	c.cancel()
	return c.WriteCloser.Close()
}
