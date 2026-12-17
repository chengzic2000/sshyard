package session

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func rsaKeyPEM(t *testing.T) ([]byte, ssh.Signer) {
	t.Helper()
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "test")
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(block), s
}

// noSecrets fails t when trace holds any of secrets.
func noSecrets(t *testing.T, trace string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if s != "" && strings.Contains(trace, s) {
			t.Errorf("the trace holds the secret %q:\n%s", s, trace)
		}
	}
}

func wantTrace(t *testing.T, trace string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(trace, w) {
			t.Errorf("the trace lacks %q:\n%s", w, trace)
		}
	}
}

// TestAuthTraceKeyThenPassword: a key the server accepts in part, then a
// password it refuses: the trace names the methods after each attempt,
// the key and the algorithm it signed with, and never the password or
// the key.
func TestAuthTraceKeyThenPassword(t *testing.T) {
	srv := server(t)
	srv.KeyThenPassword = true
	key, signer := rsaKeyPEM(t)
	srv.AuthorizedKey = signer.PublicKey()
	const pw = "hunter2-wrong-password"
	_, err := Dial(context.Background(), Config{Addr: srv.Addr, User: "demo", HostKey: trusted(t, srv).Callback(),
		Credentials: func(context.Context) (Credentials, error) {
			return Credentials{PrivateKey: key, Password: pw}, nil
		}})
	if Classify(err) != KindAuth {
		t.Fatalf("refused password: %v (%v)", err, Classify(err))
	}
	trace := AuthTrace(err)
	wantTrace(t, trace,
		"hop 1/1 (target)",
		`server version: "SSH-2.0-SSHYardTest"`,
		"methods: [publickey password keyboard-interactive]",
		"key to offer (the host's private key): ssh-rsa "+ssh.FingerprintSHA256(signer.PublicKey()),
		"server accepts key ssh-rsa "+ssh.FingerprintSHA256(signer.PublicKey())+"; signed with rsa-sha2-",
		"result: publickey partially succeeded",
		"server allows [password]; partial success [publickey]",
		"next: password",
		"result: password failed",
		"next: none left: the login ends",
		"error: ",
	)
	block, _ := pem.Decode(key)
	noSecrets(t, trace, pw, string(key), string(block.Bytes[:32]))
}

// TestAuthTraceQuestions: the keyboard-interactive rounds are in the
// trace with their questions, never with the saved password or the
// one-time password given.
func TestAuthTraceQuestions(t *testing.T) {
	srv := otpServer(t, "123456")
	const otp = "987654"
	_, err := Dial(context.Background(), Config{Name: "db", Addr: srv.Addr, User: "demo", Credentials: password("secret"), HostKey: trusted(t, srv).Callback(),
		Ask: func(context.Context, Challenge) ([]string, error) { return []string{otp}, nil }})
	if err == nil {
		t.Fatal("a wrong code logged in")
	}
	trace := AuthTrace(err)
	wantTrace(t, trace,
		"keyboard-interactive round 1:",
		`question 1: "Password: " (echo false): the saved password answers`,
		`instruction "Enter the code from your app."`,
		`question 1: "Verification code: " (echo false)`,
		"answered by the user",
		"result: keyboard-interactive failed",
	)
	noSecrets(t, trace, "secret", otp)

	// Canceled: the trace says the question was not answered.
	_, err = Dial(context.Background(), Config{Name: "db", Addr: srv.Addr, User: "demo", Credentials: password("secret"), HostKey: trusted(t, srv).Callback(),
		Ask: func(context.Context, Challenge) ([]string, error) { return nil, ErrChallengeCanceled }})
	if !errors.Is(err, ErrChallengeCanceled) || Classify(err) != KindChallenge {
		t.Fatalf("canceled: %v (%v)", err, Classify(err))
	}
	wantTrace(t, AuthTrace(err), "not answered: ")
}

