package sftpsvc

import (
	"context"
	"errors"
	"io/fs"

	"github.com/Licoy/sshyard/internal/scpfs"
	"golang.org/x/crypto/ssh"
)

// NewContainer opens the container's filesystem over the existing SSH connection.
func NewContainer(ctx context.Context, conn *ssh.Client, docker, ref string) (*Client, error) {
	target, err := scpfs.OpenContainer(ctx, conn, docker, ref)
	if err != nil {
		return nil, err
	}
	c := &Client{conn: conn, operations: operationSlots(conn), container: target}
	return c.containerOperation()
}

func (c *Client) containerOperation() (*Client, error) {
	sc, err := c.container.NewClient()
	if err != nil {
		return nil, err
	}
	return opened(&Client{c: sc, conn: c.conn, operations: c.operations, container: c.container}), nil
}

// ContainerArchive runs compression or extraction and cleans a partial
// destination only after the container has stopped writing to it.
func (c *Client) ContainerArchive(ctx context.Context, script, dst string) error {
	err := c.container.RunArchive(ctx, script)
	if err == nil || errors.Is(err, scpfs.ErrContainerArchiveUnconfirmed) {
		return err
	}
	if cleanup := c.Remove(dst); cleanup != nil && !errors.Is(cleanup, fs.ErrNotExist) {
		if errors.Is(err, context.Canceled) {
			return cleanup
		}
		return errors.Join(err, cleanup)
	}
	return err
}
