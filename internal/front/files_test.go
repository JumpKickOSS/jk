package front

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/httpapi"
	"jumpkick.build/jk/internal/journal"
)

// Only a directory with a run of its own is opened: not its parent, not a directory in it, not a
// project beside it that jk never ran in.
func TestOpenRecorded(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	for _, d := range []string{"ws/sub", "other"} {
		if err := os.MkdirAll(filepath.Join(base, filepath.FromSlash(d)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	j, err := journal.Open(t.TempDir(), journal.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := j.Begin(journal.Meta{Workspace: ws, Verb: "build"}); err != nil {
		t.Fatal(err)
	}
	tr, err := openRecorded(j, ws)
	if err != nil {
		t.Fatal(err)
	}
	tr.Close()
	unknown := func(dir string) {
		t.Helper()
		var e *httpapi.Error
		if tr, err := openRecorded(j, dir); !errors.As(err, &e) || e.Code != httpapi.CodeUnknownJob {
			t.Errorf("%s: %v", dir, err)
			if err == nil {
				tr.Close()
			}
		}
	}
	unknown(base)
	unknown(filepath.Join(ws, "sub"))
	unknown(filepath.Join(base, "other"))
	unknown(string(filepath.Separator))
	if err := os.RemoveAll(ws); err != nil {
		t.Fatal(err)
	}
	unknown(ws)
}
