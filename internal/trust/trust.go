// Package trust is the allowlist of URL prefixes that may supply code jk runs (jk tool run and
// install of a URL; jk trust add|list|remove), kept in <home>/state/trusted-sources.toml: a
// `sources = [...]` array of quoted prefixes.
//
// A prefix is a URL with a scheme and a host, or a file: URL naming a local path (the one scheme
// whose authority is empty); an empty path means /. Both sides are compared canonical: scheme and
// host lower-cased, a default port dropped, the path as the server sees it (case-sensitive, still
// percent-encoded). A match stops at a path segment boundary: https://github.com/acme covers
// https://github.com/acme/… but not https://github.com/acme-evil/…, and https://github.com covers
// no other host. A URL whose path has a . or .. segment, an empty segment, or a percent-encoded
// slash or dot is never trusted (what the origin resolves it to is not what the prefix names), nor
// one with credentials in its authority (https://github.com@evil.example/ reads as GitHub and is
// not).
package trust

import (
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/internal/secrets"
)

// FileName is the allowlist's file under the state directory.
const FileName = "trusted-sources.toml"

// Sources is a loaded allowlist.
type Sources struct{ list }

var quoted = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`) })

// Load reads the allowlist in stateDir (empty when there is none).
func Load(stateDir string) (*Sources, error) {
	s := &Sources{list{file: filepath.Join(stateDir, FileName), key: "sources",
		head: "# URL prefixes allowed to supply runnable code for `jk tool run|install`.\n" +
			"# Managed by `jk trust add|remove`; hand edits are fine.\n"}}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// Trusted reports whether rawURL falls under a trusted prefix.
func (s *Sources) Trusted(rawURL string) bool {
	c, err := Canonical(rawURL)
	if err != nil {
		return false
	}
	for _, p := range s.entries {
		if cp, err := Canonical(p); err == nil && covers(cp, c) {
			return true
		}
	}
	return false
}

// Add stores prefix in its canonical form; false when it was there already.
func (s *Sources) Add(prefix string) (bool, error) {
	p, err := Canonical(prefix)
	if err != nil {
		return false, err
	}
	return s.edit(func(entries []string) ([]string, bool) {
		for _, e := range entries {
			if c, err := Canonical(e); err == nil && c == p {
				return entries, false
			}
		}
		return append(entries, p), true
	})
}

// Remove drops prefix (as written, or any entry of the same canonical form); false when absent.
func (s *Sources) Remove(prefix string) (bool, error) {
	raw := strings.TrimSpace(prefix)
	p, perr := Canonical(prefix)
	return s.edit(func(entries []string) ([]string, bool) {
		n := len(entries)
		entries = slices.DeleteFunc(entries, func(e string) bool {
			if strings.TrimSpace(e) == raw {
				return true
			}
			c, err := Canonical(e)
			return perr == nil && err == nil && c == p
		})
		return entries, len(entries) < n
	})
}

var encodedSlashOrDot = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`%2[EeFf]`) })

// Canonical is the form a prefix is stored and compared in (the package comment), or an error
// saying why the value is no usable prefix.
func Canonical(prefix string) (string, error) {
	u := strings.TrimSpace(prefix)
	said := secrets.URLForMessage(u)
	p, err := url.Parse(u)
	if err != nil || p.Opaque != "" {
		return "", fmt.Errorf("not a URL: %s", said)
	}
	if p.Scheme == "" {
		return "", fmt.Errorf("not a URL with a scheme and a host: %s", said)
	}
	scheme := strings.ToLower(p.Scheme)
	authority := ""
	if scheme == "file" {
		if p.Host != "" || p.User != nil {
			return "", fmt.Errorf("a file: URL with a host names no local path: %s", said)
		}
	} else {
		host := strings.ToLower(p.Hostname())
		if host == "" {
			return "", fmt.Errorf("not a URL with a scheme and a host: %s", said)
		}
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		authority = host
		if port := p.Port(); port != "" && port != defaultPort(scheme) {
			authority += ":" + port
		}
	}
	if p.User != nil {
		return "", fmt.Errorf("a URL with credentials in it is not a source: %s", said)
	}
	path := p.EscapedPath()
	if path == "" {
		path = "/"
	}
	if encodedSlashOrDot().MatchString(path) {
		return "", fmt.Errorf("the path percent-encodes a slash or a dot: %s", said)
	}
	for _, seg := range strings.Split(path[1:], "/") {
		if seg == "." || seg == ".." {
			return "", fmt.Errorf("the path has a . or .. segment: %s", said)
		}
	}
	if strings.Contains(path, "//") {
		return "", fmt.Errorf("the path has an empty segment: %s", said)
	}
	return scheme + "://" + authority + path, nil
}

func defaultPort(scheme string) string {
	switch scheme {
	case "http":
		return "80"
	case "https":
		return "443"
	}
	return ""
}

// covers: a prefix ending in / covers everything below it; any other covers itself and the
// segments below it, never a sibling that merely starts with the same characters.
func covers(prefix, u string) bool {
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(u, prefix)
	}
	return u == prefix || strings.HasPrefix(u, prefix+"/")
}

// Suggested is the prefix to suggest for rawURL: scheme, host and the first path segment
// (https://github.com/acme/widgets/blob/… → https://github.com/acme/); for a file: URL the
// directory holding the target.
func Suggested(rawURL string) string {
	p, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || p.Scheme == "" {
		return rawURL
	}
	if strings.EqualFold(p.Scheme, "file") {
		t := strings.TrimSuffix(p.Path, "/")
		i := strings.LastIndexByte(t, '/')
		if i < 0 {
			return "file:///"
		}
		return "file://" + t[:i+1]
	}
	first := ""
	if segs := strings.Split(p.Path, "/"); len(segs) > 1 {
		first = segs[1]
	}
	out := strings.ToLower(p.Scheme) + "://" + strings.ToLower(p.Host) + "/"
	if first != "" {
		out += first + "/"
	}
	return out
}

// IsURL reports whether a tool spec is a URL jk would have to trust (a scheme and "//").
func IsURL(spec string) bool {
	i := strings.Index(spec, "://")
	if i <= 0 {
		return false
	}
	for _, r := range spec[:i] {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

// readPrivate is a trust list's bytes, nil when there is none: refused when it is not a regular
// file (a link), or another account could have written it (private). The checks read the open
// file's own metadata, and the bytes are read from that same open file, so what was checked is
// what is returned, whatever is renamed over the path meanwhile.
func readPrivate(file string) ([]byte, error) {
	fi, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file; jk trusts nothing from it", file)
	}
	f, err := osfile.Open(file) // shares delete: a reader never blocks an edit
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	at, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(fi, at) {
		return nil, fmt.Errorf("%s was replaced while jk read it; jk trusts nothing from it", file)
	}
	if err := private(f, file); err != nil {
		return nil, err
	}
	return io.ReadAll(f)
}
