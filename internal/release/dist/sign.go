package dist

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/release"
)

// ParsePrivateKey reads a release signing key: base64 of the 32-byte ed25519 seed or of the
// 64-byte private key (seed then public key), surrounding space ignored.
func ParsePrivateKey(s string) (ed25519.PrivateKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, errors.New("the signing key is not base64")
	}
	switch len(b) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(b), nil
	case ed25519.PrivateKeySize:
		k := ed25519.PrivateKey(b)
		if !k.Public().(ed25519.PublicKey).Equal(ed25519.NewKeyFromSeed(b[:32]).Public()) {
			return nil, errors.New("the signing key's public half does not match its seed")
		}
		return k, nil
	}
	return nil, fmt.Errorf("the signing key is %d bytes; want a 32-byte seed or a 64-byte key", len(b))
}

// PublicKey is the base64 public key clients trust for priv.
func PublicKey(priv ed25519.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
}

// Sign signs version's SHA256SUMS in site (SHA256SUMS.sig) and, when latest is set, writes
// latest/LATEST naming version, issued now, and its signature. A version whose SHA256SUMS
// already has a signature that verifies under priv is left as it is (signing is idempotent).
func Sign(site, version string, priv ed25519.PrivateKey, latest bool, now time.Time) error {
	vdir := filepath.Join(site, version)
	sums, err := os.ReadFile(filepath.Join(vdir, "SHA256SUMS"))
	if err != nil {
		return err
	}
	if _, err := release.ParseSums(sums); err != nil {
		return err
	}
	keys := release.Keys{priv.Public().(ed25519.PublicKey)}
	if old, err := os.ReadFile(filepath.Join(vdir, "SHA256SUMS.sig")); err != nil || keys.Verify(sums, old) != nil {
		if err := os.WriteFile(filepath.Join(vdir, "SHA256SUMS.sig"), release.Sign(priv, sums), 0o644); err != nil {
			return err
		}
	}
	if !latest {
		return nil
	}
	ldir := filepath.Join(site, "latest")
	if err := os.MkdirAll(ldir, 0o755); err != nil {
		return err
	}
	l := []byte(fmt.Sprintf("version %s\nissued %d\n", version, now.Unix()))
	if _, err := release.ParseLatest(l); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(ldir, "LATEST"), l, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(ldir, "LATEST.sig"), release.Sign(priv, l), 0o644)
}

// Fetcher reads one file of a release site by its path under the base.
type Fetcher func(ctx context.Context, rel string) ([]byte, error)

// SiteFetcher reads base, an http(s) URL or a directory.
func SiteFetcher(base string, client *http.Client) Fetcher {
	base = strings.TrimRight(base, "/")
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return func(_ context.Context, rel string) ([]byte, error) {
			return os.ReadFile(filepath.Join(base, filepath.FromSlash(rel)))
		}
	}
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	}
	return func(ctx context.Context, rel string) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+rel, nil)
		if err != nil {
			return nil, err
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("%s: %s: %w", rel, resp.Status, fs.ErrNotExist)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("%s: %s", rel, resp.Status)
		}
		return io.ReadAll(io.LimitReader(resp.Body, 2<<30))
	}
}

// Checked is what Verify found good.
type Checked struct {
	Version  string
	Latest   bool // the version was LATEST's
	Archives []string
	// Index is the site's release index, checked beside LATEST (nil: none served).
	Index *release.Index
}

// Verify checks a published release the way every client does, and more: LATEST's signature
// (when version is ""), SHA256SUMS's signature, every archive it lists against its digest, and
// that every platform of platforms has an archive. Any failure is an error naming it.
func Verify(ctx context.Context, get Fetcher, version string, keys release.Keys, platforms [][2]string) (Checked, error) {
	var c Checked
	if len(keys) == 0 {
		return c, errors.New("no release key to verify against")
	}
	if version == "" {
		l, ix, err := VerifyPointers(ctx, get, keys)
		if err != nil {
			return c, err
		}
		version, c.Latest, c.Index = l.Version, true, ix
	}
	c.Version = version
	sums, err := get(ctx, version+"/SHA256SUMS")
	if err != nil {
		return c, err
	}
	sig, err := get(ctx, version+"/SHA256SUMS.sig")
	if err != nil {
		return c, err
	}
	if err := keys.Verify(sums, sig); err != nil {
		return c, fmt.Errorf("%s/SHA256SUMS: %w", version, err)
	}
	table, err := release.ParseSums(sums)
	if err != nil {
		return c, err
	}
	for _, p := range platforms {
		if _, ok := table[release.ArchiveName(version, p[0], p[1])]; !ok {
			return c, fmt.Errorf("%s/SHA256SUMS has no archive for %s/%s", version, p[0], p[1])
		}
	}
	var names []string
	for n := range table {
		names = append(names, n)
	}
	slices.Sort(names)
	for _, n := range names {
		b, err := get(ctx, version+"/"+n)
		if err != nil {
			return c, err
		}
		h := sha256.Sum256(b)
		if got := hex.EncodeToString(h[:]); got != table[n] {
			return c, fmt.Errorf("%s/%s: sha256 %s, SHA256SUMS says %s", version, n, got, table[n])
		}
		c.Archives = append(c.Archives, n)
		if !platformArchive(version, n) {
			continue
		}
		if err := checkPlatformArchive(n, b, table); err != nil {
			return c, fmt.Errorf("%s/%s: %w", version, n, err)
		}
	}
	return c, nil
}

