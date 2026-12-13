package rdp

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/rc4"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"net"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
)

// serverPeerSec mirrors the server side of Standard RDP Security (MS-RDPBCGR 5.3)
// using the swapped encrypt/decrypt keys derived from the same randoms.
type serverPeerSec struct {
	method        uint32
	level         uint32
	macKey        []byte
	encInitKey    []byte
	encCurKey     []byte
	encCipher     *rc4.Cipher
	encUseCount   uint32
	encTotalCount uint32
	decInitKey    []byte
	decCurKey     []byte
	decCipher     *rc4.Cipher
	decUseCount   uint32
	decTotalCount uint32
}

func newServerPeerSec(method, level uint32, clientRandom, serverRandom [32]byte) *serverPeerSec {
	macKey, clientDecKey, clientEncKey := deriveNonFIPSKeys(method, clientRandom, serverRandom)
	encCipher, _ := rc4.NewCipher(clientDecKey)
	decCipher, _ := rc4.NewCipher(clientEncKey)
	return &serverPeerSec{
		method:     method,
		level:      level,
		macKey:     macKey,
		encInitKey: bytes.Clone(clientDecKey),
		encCurKey:  clientDecKey,
		encCipher:  encCipher,
		decInitKey: bytes.Clone(clientEncKey),
		decCurKey:  clientEncKey,
		decCipher:  decCipher,
	}
}

func (s *serverPeerSec) encrypt(plain []byte, salted bool) ([8]byte, []byte) {
	if s.encUseCount == rdpKeyUpdateInterval {
		s.encCurKey, s.encCipher = updateRC4Key(s.method, s.encInitKey, s.encCurKey)
		s.encUseCount = 0
	}
	sig := rdpNonFIPSMAC(s.macKey, plain, salted, s.encTotalCount)
	out := make([]byte, len(plain))
	s.encCipher.XORKeyStream(out, plain)
	s.encUseCount++
	s.encTotalCount++
	return sig, out
}

func (s *serverPeerSec) decrypt(sig, ciphertext []byte, salted bool) ([]byte, error) {
	if len(sig) != 8 {
		return nil, errors.New("short signature")
	}
	if s.decUseCount == rdpKeyUpdateInterval {
		s.decCurKey, s.decCipher = updateRC4Key(s.method, s.decInitKey, s.decCurKey)
		s.decUseCount = 0
	}
	plain := make([]byte, len(ciphertext))
	s.decCipher.XORKeyStream(plain, ciphertext)
	want := rdpNonFIPSMAC(s.macKey, plain, salted, s.decTotalCount)
	s.decUseCount++
	s.decTotalCount++
	if !hmac.Equal(sig, want[:]) {
		return nil, errors.New("bad MAC")
	}
	return plain, nil
}

func TestStandardRDPKeyDerivationAndUpdate(t *testing.T) {
	var clientRandom, serverRandom [32]byte
	for i := range 32 {
		clientRandom[i] = byte(i + 1)
		serverRandom[i] = byte(0x80 + i)
	}
	for _, tc := range []struct {
		name   string
		method uint32
		keyLen int
		prefix []byte
	}{
		{"40-bit", encMethod40Bit, 8, []byte{0xd1, 0x26, 0x9e}},
		{"56-bit", encMethod56Bit, 8, []byte{0xd1}},
		{"128-bit", encMethod128Bit, 16, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			macKey, decKey, encKey := deriveNonFIPSKeys(tc.method, clientRandom, serverRandom)
			for _, k := range [][]byte{macKey, decKey, encKey} {
				if len(k) != tc.keyLen || !bytes.HasPrefix(k, tc.prefix) {
					t.Fatalf("derived key %x (len=%d) missing expected len=%d prefix=%x", k, len(k), tc.keyLen, tc.prefix)
				}
			}
			plainMAC := rdpNonFIPSMAC(macKey, []byte("hello"), false, 0)
			salted0 := rdpNonFIPSMAC(macKey, []byte("hello"), true, 0)
			salted1 := rdpNonFIPSMAC(macKey, []byte("hello"), true, 1)
			if plainMAC == salted0 || salted0 == salted1 {
				t.Fatalf("salted MAC did not incorporate encryption count: plain=%x s0=%x s1=%x", plainMAC, salted0, salted1)
			}

			client, err := newRDPSecurity(tc.method, encLevelClientCompatible, clientRandom, serverRandom)
			if err != nil {
				t.Fatal(err)
			}
			defer client.clear()
			server := newServerPeerSec(tc.method, encLevelClientCompatible, clientRandom, serverRandom)

			// Exercise beyond the 4096-packet RC4 key update threshold in both directions,
			// alternating plain and salted MACs so monotonic totalCount is verified across key update.
			for i := range rdpKeyUpdateInterval + 5 {
				salted := i%2 == 1
				msg := []byte{byte(i), byte(i >> 8), 0x42, 0x99}

				sig, ct := client.encrypt(msg, salted)
				got, err := server.decrypt(sig[:], ct, salted)
				if err != nil || !bytes.Equal(got, msg) {
					t.Fatalf("c->s packet %d failed: %x %v", i, got, err)
				}

				sig, ct = server.encrypt(msg, salted)
				got, err = client.decrypt(sig[:], ct, salted)
				if err != nil || !bytes.Equal(got, msg) {
					t.Fatalf("s->c packet %d failed: %x %v", i, got, err)
				}
			}
			// Verify tampering fails with KindSecurity.
			sig, ct := server.encrypt([]byte("secret"), true)
			ct[0] ^= 1
			if _, err := client.decrypt(sig[:], ct, true); err == nil {
				t.Fatal("accepted tampered ciphertext")
			} else if kind, reason := Classify(err); kind != KindSecurity || reason != ReasonNone {
				t.Fatalf("tampered ciphertext classified as kind=%d reason=%d (%v)", kind, reason, err)
			}
		})
	}
}

