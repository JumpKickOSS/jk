package dist

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// webDist is where the dashboard's build lies, which the executables embed (package web).
const webDist = "web/dist"

// WebStamp is the file scripts/ci/web.sh adds to the dashboard's build: {"commit": "<sha>"}, the
// commit it was built from.
const WebStamp = "build.json"

// webFile is one file of the dashboard's build.
type webFile struct {
	name string
	data []byte
}

// readWeb reads the dashboard's build under root, sorted by name.
func readWeb(root string) ([]webFile, error) {
	var out []webFile
	tree := os.DirFS(filepath.Join(root, filepath.FromSlash(webDist)))
	err := fs.WalkDir(tree, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(tree, p)
		out = append(out, webFile{p, b})
		return err
	})
	return out, err
}

func webHas(files []webFile, name string) *webFile {
	if i := slices.IndexFunc(files, func(f webFile) bool { return f.name == name }); i >= 0 {
		return &files[i]
	}
	return nil
}

// checkWeb fails unless files are a dashboard built from commit.
func checkWeb(files []webFile, commit string) error {
	const remedy = "build it with scripts/ci/web.sh"
	page := webHas(files, "index.html")
	if page == nil || len(page.data) == 0 {
		return fmt.Errorf("%s holds no index.html: the dashboard was not built; %s", webDist, remedy)
	}
	stamp := webHas(files, WebStamp)
	if stamp == nil {
		return fmt.Errorf("%s holds no %s, so what commit it was built from is not known; %s", webDist, WebStamp, remedy)
	}
	var s struct {
		Commit string `json:"commit"`
	}
	if err := json.Unmarshal(stamp.data, &s); err != nil {
		return fmt.Errorf("%s/%s: %w", webDist, WebStamp, err)
	}
	if s.Commit != commit {
		return fmt.Errorf("%s was built from commit %q, the release is %s; %s", webDist, s.Commit, commit, remedy)
	}
	return nil
}

// checkEmbedded fails unless the executable holds every one of files, byte for byte: go:embed keeps
// a file's bytes as they are, in one piece.
func checkEmbedded(exe []byte, files []webFile) error {
	for _, f := range files {
		if !bytes.Contains(exe, f.data) {
			return fmt.Errorf("it does not hold %s/%s (sha256 %s)", webDist, f.name, digest(f.data))
		}
	}
	return nil
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
