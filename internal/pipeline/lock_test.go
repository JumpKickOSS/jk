package pipeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/workspace"
)

// A jk-lock.toml jkd cannot read (another tool's format, or another jk version's) is never
// overwritten by a build; a missing one and jkd's own are written, and jk lock (replace) writes
// over a foreign one, as its error says to.
func TestLockStateLeavesForeignLockAlone(t *testing.T) {
	plan := &pack.Plan{Locks: map[string]json.RawMessage{"java": json.RawMessage(`{"members":{"a":"x"}}`)}}
	const foreign = "version = 1\n\n[[artifact]]\nname = \"a:b:jar:\"\n"
	cases := []struct {
		name    string
		content string // "" means no file
		replace bool
		wrote   bool
		errPart string
	}{
		{name: "missing", wrote: true},
		{name: "foreign", content: foreign, errPart: "is not a lock jkd reads"},
		{name: "foreign replaced by jk lock", content: foreign, replace: true, wrote: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, workspace.LockName)
			if c.content != "" {
				if err := os.WriteFile(file, []byte(c.content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			ls := &lockState{file: file, replace: c.replace, inputs: map[string]string{"java": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}
			if l, err := workspace.ReadLock(file); err == nil {
				ls.lock = l
			} else {
				ls.foreign = err
			}
			wrote, err := ls.write(plan)
			if wrote != c.wrote {
				t.Fatalf("wrote %v, want %v (err %v)", wrote, c.wrote, err)
			}
			if c.errPart != "" && (err == nil || !strings.Contains(err.Error(), c.errPart)) {
				t.Fatalf("err %v, want it to say %q", err, c.errPart)
			}
			got, _ := os.ReadFile(file)
			switch {
			case c.content != "" && !c.replace && string(got) != c.content:
				t.Fatalf("the foreign lock changed:\n%s", got)
			case c.wrote:
				l, err := workspace.ReadLock(file)
				if err != nil || len(l.Packs["java"]) == 0 {
					t.Fatalf("the lock written is not jkd's (%v):\n%s", err, got)
				}
			}
		})
	}
}

// The lock read is remembered under the file's stamp, handed out as a copy, and read again once
// the file changes.
func TestReadLockCached(t *testing.T) {
	file := filepath.Join(t.TempDir(), workspace.LockName)
	l := &workspace.Lock{Inputs: map[string]string{"java": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}, Packs: map[string]json.RawMessage{"java": json.RawMessage(`{"a":1}`)}}
	if err := workspace.WriteLock(file, l); err != nil {
		t.Fatal(err)
	}
	a, err := readLockCached(file)
	if err != nil || a.Inputs["java"] != "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("read %+v, %v", a, err)
	}
	a.Inputs["java"] = "changed by the caller"
	b, _ := readLockCached(file)
	if b.Inputs["java"] != "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatalf("a caller's change reached the remembered lock: %v", b.Inputs)
	}
	l.Inputs["java"] = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	if err := workspace.WriteLock(file, l); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Minute)
	_ = os.Chtimes(file, future, future)
	c, _ := readLockCached(file)
	if c.Inputs["java"] != "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" {
		t.Fatalf("a rewritten lock read as before: %v", c.Inputs)
	}
}

