package release

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
)

// Release signatures are SSH signatures (PROTOCOL.sshsig) by an ed25519 key: the same key the
// installers build in, checked by ssh-keygen before any jk binary exists and by crypto/ed25519
// once one does. The namespace is part of the signed bytes, so a signature made for somewhere
// else does not verify here. The hash is named in those bytes too; signing uses sha512, which is
// what ssh-keygen -Y sign writes, and verification also accepts sha256.
const (
	sigMagic     = "SSHSIG"
	sigVersion   = 1
	sigNamespace = "jk-release"
	sigHash      = "sha512"
	sshEd25519   = "ssh-ed25519"
)

var errNotSSH = errors.New("the signature is not an SSH signature")

// Sign is the SSH signature a release publishes beside data.
func Sign(priv ed25519.PrivateKey, data []byte) []byte {
	return signSSH(priv, sigNamespace, data)
}

func signSSH(priv ed25519.PrivateKey, namespace string, data []byte) []byte {
	pub := priv.Public().(ed25519.PublicKey)
	raw := ed25519.Sign(priv, preamble(namespace, nil, sigHash, hashMessage(sigHash, data)))
	return armor(marshalSig(pub, namespace, nil, sigHash, raw))
}

// Verify checks an SSH signature over data against any trusted key.
func (k Keys) Verify(data, sig []byte) error {
	if len(k) == 0 {
		return errors.New("no release key is trusted: set JK_RELEASE_KEYS or [release] trusted-keys")
	}
	pub, pre, raw, err := openSig(sig, data)
	if err != nil {
		return err
	}
	for _, trusted := range k {
		if bytes.Equal(trusted, pub) && ed25519.Verify(trusted, pre, raw) {
			return nil
		}
	}
	return errors.New("the signature matches no trusted release key")
}

// openSig parses sig and rebuilds the bytes it signs. A well-formed signature for another
// namespace is refused with the same error as a bad key: it is not a release signature.
func openSig(sig, data []byte) (ed25519.PublicKey, []byte, []byte, error) {
	blob, err := unarmor(sig)
	if err != nil {
		return nil, nil, nil, err
	}
	pub, namespace, reserved, hashAlg, raw, err := splitBlob(blob)
	if err != nil {
		return nil, nil, nil, err
	}
	if namespace != sigNamespace {
		return nil, nil, nil, errors.New("the signature matches no trusted release key")
	}
	hashed := hashMessage(hashAlg, data)
	if hashed == nil {
		return nil, nil, nil, errNotSSH
	}
	return pub, preamble(namespace, reserved, hashAlg, hashed), raw, nil
}

func splitBlob(blob []byte) (pub ed25519.PublicKey, namespace string, reserved []byte, hashAlg string, raw []byte, err error) {
	if len(blob) < len(sigMagic)+4 || string(blob[:len(sigMagic)]) != sigMagic {
		return nil, "", nil, "", nil, errNotSSH
	}
	if binary.BigEndian.Uint32(blob[len(sigMagic):len(sigMagic)+4]) != sigVersion {
		return nil, "", nil, "", nil, errNotSSH
	}
	rest := blob[len(sigMagic)+4:]
	pk, rest, err := readBytes(rest)
	if err != nil {
		return nil, "", nil, "", nil, err
	}
	pub, err = parseEd25519Key(pk)
	if err != nil {
		return nil, "", nil, "", nil, err
	}
	namespace, rest, err = readString(rest)
	if err != nil || namespace == "" {
		return nil, "", nil, "", nil, errNotSSH
	}
	reserved, rest, err = readBytes(rest)
	if err != nil {
		return nil, "", nil, "", nil, err
	}
	hashAlg, rest, err = readString(rest)
	if err != nil {
		return nil, "", nil, "", nil, err
	}
	sigBlob, rest, err := readBytes(rest)
	if err != nil || len(rest) != 0 {
		return nil, "", nil, "", nil, errNotSSH
	}
	raw, err = parseEd25519Sig(sigBlob)
	if err != nil {
		return nil, "", nil, "", nil, err
	}
	return pub, namespace, reserved, hashAlg, raw, nil
}

func marshalSig(pub ed25519.PublicKey, namespace string, reserved []byte, hashAlg string, raw []byte) []byte {
	var b bytes.Buffer
	b.WriteString(sigMagic)
	var v [4]byte
	binary.BigEndian.PutUint32(v[:], sigVersion)
	b.Write(v[:])
	writeBytes(&b, ed25519Wire(pub))
	writeBytes(&b, []byte(namespace))
	writeBytes(&b, reserved)
	writeBytes(&b, []byte(hashAlg))
	writeBytes(&b, ed25519SigWire(raw))
	return b.Bytes()
}

