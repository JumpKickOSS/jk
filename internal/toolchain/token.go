package toolchain

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"

	"jumpkick.build/jk/protocol"
)

// TokenPrefix starts every toolchain token: toolchain:<kind>:<identity>.
const TokenPrefix = "toolchain:"

var kindRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z][a-z0-9-]*$`) })

// ValidKind reports whether k is a kind name (lower-case letters, digits and '-', a letter first).
func ValidKind(k string) bool { return kindRE().MatchString(k) }

// ValidIdentity says why id cannot be a toolchain identity, or nil. An identity is one path
// segment of the store as well as the tail of a token, so it is printable, has no white space,
// no separators ('/', '\\', ':'), is not "." or "..", and does not start with '.' (the store's
// own entries do).
func ValidIdentity(id string) error {
	switch {
	case id == "":
		return errors.New("toolchain: empty identity")
	case id == "." || id == ".." || strings.HasPrefix(id, "."):
		return fmt.Errorf("toolchain: identity %q starts with '.'", id)
	case len(id) > 128:
		return fmt.Errorf("toolchain: identity %q is longer than 128 bytes", id)
	}
	for _, c := range id {
		if c <= ' ' || c == 0x7f || strings.ContainsRune(`/\:*?"<>|`, c) {
			return fmt.Errorf("toolchain: identity %q contains %q", id, c)
		}
	}
	// Windows reserves device names whatever the extension.
	base := strings.ToUpper(strings.SplitN(id, ".", 2)[0])
	switch base {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return fmt.Errorf("toolchain: identity %q is a reserved device name", id)
	}
	return nil
}

// Token is toolchain:<kind>:<identity>.
func Token(kind, identity string) string { return TokenPrefix + kind + ":" + identity }

// ParseToken splits a token into its kind and identity.
func ParseToken(tok string) (kind, identity string, err error) {
	rest, ok := strings.CutPrefix(tok, TokenPrefix)
	if !ok {
		return "", "", fmt.Errorf("toolchain: %q is not a toolchain token", tok)
	}
	kind, identity, ok = strings.Cut(rest, ":")
	if !ok || !ValidKind(kind) {
		return "", "", fmt.Errorf("toolchain: %q has no valid kind", tok)
	}
	if err := ValidIdentity(identity); err != nil {
		return "", "", err
	}
	return kind, identity, nil
}

// Platform is an os/arch[/libc] in Go's spellings. It is the protocol's type.
type Platform = protocol.Platform

// PlatformKey is the platform as one string, os-arch[-variant][-libc] ("linux-amd64-musl"): the key
// of per-platform digests in a pin.
func PlatformKey(p Platform) string {
	k := p.OS + "-" + p.Arch
	if p.Variant != "" {
		k += "-" + p.Variant
	}
	if p.Libc != "" {
		k += "-" + p.Libc
	}
	return k
}

// PlatformMatches reports whether a build for want runs on have: os and arch equal, and variant
// and libc equal where want names them.
func PlatformMatches(want, have Platform) bool {
	if want.OS != have.OS || want.Arch != have.Arch {
		return false
	}
	if want.Variant != "" && want.Variant != have.Variant {
		return false
	}
	if want.Libc != "" && have.Libc != "" && want.Libc != have.Libc {
		return false
	}
	return true
}

// HostPlatform is the platform this process runs on. On Linux libc is "musl" when the musl
// loader is present and "gnu" otherwise.
func HostPlatform() Platform {
	p := Platform{OS: runtime.GOOS, Arch: runtime.GOARCH}
	if p.OS == "linux" {
		p.Libc = linuxLibc("/lib")
	}
	return p
}

func linuxLibc(libDir string) string {
	entries, err := os.ReadDir(libDir)
	if err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "ld-musl-") {
				return "musl"
			}
		}
	}
	return "gnu"
}