func TestStandardRDPNegotiationAndReasons(t *testing.T) {
	// 7-byte X.224 CC without RDP_NEG_RSP.
	shortCC := []byte{6, 0xd0, 0, 0, 0x12, 0x34, 0}
	if got, err := parseRDPSelection(shortCC, SecurityRDP, protocolRDP); err != nil || got != protocolRDP {
		t.Fatalf("SecurityRDP 7-byte CC = %d, %v", got, err)
	}
	for _, mode := range []Security{SecurityAuto, SecurityTLS, SecurityNLA} {
		_, err := parseRDPSelection(shortCC, mode, requestedProtocols(mode))
		if kind, reason := Classify(err); kind != KindSecurity || reason != ReasonStandardRDPOnly {
			t.Fatalf("mode %q 7-byte CC = kind %d reason %d (%v)", mode, kind, reason, err)
		}
	}

	// 15-byte RDP_NEG_RSP selecting PROTOCOL_RDP (0) vs TLS (1).
	rsp := func(proto uint32) []byte {
		p := []byte{14, 0xd0, 0, 0, 0x12, 0x34, 0, 2, 0, 8, 0}
		return binary.LittleEndian.AppendUint32(p, proto)
	}
	if got, err := parseRDPSelection(rsp(protocolRDP), SecurityRDP, protocolRDP); err != nil || got != protocolRDP {
		t.Fatalf("SecurityRDP PROTOCOL_RDP = %d, %v", got, err)
	}
	if _, err := parseRDPSelection(rsp(protocolTLS), SecurityRDP, protocolRDP); err == nil {
		t.Fatal("SecurityRDP accepted TLS response")
	} else if kind, reason := Classify(err); kind != KindSecurity || reason != ReasonNone {
		t.Fatalf("SecurityRDP TLS response = kind %d reason %d (%v)", kind, reason, err)
	}
	for _, mode := range []Security{SecurityAuto, SecurityTLS, SecurityNLA} {
		_, err := parseRDPSelection(rsp(protocolRDP), mode, requestedProtocols(mode))
		if kind, reason := Classify(err); kind != KindSecurity || reason != ReasonStandardRDPOnly {
			t.Fatalf("mode %q PROTOCOL_RDP = kind %d reason %d (%v)", mode, kind, reason, err)
		}
	}

	// RDP_NEG_FAILURE reason mapping.
	fail := func(code uint32) []byte {
		p := []byte{14, 0xd0, 0, 0, 0x12, 0x34, 0, 3, 0, 8, 0}
		return binary.LittleEndian.AppendUint32(p, code)
	}
	for _, tc := range []struct {
		code   uint32
		reason Reason
	}{
		{1, ReasonNone},
		{2, ReasonStandardRDPOnly},
		{3, ReasonServerNoCert},
		{4, ReasonNone},
		{5, ReasonNLARequired},
		{6, ReasonNone},
		{7, ReasonNone},
	} {
		_, err := parseRDPSelection(fail(tc.code), SecurityAuto, requestedProtocols(SecurityAuto))
		if kind, reason := Classify(err); kind != KindSecurity || reason != tc.reason {
			t.Errorf("failure code %d: got kind=%d reason=%d, want KindSecurity/%d (%v)", tc.code, kind, reason, tc.reason, err)
		}
	}
}

