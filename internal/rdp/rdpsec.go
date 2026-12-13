package rdp

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rc4"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"slices"
)

const (
	encMethodNone   uint32 = 0x00000000
	encMethod40Bit  uint32 = 0x00000001
	encMethod128Bit uint32 = 0x00000002
	encMethod56Bit  uint32 = 0x00000008
	encMethodFIPS   uint32 = 0x00000010

	encLevelNone             uint32 = 0
	encLevelLow              uint32 = 1
	encLevelClientCompatible uint32 = 2
	encLevelHigh             uint32 = 3
	encLevelFIPS             uint32 = 4

	rdpSupportedEncMethods = encMethod40Bit | encMethod56Bit | encMethod128Bit

	secExchangePkt      uint16 = 0x0001
	secEncrypt          uint16 = 0x0008
	secInfoPkt          uint16 = 0x0040
	secLicensePkt       uint16 = 0x0080
	secLicenseEncryptCS uint16 = 0x0200
	secSecureChecksum   uint16 = 0x0800

	fastPathSecureChecksum byte = 0x40
	fastPathEncrypted      byte = 0x80

	rdpKeyUpdateInterval = 4096
)

var (
	rdpPad1 = [40]byte{
		0x36, 0x36, 0x36, 0x36, 0x36, 0x36, 0x36, 0x36,
		0x36, 0x36, 0x36, 0x36, 0x36, 0x36, 0x36, 0x36,
		0x36, 0x36, 0x36, 0x36, 0x36, 0x36, 0x36, 0x36,
		0x36, 0x36, 0x36, 0x36, 0x36, 0x36, 0x36, 0x36,
		0x36, 0x36, 0x36, 0x36, 0x36, 0x36, 0x36, 0x36,
	}
	rdpPad2 = [48]byte{
		0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c,
		0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c,
		0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c,
		0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c,
		0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c,
		0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c, 0x5c,
	}
)

type serverCert struct {
	pub         *rsa.PublicKey
	chain       []*x509.Certificate
	fingerprint [32]byte
}

func validRDPEncryption(method, level uint32) bool {
	switch level {
	case encLevelLow, encLevelClientCompatible:
		return method == encMethod40Bit || method == encMethod56Bit || method == encMethod128Bit
	case encLevelHigh:
		return method == encMethod128Bit
	default:
		return false
	}
}

// parseServerCertificate reads a Standard RDP Security server certificate from
// SC_SECURITY (MS-RDPBCGR 2.2.1.4.3.1), returning the server's RSA public key
// and a leaf-first certificate chain for VerifyCert.
func parseServerCertificate(p []byte) (serverCert, error) {
	if len(p) < 4 {
		return serverCert{}, securityError(0, "truncated standard RDP server certificate")
	}
	switch binary.LittleEndian.Uint32(p) & 0x7fffffff {
	case 1:
		pub, err := parseProprietaryRSA(p)
		if err != nil {
			return serverCert{}, securityError(0, err.Error())
		}
		spki, err := x509.MarshalPKIXPublicKey(pub)
		if err != nil {
			return serverCert{}, securityError(0, "invalid standard RDP server RSA public key")
		}
		return serverCert{
			pub:         pub,
			chain:       []*x509.Certificate{{Raw: spki, PublicKey: pub}},
			fingerprint: sha256.Sum256(spki),
		}, nil
	case 2:
		pub, chain, err := parseX509RSAChain(p[4:], 1, true)
		if err != nil {
			return serverCert{}, securityError(0, err.Error())
		}
		// MS-RDPBCGR 2.2.1.4.3.1.2 orders X.509 chains issuer-first; VerifyCert expects leaf-first.
		slices.Reverse(chain)
		return serverCert{
			pub:         pub,
			chain:       chain,
			fingerprint: sha256.Sum256(chain[0].Raw),
		}, nil
	default:
		return serverCert{}, securityError(0, "unsupported standard RDP server certificate version")
	}
}

// securityExchangePDU builds TS_SECURITY_PACKET (MS-RDPBCGR 2.2.1.10).
func securityExchangePDU(pub *rsa.PublicKey, clientRandom [32]byte) ([]byte, error) {
	enc, err := encryptRSALittleEndian(pub, clientRandom[:])
	if err != nil {
		return nil, securityError(0, err.Error())
	}
	p := make([]byte, 8, 8+len(enc))
	binary.LittleEndian.PutUint16(p, secExchangePkt)
	binary.LittleEndian.PutUint32(p[4:], uint32(len(enc)))
	return append(p, enc...), nil
}

