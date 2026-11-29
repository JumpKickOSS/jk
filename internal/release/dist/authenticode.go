package dist

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"jumpkick.build/jk/internal/release"
)

// Authenticode: the Windows executables of a release are signed where the signing identity lives
// (a Windows runner of the release workflow), between the build and the ed25519 signature. The
// build's archives are reproducible; the signed ones are not (a signature carries a timestamp), so
// the unsigned build is what build.sh compares, and SwapSigned proves that each signed file is
// the unsigned one with only a signature added.
//
//	jk-dist windows-exes -site SITE -version V -out DIR    every .exe of the Windows archives, as DIR/<os>-<arch>/<path>
//	(sign them in place on Windows)
//	jk-dist swap-signed  -site SITE -version V -from DIR   the archives rebuilt with the signed files; SHA256SUMS rewritten

// windowsArchives are the version's .zip archives, as SHA256SUMS lists them, each checked against
// its digest.
func windowsArchives(site, version string) (map[string][]byte, map[string]string, error) {
	vdir := filepath.Join(site, version)
	b, err := os.ReadFile(filepath.Join(vdir, "SHA256SUMS"))
	if err != nil {
		return nil, nil, err
	}
	sums, err := release.ParseSums(b)
	if err != nil {
		return nil, nil, err
	}
	out := map[string][]byte{}
	for name, want := range sums {
		if !strings.HasSuffix(name, ".zip") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(vdir, name))
		if err != nil {
			return nil, nil, err
		}
		h := sha256.Sum256(data)
		if got := hex.EncodeToString(h[:]); got != want {
			return nil, nil, fmt.Errorf("%s: sha256 %s, SHA256SUMS says %s", name, got, want)
		}
		out[name] = data
	}
	if len(out) == 0 {
		return nil, nil, fmt.Errorf("%s/SHA256SUMS lists no Windows archive", version)
	}
	return out, sums, nil
}

// platformDir is the directory name of an archive's platform: jk-<v>-windows-amd64.zip is
// windows-amd64.
func platformDir(version, name string) string {
	return strings.TrimSuffix(strings.TrimPrefix(name, "jk-"+version+"-"), path.Ext(name))
}

func isExe(p string) bool { return strings.EqualFold(path.Ext(p), ".exe") }

