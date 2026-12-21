package toolchain

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// An install one Service holds is removed by no other Service on the same store (two jkd on one
// home), neither by the cache limit (Evict) nor by the age rule (GC), until the holder lets go.
func TestAHeldInstallIsRemovedByNoOtherProcess(t *testing.T) {
	srv := newServer(t)
	a, c := newSvc(t, linuxAMD, nil)
	b, err := New(Config{Sync: noSync, Root: a.Root(), Platform: linuxAMD, Now: c.now, Sleep: c.sleep,
		Getenv: func(string) string { return "" }, HomeDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	data := toolArchive(t, "1.0.0")
	e := Entry{Version: "1.0.0", Platform: linuxAMD, URL: srv.put("/1", data), SHA256: sha(data), Archive: ArchiveTarGz, StripComponents: 1}
	inst, err := a.Install(context.Background(), "tool", e, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	release, ok := a.Hold(inst)
	if !ok {
		t.Fatal("not held")
	}
	c.advance(90 * 24 * time.Hour)
	for _, step := range []struct {
		name   string
		remove func() bool
	}{
		{"the limit", func() bool {
			for _, m := range b.ByUse(context.Background()) {
				if m.Identity == inst.Identity {
					return b.Evict(m)
				}
			}
			return false
		}},
		{"the age rule", func() bool {
			rep, err := b.GC(context.Background(), GCOptions{Unused: 60 * 24 * time.Hour})
			return err == nil && len(rep.Removed) > 0
		}},
	} {
		if step.remove() {
			t.Fatalf("%s removed an install another process holds", step.name)
		}
		if _, still := b.Lookup("tool", inst.Identity); !still {
			t.Fatalf("%s: the held install is gone", step.name)
		}
	}
	release()
	rep, err := b.GC(context.Background(), GCOptions{Unused: 60 * 24 * time.Hour})
	if err != nil || len(rep.Removed) != 1 {
		t.Fatalf("once let go, the age rule did not remove it: %+v %v", rep, err)
	}
	// Holding what is gone says so.
	if _, ok := a.Hold(inst); ok {
		t.Error("held an install that is gone")
	}
}

// A use is written to the stamp at most once a day: a stat and no write for a toolchain used
// today. Hold and InstallAt find an install by any path in it; TouchHomes stamps a store home
// without a Service and leaves a path outside the store alone.
func TestUseStamps(t *testing.T) {
	srv := newServer(t)
	s, c := newSvc(t, linuxAMD, nil)
	data := toolArchive(t, "1.0.0")
	e := Entry{Version: "1.0.0", Platform: linuxAMD, URL: srv.put("/1", data), SHA256: sha(data), Archive: ArchiveTarGz, StripComponents: 1}
	inst, err := s.Install(context.Background(), "tool", e, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	stamp := func() time.Time {
		fi, err := os.Stat(s.store.usedPath("tool", inst.Identity))
		if err != nil {
			return time.Time{}
		}
		return fi.ModTime()
	}
	if got, ok := s.InstallAt(filepath.Join(inst.Home, "bin")); !ok || got.Identity != inst.Identity {
		t.Fatalf("InstallAt = %+v %v", got, ok)
	}
	if _, ok := s.InstallAt(t.TempDir()); ok {
		t.Fatal("a path outside the store is an install")
	}
	first := stamp()
	c.advance(23 * time.Hour)
	s.Touch(inst)
	if !stamp().Equal(first) {
		t.Fatal("a second use within a day wrote the stamp")
	}
	c.advance(2 * time.Hour)
	release, _ := s.Hold(inst)
	release()
	if !stamp().After(first) {
		t.Fatal("a use a day later was not written")
	}
	second := stamp()
	TouchHomes(s.Root(), []string{inst.Home, t.TempDir()}, c.now().Add(25*time.Hour))
	if !stamp().After(second) {
		t.Fatal("TouchHomes did not stamp a store home")
	}
}

// The age rule spares what Keep spares, and takes what it does not once unused long enough.
func TestGCSparesWhatKeepSpares(t *testing.T) {
	srv := newServer(t)
	s, c := newSvc(t, linuxAMD, nil)
	var insts []Installed
	for _, v := range []string{"1.0.0", "2.0.0"} {
		data := toolArchive(t, v)
		e := Entry{Version: v, Platform: linuxAMD, URL: srv.put("/"+v, data), SHA256: sha(data), Archive: ArchiveTarGz, StripComponents: 1}
		inst, err := s.Install(context.Background(), "tool", e, InstallOptions{})
		if err != nil {
			t.Fatal(err)
		}
		insts = append(insts, inst)
	}
	c.advance(61 * 24 * time.Hour)
	rep, err := s.GC(context.Background(), GCOptions{Unused: 60 * 24 * time.Hour, Keep: func(i Installed) bool { return i.Identity == insts[0].Identity }})
	if err != nil || len(rep.Removed) != 1 || rep.Removed[0].Identity != insts[1].Identity || rep.Bytes <= 0 {
		t.Fatalf("GC %+v %v: want only %s removed", rep, err, insts[1].Identity)
	}
	if _, ok := s.Lookup("tool", insts[0].Identity); !ok {
		t.Fatal("the kept install went")
	}
}
