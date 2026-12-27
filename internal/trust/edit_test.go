package trust

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
)

// Two edits begun from the same list (two jk trust runs) both hold: what one takes out does not come
// back with the other's write, and what one adds is not lost to it.
func TestEditsAtOnceBothHold(t *testing.T) {
	dir := privateDir(t)
	load := func() *Sources {
		s, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if _, err := load().Add("https://a.example/old"); err != nil {
		t.Fatal(err)
	}
	one, two := load(), load()
	if ok, err := one.Remove("https://a.example/old"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := two.Add("https://b.example/new"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	want := []string{"https://b.example/new"}
	if got := load().List(); !slices.Equal(got, want) || !slices.Equal(two.List(), want) {
		t.Errorf("the file holds %v, the second edit %v, want %v", got, two.List(), want)
	}

	var wg sync.WaitGroup
	for i := range 16 {
		p, err := LoadPlugins(dir)
		if err != nil {
			t.Fatal(err)
		}
		wg.Go(func() {
			if _, err := p.Add(fmt.Sprintf("sha256:%064x", i)); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if p, err := LoadPlugins(dir); err != nil || len(p.List()) != 16 {
		t.Errorf("%d of 16 plugins added at once are there (%v)", len(p.List()), err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".put-*")); len(left) > 0 {
		t.Errorf("staged files left: %v", left)
	}
	if _, err := os.Stat(filepath.Join(dir, FileName)); err != nil {
		t.Error(err)
	}
}