// WindowsExecutables writes every .exe entry of the version's Windows archives to
// out/<os>-<arch>/<entry path> and returns their paths, sorted.
func WindowsExecutables(site, version, out string) ([]string, error) {
	archives, _, err := windowsArchives(site, version)
	if err != nil {
		return nil, err
	}
	var written []string
	for name, data := range archives {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, f := range zr.File {
			if !isExe(f.Name) {
				continue
			}
			b, err := readZipFile(f)
			if err != nil {
				return nil, fmt.Errorf("%s: %s: %w", name, f.Name, err)
			}
			p := filepath.Join(out, platformDir(version, name), filepath.FromSlash(f.Name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(p, b, 0o755); err != nil {
				return nil, err
			}
			written = append(written, p)
		}
	}
	slices.Sort(written)
	return written, nil
}

func readZipFile(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}

// SwapSigned rebuilds each Windows archive of the version with its .exe entries replaced by the
// signed files under from/<os>-<arch>/<entry path>, every other entry, mode and time kept, and
// rewrites SHA256SUMS. Every .exe must have a signed file, and each must be the unsigned one with
// only an Authenticode signature added (SignedFrom). A version already ed25519-signed is refused:
// the swap comes before that signature. It returns the entries swapped.
func SwapSigned(site, version, from string) ([]string, error) {
	vdir := filepath.Join(site, version)
	if _, err := os.Stat(filepath.Join(vdir, "SHA256SUMS.sig")); err == nil {
		return nil, fmt.Errorf("%s is signed already: the Windows executables are swapped before SHA256SUMS is signed", vdir)
	}
	archives, sums, err := windowsArchives(site, version)
	if err != nil {
		return nil, err
	}
	var swapped []string
	for name, data := range archives {
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		var es []release.Entry
		var epoch time.Time
		for _, f := range zr.File {
			b, err := readZipFile(f)
			if err != nil {
				return nil, fmt.Errorf("%s: %s: %w", name, f.Name, err)
			}
			if epoch.IsZero() {
				epoch = f.Modified
			} else if !f.Modified.Equal(epoch) {
				return nil, fmt.Errorf("%s: %s has another time than the archive's other entries: not a jk-dist build", name, f.Name)
			}
			if isExe(f.Name) {
				p := filepath.Join(from, platformDir(version, name), filepath.FromSlash(f.Name))
				signed, err := os.ReadFile(p)
				if err != nil {
					return nil, fmt.Errorf("%s: no signed %s: %w", name, f.Name, err)
				}
				if err := SignedFrom(b, signed); err != nil {
					return nil, fmt.Errorf("%s: %s: %w", name, f.Name, err)
				}
				b = signed
				swapped = append(swapped, platformDir(version, name)+"/"+f.Name)
			}
			es = append(es, release.Entry{Path: f.Name, Data: b, Mode: int64(f.Mode().Perm())})
		}
		out, err := Archive(name, es, epoch)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(vdir, name), out, 0o644); err != nil {
			return nil, err
		}
		h := sha256.Sum256(out)
		sums[name] = hex.EncodeToString(h[:])
	}
	var names []string
	for n := range sums {
		names = append(names, n)
	}
	slices.Sort(names)
	var buf bytes.Buffer
	for _, n := range names {
		fmt.Fprintf(&buf, "%s  %s\n", sums[n], n)
	}
	if err := os.WriteFile(filepath.Join(vdir, "SHA256SUMS"), buf.Bytes(), 0o644); err != nil {
		return nil, err
	}
	slices.Sort(swapped)
	return swapped, nil
}

// peLayout is where a PE file keeps the two header fields Authenticode signing writes: the
// optional header's CheckSum and the Certificate Table entry of its data directories.
type peLayout struct{ checksum, certEntry int }

func pe(b []byte) (peLayout, error) {
	if len(b) < 0x40 || b[0] != 'M' || b[1] != 'Z' {
		return peLayout{}, errors.New("not a PE file (no MZ header)")
	}
	off := int(binary.LittleEndian.Uint32(b[0x3c:]))
	if off < 0 || off+24+2 > len(b) || !bytes.Equal(b[off:off+4], []byte("PE\x00\x00")) {
		return peLayout{}, errors.New("not a PE file (no PE signature)")
	}
	opt := off + 24
	var dirs int
	switch binary.LittleEndian.Uint16(b[opt:]) {
	case 0x10b: // PE32
		dirs = opt + 96
	case 0x20b: // PE32+
		dirs = opt + 112
	default:
		return peLayout{}, errors.New("not a PE file (unknown optional header)")
	}
	l := peLayout{checksum: opt + 64, certEntry: dirs + 4*8}
	if l.certEntry+8 > len(b) {
		return peLayout{}, errors.New("PE headers cut short")
	}
	return l, nil
}

// SignedFrom checks that signed is unsigned with an Authenticode signature added and nothing
// else changed: the same bytes except the CheckSum and the Certificate Table entry, then zero
// padding to the table, which runs to the end of the file. That is all signing writes, so the
// signed executable is the reproducible build's.
func SignedFrom(unsigned, signed []byte) error {
	l, err := pe(unsigned)
	if err != nil {
		return err
	}
	if !bytes.Equal(unsigned[l.certEntry:l.certEntry+8], make([]byte, 8)) {
		return errors.New("the unsigned build carries a certificate table already")
	}
	if ls, err := pe(signed); err != nil || ls != l {
		return errors.New("the signed file's PE headers are not the build's")
	}
	at := int(binary.LittleEndian.Uint32(signed[l.certEntry:]))
	size := int(binary.LittleEndian.Uint32(signed[l.certEntry+4:]))
	if size == 0 {
		return errors.New("the signed file carries no Authenticode signature")
	}
	if at < len(unsigned) || at+size != len(signed) {
		return fmt.Errorf("the signature table (offset %d, %d bytes) is not appended after the build's %d bytes", at, size, len(unsigned))
	}
	for i := range unsigned {
		if i >= l.checksum && i < l.checksum+4 || i >= l.certEntry && i < l.certEntry+8 {
			continue
		}
		if unsigned[i] != signed[i] {
			return fmt.Errorf("byte %d differs from the build: signing changed more than the signature", i)
		}
	}
	for _, c := range signed[len(unsigned):at] {
		if c != 0 {
			return errors.New("the padding before the signature is not zeros")
		}
	}
	return nil
}