// rdpSecurity holds Standard RDP Security (MS-RDPBCGR 5.3) session state.
// Encrypt and decrypt fields are disjoint so the session's writer and reader
// goroutines can operate independently without sharing mutable cipher state.
type rdpSecurity struct {
	method       uint32
	level        uint32
	clientRandom [32]byte
	macKey       []byte

	encInitKey    []byte
	encCurKey     []byte
	encCipher     *rc4.Cipher
	encUseCount   uint32
	encTotalCount uint32

	decInitKey       []byte
	decCurKey        []byte
	decCipher        *rc4.Cipher
	decUseCount      uint32
	decTotalCount    uint32
	encryptLicenseCS bool
}

func newRDPSecurity(method, level uint32, clientRandom, serverRandom [32]byte) (*rdpSecurity, error) {
	if !validRDPEncryption(method, level) {
		return nil, securityError(method, "unsupported standard RDP encryption method or level")
	}
	macKey, decKey, encKey := deriveNonFIPSKeys(method, clientRandom, serverRandom)
	encCipher, err := rc4.NewCipher(encKey)
	if err != nil {
		clear(macKey)
		clear(decKey)
		clear(encKey)
		return nil, err
	}
	decCipher, err := rc4.NewCipher(decKey)
	if err != nil {
		encCipher.Reset()
		clear(macKey)
		clear(decKey)
		clear(encKey)
		return nil, err
	}
	return &rdpSecurity{
		method:       method,
		level:        level,
		clientRandom: clientRandom,
		macKey:       macKey,
		encInitKey:   bytes.Clone(encKey),
		encCurKey:    encKey,
		encCipher:    encCipher,
		decInitKey:   bytes.Clone(decKey),
		decCurKey:    decKey,
		decCipher:    decCipher,
	}, nil
}

func (s *rdpSecurity) encryptsServerToClient() bool {
	return s.level >= encLevelClientCompatible
}

func (s *rdpSecurity) encrypt(plain []byte, salted bool) ([8]byte, []byte) {
	if s.encUseCount == rdpKeyUpdateInterval {
		nextKey, nextCipher := updateRC4Key(s.method, s.encInitKey, s.encCurKey)
		s.encCipher.Reset()
		clear(s.encCurKey)
		s.encCurKey, s.encCipher = nextKey, nextCipher
		s.encUseCount = 0
	}
	sig := rdpNonFIPSMAC(s.macKey, plain, salted, s.encTotalCount)
	out := make([]byte, len(plain))
	s.encCipher.XORKeyStream(out, plain)
	s.encUseCount++
	s.encTotalCount++
	return sig, out
}

func (s *rdpSecurity) decrypt(sig, ciphertext []byte, salted bool) ([]byte, error) {
	if len(sig) != 8 {
		return nil, securityError(0, "truncated standard RDP security signature")
	}
	if s.decUseCount == rdpKeyUpdateInterval {
		nextKey, nextCipher := updateRC4Key(s.method, s.decInitKey, s.decCurKey)
		s.decCipher.Reset()
		clear(s.decCurKey)
		s.decCurKey, s.decCipher = nextKey, nextCipher
		s.decUseCount = 0
	}
	plain := make([]byte, len(ciphertext))
	s.decCipher.XORKeyStream(plain, ciphertext)
	want := rdpNonFIPSMAC(s.macKey, plain, salted, s.decTotalCount)
	s.decUseCount++
	s.decTotalCount++
	if !hmac.Equal(sig, want[:]) {
		clear(plain)
		return nil, securityError(0, "invalid standard RDP security MAC")
	}
	return plain, nil
}

func (s *rdpSecurity) clear() {
	clear(s.clientRandom[:])
	clear(s.macKey)
	clear(s.encInitKey)
	clear(s.encCurKey)
	clear(s.decInitKey)
	clear(s.decCurKey)
	if s.encCipher != nil {
		s.encCipher.Reset()
	}
	if s.decCipher != nil {
		s.decCipher.Reset()
	}
}

