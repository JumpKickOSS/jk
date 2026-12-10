package transport

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

// AuthTimeout bounds each side's wait for the other's handshake line.
const AuthTimeout = 10 * time.Second

const (
	labelDaemon = "jk-daemon"
	labelClient = "jk-client"
	maxNonce    = 128
	maxAuthLine = 4 << 10
)

// errNotDaemon: the peer on the endpoint did not prove it holds the token (a stale endpoint whose
// port another process took, or a daemon with a different token).
var errNotDaemon = errors.New("the process on the daemon's endpoint did not prove it is the daemon")

// ErrAuth is returned by a daemon-side handshake the client failed.
var ErrAuth = errors.New("transport: client failed authentication")

type authLine struct {
	Type    string `json:"type"`
	Nonce   string `json:"nonce,omitempty"`
	Proof   string `json:"proof,omitempty"`
	Message string `json:"message,omitempty"`
}

// NewToken returns a fresh secret: 24 random bytes, URL-safe base64.
func NewToken() string { return randomB64(24) }

func randomB64(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func mac(token, label, clientNonce, daemonNonce string) string {
	h := hmac.New(sha256.New, []byte(token))
	io.WriteString(h, label+"\n"+clientNonce+"\n"+daemonNonce)
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func proofMatches(presented, expected string) bool {
	return hmac.Equal([]byte(presented), []byte(expected))
}

// clientHandshake runs the client side on a fresh connection. It returns errNotDaemon when the
// peer answered but failed to prove itself.
func clientHandshake(c net.Conn, token string, timeout time.Duration) error {
	_ = c.SetDeadline(time.Now().Add(timeout))
	defer c.SetDeadline(time.Time{})
	cn := randomB64(32)
	if err := writeAuth(c, authLine{Type: "auth", Nonce: cn}); err != nil {
		if isReset(err) {
			return fmt.Errorf("%w: closed during the handshake: %w", errNotDaemon, err)
		}
		return err
	}
	ack, err := readAuth(c)
	if err != nil {
		// A daemon closing its listener drops what it accepted and had not served: a close the
		// client reads as the end of the stream, or (Windows, always) as a reset.
		if errors.Is(err, io.EOF) || isReset(err) {
			return fmt.Errorf("%w: closed during the handshake: %w", errNotDaemon, err)
		}
		return err
	}
	switch {
	case ack.Type == "auth-error":
		return fmt.Errorf("transport: the daemon refused the handshake: %s", ack.Message)
	case ack.Type != "auth-ack" || ack.Nonce == "" || ack.Proof == "" ||
		!proofMatches(ack.Proof, mac(token, labelDaemon, cn, ack.Nonce)):
		return errNotDaemon
	}
	return writeAuth(c, authLine{Type: "auth-proof", Proof: mac(token, labelClient, cn, ack.Nonce)})
}

// serverHandshake runs the daemon side; ErrAuth when the client did not prove it holds the token.
func serverHandshake(c net.Conn, token string, timeout time.Duration) error {
	_ = c.SetDeadline(time.Now().Add(timeout))
	defer c.SetDeadline(time.Time{})
	hello, err := readAuth(c)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrAuth, err)
	}
	if hello.Type != "auth" || hello.Nonce == "" || len(hello.Nonce) > maxNonce {
		_ = writeAuth(c, authLine{Type: "auth-error", Message: "expected auth"})
		return ErrAuth
	}
	dn := randomB64(32)
	if err := writeAuth(c, authLine{Type: "auth-ack", Nonce: dn, Proof: mac(token, labelDaemon, hello.Nonce, dn)}); err != nil {
		return err
	}
	proof, err := readAuth(c)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrAuth, err)
	}
	if proof.Type != "auth-proof" || !proofMatches(proof.Proof, mac(token, labelClient, hello.Nonce, dn)) {
		_ = writeAuth(c, authLine{Type: "auth-error", Message: "bad proof"})
		return ErrAuth
	}
	return nil
}

func writeAuth(w io.Writer, l authLine) error {
	b, err := json.Marshal(l)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// readAuth reads one line a byte at a time, so nothing after it (the first JSON-RPC message) is
// consumed from the connection.
func readAuth(r io.Reader) (authLine, error) {
	var buf []byte
	var one [1]byte
	for {
		n, err := r.Read(one[:])
		if n == 1 {
			if one[0] == '\n' {
				break
			}
			buf = append(buf, one[0])
			if len(buf) > maxAuthLine {
				return authLine{}, errors.New("handshake line too long")
			}
			continue
		}
		if err != nil {
			return authLine{}, err
		}
	}
	var l authLine
	if err := json.Unmarshal(buf, &l); err != nil {
		return authLine{}, fmt.Errorf("handshake line: %w", err)
	}
	return l, nil
}
