//go:build windows

package rdplaunch

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	advapi32       = windows.NewLazySystemDLL("advapi32.dll")
	procCredWrite  = advapi32.NewProc("CredWriteW")
	procCredRead   = advapi32.NewProc("CredReadW")
	procCredDelete = advapi32.NewProc("CredDeleteW")
	procCredFree   = advapi32.NewProc("CredFree")
)

const (
	credTypeDomainPassword = 2
	credPersistSession     = 1
)

// credential is CREDENTIALW.
type credential struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        windows.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

// SystemStore is the Windows credential store of the user signed in.
func SystemStore() Store { return winStore{} }

type winStore struct{}

func (winStore) Comment(target string) (string, bool, error) {
	t, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return "", false, err
	}
	var p *credential
	r, _, e := procCredRead.Call(uintptr(unsafe.Pointer(t)), credTypeDomainPassword, 0, uintptr(unsafe.Pointer(&p)))
	if r == 0 {
		if errors.Is(e, windows.ERROR_NOT_FOUND) {
			return "", false, nil
		}
		return "", false, e
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(p)))
	return windows.UTF16PtrToString(p.Comment), true, nil
}

func (winStore) Write(target, user, password string) error {
	t, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	u, err := windows.UTF16PtrFromString(user)
	if err != nil {
		return err
	}
	cm, _ := windows.UTF16PtrFromString(Marker)
	pw, err := windows.UTF16FromString(password)
	if err != nil {
		return err
	}
	pw = pw[:len(pw)-1] // no terminating zero
	blob := make([]byte, 2*len(pw))
	for i, r := range pw {
		blob[2*i], blob[2*i+1] = byte(r), byte(r>>8)
	}
	defer clear(blob)
	defer clear(pw)
	c := credential{Type: credTypeDomainPassword, TargetName: t, Comment: cm, UserName: u, Persist: credPersistSession, CredentialBlobSize: uint32(len(blob))}
	if len(blob) > 0 {
		c.CredentialBlob = &blob[0]
	}
	if r, _, e := procCredWrite.Call(uintptr(unsafe.Pointer(&c)), 0); r == 0 {
		return e
	}
	return nil
}

func (winStore) Delete(target string) error {
	t, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	if r, _, e := procCredDelete.Call(uintptr(unsafe.Pointer(t)), credTypeDomainPassword, 0); r == 0 && !errors.Is(e, windows.ERROR_NOT_FOUND) {
		return e
	}
	return nil
}
