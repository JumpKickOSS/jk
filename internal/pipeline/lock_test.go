package pipeline

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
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

// A lock jk 0.60 or earlier wrote stops every job but jk lock before any work, unless
// JK_LEGACY_LOCK=read; jk lock hands its text to each pack without a section, in lock mode, and
// writes the answer over it. Another tool's lock is not taken for one.
func TestLegacyLockStopsAndIsAdopted(t *testing.T) {
	const old = "version = 1\ngenerated-by = \"jk 0.53.0\"\n\n[[artifact]]\nname = \"a:b:jar:\"\nversion = \"1\"\n"
	dir := t.TempDir()
	file := filepath.Join(dir, workspace.LockName)
	if err := os.WriteFile(file, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	ls := &lockState{file: file, inputs: map[string]string{"java": "sha256:" + strings.Repeat("a", 64)}}
	ls.readFile()
	if ls.legacy == nil || ls.legacy.GeneratedBy != "jk 0.53.0" {
		t.Fatalf("not recognised: %v", ls.foreign)
	}
	none := func(string) string { return "" }
	for _, verb := range []string{"build", "test", "run", "guard"} {
		err := ls.legacyLockStop(verb, none)
		if err == nil || !strings.Contains(err.Error(), "jk migrate") || !strings.Contains(err.Error(), "jk 0.53.0") {
			t.Errorf("%s: %v", verb, err)
		}
	}
	if err := ls.legacyLockStop("lock", none); err != nil {
		t.Errorf("jk lock stopped: %v", err)
	}
	if err := ls.legacyLockStop("build", func(k string) string { return map[string]string{LegacyLockEnv: "read"}[k] }); err != nil {
		t.Errorf("JK_LEGACY_LOCK=read stopped: %v", err)
	}
	locks := map[string]json.RawMessage{"node": json.RawMessage(`{"x":1}`)}
	modes := map[string]string{"java": protocol.ResolveLock, "node": protocol.ResolveFrozen, "rust": protocol.ResolveUpdate}
	ls.adoptLegacy(locks, modes)
	var sec struct{ Adopt string }
	if err := json.Unmarshal(locks["java"], &sec); err != nil || sec.Adopt != old || modes["java"] != protocol.ResolveLock {
		t.Errorf("java not handed the old lock: %s %s", locks["java"], modes["java"])
	}
	if string(locks["node"]) != `{"x":1}` || modes["node"] != protocol.ResolveFrozen {
		t.Errorf("a pack with its own section was handed the old lock")
	}
	if _, ok := locks["rust"]; ok {
		t.Errorf("an update was handed the old lock")
	}
	// Set aside while the packs read the workspace; put back when no lock was written.
	restore, err := ls.setAside()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err == nil {
		t.Fatal("the old lock is still in the packs' sight")
	}
	// jkd stopped mid-way: the set-aside file is still the workspace's lock.
	again := &lockState{file: file}
	again.readFile()
	if again.legacy == nil || again.legacy.File != file || again.legacyLockStop("build", none) == nil {
		t.Fatalf("a conversion left half-way was not taken for the old lock: %v", again.foreign)
	}
	restore()
	if b, err := os.ReadFile(file); err != nil || string(b) != old {
		t.Fatalf("the old lock was not put back: %v", err)
	}
	restore, _ = ls.setAside()
	ls.replace = true
	plan := &pack.Plan{Locks: map[string]json.RawMessage{"java": json.RawMessage(`{"members":{".":"x"}}`)}}
	if wrote, err := ls.write(plan); !wrote || err != nil {
		t.Fatalf("jk lock did not write over it: %v %v", wrote, err)
	}
	restore()
	if l, err := workspace.ReadLock(file); err != nil || len(l.Packs["java"]) == 0 {
		t.Fatalf("not this jk's lock after jk lock: %v", err)
	}
	if _, err := os.Stat(file + legacyAside); err == nil {
		t.Error("the set-aside old lock was left after the new one was written")
	}
	// No pack answers a section (every member is one whose own lock file pins its packages): the
	// old lock is still replaced, by an empty one.
	if err := os.WriteFile(file, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	none2 := &lockState{file: file, replace: true}
	none2.readFile()
	if wrote, err := none2.write(&pack.Plan{}); !wrote || err != nil {
		t.Fatalf("an old lock no pack keeps was not replaced: %v %v", wrote, err)
	}
	if l, err := workspace.ReadLock(file); err != nil || l == nil {
		t.Fatalf("not this jk's lock: %v", err)
	}
	other := &lockState{foreign: errors.New("x")}
	if other.legacyLockStop("build", none) != nil {
		t.Error("another tool's lock stopped a build")
	}
}

// A failed conversion keeps the old lock unless some member resolved: every error names a member's
// manifest and some member's is named by none (an Android member beside two that resolve); an
// error that names no manifest, a problem, or every member failing keeps it.
func TestSomeMemberResolved(t *testing.T) {
	root := t.TempDir()
	members := []pack.Member{{ID: "lib", Dir: filepath.Join(root, "lib")}, {ID: "droid", Dir: filepath.Join(root, "droid")}}
	at := func(id string) *protocol.Location {
		return &protocol.Location{File: filepath.Join(root, id, workspace.ManifestName)}
	}
	diag := func(sev protocol.Severity, loc *protocol.Location) pack.PackDiagnostic {
		return pack.PackDiagnostic{Pack: "java", Diagnostic: protocol.Diagnostic{Severity: sev, Message: "x", Location: loc}}
	}
	cases := []struct {
		name string
		pe   pack.PlanError
		want bool
	}{
		{"one refused", pack.PlanError{Diagnostics: []pack.PackDiagnostic{diag(protocol.SeverityError, at("droid")), diag(protocol.SeverityWarning, nil)}}, true},
		{"all refused", pack.PlanError{Diagnostics: []pack.PackDiagnostic{diag(protocol.SeverityError, at("droid")), diag(protocol.SeverityError, at("lib"))}}, false},
		{"an error naming no manifest", pack.PlanError{Diagnostics: []pack.PackDiagnostic{diag(protocol.SeverityError, at("droid")), diag(protocol.SeverityError, nil)}}, false},
		{"a problem", pack.PlanError{Problems: []string{"member lib depends on x"}}, false},
	}
	for _, c := range cases {
		if got := someMemberResolved(&c.pe, members); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A failed conversion replaces the old lock when every member is refused (JK-YSST3: an Android
// project, whose old lock stopped every verb with "run jk migrate" in place of the refusal): every
// error is a refusal (kind unsupported) naming a member's manifest, and every member's is named. A
// failure that is not a refusal (offline, a conflict), an unnamed error, a problem, or a member
// not refused keeps it.
func TestEveryMemberRefused(t *testing.T) {
	root := t.TempDir()
	members := []pack.Member{{ID: "lib", Dir: filepath.Join(root, "lib")}, {ID: "droid", Dir: filepath.Join(root, "droid")}}
	at := func(id string) *protocol.Location {
		return &protocol.Location{File: filepath.Join(root, id, workspace.ManifestName)}
	}
	diag := func(sev protocol.Severity, code string, loc *protocol.Location) pack.PackDiagnostic {
		return pack.PackDiagnostic{Pack: "java", Diagnostic: protocol.Diagnostic{Severity: sev, Code: code, Message: "x", Location: loc}}
	}
	const refusal, resolve = "java:unsupported", "java:resolve"
	cases := []struct {
		name string
		pe   pack.PlanError
		want bool
	}{
		{"all refused", pack.PlanError{Diagnostics: []pack.PackDiagnostic{diag(protocol.SeverityError, refusal, at("droid")), diag(protocol.SeverityError, refusal, at("lib")), diag(protocol.SeverityWarning, resolve, nil)}}, true},
		{"one refused", pack.PlanError{Diagnostics: []pack.PackDiagnostic{diag(protocol.SeverityError, refusal, at("droid"))}}, false},
		{"all failed to resolve", pack.PlanError{Diagnostics: []pack.PackDiagnostic{diag(protocol.SeverityError, resolve, at("droid")), diag(protocol.SeverityError, resolve, at("lib"))}}, false},
		{"refused and a failure", pack.PlanError{Diagnostics: []pack.PackDiagnostic{diag(protocol.SeverityError, refusal, at("droid")), diag(protocol.SeverityError, refusal, at("lib")), diag(protocol.SeverityError, resolve, at("lib"))}}, false},
		{"a refusal naming no manifest", pack.PlanError{Diagnostics: []pack.PackDiagnostic{diag(protocol.SeverityError, refusal, at("droid")), diag(protocol.SeverityError, refusal, nil)}}, false},
		{"a problem", pack.PlanError{Problems: []string{"x"}, Diagnostics: []pack.PackDiagnostic{diag(protocol.SeverityError, refusal, at("droid")), diag(protocol.SeverityError, refusal, at("lib"))}}, false},
	}
	for _, c := range cases {
		if got := everyMemberRefused(&c.pe, members); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	for code, want := range map[string]bool{"java:unsupported": true, "core:unsupported": true, "unsupported": false, "java:resolve": false, "": false} {
		if protocol.IsRefusal(code) != want {
			t.Errorf("IsRefusal(%q) = %v", code, !want)
		}
	}
}