// deriveNonFIPSKeys implements MS-RDPBCGR 5.3.5.1 for 40-bit, 56-bit, and 128-bit RC4.
func deriveNonFIPSKeys(method uint32, clientRandom, serverRandom [32]byte) (macKey, decryptKey, encryptKey []byte) {
	var preMaster [48]byte
	copy(preMaster[:24], clientRandom[:24])
	copy(preMaster[24:], serverRandom[:24])
	defer clear(preMaster[:])

	master := licenseSaltedHash(preMaster[:], clientRandom[:], serverRandom[:])
	defer clear(master[:])

	session := licenseSaltedHash(master[:], serverRandom[:], clientRandom[:])
	defer clear(session[:])

	dec128 := rdpFinalHash(session[16:32], clientRandom[:], serverRandom[:])
	defer clear(dec128[:])
	enc128 := rdpFinalHash(session[32:48], clientRandom[:], serverRandom[:])
	defer clear(enc128[:])

	keyLen := 16
	if method == encMethod40Bit || method == encMethod56Bit {
		keyLen = 8
	}
	macKey = bytes.Clone(session[:keyLen])
	decryptKey = bytes.Clone(dec128[:keyLen])
	encryptKey = bytes.Clone(enc128[:keyLen])
	weakenRC4Key(method, macKey)
	weakenRC4Key(method, decryptKey)
	weakenRC4Key(method, encryptKey)
	return macKey, decryptKey, encryptKey
}

func rdpFinalHash(key, firstRandom, secondRandom []byte) [16]byte {
	md := md5.New()
	_, _ = md.Write(key)
	_, _ = md.Write(firstRandom)
	_, _ = md.Write(secondRandom)
	var out [16]byte
	md.Sum(out[:0])
	return out
}

func weakenRC4Key(method uint32, key []byte) {
	switch method {
	case encMethod40Bit:
		key[0], key[1], key[2] = 0xd1, 0x26, 0x9e
	case encMethod56Bit:
		key[0] = 0xd1
	}
}

// updateRC4Key implements the 4096-packet Non-FIPS session key update (MS-RDPBCGR 5.3.5.1).
func updateRC4Key(method uint32, initialKey, currentKey []byte) ([]byte, *rc4.Cipher) {
	sha := sha1.New()
	_, _ = sha.Write(initialKey)
	_, _ = sha.Write(rdpPad1[:])
	_, _ = sha.Write(currentKey)
	var shaSum [sha1.Size]byte
	sha.Sum(shaSum[:0])

	md := md5.New()
	_, _ = md.Write(initialKey)
	_, _ = md.Write(rdpPad2[:])
	_, _ = md.Write(shaSum[:])
	var temp [md5.Size]byte
	md.Sum(temp[:0])
	defer clear(temp[:])

	keyLen := len(initialKey)
	tmpCipher, _ := rc4.NewCipher(temp[:keyLen])
	nextKey := make([]byte, keyLen)
	tmpCipher.XORKeyStream(nextKey, temp[:keyLen])
	tmpCipher.Reset()
	weakenRC4Key(method, nextKey)
	nextCipher, _ := rc4.NewCipher(nextKey)
	return nextKey, nextCipher
}

// rdpNonFIPSMAC implements MS-RDPBCGR 5.3.6.1 and 5.3.6.1.1 (Salted MAC).
func rdpNonFIPSMAC(macKey, data []byte, salted bool, count uint32) [8]byte {
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(data)))
	sha := sha1.New()
	_, _ = sha.Write(macKey)
	_, _ = sha.Write(rdpPad1[:])
	_, _ = sha.Write(lenBuf[:])
	_, _ = sha.Write(data)
	if salted {
		var countBuf [4]byte
		binary.LittleEndian.PutUint32(countBuf[:], count)
		_, _ = sha.Write(countBuf[:])
	}
	var shaSum [sha1.Size]byte
	sha.Sum(shaSum[:0])

	md := md5.New()
	_, _ = md.Write(macKey)
	_, _ = md.Write(rdpPad2[:])
	_, _ = md.Write(shaSum[:])
	var full [md5.Size]byte
	md.Sum(full[:0])
	var out [8]byte
	copy(out[:], full[:8])
	return out
}
