package session

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/ssh"
)

// AuthTraceError is a failed login with the record of how it went, hop by
// hop, for the user to copy into a report (AuthTrace).
type AuthTraceError struct {
	Err   error
	Trace string
}

func (e *AuthTraceError) Error() string { return e.Err.Error() }
func (e *AuthTraceError) Unwrap() error { return e.Err }

// AuthTrace is the record of the logins err failed after, "" for none: the
// server's version and algorithms, the methods it listed after each
// attempt, the public keys offered and the one that signed, the
// keyboard-interactive questions. It holds no secret: never a password,
// passphrase, private key, token or answer, only public keys' fingerprints
// and the server's own words. It lives in memory only, with the error.
func AuthTrace(err error) string {
	var e *AuthTraceError
	if errors.As(err, &e) {
		return e.Trace
	}
	return ""
}

// maxTraceLines bounds a trace: x/crypto stops a login after 64 attempts.
const maxTraceLines = 400

// maxTraceText bounds the server's text quoted in a trace.
const maxTraceText = 200

// authTrace records the logins of one Dial (AuthTrace). A nil one records
// nothing.
type authTrace struct {
	mu    sync.Mutex
	start time.Time
	lines []string
	// reached is whether the hop being dialed got to its login; names
	// are its methods, in order.
	reached bool
	names   []string
}

func newAuthTrace() *authTrace { return &authTrace{start: time.Now()} }

func (t *authTrace) add(format string, args ...any) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.lines) == maxTraceLines {
		t.lines = append(t.lines, "…")
	}
	if len(t.lines) > maxTraceLines {
		return
	}
	t.lines = append(t.lines, fmt.Sprintf("+%dms ", time.Since(t.start).Milliseconds())+fmt.Sprintf(format, args...))
}

func (t *authTrace) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, "\n")
}

// hop starts the record of hop i of n.
func (t *authTrace) hop(i, n int, jump bool) {
	if t == nil {
		return
	}
	role := "target"
	if jump {
		role = "jump host"
	}
	t.mu.Lock()
	t.reached = false
	t.mu.Unlock()
	t.add("hop %d/%d (%s)", i+1, n, role)
}

// attach puts the trace on err, the failure of a hop that got to its
// login; other failures (no connection, no greeting) have nothing of a
// login to tell.
func (t *authTrace) attach(err error) error {
	if t == nil || err == nil {
		return err
	}
	t.mu.Lock()
	reached := t.reached
	t.mu.Unlock()
	if !reached {
		return err
	}
	t.add("error: %v", err)
	return &AuthTraceError{Err: err, Trace: t.String()}
}

// clip quotes s, the server's text, cut to maxTraceText runes.
func clip(s string) string {
	if utf8.RuneCountInString(s) > maxTraceText {
		s = string([]rune(s)[:maxTraceText]) + "…"
	}
	return fmt.Sprintf("%q", s)
}

// methods records names, the methods the hop's login has, in order.
func (t *authTrace) methods(names []string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	t.names = names
	t.mu.Unlock()
	t.add("methods: %v (x/crypto tries none first)", names)
}

