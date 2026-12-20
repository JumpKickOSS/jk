package dist

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/release"
)

// fakePE is a minimal PE32+ image: MZ, e_lfanew, PE signature, COFF header, an optional header
// with its data directories, then body.
func fakePE(body string) []byte {
	b := make([]byte, 0x40+24+112+16*8)
	b[0], b[1] = 'M', 'Z'
	binary.LittleEndian.PutUint32(b[0x3c:], 0x40)
	copy(b[0x40:], "PE\x00\x00")
	binary.LittleEndian.PutUint16(b[0x40+24:], 0x20b)
	return append(b, body...)
}

// authenticode signs as signtool does: zero padding to eight bytes, the certificate table
// appended, its offset and size in the Certificate Table entry, the CheckSum rewritten.
func authenticode(unsigned []byte, sig string) []byte {
	l, _ := pe(unsigned)
	s := bytes.Clone(unsigned)
	for len(s)%8 != 0 {
		s = append(s, 0)
	}
	at := len(s)
	s = append(s, sig...)
	binary.LittleEndian.PutUint32(s[l.certEntry:], uint32(at))
	binary.LittleEndian.PutUint32(s[l.certEntry+4:], uint32(len(sig)))
	binary.LittleEndian.PutUint32(s[l.checksum:], 0xdeadbeef)
	return s
}

func TestSignedFrom(t *testing.T) {
	u := fakePE("code!")
	good := authenticode(u, "WIN_CERTIFICATE")
	if err := SignedFrom(u, good); err != nil {
		t.Fatalf("a signature added: %v", err)
	}
	tampered := bytes.Clone(good)
	tampered[len(u)-1] ^= 1
	headerless := bytes.Clone(good)
	headerless[0] = 'X'
	notAtEnd := append(bytes.Clone(good), "trailing"...)
	padded := authenticode(u, "WIN_CERTIFICATE")
	l, _ := pe(u)
	at := binary.LittleEndian.Uint32(padded[l.certEntry:])
	if int(at) > len(u) {
		padded[len(u)] = 1
	}
	for _, c := range []struct {
		name     string
		u, s     []byte
		contains string
	}{
		{"unsigned", u, u, "no Authenticode signature"},
		{"a byte of the build changed", u, tampered, "differs from the build"},
		{"not a PE", u, headerless, "PE headers"},
		{"bytes after the table", u, notAtEnd, "not appended"},
		{"padding not zero", u, padded, "padding"},
		{"signed twice", good, authenticode(good, "again"), "certificate table already"},
		{"not a PE at all", []byte("hello"), []byte("hello"), "not a PE file"},
	} {
		err := SignedFrom(c.u, c.s)
		if err == nil || !strings.Contains(err.Error(), c.contains) {
			t.Errorf("%s: %v, want %q", c.name, err, c.contains)
		}
	}
}