// VerifyPointers checks what moves on a site: LATEST's signature and issue time, and the release
// index's when the site serves one (nil when it does not), which must name LATEST's version by a
// release line (a jk refuses an index that does not name its own release, and the installers
// install LATEST's) and must not withdraw it.
func VerifyPointers(ctx context.Context, get Fetcher, keys release.Keys) (release.Latest, *release.Index, error) {
	var pl release.Latest
	if len(keys) == 0 {
		return pl, nil, errors.New("no release key to verify against")
	}
	l, err := get(ctx, "latest/LATEST")
	if err != nil {
		return pl, nil, err
	}
	sig, err := get(ctx, "latest/LATEST.sig")
	if err != nil {
		return pl, nil, err
	}
	if err := keys.Verify(l, sig); err != nil {
		return pl, nil, fmt.Errorf("latest/LATEST: %w", err)
	}
	if pl, err = release.ParseLatest(l); err != nil {
		return pl, nil, err
	}
	if pl.Issued.After(time.Now().Add(time.Hour)) {
		return pl, nil, fmt.Errorf("latest/LATEST is issued in the future (%s)", pl.Issued.UTC().Format(time.RFC3339))
	}
	ix, _, err := ReadIndex(ctx, get, keys)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return pl, nil, nil
	case err != nil:
		return pl, nil, err
	case ix.Issued.After(time.Now().Add(time.Hour)):
		return pl, nil, fmt.Errorf("%s is issued in the future (%s)", release.IndexFile, ix.Issued.UTC().Format(time.RFC3339))
	}
	if s, w := ix.Successor(pl.Version); w {
		return pl, nil, fmt.Errorf("latest/LATEST names %s, which %s withdraws (for %s)", pl.Version, release.IndexFile, s)
	}
	if !slices.ContainsFunc(ix.Releases, func(r release.Release) bool { return r.Version == pl.Version }) {
		return pl, nil, fmt.Errorf("latest/LATEST names %s, for which %s has no release line: the jk it installs would refuse that index", pl.Version, release.IndexFile)
	}
	return pl, ix, nil
}

// platformArchive says name is one of version's platform archives (release.ArchiveName's form),
// not another file SHA256SUMS lists: a pack's archive, the plugin SDK's jk-repo-<version>.sha256.
func platformArchive(version, name string) bool {
	return strings.HasPrefix(name, "jk-"+version+"-") && (strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".zip"))
}

// checkPlatformArchive fails unless a platform archive carries ENTRY at its root (release.EntryFile:
// without it a package manager's jk never installs into a home, nor updates) and the packs'
// payload.json files in it each name an archive SHA256SUMS lists, with the digest it lists: a stub
// that pins another payload than the one published would refuse it on every first use.
func checkPlatformArchive(name string, data []byte, table map[string]string) error {
	entry := false
	var pins [][]byte
	isPin := func(p string) bool {
		parts := strings.Split(p, "/")
		return len(parts) == 3 && parts[0] == "packs" && parts[2] == release.PayloadFile
	}
	switch {
	case strings.HasSuffix(name, ".zip"):
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return err
		}
		for _, f := range zr.File {
			if path.Clean(f.Name) == release.EntryFile {
				entry = true
			}
			if !isPin(f.Name) {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return err
			}
			b, err := io.ReadAll(io.LimitReader(rc, 1<<16))
			rc.Close()
			if err != nil {
				return err
			}
			pins = append(pins, b)
		}
	case strings.HasSuffix(name, ".tar.gz"):
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return err
		}
		tr := tar.NewReader(gz)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			if path.Clean(h.Name) == release.EntryFile && h.Typeflag == tar.TypeReg {
				entry = true
			}
			if isPin(h.Name) {
				b, err := io.ReadAll(io.LimitReader(tr, 1<<16))
				if err != nil {
					return err
				}
				pins = append(pins, b)
			}
		}
	}
	if !entry {
		return fmt.Errorf("it has no %s at its root: a package manager's jk would never install into a home", release.EntryFile)
	}
	for _, b := range pins {
		var p release.PackPayload
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		if got, ok := table[p.Archive]; !ok || got != p.SHA256 {
			return fmt.Errorf("its %s pack pins %s at sha256 %s, SHA256SUMS lists %q", p.Pack, p.Archive, p.SHA256, got)
		}
	}
	return nil
}