func preamble(namespace string, reserved []byte, hashAlg string, hashed []byte) []byte {
	var b bytes.Buffer
	b.WriteString(sigMagic)
	writeBytes(&b, []byte(namespace))
	writeBytes(&b, reserved)
	writeBytes(&b, []byte(hashAlg))
	writeBytes(&b, hashed)
	return b.Bytes()
}

func hashMessage(alg string, data []byte) []byte {
	switch alg {
	case "sha512":
		s := sha512.Sum512(data)
		return s[:]
	case "sha256":
		s := sha256.Sum256(data)
		return s[:]
	default:
		return nil
	}
}

func ed25519Wire(pub ed25519.PublicKey) []byte {
	var b bytes.Buffer
	writeBytes(&b, []byte(sshEd25519))
	writeBytes(&b, pub)
	return b.Bytes()
}

func ed25519SigWire(raw []byte) []byte {
	var b bytes.Buffer
	writeBytes(&b, []byte(sshEd25519))
	writeBytes(&b, raw)
	return b.Bytes()
}

func parseEd25519Key(blob []byte) (ed25519.PublicKey, error) {
	typ, rest, err := readString(blob)
	if err != nil || typ != sshEd25519 {
		return nil, errNotSSH
	}
	key, rest, err := readBytes(rest)
	if err != nil || len(rest) != 0 || len(key) != ed25519.PublicKeySize {
		return nil, errNotSSH
	}
	return key, nil
}

func parseEd25519Sig(blob []byte) ([]byte, error) {
	typ, rest, err := readString(blob)
	if err != nil || typ != sshEd25519 {
		return nil, errNotSSH
	}
	raw, rest, err := readBytes(rest)
	if err != nil || len(rest) != 0 || len(raw) != ed25519.SignatureSize {
		return nil, errNotSSH
	}
	return raw, nil
}

// openSSHPublic is the one-line public key ssh-keygen -Y verify's allowed_signers file takes.
func openSSHPublic(pub ed25519.PublicKey) string {
	return sshEd25519 + " " + base64.StdEncoding.EncodeToString(ed25519Wire(pub))
}

func armor(blob []byte) []byte {
	b64 := base64.StdEncoding.EncodeToString(blob)
	var b strings.Builder
	b.WriteString("-----BEGIN SSH SIGNATURE-----\n")
	for len(b64) > 0 {
		n := 70
		if n > len(b64) {
			n = len(b64)
		}
		b.WriteString(b64[:n])
		b.WriteByte('\n')
		b64 = b64[n:]
	}
	b.WriteString("-----END SSH SIGNATURE-----\n")
	return []byte(b.String())
}

func unarmor(sig []byte) ([]byte, error) {
	const begin = "-----BEGIN SSH SIGNATURE-----"
	const end = "-----END SSH SIGNATURE-----"
	s := string(sig)
	nl := "\n"
	if strings.HasPrefix(s, begin+"\r\n") {
		nl = "\r\n"
	} else if !strings.HasPrefix(s, begin+"\n") {
		return nil, errNotSSH
	}
	rest := strings.TrimRight(s[len(begin)+len(nl):], "\r\n")
	if !strings.HasSuffix(rest, end) {
		return nil, errNotSSH
	}
	body := strings.TrimRight(rest[:len(rest)-len(end)], "\r\n")
	if body == "" || strings.Contains(body, "-----") {
		return nil, errNotSSH
	}
	compact := strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', ' ', '\t':
			return -1
		default:
			return r
		}
	}, body)
	raw, err := base64.StdEncoding.DecodeString(compact)
	if err != nil || len(raw) == 0 {
		return nil, errNotSSH
	}
	return raw, nil
}

func writeBytes(b *bytes.Buffer, s []byte) {
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(s)))
	b.Write(l[:])
	b.Write(s)
}

func readBytes(b []byte) ([]byte, []byte, error) {
	if len(b) < 4 {
		return nil, nil, errNotSSH
	}
	n := binary.BigEndian.Uint32(b[:4])
	if uint64(n) > uint64(len(b)-4) {
		return nil, nil, errNotSSH
	}
	return b[4 : 4+n], b[4+n:], nil
}

func readString(b []byte) (string, []byte, error) {
	s, rest, err := readBytes(b)
	return string(s), rest, err
}
