package front

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/gopack"
	"jumpkick.build/jk/internal/mcp/tools"
	"jumpkick.build/jk/internal/pipeline"
	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/protocol"
)

// An agent edits a file while the job it asks for next runs already, and asks: the verdict it gets
// is over its edit, from a second job that waits for the first. While that one waits, asking again
// is asking for it; and the first is still reached by its id. Real builds, through the Go pack.
func TestABuildAskedForAfterAnEditSeesIt(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the go command")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go command")
	}
	out, err := exec.Command(goBin, "env", "GOROOT").Output()
	if err != nil {
		t.Skipf("go env GOROOT: %v", err)
	}
	goroot := strings.TrimSpace(string(out))
	inst, ok := gopack.InspectHome(goroot)
	if !ok {
		t.Skipf("no Go install at %s", goroot)
	}
	opts := gopack.Options{Installs: func() []protocol.Install { return []protocol.Install{inst} }}

	base := t.TempDir()
	home, root := filepath.Join(base, "jkhome"), filepath.Join(base, "ws")
	begun, gate := filepath.Join(base, "begun"), filepath.Join(base, "gate")
	write := func(p, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "jk.toml"), "name = \"m\"\n")
	write(filepath.Join(root, "go.mod"), "module m\n\ngo 1.22\n")
	write(filepath.Join(root, "a.go"), "package m\n\nfunc Answer() int { return 42 }\n")
	// The test runs until the gate opens, so the first job is caught after it read its sources.
	write(filepath.Join(root, "a_test.go"), fmt.Sprintf(`package m

import (
	"os"
	"testing"
	"time"
)

func TestAnswer(t *testing.T) {
	if err := os.WriteFile(%q, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(%q); err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if Answer() != 42 {
		t.Fatal("wrong answer")
	}
}
`, begun, gate))
	t.Setenv("JK_CEILING_DIRECTORIES", base)
	pl, err := pipeline.New(pipeline.Config{Home: home, HelperDir: t.TempDir(), Packs: []string{},
		InProcess: []pipeline.InProcessPack{{Descriptor: gopack.New(opts).Descriptor(), New: func() pipeline.InProcessHost { return gopack.New(opts) }}}})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := transport.Listen(transport.ListenOptions{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	d, err := daemon.New(daemon.Config{Listener: ln, Version: "9.9.9", Runner: pl, Journal: pl})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = d.Serve(context.Background()) }()
	t.Cleanup(func() {
		_ = os.WriteFile(gate, nil, 0o644)
		d.Shutdown(daemon.ModeNow, 0)
		<-d.Done()
		if err := pl.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	m := &mcpBackends{f: &Front{cfg: Config{Home: home, Daemon: d, Pipeline: pl}, push: &anchorPush{}}}
	spec := tools.JobSpec{Kind: "test", Dir: root, Env: map[string]string{"HOME": filepath.Join(base, "home"),
		"PATH": filepath.Join(goroot, "bin") + string(os.PathListSeparator) + os.Getenv("PATH"), "GOPATH": filepath.Join(base, "gopath"),
		"GOCACHE": filepath.Join(base, "gocache"), "GOFLAGS": "", "GOTOOLCHAIN": "local", "GOPROXY": "off"}}
	submit := func() int64 {
		t.Helper()
		id, err := m.Submit(context.Background(), spec)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	status := func(id int64) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), hungAfter)
		defer cancel()
		if err := m.Wait(ctx, id); err != nil {
			t.Fatalf("job %d: %v", id, err)
		}
		r, ok, err := m.FindJob(ctx, id)
		if err != nil || !ok {
			t.Fatalf("job %d is not recorded: %v", id, err)
		}
		return r.Status
	}

	first := submit()
	waitUntil(t, "the first job's test", func() bool {
		_, err := os.Stat(begun)
		if o, settled := d.Job(first).Outcome(); settled {
			t.Fatalf("the first job settled before its test ran: %+v", o)
		}
		return err == nil
	})
	write(filepath.Join(root, "a.go"), "package m\n\nfunc Answer() int { return 41 }\n")
	second := submit()
	if second != first {
		waitUntil(t, "the second job's wait", func() bool {
			raws, _ := d.Job(second).Events(0, 0)
			for _, raw := range raws {
				if strings.Contains(string(raw), "another job runs on this workspace") {
					return true
				}
			}
			return false
		})
		if third := submit(); third != second {
			t.Errorf("asked again while job %d waits: job %d", second, third)
		}
	}
	write(gate, "")
	if got := status(second); got != string(protocol.JobFailed) {
		t.Errorf("the verdict after the edit that breaks the test: job %d (the first is %d) %s", second, first, got)
	}
	if got := status(first); second != first && got != string(protocol.JobSucceeded) {
		t.Errorf("the job before the edit: %s", got)
	}
}
