package toolchain

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ByUse lists the store's installs least recently used first with their sizes, and Evict takes
// one only when it was not used since the listing and no process holds its install lock.
func TestByUseAndEvict(t *testing.T) {
	srv := newServer(t)
	s, c := newSvc(t, linuxAMD, nil)
	install := func(v string) Installed {
		data := toolArchive(t, v)
		e := Entry{Version: v, Platform: linuxAMD, URL: srv.put("/"+v, data), SHA256: sha(data), Archive: ArchiveTarGz, StripComponents: 1}
		inst, err := s.Install(context.Background(), "tool", e, InstallOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return inst
	}
	a := install("1.0.0")
	c.advance(2 * time.Hour)
	b := install("2.0.0")
	c.advance(2 * time.Hour)
	k := install("3.0.0")
	c.advance(UseStampEvery)
	s.Touch(a) // a used last
	// A link in the store to a tree elsewhere is not an install: never listed, never removed.
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "keep"), []byte("not jk's"), 0o600)
	if err := os.Symlink(outside, filepath.Join(s.Root(), "tool", "9.9.9")); err != nil {
		t.Fatal(err)
	}

	list := s.ByUse(context.Background())
	var order []string
	for _, m := range list {
		order = append(order, m.Identity)
		if m.Bytes <= 0 {
			t.Errorf("%s: size %d", m.Identity, m.Bytes)
		}
	}
	if want := []string{b.Identity, k.Identity, a.Identity}; len(order) != 3 || order[0] != want[0] || order[1] != want[1] || order[2] != want[2] {
		t.Fatalf("by use %v, want %v", order, want)
	}

	cases := []struct {
		name string
		m    ManagedInstall
		prep func() func()
		gone bool
	}{
		{"used since the listing", list[2], func() func() { c.advance(UseStampEvery + time.Hour); s.Touch(a); return func() {} }, false},
		{"its install lock held", list[1], func() func() {
			release, err := s.store.lock(context.Background(), k.Kind, k.Identity)
			if err != nil {
				t.Fatal(err)
			}
			return release
		}, false},
		{"unused since and unlocked", list[0], func() func() { return func() {} }, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			done := tc.prep()
			got := s.Evict(tc.m)
			done()
			_, still := s.Lookup(tc.m.Kind, tc.m.Identity)
			if got != tc.gone || still == tc.gone {
				t.Fatalf("Evict = %v, still installed %v; want gone %v", got, still, tc.gone)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(outside, "keep")); err != nil {
		t.Fatalf("a file outside the store went: %v", err)
	}
}