func TestStandardRDPServerGCCAndCertificates(t *testing.T) {
	// Reject unencrypted and FIPS modes under Standard RDP Security.
	for _, tc := range []struct {
		name          string
		method, level uint32
	}{
		{"unencrypted none", encMethodNone, encLevelNone},
		{"unencrypted zero method", encMethodNone, encLevelLow},
		{"fips", encMethodFIPS, encLevelFIPS},
		{"high with 40bit", encMethod40Bit, encLevelHigh},
	} {
		sec := make([]byte, 8)
		binary.LittleEndian.PutUint32(sec[0:], tc.method)
		binary.LittleEndian.PutUint32(sec[4:], tc.level)
		pkt := testStandardGCCResponse(0, false, []uint16{1004}, sec)
		gcc, err := mcsConnectResponse(pkt)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parseServerGCC(gcc, protocolRDP, 0, 1); err == nil {
			t.Errorf("%s: accepted invalid SC_SECURITY", tc.name)
		} else if kind, reason := Classify(err); kind != KindSecurity || reason != ReasonNone {
			t.Errorf("%s: classified as kind=%d reason=%d (%v)", tc.name, kind, reason, err)
		}
	}

	// X.509 v2 certificate chain: 2-cert (including MD5WithRSA), 1-cert without trailing padding,
	// leaf-first reversal for VerifyCert.
	for _, tc := range []struct {
		name    string
		single  bool
		md5Sig  bool
		padding bool
	}{
		{"two-cert sha256 padded", false, false, true},
		{"two-cert md5 padded", false, true, true},
		{"single-cert unpadded", true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, leaf, blob := standardRDPTestX509Cert(t, tc.single, tc.md5Sig, tc.padding)
			sc, err := parseServerCertificate(blob)
			if err != nil {
				t.Fatalf("parseServerCertificate failed: %v", err)
			}
			if sc.pub.N.Cmp(key.N) != 0 || sc.pub.E != key.E {
				t.Fatal("parsed RSA key mismatch")
			}
			if len(sc.chain) == 0 || !bytes.Equal(sc.chain[0].Raw, leaf.Raw) {
				t.Fatal("VerifyCert chain is not leaf-first")
			}
			if Fingerprint(sc.chain[0]) != Fingerprint(leaf) {
				t.Fatal("fingerprint mismatch")
			}
		})
	}

	// Proprietary v1 certificate with tampered signature must be rejected.
	badProp := make([]byte, 12)
	binary.LittleEndian.PutUint32(badProp[0:], 1)
	binary.LittleEndian.PutUint32(badProp[4:], 1)
	binary.LittleEndian.PutUint32(badProp[8:], 1)
	if _, err := parseServerCertificate(badProp); err == nil {
		t.Fatal("accepted truncated proprietary certificate")
	} else if kind, _ := Classify(err); kind != KindSecurity {
		t.Fatalf("bad proprietary cert kind = %d (%v)", kind, err)
	}
}

func TestStandardRDPSessionEndToEnd(t *testing.T) {
	for _, tc := range []struct {
		name          string
		method, level uint32
		shortCC       bool
		salted        bool
		encryptLic    bool
	}{
		{"high 128-bit salted encrypted license", encMethod128Bit, encLevelHigh, false, true, true},
		{"client-compatible 40-bit", encMethod40Bit, encLevelClientCompatible, false, false, false},
		{"low 56-bit 7-byte CC", encMethod56Bit, encLevelLow, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, leaf, certBlob := standardRDPTestX509Cert(t, false, false, true)
			known, err := OpenKnownCerts(filepath.Join(t.TempDir(), KnownCertsFile))
			if err != nil {
				t.Fatal(err)
			}

			const password = "Password"
			cfg := Config{
				Addr:       "win10.lan:3389",
				User:       "admin",
				Domain:     "WORKGROUP",
				ClientName: "SSHYard",
				Security:   SecurityRDP,
				Width:      640,
				Height:     480,
				Clipboard:  true,
				VerifyCert: known.Verify,
				Timeout:    5 * time.Second,
				Password:   func(context.Context) (string, error) { return password, nil },
			}

			finished, finish := context.WithCancel(context.Background())
			defer finish()

			var dials atomic.Int32
			serverErr := make(chan error, 2)
			inputCount := make(chan int, 2)
			clipReceived := make(chan string, 1)

			cfg.Dial = func(context.Context, string, string) (net.Conn, error) {
				attempt := dials.Add(1)
				client, server := net.Pipe()
				go func() {
					defer server.Close()
					serverErr <- serveStandardRDPDesktop(server, key, certBlob, cfg, tc.method, tc.level, tc.shortCC, tc.salted, tc.encryptLic, attempt == 1, password, inputCount, finished.Done())
				}()
				return client, nil
			}

			s := New(cfg, Options{AutoReconnect: false})
			defer s.Close()
			s.OnClipboard = func(text string) { clipReceived <- text }
			changes := changesForTest(s)

			// First attempt must stop at StepTLS with an untrusted CertError for the X.509 leaf.
			s.Start()
			awaitSession(t, s, changes, func(st Status) bool { return st.State == Failed })
			st := s.Status()
			var certErr *CertError
			if !errors.As(st.Err, &certErr) || st.Step != StepTLS || certErr.Fingerprint != Fingerprint(leaf) || certErr.Known != "" {
				t.Fatalf("first attempt status = %+v (%v)", st, st.Err)
			}
			if err := <-serverErr; err != nil {
				t.Fatalf("attempt 1 server error: %v", err)
			}

			// Trust the certificate and reconnect.
			if err := known.Trust(certErr.Addr, certErr.Fingerprint); err != nil {
				t.Fatal(err)
			}
			s.Reconnect()
			awaitSession(t, s, changes, func(st Status) bool { return st.State == Connected })

			// Verify encrypted fast-path bitmap output reached the framebuffer.
			awaitSession(t, s, changes, func(Status) bool {
				frame, ver, _ := s.CopyFrame(nil, 0)
				return frame != nil && ver > 0 && bytes.Equal(frame.Pix[frame.PixOffset(10, 15):][:4], []byte{255, 0, 0, 255})
			})

			// Queue 16 key events to verify encrypted fast-path input splits at 15 events.
			for i := range 16 {
				s.Key(uint16(0x10+i), false, true)
			}
			totalEvents := 0
			for totalEvents < 16 {
				select {
				case n := <-inputCount:
					totalEvents += n
				case err := <-serverErr:
					t.Fatalf("server ended early before input: %v", err)
				case <-time.After(3 * time.Second):
					t.Fatalf("timed out waiting for input events (got %d)", totalEvents)
				}
			}

			// Verify encrypted virtual channel clipboard delivery.
			select {
			case got := <-clipReceived:
				if got != "hello rdp" {
					t.Fatalf("clipboard = %q, want %q", got, "hello rdp")
				}
			case err := <-serverErr:
				t.Fatalf("server ended early before clipboard: %v", err)
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for clipboard")
			}

			finish()
			awaitSession(t, s, changes, func(st Status) bool { return st.State == Disconnected })
			if err := <-serverErr; err != nil {
				t.Fatalf("attempt 2 server error: %v", err)
			}
		})
	}
}

