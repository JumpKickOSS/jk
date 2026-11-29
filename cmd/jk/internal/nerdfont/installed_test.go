package nerdfont

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"jumpkick.build/jk/internal/cli/output"
)

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFontFileCaps(t *testing.T) {
	cases := []struct {
		name string
		want output.NerdCaps
	}{
		{"SymbolsNerdFont-Regular.ttf", output.NerdAll},
		{"HackNerdFontMono-Bold.ttf", output.NerdAll},
		{"MesloLGS NF Regular.ttf", output.NerdAll},
		{"JetBrainsMonoNFM-Regular.ttf", output.NerdAll},
		{"Hack-Nerd-Font.OTF", output.NerdAll},
		{"Meslo LG M Regular for Powerline.otf", output.WedgeOnly},
		{"Menlo.ttc", output.NerdNone},
		{"Inconsolata-Regular.ttf", output.NerdNone},
		{"NFL Team.ttf", output.NerdNone},
		{"HackNerdFont.txt", output.NerdNone},
		{"README", output.NerdNone},
	}
	for _, c := range cases {
		if got := fontFileCaps(c.name); got != c.want {
			t.Errorf("fontFileCaps(%q) = %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestScanFonts(t *testing.T) {
	cases := []struct {
		name  string
		files []string // relative to the root
		want  output.NerdCaps
	}{
		{"plain family", []string{"truetype/hack/Menlo.ttf"}, output.NerdNone},
		{"nested nerd font", []string{"truetype/hack/Menlo.ttf", "truetype/hack/HackNerdFont-Regular.ttf"}, output.NerdAll},
		{"powerline", []string{"a/Meslo LG M Regular for Powerline.otf"}, output.WedgeOnly},
		{"at the depth bound", []string{"a/b/c/HackNerdFont-Regular.ttf"}, output.NerdAll},
		{"deeper than the bound", []string{"a/b/c/d/e/HackNerdFont-Regular.ttf"}, output.NerdNone},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			for _, f := range c.files {
				touch(t, filepath.Join(root, filepath.FromSlash(f)))
			}
			if got := ScanFonts([]string{root}).Caps; got != c.want {
				t.Errorf("caps = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestScanFontsStamp(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "fonts")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	before := ScanFonts([]string{dir}).Stamp
	touch(t, filepath.Join(dir, "HackNerdFont-Regular.ttf"))
	later := time.Now().Add(5 * time.Second)
	if err := os.Chtimes(dir, later, later); err != nil {
		t.Fatal(err)
	}
	if after := ScanFonts([]string{dir}).Stamp; after == before {
		t.Errorf("stamp unchanged after a font was installed: %q", after)
	}
	// The format the stored fingerprints were taken with.
	want := dir + "=" + strconv.FormatInt(later.UnixMilli(), 10) + ";"
	if got := ScanFonts([]string{dir}).Stamp; got != want {
		t.Errorf("stamp = %q, want %q", got, want)
	}

	missing := ScanFonts([]string{filepath.Join(root, "absent")})
	if missing.Caps != output.NerdNone || missing.Stamp != "" {
		t.Errorf("missing root scanned as %+v", missing)
	}
}

func TestScanFontsVisitsSubdirectoriesInOrder(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"b", "a", "a/z", "a/y"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var want string
	for _, d := range []string{"", "a", "a/y", "a/z", "b"} {
		p := filepath.Join(root, filepath.FromSlash(d))
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		want += p + "=" + strconv.FormatInt(fi.ModTime().UnixMilli(), 10) + ";"
	}
	if got := ScanFonts([]string{root}).Stamp; got != want {
		t.Errorf("stamp =\n %q\nwant\n %q", got, want)
	}
}
