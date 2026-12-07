package rdplaunch

import (
	"errors"
	"sync"
)

// ErrUnsupported is returned where there is no Windows remote desktop
// client.
var ErrUnsupported = errors.New("rdplaunch: the Windows remote desktop client is only on Windows")

// Marker is the comment on the saved passwords this package writes,
// which tells them from those the user saved.
const Marker = "SSHYard"

// Store is the Windows credential store, as Creds uses it.
type Store interface {
	// Comment is the comment of the password saved for target, and
	// false when there is none.
	Comment(target string) (string, bool, error)
	// Write saves user's password for target for this sign-in only,
	// with Marker as its comment, over any of its own.
	Write(target, user, password string) error
	// Delete deletes the password saved for target.
	Delete(target string) error
}

// Creds lends the client passwords through the credential store: each
// lent until the last client using it quits, and never over, nor
// deleting, one the user saved. Safe for concurrent use.
type Creds struct {
	s    Store
	mu   sync.Mutex
	held map[string]int
}

// NewCreds lends passwords through s.
func NewCreds(s Store) *Creds { return &Creds{s: s, held: map[string]int{}} }

// Lend saves password for target, and returns how to give it back: the
// last to give it back deletes it. When the user saved their own for
// target, it stays and is what the client uses.
func (c *Creds) Lend(target, user, password string) (func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.held[target] == 0 {
		comment, ok, err := c.s.Comment(target)
		if err != nil {
			return nil, err
		}
		if ok && comment != Marker {
			return func() {}, nil
		}
	}
	if err := c.s.Write(target, user, password); err != nil {
		return nil, err
	}
	c.held[target]++
	var once sync.Once
	return func() { once.Do(func() { c.giveBack(target) }) }, nil
}

func (c *Creds) giveBack(target string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.held[target]--; c.held[target] > 0 {
		return
	}
	delete(c.held, target)
	// The user may have saved their own since.
	if comment, ok, err := c.s.Comment(target); err == nil && ok && comment == Marker {
		_ = c.s.Delete(target)
	}
}