func TestStandardRDPRejectsUnencryptedServerPacket(t *testing.T) {
	var clientRandom, serverRandom [32]byte
	sec, err := newRDPSecurity(encMethod128Bit, encLevelHigh, clientRandom, serverRandom)
	if err != nil {
		t.Fatal(err)
	}
	defer sec.clear()

	// Unencrypted slow-path Share PDU after licensing must be rejected.
	c1, s1 := net.Pipe()
	defer c1.Close()
	defer s1.Close()
	tr := &rdpTransport{Conn: c1, protocol: protocolRDP, sec: sec, licensed: true, globalID: 1003, userID: 1006}
	go func() {
		srv := &rdpTransport{Conn: s1, userID: 1002}
		body := binary.BigEndian.AppendUint16([]byte{0x68}, 1002-mcsUserIDBase)
		body = binary.BigEndian.AppendUint16(body, 1003)
		body = append(body, 0x70)
		body = appendMCSData(body, []byte{0, 0, 0, 0, 1, 2, 3, 4})
		_ = srv.writeMCS(body)
	}()
	if _, _, _, err := tr.receiveData(); err == nil {
		t.Fatal("accepted unencrypted slow-path PDU on Level High connection")
	} else if kind, _ := Classify(err); kind != KindSecurity {
		t.Fatalf("unencrypted slow-path error kind = %d (%v)", kind, err)
	}

	// Unencrypted fast-path output must be rejected.
	c2, s2 := net.Pipe()
	defer c2.Close()
	defer s2.Close()
	tr2 := &rdpTransport{Conn: c2, protocol: protocolRDP, sec: sec, licensed: true, globalID: 1003, userID: 1006}
	go func() {
		_ = writeRDP(s2, []byte{0x00, 4, 0x01, 0x00})
	}()
	if _, _, _, err := tr2.receiveData(); err == nil {
		t.Fatal("accepted unencrypted fast-path output on Level High connection")
	} else if kind, _ := Classify(err); kind != KindSecurity {
		t.Fatalf("unencrypted fast-path error kind = %d (%v)", kind, err)
	}
}

func TestStandardRDPARCCookieUsesClientRandom(t *testing.T) {
	cookie := arcCookie{id: 42}
	for i := range cookie.random {
		cookie.random[i] = byte(i + 10)
	}
	var zero, nonZero [32]byte
	for i := range nonZero {
		nonZero[i] = byte(0xa0 + i)
	}
	pktZero := cookie.clientPacket(zero)
	pktRand := cookie.clientPacket(nonZero)
	if bytes.Equal(pktZero, pktRand) {
		t.Fatal("ARC verifier ignored clientRandom")
	}
	m := hmac.New(md5.New, cookie.random[:])
	_, _ = m.Write(nonZero[:])
	if !bytes.Equal(pktRand[12:], m.Sum(nil)) {
		t.Fatalf("ARC verifier mismatch: got %x", pktRand[12:])
	}
}