// callback wraps next, the login's ssh.ClientAuthCallback, to record what
// the server said after each attempt and what is tried next: when next
// picks none, x/crypto tries the first of the login's methods the server
// lists that was not tried yet.
func (t *authTrace) callback(next ssh.ClientAuthCallback) ssh.ClientAuthCallback {
	if t == nil {
		return next
	}
	first := true
	var tried, partial int
	return func(ctx *ssh.ClientAuthContext) (ssh.AuthMethod, error) {
		if first {
			first = false
			t.mu.Lock()
			t.reached = true
			t.mu.Unlock()
			if md := ctx.Metadata; md != nil {
				t.add("server version: %s; client version: %s", clip(string(md.ServerVersion())), clip(string(md.ClientVersion())))
			}
			a := ctx.Algorithms
			mac := func(m string) string {
				if m == "" {
					return "(the cipher's)"
				}
				return m
			}
			t.add("algorithms: kex %s; host key %s; cipher %s / %s; mac %s / %s", a.KeyExchange, a.HostKey, a.Write.Cipher, a.Read.Cipher, mac(a.Write.MAC), mac(a.Read.MAC))
		}
		switch {
		case len(ctx.PartialSuccessMethods) > partial:
			t.add("result: %s partially succeeded", ctx.PartialSuccessMethods[len(ctx.PartialSuccessMethods)-1])
		case len(ctx.TriedMethods) > tried:
			t.add("result: %s failed", ctx.TriedMethods[len(ctx.TriedMethods)-1])
		}
		partial, tried = len(ctx.PartialSuccessMethods), len(ctx.TriedMethods)
		t.add("server allows %v; partial success %v; tried %v", ctx.AllowedMethods, ctx.PartialSuccessMethods, ctx.TriedMethods)
		m, err := next(ctx)
		switch {
		case err != nil:
			t.add("next: stop (%v)", err)
		case m != nil:
			t.add("next: keyboard-interactive, though the server does not list it")
		default:
			pick := "none left: the login ends"
			t.mu.Lock()
			names := t.names
			t.mu.Unlock()
			for _, n := range names {
				if !slices.Contains(ctx.TriedMethods, n) && slices.Contains(ctx.AllowedMethods, n) {
					pick = n
					break
				}
			}
			t.add("next: %s", pick)
		}
		return m, err
	}
}

// banner records a banner the server sent, not what it says.
func (t *authTrace) banner(msg string) error {
	t.add("banner received (%d bytes)", len(msg))
	return nil
}

// signers wraps the keys a publickey method offers, from where they come,
// so that t hears which signed and with what algorithm: a signature means
// the server accepted the key's public half (PK_OK). A wrapper is what
// its signer is to x/crypto's choice of algorithm: a MultiAlgorithmSigner
// stays one, an AlgorithmSigner one too.
func (t *authTrace) signers(from string, ss []ssh.Signer) []ssh.Signer {
	if t == nil {
		return ss
	}
	out := make([]ssh.Signer, len(ss))
	for i, s := range ss {
		pub := s.PublicKey()
		t.add("key to offer (%s): %s %s", from, pub.Type(), ssh.FingerprintSHA256(pub))
		ts := &tracedSigner{Signer: s, t: t}
		switch s := s.(type) {
		case ssh.MultiAlgorithmSigner:
			out[i] = &tracedMultiSigner{tracedAlgSigner{ts, s}, s}
		case ssh.AlgorithmSigner:
			out[i] = &tracedAlgSigner{ts, s}
		default:
			out[i] = ts
		}
	}
	return out
}

type tracedSigner struct {
	ssh.Signer
	t *authTrace
}

func (s *tracedSigner) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	sig, err := s.Signer.Sign(rand, data)
	s.signed(sig, err)
	return sig, err
}

func (s *tracedSigner) signed(sig *ssh.Signature, err error) {
	pub := s.Signer.PublicKey()
	if err != nil {
		s.t.add("server accepts key %s %s; signing failed: %v", pub.Type(), ssh.FingerprintSHA256(pub), err)
		return
	}
	s.t.add("server accepts key %s %s; signed with %s", pub.Type(), ssh.FingerprintSHA256(pub), sig.Format)
}

type tracedAlgSigner struct {
	*tracedSigner
	as ssh.AlgorithmSigner
}

func (s *tracedAlgSigner) SignWithAlgorithm(rand io.Reader, data []byte, algorithm string) (*ssh.Signature, error) {
	sig, err := s.as.SignWithAlgorithm(rand, data, algorithm)
	s.signed(sig, err)
	return sig, err
}

type tracedMultiSigner struct {
	tracedAlgSigner
	ms ssh.MultiAlgorithmSigner
}

func (s *tracedMultiSigner) Algorithms() []string { return s.ms.Algorithms() }
