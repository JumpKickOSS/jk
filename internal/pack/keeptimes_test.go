package pack

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/protocol"
)

// An output stored packed with keepTimes is restored with its files' modification times (a JVM
// startup cache checks its jars' times); one without keeps no time, so the restore's is now.
func TestPackedKeepTimes(t *testing.T) {
	src := filepath.Join(t.TempDir(), "t")
	jar := filepath.Join(src, "lib", "a.jar")
	if err := os.MkdirAll(filepath.Dir(jar), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(jar, []byte("jar"), 0o644); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 11, 3, 4, 5, 6, 789_000_000, time.UTC)
	if err := os.Chtimes(jar, when, when); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		keep bool
		same bool
	}{{true, true}, {false, false}} {
		var buf bytes.Buffer
		if err := packTree(src, &buf, c.keep); err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(t.TempDir(), "t")
		if err := unpackTree(bytes.NewReader(buf.Bytes()), dst); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(filepath.Join(dst, "lib", "a.jar"))
		if err != nil {
			t.Fatal(err)
		}
		if got := fi.ModTime().Equal(when); got != c.same {
			t.Errorf("keepTimes %v: restored time %v, recorded %v", c.keep, fi.ModTime(), when)
		}
	}
}

// keepTimes is refused on an output not stored packed: only the archive holds the times.
func TestKeepTimesNeedsPacked(t *testing.T) {
	d := protocol.Descriptor{Pack: "toy",
		StepKinds: []protocol.StepKindDecl{{Kind: "toy:x"}}, Workers: []protocol.WorkerLaunch{{Pool: "p"}}}
	act := func(store string) protocol.Action {
		return protocol.Action{ID: "m:x", Member: "m", Kind: "toy:x",
			Outputs: []protocol.OutputDecl{{Name: "o", Path: "o", Kind: "dir", Store: store, KeepTimes: true}},
			Key:     protocol.KeyMaterial{Version: "1"}, Run: protocol.Run{Worker: &protocol.WorkerRun{Pool: "p"}}}
	}
	if ps := ValidateActions(d, []string{"m"}, nil, []protocol.Action{act("files")}); !strings.Contains(strings.Join(ps, "\n"), "keepTimes needs store packed") {
		t.Errorf("keepTimes with store files: %v", ps)
	}
	if ps := ValidateActions(d, []string{"m"}, nil, []protocol.Action{act(protocol.StorePacked)}); strings.Contains(strings.Join(ps, "\n"), "keepTimes") {
		t.Errorf("keepTimes with store packed: %v", ps)
	}
}
