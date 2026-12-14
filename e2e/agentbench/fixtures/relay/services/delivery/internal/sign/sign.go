// Package sign signs payloads, so a subscriber knows a delivery came from us:
//
//	Relay-Signature: t=<unix seconds>,v1=<hex HMAC-SHA256 of "<t>.<body>">
package sign

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
)

// DefaultTolerance is how far a signature's time may be from now, in seconds.
const DefaultTolerance = 300

func mac(secret string, t int64, body []byte) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(strconv.FormatInt(t, 10) + "."))
	m.Write(body)
	return m.Sum(nil)
}

// Header is the signature header for body at time t.
func Header(secret string, body []byte, t int64) string {
	return "t=" + strconv.FormatInt(t, 10) + ",v1=" + hex.EncodeToString(mac(secret, t, body))
}

// Parse reads a header's time and signature.
func Parse(header string) (t int64, v1 []byte, ok bool) {
	for _, kv := range strings.Split(header, ",") {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "t":
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return 0, nil, false
			}
			t = n
		case "v1":
			b, err := hex.DecodeString(v)
			if err != nil {
				return 0, nil, false
			}
			v1 = b
		}
	}
	return t, v1, t != 0 && v1 != nil
}

// Verify reports whether header signs body with secret, at most tolerance seconds from now.
func Verify(secret string, body []byte, header string, now, tolerance int64) bool {
	t, v1, ok := Parse(header)
	if !ok {
		return false
	}
	if d := now - t; d > tolerance || d < -tolerance {
		return false
	}
	return hmac.Equal(v1, mac(secret, t, body))
}
