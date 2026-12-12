//go:build windows

package toolchain

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/osfile"
)

// An install a running tool still holds a file of is not half removed: the uninstall says who
// holds it, and the install stays whole under its name.
func TestUninstallNamesTheHolder(t *testing.T) {
	srv := newServer(t)
	s, _ := newSvc(t, linuxAMD, nil)
	data := toolArchive(t, "1.0.0")
	e := Entry{Version: "1.0.0", Platform: linuxAMD, URL: srv.put("/1.0.0", data), SHA256: sha(data), Archive: ArchiveTarGz, StripComponents: 1}
	inst, err := s.Install(context.Background(), "tool", e, InstallOptions{})
	if err != nil {
		t.Fatal(err)
	}
	held := filepath.Join(inst.Root, "running.lock")
	f, err := os.Create(held)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	err = s.Uninstall(context.Background(), "tool", "1.0.0")
	var he *osfile.HeldError
	if !errors.As(err, &he) {
		t.Fatalf("uninstall of a held install: %v, want it to name the holder", err)
	}
	if !containsHolder(he, os.Getpid()) {
		t.Fatalf("%v does not name this process (pid %d)", err, os.Getpid())
	}
	if _, ok := s.Lookup("tool", "1.0.0"); !ok {
		t.Fatal("the held install was taken out of its name")
	}
}

func containsHolder(e *osfile.HeldError, pid int) bool {
	for _, h := range e.Holders {
		if h.PID == pid {
			return true
		}
	}
	return false
}