func standardRDPTestX509Cert(t *testing.T, single, md5Sig, padded bool) (*rsa.PrivateKey, *x509.Certificate, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test RDP CA"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}
	var ders [][]byte
	var leaf *x509.Certificate
	if single {
		ders = [][]byte{caDER}
		leaf = caCert
	} else {
		leafTemplate := &x509.Certificate{
			SerialNumber: big.NewInt(2),
			Subject:      pkix.Name{CommonName: "win10.lan"},
			NotBefore:    now.Add(-time.Hour),
			NotAfter:     now.Add(time.Hour),
		}
		leafDER, err := x509.CreateCertificate(rand.Reader, leafTemplate, caCert, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		if md5Sig {
			leafDER = reSignCertMD5WithRSA(t, leafDER, key)
		}
		leaf, err = x509.ParseCertificate(leafDER)
		if err != nil {
			t.Fatal(err)
		}
		ders = [][]byte{caDER, leafDER}
	}
	blob := binary.LittleEndian.AppendUint32(nil, 2)
	blob = binary.LittleEndian.AppendUint32(blob, uint32(len(ders)))
	for _, der := range ders {
		blob = testLicenseField(blob, der)
	}
	if padded {
		blob = append(blob, make([]byte, 8+4*len(ders))...)
	}
	return key, leaf, blob
}

// reSignCertMD5WithRSA rewrites an X.509 certificate's inner and outer
// signature algorithm from SHA256WithRSA to MD5WithRSA so legacy Hydra CA
// chains are tested end to end.
func reSignCertMD5WithRSA(t *testing.T, der []byte, key *rsa.PrivateKey) []byte {
	t.Helper()
	var parsed struct {
		TBS asn1.RawValue
		Alg pkix.AlgorithmIdentifier
		Sig asn1.BitString
	}
	if _, err := asn1.Unmarshal(der, &parsed); err != nil {
		t.Fatal(err)
	}
	sha256OID := []byte{0x06, 0x09, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x01, 0x0b}
	md5OID := []byte{0x06, 0x09, 0x2a, 0x86, 0x48, 0x86, 0xf7, 0x0d, 0x01, 0x01, 0x04}
	if !bytes.Contains(parsed.TBS.FullBytes, sha256OID) {
		t.Fatal("SHA256WithRSA OID not found in TBSCertificate")
	}
	tbs := bytes.Replace(parsed.TBS.FullBytes, sha256OID, md5OID, 1)
	sum := md5.Sum(tbs)
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.MD5, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	parsed.TBS = asn1.RawValue{FullBytes: tbs}
	parsed.Alg = pkix.AlgorithmIdentifier{
		Algorithm:  asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 4},
		Parameters: asn1.NullRawValue,
	}
	parsed.Sig = asn1.BitString{Bytes: sig, BitLength: len(sig) * 8}
	out, err := asn1.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func testStandardGCCResponse(requested uint32, skip bool, ids []uint16, secBody []byte) []byte {
	core := binary.LittleEndian.AppendUint32([]byte{4, 0, 8, 0}, requested)
	caps := uint32(0)
	if skip {
		caps = 8
	}
	blocks := gccBlock(0x0c01, binary.LittleEndian.AppendUint32(core, caps))
	blocks = append(blocks, gccBlock(0x0c02, secBody)...)
	network := binary.LittleEndian.AppendUint16([]byte{0xeb, 3}, uint16(len(ids)))
	for _, id := range ids {
		network = binary.LittleEndian.AppendUint16(network, id)
	}
	if len(ids)%2 == 1 {
		network = append(network, 0, 0)
	}
	blocks = append(blocks, gccBlock(0x0c03, network)...)
	conference := []byte{0, 5, 0, 0x14, 0x7c, 0, 1, 0x2a, 0x14, 0x76, 0x0a, 1, 1, 0, 1, 0xc0, 0, 'M', 'c', 'D', 'n'}
	conference = append(appendMCSLength(conference, len(blocks)), blocks...)
	p := append([]byte{0x0a, 1, 0, 2, 1, 0}, mcsDomainParameters(34, 3, 0, 65528)...)
	p = append(p, mcsBERField(4, conference)...)
	return append(appendMCSBERLength([]byte{0x7f, 0x66}, len(p)), p...)
}

func serveStandardRDPDesktop(
	raw net.Conn, key *rsa.PrivateKey, certBlob []byte, cfg Config,
	method, level uint32, shortCC, salted, encryptLic, expectCertReject bool,
	wantPassword string, inputCount chan<- int, finish <-chan struct{},
) error {
	if err := raw.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	req, _, err := readRDPFrame(raw, false)
	if err != nil || len(req) != 15 || req[1] != 0xe0 || binary.LittleEndian.Uint32(req[11:]) != protocolRDP {
		return fmt.Errorf("bad standard RDP X.224 CR: %x %v", req, err)
	}
	if shortCC {
		if err := writeTPKT(raw, []byte{6, 0xd0, 0, 0, 0x12, 0x34, 0}); err != nil {
			return err
		}
	} else {
		confirm := []byte{14, 0xd0, 0, 0, 0x12, 0x34, 0, 2, 0, 8, 0, 0, 0, 0, 0}
		if err := writeTPKT(raw, confirm); err != nil {
			return err
		}
	}

	t := &rdpTransport{Conn: raw, userID: 1006, globalID: 1003, protocol: protocolRDP}
	p, err := t.readMCS()
	if err != nil || !bytes.Contains(p, []byte("Duca")) {
		return fmt.Errorf("missing MCS Connect Initial: %v", err)
	}
	var serverRandom [32]byte
	for i := range serverRandom {
		serverRandom[i] = byte(0x50 + i)
	}
	secBody := make([]byte, 16, 16+32+len(certBlob))
	binary.LittleEndian.PutUint32(secBody[0:], method)
	binary.LittleEndian.PutUint32(secBody[4:], level)
	binary.LittleEndian.PutUint32(secBody[8:], 32)
	binary.LittleEndian.PutUint32(secBody[12:], uint32(len(certBlob)))
	secBody = append(secBody, serverRandom[:]...)
	secBody = append(secBody, certBlob...)
	if err := t.writeMCS(testStandardGCCResponse(0, false, []uint16{1004, 1005}, secBody)); err != nil {
		return err
	}
	if expectCertReject {
		// Client must close immediately after VerifyCert denies the server certificate.
		var b [1]byte
		if n, err := raw.Read(b[:]); n != 0 || err == nil {
			return fmt.Errorf("client continued after cert rejection: n=%d err=%v", n, err)
		}
		return nil
	}

	if _, err := t.readMCS(); err != nil {
		return err
	}
	if _, err := t.readMCS(); err != nil {
		return err
	}
	if err := t.writeMCS([]byte{0x2e, 0, 0, 5}); err != nil {
		return err
	}
	for _, ch := range []uint16{1006, 1003, 1004, 1005} {
		req, err := t.readMCS()
		if err != nil {
			return err
		}
		if err := t.writeMCS(binary.BigEndian.AppendUint16(append([]byte{0x3e, 0}, req[1:]...), ch)); err != nil {
			return err
		}
	}

	// Read unencrypted Security Exchange PDU and decrypt clientRandom.
	ch, exch, err := testReadClientMCSRaw(t)
	if err != nil || ch != 1003 || len(exch) < 8 || binary.LittleEndian.Uint16(exch) != secExchangePkt {
		return fmt.Errorf("bad Security Exchange PDU: ch=%d len=%d err=%v", ch, len(exch), err)
	}
	encLen := int(binary.LittleEndian.Uint32(exch[4:]))
	if encLen != key.Size()+8 || len(exch) != 8+encLen || !licenseZero(exch[8+key.Size():]) {
		return fmt.Errorf("bad encryptedClientRandom length %d", encLen)
	}
	m := new(big.Int).Exp(licenseLittleInt(exch[8:8+key.Size()]), key.D, key.N).FillBytes(make([]byte, 32))
	slices.Reverse(m)
	var clientRandom [32]byte
	copy(clientRandom[:], m)

	srvSec := newServerPeerSec(method, level, clientRandom, serverRandom)

	// Read encrypted Client Info PDU and verify INFO_AUTOLOGON + password.
	ch, infoFlags, infoPlain, err := testReadClientMCSEncrypted(t, srvSec)
	if err != nil || ch != 1003 || infoFlags != secInfoPkt|secEncrypt {
		return fmt.Errorf("bad encrypted Client Info: ch=%d flags=%#x err=%v", ch, infoFlags, err)
	}
	if len(infoPlain) < 20 || binary.LittleEndian.Uint32(infoPlain[4:])&0x0008 == 0 {
		return fmt.Errorf("Client Info missing INFO_AUTOLOGON: %x", infoPlain[:min(len(infoPlain), 20)])
	}
	wantUTF16 := rdpUTF16Bytes(utf16.Encode([]rune(wantPassword)))
	if !bytes.Contains(infoPlain, wantUTF16) {
		return errors.New("Client Info missing password")
	}

	// Exercise licensing with omitted certificate (forces fallback to SC_SECURITY RSA key)
	// and either encrypted or unencrypted license exchange.
	licReqBody := append(bytes.Clone(serverRandom[:]), 0, 0, 6, 0)
	licReqBody = testLicenseField(testLicenseField(licReqBody, ntlmUTF16("Sample\x00")), ntlmUTF16("A02\x00"))
	licReqBody = appendLicenseBlob(licReqBody, 0x0d, []byte{1, 0, 0, 0})
	licReqBody = appendLicenseBlob(licReqBody, 3, nil) // omit cert
	licReqBody = appendLicenseBlob(append(licReqBody, 1, 0, 0, 0), 0x0e, []byte("win10.lan\x00"))
	licReqPreamble := append(binary.LittleEndian.AppendUint16([]byte{1, 3}, uint16(len(licReqBody)+4)), licReqBody...)
	if err := testSendServerLicense(t, srvSec, licReqPreamble, encryptLic, salted); err != nil {
		return err
	}

	// Read Client New License Request (encrypted iff encryptLic).
	ch, rawLic, err := testReadClientMCSRaw(t)
	if err != nil || ch != 1003 || len(rawLic) < 4 {
		return fmt.Errorf("bad client license request: %v", err)
	}
	licFlags := binary.LittleEndian.Uint16(rawLic)
	if encryptLic {
		if licFlags != secLicensePkt|secEncrypt || len(rawLic) < 12 {
			return fmt.Errorf("expected encrypted client license, got flags=%#x", licFlags)
		}
		if _, err := srvSec.decrypt(rawLic[4:12], rawLic[12:], false); err != nil {
			return fmt.Errorf("decrypt client license failed: %v", err)
		}
	} else if licFlags != secLicensePkt {
		return fmt.Errorf("expected unencrypted client license, got flags=%#x", licFlags)
	}

	// Send STATUS_VALID_CLIENT.
	validAlert := []byte{0xff, 3, 16, 0, 7, 0, 0, 0, 2, 0, 0, 0, 4, 0, 0, 0}
	if err := testSendServerLicense(t, srvSec, validAlert, encryptLic, salted); err != nil {
		return err
	}

	// Send Demand Active and complete activation.
	if err := testSendServerStandardData(t, srvSec, 1003, testDemandActive(cfg.Width, cfg.Height, true), salted); err != nil {
		return err
	}
	for _, wantKind := range []struct {
		share uint16
		data  byte
	}{
		{shareConfirmActive, 0},
		{shareData, dataSynchronize},
		{shareData, dataControl},
		{shareData, dataControl},
		{shareData, dataFontList},
	} {
		ch, flags, plain, err := testReadClientMCSEncrypted(t, srvSec)
		if err != nil || ch != 1003 || flags != secEncrypt {
			return fmt.Errorf("activation packet error: ch=%d flags=%#x err=%v", ch, flags, err)
		}
		pdu, rest, err := readSharePDU(plain)
		if err != nil || len(rest) != 0 || pdu.kind != wantKind.share {
			return fmt.Errorf("unexpected activation share PDU %+v (want %d): %v", pdu, wantKind.share, err)
		}
		if wantKind.share == shareData {
			_, dk, _, err := readDataPDU(pdu.data)
			if err != nil || dk != wantKind.data {
				return fmt.Errorf("unexpected activation data PDU %#x (want %#x): %v", dk, wantKind.data, err)
			}
		}
	}
	if err := testSendServerStandardData(t, srvSec, 1003, dataPDU(serverChannelID, testDesktopShareID, dataSynchronize, words(1, 1006)), salted); err != nil {
		return err
	}
	if err := testSendServerStandardData(t, srvSec, 1003, dataPDU(serverChannelID, testDesktopShareID, dataControl, words(4, 0, 0, 0)), salted); err != nil {
		return err
	}
	if err := testSendServerStandardData(t, srvSec, 1003, dataPDU(serverChannelID, testDesktopShareID, dataControl, words(2, 0, 0, 0)), salted); err != nil {
		return err
	}
	if err := testSendServerStandardData(t, srvSec, 1003, dataPDU(serverChannelID, testDesktopShareID, dataFontMap, words(0, 0, 3, 4)), salted); err != nil {
		return err
	}

	// Consume the initial sync fast-path input sent on ready.
	if _, err := testReadClientFastInputEncrypted(t, srvSec); err != nil {
		return fmt.Errorf("initial sync fast-path input: %v", err)
	}

	// Send fast-path bitmap update (opaque red at (10, 15)).
	bitmap := append(words(1, 1, 10, 15, 10, 15, 2, 1, 32, 0, 8), 0, 0, 255, 0, 0, 255, 0, 0)
	fpUpdate := append(binary.LittleEndian.AppendUint16([]byte{1}, uint16(len(bitmap))), bitmap...)
	if err := testSendServerFastOutput(t, srvSec, fpUpdate, salted); err != nil {
		return err
	}

	// Receive the 16 queued key events across encrypted fast-path input PDUs (<= 15 events per PDU).
	gotEvents := 0
	for gotEvents < 16 {
		n, err := testReadClientFastInputEncrypted(t, srvSec)
		if err != nil {
			return fmt.Errorf("key fast-path input: %v", err)
		}
		if n < 1 || n > 15 {
			return fmt.Errorf("encrypted fast-path input event count %d out of 1..15", n)
		}
		gotEvents += n
		select {
		case inputCount <- n:
		case <-finish:
			return nil
		}
	}

	// Exercise encrypted static virtual channel (cliprdr: monitor ready + format list + text response).
	clipMonitorReady := []byte{1, 0, 0, 0, 0, 0, 0, 0}
	if err := testSendServerStandardVC(t, srvSec, 1005, clipMonitorReady, salted); err != nil {
		return err
	}
	// Client responds with an empty FormatList on cliprdr (1005).
	if ch, flags, _, err := testReadClientMCSEncrypted(t, srvSec); err != nil || ch != 1005 || flags != secEncrypt {
		return fmt.Errorf("cliprdr handshake packet: ch=%d flags=%#x err=%v", ch, flags, err)
	}
	// Server announces CF_UNICODETEXT (13) in short-name format (36 bytes).
	fmtList := append([]byte{2, 0, 0, 0, 36, 0, 0, 0, 13, 0, 0, 0}, make([]byte, 32)...)
	if err := testSendServerStandardVC(t, srvSec, 1005, fmtList, salted); err != nil {
		return err
	}
	// Client sends FormatListResponse + FormatDataRequest.
	for range 2 {
		ch, flags, _, err := testReadClientMCSEncrypted(t, srvSec)
		if err != nil || ch != 1005 || flags != secEncrypt {
			return fmt.Errorf("cliprdr request packet: ch=%d flags=%#x err=%v", ch, flags, err)
		}
	}
	// Server responds with FormatDataResponse containing "hello rdp\x00".
	textUTF16 := append(ntlmUTF16("hello rdp"), 0, 0)
	resp := binary.LittleEndian.AppendUint32([]byte{5, 0, 1, 0}, uint32(len(textUTF16)))
	resp = append(resp, textUTF16...)
	if err := testSendServerStandardVC(t, srvSec, 1005, resp, salted); err != nil {
		return err
	}

	// Wait until the client observes the clipboard callback before ending the session,
	// so serverErr does not race with asynchronous OnClipboard delivery.
	select {
	case <-finish:
	case <-time.After(5 * time.Second):
		return errors.New("timed out waiting for client clipboard delivery")
	}

	// End session cleanly via Error Info LoggedOff.
	return testSendServerStandardData(t, srvSec, 1003, dataPDU(serverChannelID, testDesktopShareID, dataErrorInfo, []byte{0x0c, 0, 0, 0}), salted)
}

func testReadClientMCSRaw(t *rdpTransport) (uint16, []byte, error) {
	p, err := t.readMCS()
	if err != nil {
		return 0, nil, err
	}
	if len(p) < 7 || p[0] != 0x64 {
		return 0, nil, fmt.Errorf("not MCS Send Data Request: %x", p)
	}
	ch := binary.BigEndian.Uint16(p[3:5])
	body, ok := takeMCSData(p[6:])
	if !ok {
		return 0, nil, errors.New("invalid MCS data")
	}
	return ch, body, nil
}

func testReadClientMCSEncrypted(t *rdpTransport, sec *serverPeerSec) (uint16, uint16, []byte, error) {
	ch, body, err := testReadClientMCSRaw(t)
	if err != nil {
		return 0, 0, nil, err
	}
	if len(body) < 12 {
		return 0, 0, nil, errors.New("truncated encrypted client MCS data")
	}
	flags := binary.LittleEndian.Uint16(body)
	if flags&secEncrypt == 0 {
		return 0, flags, nil, errors.New("client packet was not encrypted")
	}
	plain, err := sec.decrypt(body[4:12], body[12:], flags&secSecureChecksum != 0)
	return ch, flags, plain, err
}

func testReadClientFastInputEncrypted(t *rdpTransport, sec *serverPeerSec) (int, error) {
	p, fast, err := readRDPFrame(t.Conn, true)
	if err != nil || !fast {
		return 0, fmt.Errorf("expected fast-path input frame: fast=%v err=%v", fast, err)
	}
	if p[0]&fastPathEncrypted == 0 || len(p) < 9 {
		return 0, fmt.Errorf("unencrypted or short fast-path input: %x", p)
	}
	n := int((p[0] >> 2) & 0x0f)
	if _, err := sec.decrypt(p[1:9], p[9:], p[0]&fastPathSecureChecksum != 0); err != nil {
		return 0, err
	}
	return n, nil
}

func testSendServerStandardRaw(t *rdpTransport, ch uint16, payload []byte) error {
	data := binary.BigEndian.AppendUint16([]byte{0x68}, serverChannelID-mcsUserIDBase)
	data = binary.BigEndian.AppendUint16(data, ch)
	data = append(data, 0x70)
	data = appendMCSData(data, payload)
	return t.writeMCS(data)
}

func testSendServerLicense(t *rdpTransport, sec *serverPeerSec, preamble []byte, encrypted, salted bool) error {
	if !encrypted || sec.level < encLevelClientCompatible {
		flags := secLicensePkt
		if encrypted {
			flags |= secLicenseEncryptCS
		}
		p := make([]byte, 4+len(preamble))
		binary.LittleEndian.PutUint16(p, flags)
		copy(p[4:], preamble)
		return testSendServerStandardRaw(t, 1003, p)
	}
	flags := secLicensePkt | secLicenseEncryptCS | secEncrypt
	if salted {
		flags |= secSecureChecksum
	}
	sig, ct := sec.encrypt(preamble, salted)
	p := make([]byte, 12+len(ct))
	binary.LittleEndian.PutUint16(p, flags)
	copy(p[4:12], sig[:])
	copy(p[12:], ct)
	return testSendServerStandardRaw(t, 1003, p)
}

func testSendServerStandardData(t *rdpTransport, sec *serverPeerSec, ch uint16, payload []byte, salted bool) error {
	if sec.level < encLevelClientCompatible {
		return testSendServerStandardRaw(t, ch, payload)
	}
	flags := secEncrypt
	if salted {
		flags |= secSecureChecksum
	}
	sig, ct := sec.encrypt(payload, salted)
	p := make([]byte, 12+len(ct))
	binary.LittleEndian.PutUint16(p, flags)
	copy(p[4:12], sig[:])
	copy(p[12:], ct)
	return testSendServerStandardRaw(t, ch, p)
}

func testSendServerStandardVC(t *rdpTransport, sec *serverPeerSec, ch uint16, payload []byte, salted bool) error {
	pkt := make([]byte, 8+len(payload))
	binary.LittleEndian.PutUint32(pkt, uint32(len(payload)))
	binary.LittleEndian.PutUint32(pkt[4:], vcFirst|vcLast)
	copy(pkt[8:], payload)
	return testSendServerStandardData(t, sec, ch, pkt, salted)
}

func testSendServerFastOutput(t *rdpTransport, sec *serverPeerSec, updates []byte, salted bool) error {
	if sec.level < encLevelClientCompatible {
		total := 2 + len(updates)
		if total <= 127 {
			return writeRDP(t.Conn, append([]byte{0, byte(total)}, updates...))
		}
		total++
		return writeRDP(t.Conn, append([]byte{0, byte(total>>8) | 0x80, byte(total)}, updates...))
	}
	header := fastPathEncrypted
	if salted {
		header |= fastPathSecureChecksum
	}
	sig, ct := sec.encrypt(updates, salted)
	total := 1 + 1 + len(sig) + len(ct)
	var frame []byte
	if total <= 127 {
		frame = append([]byte{header, byte(total)}, sig[:]...)
	} else {
		total++
		frame = append([]byte{header, byte(total>>8) | 0x80, byte(total)}, sig[:]...)
	}
	return writeRDP(t.Conn, append(frame, ct...))
}
