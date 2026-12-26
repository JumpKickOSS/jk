package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/httpapi/static"
)

// built is the page as this package was compiled, or a skip where it was compiled without it (a
// .gitkeep alone: a clone with no Node). Half a build fails.
func built(t *testing.T) string {
	t.Helper()
	page, err := fs.ReadFile(Files(), "index.html")
	if err != nil {
		es, err := fs.ReadDir(Files(), ".")
		if err != nil || len(es) != 1 || es[0].Name() != ".gitkeep" {
			t.Fatalf("no index.html among %v (%v): half a build", es, err)
		}
		t.Skip("the dashboard is not built (scripts/ci/web.sh)")
	}
	return string(page)
}

// named are the files that the page asks for by itself.
func named(page string) []string {
	var names []string
	for _, m := range regexp.MustCompile(`(?:src|href)="([^"]+)"`).FindAllStringSubmatch(page, -1) {
		names = append(names, m[1])
	}
	return names
}

func TestPageNamesOnlyWhatIsThere(t *testing.T) {
	names := named(built(t))
	if len(names) < 3 {
		t.Fatalf("the page names %v: want its script, its stylesheet and its manifest", names)
	}
	for _, name := range append(names, "/sw.js", "/"+static.PreviewFrame, "/preview/markdown.js", "/preview/diagrams.js") {
		file, ok := strings.CutPrefix(name, "/")
		if !ok {
			t.Errorf("the page names %s, not a path of its own origin", name)
		} else if _, err := fs.Stat(Files(), file); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The preview's document runs one script, its own: the policy in it names that script's hash, and
// jkd's header (static.PreviewPolicy) lets no page do more than both say.
func TestPreviewFrameRunsItsScriptAlone(t *testing.T) {
	built(t)
	frame, err := fs.ReadFile(Files(), static.PreviewFrame)
	if err != nil {
		t.Fatal(err)
	}
	scripts := regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindAllSubmatch(frame, -1)
	if len(scripts) != 1 {
		t.Fatalf("%d scripts in the preview's document, want 1", len(scripts))
	}
	sum := sha256.Sum256(scripts[0][1])
	want := "script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "';"
	if head, _, _ := bytes.Cut(frame, []byte("<script>")); !bytes.Contains(head, []byte(want)) {
		t.Errorf("the preview's policy does not say %s", want)
	}
}

// What a person waits for before the page shows, and what every jk carries. A limit is some 10%
// over the size measured when it was set. One that is passed is a question: what came in, and is it
// worth that to everyone? Say so in the commit that raises it.
const (
	// The page and all that it names, compressed one by one, as sent: 106,305 bytes on 2026-12-26.
	maxEntry = 117_000
	// dist/ as it is in the executable, not compressed: 4,967,358 bytes on 2026-12-26, of which the
	// diagrams (Mermaid) are 2,599,517.
	maxWhole = 5_460_000
)

func TestSizeIsWithinItsLimits(t *testing.T) {
	page := built(t)
	entry := compressed(t, "index.html")
	for _, name := range named(page) {
		if ext := path.Ext(name); ext == ".js" || ext == ".css" {
			entry += compressed(t, strings.TrimPrefix(name, "/"))
		}
	}
	var whole int64
	err := fs.WalkDir(Files(), ".", func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if err == nil {
			whole += info.Size()
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the entry is %d bytes compressed (limit %d), dist/ is %d (limit %d)", entry, maxEntry, whole, maxWhole)
	if entry > maxEntry {
		t.Errorf("the entry is %d bytes compressed, over its limit of %d", entry, maxEntry)
	}
	if whole > maxWhole {
		t.Errorf("dist/ is %d bytes, over its limit of %d", whole, maxWhole)
	}
}

func compressed(t *testing.T, name string) int {
	t.Helper()
	b, err := fs.ReadFile(Files(), name)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	_, _ = w.Write(b)
	_ = w.Close()
	return out.Len()
}
