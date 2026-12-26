package dist

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckWeb(t *testing.T) {
	page := webFile{"index.html", []byte("<!doctype html>")}
	stamp := func(s string) webFile { return webFile{WebStamp, []byte(s)} }
	for _, c := range []struct {
		name  string
		files []webFile
		want  string // "" for none
	}{
		{"built from the commit", []webFile{page, stamp(`{"commit":"abc"}`)}, ""},
		{"nothing built", []webFile{{".gitkeep", nil}}, "holds no index.html"},
		{"an empty page", []webFile{{"index.html", nil}, stamp(`{"commit":"abc"}`)}, "holds no index.html"},
		{"no stamp", []webFile{page}, "holds no build.json"},
		{"another commit", []webFile{page, stamp(`{"commit":"abd"}`)}, `built from commit "abd", the release is abc`},
		{"a broken stamp", []webFile{page, stamp(`commit abc`)}, "web/dist/build.json"},
	} {
		err := checkWeb(c.files, "abc")
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

func TestCheckEmbedded(t *testing.T) {
	root := t.TempDir()
	assets := filepath.Join(root, "web", "dist", "assets")
	if err := os.MkdirAll(assets, 0o755); err != nil {
		t.Fatal(err)
	}
	for p, body := range map[string]string{filepath.Join(assets, "a.js"): "code of a", filepath.Join(root, "web", "dist", "index.html"): "the page"} {
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files, err := readWeb(root)
	if err != nil || len(files) != 2 || files[0].name != "assets/a.js" {
		t.Fatalf("read %v, %v", files, err)
	}
	if err := checkEmbedded([]byte("\x7fELF…the page…code of a…"), files); err != nil {
		t.Error(err)
	}
	if err := checkEmbedded([]byte("\x7fELF…the page…code of b…"), files); err == nil || !strings.Contains(err.Error(), "web/dist/assets/a.js (sha256 ") {
		t.Errorf("an asset that differs: %v", err)
	}
}