// TestAuthTraceUnlistedKbd: a refused key on a server that lists no
// keyboard-interactive login: the trace shows the login tried it anyway.
func TestAuthTraceUnlistedKbd(t *testing.T) {
	srv := server(t)
	key, _ := keyPEM(t, "")
	_, srv.AuthorizedKey = keyPEM(t, "")
	_, err := Dial(context.Background(), Config{Addr: srv.Addr, User: "demo", HostKey: trusted(t, srv).Callback(),
		Credentials: func(context.Context) (Credentials, error) { return Credentials{PrivateKey: key}, nil },
		Ask:         func(context.Context, Challenge) ([]string, error) { return nil, nil }})
	if Classify(err) != KindAuth {
		t.Fatalf("refused key: %v (%v)", err, Classify(err))
	}
	trace := AuthTrace(err)
	wantTrace(t, trace, "result: publickey failed", "next: keyboard-interactive, though the server does not list it", "result: keyboard-interactive failed")
	if strings.Contains(trace, "server accepts key") {
		t.Errorf("a refused key signed:\n%s", trace)
	}
}

// TestAuthTraceNotBeforeLogin: a connection that never got to its login
// carries no trace.
func TestAuthTraceNotBeforeLogin(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	_, err = Dial(context.Background(), Config{Addr: addr, User: "demo", Credentials: password("secret"), HostKey: ssh.InsecureIgnoreHostKey()})
	if err == nil || AuthTrace(err) != "" {
		t.Fatalf("refused connection: %v, trace %q", err, AuthTrace(err))
	}
}

type plainSigner struct{ ssh.Signer }

// algSigner is an AlgorithmSigner and no MultiAlgorithmSigner, as an
// agent's keys are.
type algSigner struct{ ssh.AlgorithmSigner }

func (p plainSigner) Sign(rand io.Reader, data []byte) (*ssh.Signature, error) {
	return p.Signer.Sign(rand, data)
}

// TestTraceSignersKeepAlgorithms: wrapping a signer for the trace keeps
// what x/crypto picks its signature algorithm from.
func TestTraceSignersKeepAlgorithms(t *testing.T) {
	_, rs := rsaKeyPEM(t)
	multi, err := ssh.NewSignerWithAlgorithms(rs.(ssh.AlgorithmSigner), []string{ssh.KeyAlgoRSASHA256})
	if err != nil {
		t.Fatal(err)
	}
	cert := &ssh.Certificate{Key: rs.PublicKey(), CertType: ssh.UserCert, ValidPrincipals: []string{"demo"}, ValidBefore: ssh.CertTimeInfinity}
	if err := cert.SignCert(rand.Reader, rs); err != nil {
		t.Fatal(err)
	}
	cs, err := ssh.NewCertSigner(cert, rs)
	if err != nil {
		t.Fatal(err)
	}
	tr := newAuthTrace()
	got := tr.signers("test", []ssh.Signer{multi, algSigner{rs.(ssh.AlgorithmSigner)}, plainSigner{rs}, cs})
	if m, ok := got[0].(ssh.MultiAlgorithmSigner); !ok || strings.Join(m.Algorithms(), ",") != ssh.KeyAlgoRSASHA256 {
		t.Errorf("a MultiAlgorithmSigner is no longer one: %T", got[0])
	}
	if _, ok := got[1].(ssh.MultiAlgorithmSigner); ok {
		t.Errorf("an AlgorithmSigner became a MultiAlgorithmSigner")
	}
	if _, ok := got[1].(ssh.AlgorithmSigner); !ok {
		t.Errorf("an AlgorithmSigner is no longer one: %T", got[1])
	}
	if _, ok := got[2].(ssh.AlgorithmSigner); ok {
		t.Errorf("a plain Signer became an AlgorithmSigner")
	}
	if _, ok := got[3].PublicKey().(*ssh.Certificate); !ok {
		t.Errorf("the certificate signer offers %T", got[3].PublicKey())
	}
	if _, ok := got[3].(ssh.MultiAlgorithmSigner); !ok {
		t.Errorf("the certificate signer is no longer a MultiAlgorithmSigner: %T", got[3])
	}
	sig, err := got[1].(ssh.AlgorithmSigner).SignWithAlgorithm(rand.Reader, []byte("data"), ssh.KeyAlgoRSASHA512)
	if err != nil || sig.Format != ssh.KeyAlgoRSASHA512 {
		t.Fatalf("signed %v: %v", sig, err)
	}
	wantTrace(t, tr.String(), "signed with "+ssh.KeyAlgoRSASHA512)
}
