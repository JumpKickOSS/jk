package quarantine

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func at(t *testing.T, root string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(Path(root)), 0o755); err != nil {
		t.Fatal(err)
	}
}

// A checkout that ships a link beside the quarantine file, at the name a save once staged under, has
// nothing written through it.
func TestAnEditWritesThroughNoLinkTheCheckoutHas(t *testing.T) {
	root, outside := t.TempDir(), filepath.Join(t.TempDir(), "mine")
	at(t, root)
	if err := os.WriteFile(outside, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, Path(root)+".tmp"); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("no right to make a link:", err)
		}
		t.Fatal(err)
	}
	if added, err := Add(root, "app", "FlakyTest", "why", time.Now()); !added || err != nil {
		t.Fatal(added, err)
	}
	if b, _ := os.ReadFile(outside); string(b) != "mine" {
		t.Errorf("the link's target holds %q", b)
	}
}

// An edit of a file another process wrote after it was read is made again over what that one wrote.
func TestAnEditKeepsWhatAnotherWroteMeanwhile(t *testing.T) {
	root := t.TempDir()
	at(t, root)
	other := Quarantine{Entries: []Entry{{Container: "OtherTest", Member: "app", Reason: "theirs"}}}
	calls := 0
	after, err := Edit(root, func(q Quarantine) (Quarantine, error) {
		if calls++; calls == 1 {
			if err := os.WriteFile(Path(root), []byte(other.Render()), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return q.With(Entry{Container: "MineTest", Member: "app", Reason: "mine"}), nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("%d calls, %v", calls, err)
	}
	got, err := Read(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"OtherTest", "MineTest"} {
		if !got.Holds("app", name) || !after.Holds("app", name) {
			t.Errorf("%s is lost: %+v", name, got.Entries)
		}
	}
}
