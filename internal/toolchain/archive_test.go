package toolchain

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ulikunitz/xz"
)

func extractBytes(t *testing.T, format string, data []byte, strip int, decoders map[string]Decoder) (string, error) {
	t.Helper()
	d := t.TempDir()
	arc := filepath.Join(d, "a")
	if err := os.WriteFile(arc, data, 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(d, "out")
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	return dest, extract(context.Background(), arc, dest, extractOptions{format: format, strip: strip, fileName: "tool", decoders: decoders})
}

func TestExtractGood(t *testing.T) {
	entries := []ent{
		dir("pkg-1.0/"),
		dir("pkg-1.0/bin/"),
		exe("pkg-1.0/bin/tool", "#!tool"),
		withMode(file("pkg-1.0/bin/suid", "s"), 0o4777),
		file("pkg-1.0/lib/a.txt", "A"),
		symlink("pkg-1.0/lib/b.txt", "a.txt"),
		symlink("pkg-1.0/jre/lib", "../lib"),
		hardlink("pkg-1.0/lib/c.txt", "pkg-1.0/lib/a.txt"),
		file("pkg-1.0/._junk", "appledouble"),
	}
	for _, format := range []string{ArchiveTarGz, ArchiveTar, ArchiveZip} {
		t.Run(format, func(t *testing.T) {
			var data []byte
			es := entries
			switch format {
			case ArchiveTarGz:
				data = tarGz(t, es...)
			case ArchiveTar:
				data = tarOf(t, es...)
			case ArchiveZip:
				es = nil
				for _, e := range entries {
					if e.typ != 'l' && e.typ != '1' { // zip has no hard links
						es = append(es, e)
					}
				}
				data = zipOf(t, es...)
			}
			dest, err := extractBytes(t, format, data, 1, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := readAll(t, filepath.Join(dest, "bin", "tool")); got != "#!tool" {
				t.Errorf("tool = %q", got)
			}
			if _, err := os.Stat(filepath.Join(dest, "._junk")); err == nil {
				t.Error("AppleDouble sidecar unpacked")
			}
			if runtime.GOOS != "windows" {
				if got := readAll(t, filepath.Join(dest, "lib", "b.txt")); got != "A" {
					t.Errorf("symlink reads %q", got)
				}
				if got := readAll(t, filepath.Join(dest, "jre", "lib", "a.txt")); got != "A" {
					t.Errorf("dir symlink reads %q", got)
				}
				fi, _ := os.Stat(filepath.Join(dest, "bin", "tool"))
				if fi.Mode().Perm()&0o111 == 0 {
					t.Errorf("tool mode %v lost exec", fi.Mode())
				}
				fi, _ = os.Stat(filepath.Join(dest, "bin", "suid"))
				if fi.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || fi.Mode().Perm()&0o022 != 0 {
					t.Errorf("suid mode %v kept set-id or group/other write", fi.Mode())
				}
			}
			if format != ArchiveZip {
				if got := readAll(t, filepath.Join(dest, "lib", "c.txt")); got != "A" {
					t.Errorf("hard link reads %q", got)
				}
			}
		})
	}
}

func TestExtractNone(t *testing.T) {
	dest, err := extractBytes(t, ArchiveNone, []byte("binary"), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, filepath.Join(dest, "tool")); got != "binary" {
		t.Fatal(got)
	}
}

func TestExtractRefusesMalicious(t *testing.T) {
	outside := func(t *testing.T, dest string) {
		// Nothing may appear beside dest.
		entries, _ := os.ReadDir(filepath.Dir(dest))
		for _, e := range entries {
			if e.Name() != "out" && e.Name() != "a" {
				t.Errorf("wrote %s outside the destination", e.Name())
			}
		}
	}
	cases := []struct {
		name   string
		format string
		data   func(t *testing.T) []byte
	}{
		{"dotdot", ArchiveTarGz, func(t *testing.T) []byte { return tarGz(t, file("../evil", "x")) }},
		{"dotdot-inner", ArchiveTarGz, func(t *testing.T) []byte { return tarGz(t, file("a/../../evil", "x")) }},
		{"absolute", ArchiveTarGz, func(t *testing.T) []byte { return tarGz(t, file("/tmp/evil", "x")) }},
		{"backslash", ArchiveTarGz, func(t *testing.T) []byte { return tarGz(t, file(`..\evil`, "x")) }},
		{"drive", ArchiveZip, func(t *testing.T) []byte { return zipOf(t, file("C:/evil", "x")) }},
		{"zip-slip", ArchiveZip, func(t *testing.T) []byte { return zipOf(t, file("../../evil", "x")) }},
		{"symlink-absolute", ArchiveTarGz, func(t *testing.T) []byte { return tarGz(t, symlink("l", "/etc")) }},
		{"symlink-dotdot", ArchiveTarGz, func(t *testing.T) []byte { return tarGz(t, symlink("d/l", "../../x")) }},
		{"zip-symlink-escape", ArchiveZip, func(t *testing.T) []byte { return zipOf(t, symlink("l", "../x")) }},
		// The chain: d/l -> . is inside, d/l/l/.. lexically is inside, physically is dest's parent.
		{"symlink-chain", ArchiveTarGz, func(t *testing.T) []byte {
			return tarGz(t, dir("d/"), symlink("d/l", "."), symlink("x", "d/l/l/../.."))
		}},
		// A link, then a file written through it.
		{"write-through-link", ArchiveTarGz, func(t *testing.T) []byte {
			return tarGz(t, symlink("lib", "."), file("lib/evil", "x"))
		}},
		{"replace-then-escape", ArchiveTarGz, func(t *testing.T) []byte {
			return tarGz(t, dir("a/"), symlink("b", "a"), file("b", "x"))
		}},
		{"case-collision", ArchiveTarGz, func(t *testing.T) []byte { return tarGz(t, file("README", "a"), file("readme", "b")) }},
		{"case-collision-dir", ArchiveZip, func(t *testing.T) []byte { return zipOf(t, file("Lib/a", "a"), file("lib/b", "b")) }},
		{"duplicate", ArchiveTarGz, func(t *testing.T) []byte { return tarGz(t, file("a", "1"), file("a", "2")) }},
		{"device", ArchiveTarGz, func(t *testing.T) []byte { return tarGz(t, device("dev")) }},
		{"hardlink-outside", ArchiveTarGz, func(t *testing.T) []byte { return tarGz(t, hardlink("h", "../etc/passwd")) }},
		{"hardlink-to-nothing", ArchiveTarGz, func(t *testing.T) []byte { return tarGz(t, hardlink("h", "missing")) }},
		{"hardlink-to-link", ArchiveTarGz, func(t *testing.T) []byte { return tarGz(t, symlink("l", "."), hardlink("h", "l")) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dest, err := extractBytes(t, c.format, c.data(t), 0, nil)
			if !errors.Is(err, ErrUnsafeArchive) {
				t.Fatalf("err = %v, want ErrUnsafeArchive", err)
			}
			outside(t, dest)
		})
	}
}

func TestExtractBomb(t *testing.T) {
	d := t.TempDir()
	arc := filepath.Join(d, "a")
	os.WriteFile(arc, tarGz(t, file("big", strings.Repeat("x", 4096))), 0o600)
	dest := filepath.Join(d, "out")
	os.Mkdir(dest, 0o755)
	err := extract(context.Background(), arc, dest, extractOptions{format: ArchiveTarGz, maxBytes: 1000})
	if !errors.Is(err, ErrUnsafeArchive) {
		t.Fatalf("err = %v", err)
	}
}

func TestExtractXz(t *testing.T) {
	data := tarOf(t, file("p/bin/x", "xz"))
	if _, err := extractBytes(t, ArchiveTarXz, data, 1, nil); !errors.Is(err, ErrNeedDecoder) {
		t.Fatalf("no decoder: %v", err)
	}
	// A registered decoder is used; this one is the identity, over a plain tar.
	dec := map[string]Decoder{"xz": func(r io.Reader) (io.Reader, error) { return r, nil }}
	dest, err := extractBytes(t, ArchiveTarXz, data, 1, dec)
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, filepath.Join(dest, "bin", "x")); got != "xz" {
		t.Fatal(got)
	}
}

func TestExtractCorrupt(t *testing.T) {
	if _, err := extractBytes(t, ArchiveTarGz, []byte("not gzip"), 0, nil); err == nil {
		t.Fatal("corrupt gzip accepted")
	}
	if _, err := extractBytes(t, ArchiveZip, bytes.Repeat([]byte{1}, 100), 0, nil); err == nil {
		t.Fatal("corrupt zip accepted")
	}
	if _, err := extractBytes(t, "rar", []byte("x"), 0, nil); err == nil {
		t.Fatal("unknown format accepted")
	}
}

func TestEscapes(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "d"), 0o755)
	if runtime.GOOS != "windows" {
		os.Symlink(".", filepath.Join(root, "d", "l"))
		os.Symlink("/etc", filepath.Join(root, "abs"))
	}
	cases := map[string]bool{
		"a/b":          false,
		"a/../b":       false,
		"..":           true,
		"a/../../b":    true,
		"d/l/l/x":      false,
		"d/l/../x":     false,
		"d/l/../../x":  runtime.GOOS != "windows", // through the link to "." (none made on Windows)
		"abs/passwd":   runtime.GOOS != "windows",
		"missing/../x": false,
	}
	for p, want := range cases {
		if got := escapes(root, p); got != want {
			t.Errorf("escapes(%q) = %v, want %v", p, got, want)
		}
	}
}

// A real xz stream through the decoder every Service registers.
func TestExtractRealXz(t *testing.T) {
	var buf bytes.Buffer
	w, err := xz.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(tarOf(t, file("jdk-25/bin/java", "java"), file("jdk-25/release", `JAVA_VERSION="25"`))); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Sync: noSync, Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	dest, err := extractBytes(t, ArchiveTarXz, buf.Bytes(), 1, s.decoders)
	if err != nil {
		t.Fatal(err)
	}
	if got := readAll(t, filepath.Join(dest, "bin", "java")); got != "java" {
		t.Errorf("bin/java = %q", got)
	}
	// Corrupt input fails as an xz error, not a panic.
	if _, err := extractBytes(t, ArchiveTarXz, []byte("not xz at all"), 0, s.decoders); err == nil {
		t.Error("garbage decoded as xz")
	}
}