// writeSite lays down a version with a Linux and a Windows archive and their SHA256SUMS.
func writeSite(t *testing.T, site, v string, epoch time.Time) {
	t.Helper()
	vdir := filepath.Join(site, v)
	if err := os.MkdirAll(vdir, 0o755); err != nil {
		t.Fatal(err)
	}
	arch := map[string][]release.Entry{
		release.ArchiveName(v, "linux", "amd64"): {{Path: "bin/jk", Data: []byte("elf"), Mode: 0o755}, {Path: release.EntryFile, Data: []byte(EntryText), Mode: 0o644}},
		release.ArchiveName(v, "windows", "amd64"): {
			{Path: "bin/jk.exe", Data: fakePE("jk"), Mode: 0o755},
			{Path: release.EntryFile, Data: []byte(EntryText), Mode: 0o644},

			{Path: "LICENSE", Data: []byte("apache"), Mode: 0o644},
			{Path: "packs/p/bin/tool.exe", Data: fakePE("tool"), Mode: 0o755},
		},
	}
	var sums strings.Builder
	for _, n := range []string{release.ArchiveName(v, "linux", "amd64"), release.ArchiveName(v, "windows", "amd64")} {
		data, err := Archive(n, arch[n], epoch)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(vdir, n), data, 0o644); err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(data)
		fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(h[:]), n)
	}
	if err := os.WriteFile(filepath.Join(vdir, "SHA256SUMS"), []byte(sums.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The Windows executables go out to be signed and come back; the archives are rebuilt with them,
// everything else as it was, and the rewritten SHA256SUMS verifies once signed.
func TestSwapSigned(t *testing.T) {
	site, v, epoch := t.TempDir(), "1.0.0", time.Unix(1795000000, 0)
	writeSite(t, site, v, epoch)
	linux := release.ArchiveName(v, "linux", "amd64")
	win := release.ArchiveName(v, "windows", "amd64")
	linuxBefore, _ := os.ReadFile(filepath.Join(site, v, linux))

	out := t.TempDir()
	exes, err := WindowsExecutables(site, v, out)
	if err != nil {
		t.Fatal(err)
	}
	if len(exes) != 2 {
		t.Fatalf("executables %v, want jk.exe and the pack's tool.exe", exes)
	}
	// Missing one signed file: refused, nothing written.
	for _, p := range exes {
		b, _ := os.ReadFile(p)
		if strings.HasSuffix(p, "tool.exe") {
			continue
		}
		if err := os.WriteFile(p, authenticode(b, "SIG"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := SwapSigned(site, v, out); err == nil || !strings.Contains(err.Error(), "packs/p/bin/tool.exe") {
		t.Fatalf("an unsigned executable: %v", err)
	}
	tool := filepath.Join(out, "windows-amd64", "packs", "p", "bin", "tool.exe")
	b, _ := os.ReadFile(tool)
	if err := os.WriteFile(tool, authenticode(b, "SIG"), 0o755); err != nil {
		t.Fatal(err)
	}
	swapped, err := SwapSigned(site, v, out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(swapped, " ") != "windows-amd64/bin/jk.exe windows-amd64/packs/p/bin/tool.exe" {
		t.Errorf("swapped %v", swapped)
	}
	if after, _ := os.ReadFile(filepath.Join(site, v, linux)); !bytes.Equal(after, linuxBefore) {
		t.Error("the Linux archive changed")
	}
	data, _ := os.ReadFile(filepath.Join(site, v, win))
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		got, _ := readZipFile(f)
		if strings.HasSuffix(f.Name, ".exe") && !bytes.HasSuffix(got, []byte("SIG")) {
			t.Errorf("%s is not the signed file", f.Name)
		}
		if f.Name == "LICENSE" && string(got) != "apache" {
			t.Errorf("LICENSE: %q", got)
		}
		if !f.Modified.Equal(epoch.UTC()) {
			t.Errorf("%s: time %s, want the build's", f.Name, f.Modified)
		}
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	if err := Sign(site, v, priv, false, time.Now()); err != nil {
		t.Fatal(err)
	}
	keys := release.Keys{pub}
	if _, err := Verify(t.Context(), SiteFetcher(site, nil), v, keys, [][2]string{{"windows", "amd64"}, {"linux", "amd64"}}); err != nil {
		t.Fatalf("the swapped release does not verify: %v", err)
	}
	// Once signed, a version takes no more swaps.
	if _, err := SwapSigned(site, v, out); err == nil || !strings.Contains(err.Error(), "signed already") {
		t.Errorf("a swap after signing: %v", err)
	}
}

func TestCheckPackVersion(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("pack.json", `{"pack":"p","describe":"describe.json"}`)
	files := []string{"describe.json", "pack.json"}
	for _, c := range []struct {
		describe string
		files    []string
		ok       bool
	}{
		{`{"pack":"p","version":"0.70.0"}`, files, true},
		{`{"pack":"p","version":"0.2.0"}`, files, false},
		{`{"pack":"p"}`, files, false},
		{`{"pack":"p","version":"0.2.0"}`, []string{"pack.json"}, true}, // ships no describe answer
		{`{"pack":"p","version":"0.2.0"}`, []string{"lib/a.jar"}, true}, // ships no descriptor
	} {
		write("describe.json", c.describe)
		err := CheckPackVersion(dir, c.files, "0.70.0")
		if (err == nil) != c.ok {
			t.Errorf("%s shipping %v: %v", c.describe, c.files, err)
		}
	}
}
