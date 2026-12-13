package scpfs

import (
	"context"
	"errors"
	"fmt"
	"time"
)

var (
	ErrContainerArchiveNeedsSetsid = errors.New("scp: container archive requires setsid")
	ErrContainerArchiveUnconfirmed = errors.New("scp: container archive exit could not be confirmed")
)

const archiveEnded = "sshyard-archive-ended"
const archiveNoSetsid = "sshyard-archive-no-setsid"

// The watcher reads the Docker exec's stdin. EOF kills the whole archive
// process group, including helpers such as gzip. The foreground SSH
// command reports completion only after the container's worker exits.
const archiveWorker = `
(
	IFS= read -r unused <&3
	kill -KILL "-$$"
) &
watch=$!
exec 3<&-
sh -c "$1" </dev/null >&2
status=$?
kill "$watch" 2>/dev/null || :
wait "$watch" 2>/dev/null || :
exit "$status"`

func supervisedArchive(script string) string {
	// As a background child of the non-interactive shell, setsid is not
	// a process group leader and need not fork. This also works with the
	// BusyBox applet, which need not support a wait option.
	return `if ! command -v setsid >/dev/null 2>&1; then printf %s ` + archiveNoSetsid + `; exit 1; fi
set +m
exec 3<&0
setsid sh -c ` + quote(archiveWorker) + " sh " + quote(script) + ` <&3 &
wait "$!"
status=$?
printf %s ` + archiveEnded + `
exit "$status"`
}

// RunArchive waits for the container to acknowledge exit, even when ctx
// is canceled. An unconfirmed exit means the destination may still be in use.
func (c *Container) RunArchive(ctx context.Context, script string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s, err := c.remote.conn.NewSession()
	if err != nil {
		return err
	}
	defer s.Close()
	in, err := s.StdinPipe()
	if err != nil {
		return err
	}
	var marker, stderr limited
	s.Stdout, s.Stderr = &marker, &stderr
	done := make(chan error, 1)
	go func() { done <- s.Run(c.Command(supervisedArchive(script))) }()
	select {
	case err = <-done:
	case <-ctx.Done():
		// Send EOF without closing the channel underneath docker exec.
		go in.Close()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case err = <-done:
		case <-timer.C:
			return ErrContainerArchiveUnconfirmed
		}
	}
	switch marker.String() {
	case archiveNoSetsid:
		return ErrContainerArchiveNeedsSetsid
	case archiveEnded:
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return c.remote.commandError(err, stderr.String())
	default:
		if cause := c.remote.commandError(err, stderr.String()); cause != nil {
			return fmt.Errorf("%w: %w", ErrContainerArchiveUnconfirmed, cause)
		}
		return ErrContainerArchiveUnconfirmed
	}
}
