//go:build !windows

package rdplaunch

// Supported reports whether this system has the client.
const Supported = false

func startClient(string) (func() error, error) { return nil, ErrUnsupported }

// SystemStore is the Windows credential store, none here.
func SystemStore() Store { return noStore{} }

type noStore struct{}

func (noStore) Comment(string) (string, bool, error) { return "", false, ErrUnsupported }
func (noStore) Write(string, string, string) error   { return ErrUnsupported }
func (noStore) Delete(string) error                  { return ErrUnsupported }