// A section a plan of some of a pack's members answered (jk build -m) is written without the
// inputs digest, so the next build of the whole workspace resolves in lock mode instead of reading
// it frozen and refusing the members it lacks (hoplite after `jk build -m hoplite-aws-kotlin`).
// A plan of every member records the digest; a fresh whole lock keeps it through a partial plan.
func TestLockStatePartialPlanIsNotFrozen(t *testing.T) {
	const digest = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	sec := json.RawMessage(`{"members":{"a":"x"}}`)
	planOf := func(ids ...string) *pack.Plan {
		p := &pack.Plan{Locks: map[string]json.RawMessage{"java": sec}, Members: map[string]pack.PlannedMember{}}
		for _, id := range ids {
			p.Members[id] = pack.PlannedMember{}
		}
		return p
	}
	cases := []struct {
		name   string
		stored string // the lock's recorded digest before the write ("" for no lock)
		plan   *pack.Plan
		want   string
	}{
		{"partial, no lock", "", planOf("a"), ""},
		{"whole, no lock", "", planOf("a", "b"), digest},
		{"partial over a fresh whole lock", digest, planOf("a"), digest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), workspace.LockName)
			ls := &lockState{file: file, inputs: map[string]string{"java": digest},
				packMembers: map[string][]string{"java": {"a", "b"}}}
			if c.stored != "" {
				ls.lock = &workspace.Lock{Packs: map[string]json.RawMessage{"java": sec}, Inputs: map[string]string{"java": c.stored}}
			}
			wrote, err := ls.write(c.plan)
			if err != nil {
				t.Fatal(err)
			}
			if c.stored != "" {
				if wrote {
					t.Errorf("a partial plan over a fresh whole lock rewrote it")
				}
				return
			}
			l, err := workspace.ReadLock(file)
			if err != nil {
				t.Fatal(err)
			}
			if got := l.Inputs["java"]; got != c.want {
				t.Errorf("recorded inputs %q, want %q", got, c.want)
			}
		})
	}
}

// TestSourcePins: a build writes its git pins over the lock's and keeps the others (a member it
// did not plan may name them); jk lock of every member writes its own pins alone.
func TestSourcePins(t *testing.T) {
	pin := func(name, commit string) workspace.SourcePin {
		return workspace.SourcePin{Name: name, Git: "file:///r/" + name, Ref: "tag:v1", Commit: strings.Repeat(commit, 40), Tree: strings.Repeat("f", 40)}
	}
	whole := &pack.Plan{Locks: map[string]json.RawMessage{"java": json.RawMessage(`{}`)}, Members: map[string]pack.PlannedMember{"app": {}, "tool": {}}}
	part := &pack.Plan{Locks: map[string]json.RawMessage{"java": json.RawMessage(`{}`)}, Members: map[string]pack.PlannedMember{"app": {}}}
	cases := []struct {
		name      string
		held, got []workspace.SourcePin
		replace   bool
		plan      *pack.Plan
		want      []string
		moved     bool
	}{
		{"none", nil, nil, false, whole, nil, false},
		{"first pin", nil, []workspace.SourcePin{pin("lib", "a")}, false, whole, []string{"lib@a"}, true},
		{"same pin", []workspace.SourcePin{pin("lib", "a")}, []workspace.SourcePin{pin("lib", "a")}, false, whole, []string{"lib@a"}, false},
		{"moved", []workspace.SourcePin{pin("lib", "a")}, []workspace.SourcePin{pin("lib", "b")}, false, whole, []string{"lib@b"}, true},
		{"build keeps another's", []workspace.SourcePin{pin("util", "c")}, []workspace.SourcePin{pin("lib", "a")}, false, whole, []string{"lib@a", "util@c"}, true},
		{"lock drops an unnamed one", []workspace.SourcePin{pin("lib", "a"), pin("util", "c")}, []workspace.SourcePin{pin("lib", "a")}, true, whole, []string{"lib@a"}, true},
		{"lock drops the last one", []workspace.SourcePin{pin("lib", "a")}, nil, true, whole, nil, true},
		{"lock of some members keeps it", []workspace.SourcePin{pin("util", "c")}, nil, true, part, []string{"util@c"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ls := &lockState{lock: &workspace.Lock{Sources: c.held}, sources: c.got, replace: c.replace,
				packMembers: map[string][]string{"java": {"app", "tool"}}}
			out, moved := ls.sourcePins(c.plan)
			var got []string
			for _, p := range out {
				got = append(got, p.Name+"@"+p.Commit[:1])
			}
			if !slices.Equal(got, c.want) || moved != c.moved {
				t.Fatalf("sourcePins = %v, %v; want %v, %v", got, moved, c.want, c.moved)
			}
		})
	}
}
