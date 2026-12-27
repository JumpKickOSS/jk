package pack

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// What an output declares as its tool's scratch is gone after the run and in neither the output's
// digest nor what the cache keeps; a link on the way to it is refused, not followed.
func TestScratchIsNotStored(t *testing.T) {
	dir := t.TempDir()
	put := func(rel string) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(rel), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pa := &PlannedAction{Dir: dir, Action: protocol.Action{ID: "m:x", Outputs: []protocol.OutputDecl{
		{Name: "o", Path: "out", Kind: "dir", Base: protocol.BaseMember, Scratch: []string{"cache/tool"}}}}}
	run := func() (string, storedOutputs, error) {
		outs := map[string]OutputInfo{"o": {Path: filepath.Join(dir, "out")}}
		st, err := collect(context.Background(), pa, outs, nil, keeping{})
		return outs["o"].Content, st, err
	}
	put("out/app.js")
	put("out/cache/kept.js")
	want, _, err := run()
	if err != nil {
		t.Fatal(err)
	}
	put("out/cache/tool/big")
	got, st, err := run()
	if err != nil || got != want {
		t.Errorf("the output's digest with scratch in it is %q (%v), want %q", got, err, want)
	}
	files := make([]string, 0, len(st.files))
	for f := range st.files {
		files = append(files, f)
	}
	slices.Sort(files)
	if !slices.Equal(files, []string{"@member/out/app.js", "@member/out/cache/kept.js"}) {
		t.Errorf("stored %v", files)
	}
	if _, err := os.Lstat(filepath.Join(dir, "out", "cache", "tool")); !os.IsNotExist(err) {
		t.Errorf("the scratch is still there: %v", err)
	}

	elsewhere := t.TempDir()
	if err := os.MkdirAll(filepath.Join(elsewhere, "tool"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "out", "cache")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(dir, "out", "cache")); err != nil {
		t.Skip(err)
	}
	if _, _, err := run(); err == nil || !strings.Contains(err.Error(), "link") {
		t.Errorf("a link on the way to the scratch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(elsewhere, "tool")); err != nil {
		t.Errorf("the scratch was removed through a link: %v", err)
	}
}

func TestScratchIsBelowAClearedDirectory(t *testing.T) {
	d := protocol.Descriptor{Pack: "toy",
		StepKinds: []protocol.StepKindDecl{{Kind: "toy:x"}}, Workers: []protocol.WorkerLaunch{{Pool: "p"}}}
	for _, c := range []struct {
		o  protocol.OutputDecl
		ok bool
	}{
		{protocol.OutputDecl{Kind: "dir", Scratch: []string{"cache"}}, true},
		{protocol.OutputDecl{Kind: "file", Scratch: []string{"cache"}}, false},
		{protocol.OutputDecl{Kind: "dir", Scratch: []string{"../cache"}}, false},
		{protocol.OutputDecl{Kind: "dir", Store: protocol.StoreDigest, Scratch: []string{"cache"}}, false},
	} {
		c.o.Name, c.o.Path = "o", "o"
		ps := ValidateActions(d, []string{"m"}, nil, []protocol.Action{{ID: "m:x", Member: "m", Kind: "toy:x",
			Outputs: []protocol.OutputDecl{c.o}, Key: protocol.KeyMaterial{Version: "1"}, Run: protocol.Run{Worker: &protocol.WorkerRun{Pool: "p"}}}})
		if ok := !strings.Contains(strings.Join(ps, "\n"), "scratch"); ok != c.ok {
			t.Errorf("%+v: %v", c.o, ps)
		}
	}
}
