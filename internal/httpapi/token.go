package httpapi

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/transport"
)

// LoadOrMintToken returns the bearer token persisted at path, or mints one (32 random bytes,
// base64url) and persists it. The token is stable across restarts so an open dashboard tab and a
// bookmarked `#t=` link keep working; rotating it is deleting the file and restarting.
//
// write persists a new token owner-only. nil uses the default: the directory is created 0700 and
// the file written 0600 through a temporary file and a rename. That is owner-only on POSIX; on
// Windows the mode bits mean nothing, so the daemon passes its own owner-only writer (an ACL
// granting only the user, inheriting nothing), as the socket token already has. A token another
// account could read, or wrote, may be known to it: closing the file does not take it back, so a
// new one replaces it (an open dashboard then asks for the link again).
func LoadOrMintToken(path string, write func(path string, data []byte) error) (string, error) {
	if b, err := os.ReadFile(path); err == nil {
		if t := strings.TrimSpace(string(b)); t != "" && osfile.OpenToOthers(path, osfile.ReadAccess|osfile.WriteAccess) == nil {
			return t, nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("httpapi: read token: %w", err)
	}
	t, err := NewToken()
	if err != nil {
		return "", err
	}
	if write == nil {
		write = transport.WriteOwnerOnly // a protected DACL on Windows, 0600 elsewhere
	}
	if err := write(path, []byte(t+"\n")); err != nil {
		return "", fmt.Errorf("httpapi: persist token: %w", err)
	}
	return t, nil
}

// NewToken mints a bearer token: 32 random bytes, base64url without padding (the characters the
// dashboard's `#t=` fragment accepts).
func NewToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("httpapi: mint token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}
