package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/agents"
	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/ci"
	"jumpkick.build/jk/internal/ownwrite"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/releasetree"
	"jumpkick.build/jk/internal/tui"
	"jumpkick.build/jk/internal/workspace"
	"jumpkick.build/jk/protocol"
)

// A jk-lock.toml jkd cannot read (another tool's format, or another jk version's) is never
// overwritten by a build; a missing one and jkd's own are written, and jk lock (replace) writes
// over a foreign one, as its error says to.
func TestLockStateLeavesForeignLockAlone(t *testing.T) {
	plan := &pack.Plan{Locks: map[string]json.RawMessage{"java": json.RawMessage(`{"members":{"a":{}}}`)}}
	const foreign = "version = 1\n\n[[artifact]]\nname = \"a:b:jar:\"\n"
	cases := []struct {
		name    string
		content string // "" means no file
		replace bool
		wrote   bool
		errPart string
	}{
		{name: "missing", wrote: true},
		{name: "foreign", content: foreign},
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
			wrote, err := ls.write(plan, false)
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

// A lock that does not parse names no form, whatever its text says: an unresolved merge's form
// line is not read, no job writes it (stamping or not, frozen or not), and every job warns, naming
// its first bad line and jk lock; jk lock replaces it.
func TestLockStateBrokenLock(t *testing.T) {
	next := strconv.Itoa(release.Form + 1)
	conflict := "# jk-lock.toml: written by jk.\n<<<<<<< HEAD\nform = 1\n=======\nform = " + next + "\n>>>>>>> other\n"
	for _, c := range []struct {
		name, text, line string
		at               int
	}{
		{"conflict markers", conflict, "<<<<<<< HEAD", 2},
		{"a TOML error", "# h\nform = 1\n[inputs\n", "[inputs", 3},
		{"a key this jk does not know at its form", "form = " + strconv.Itoa(release.Form) + "\nmystery = 1\n", "mystery = 1", 2},
	} {
		for _, frozen := range []string{"", "CI=true"} {
			t.Run(c.name+"/"+frozen, func(t *testing.T) {
				dir := t.TempDir()
				file := filepath.Join(dir, workspace.LockName)
				if err := os.WriteFile(file, []byte(c.text), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, workspace.ManifestName), nil, 0o644); err != nil {
					t.Fatal(err)
				}
				ls := &lockState{file: file, frozen: frozen, owned: true}
				ls.readFile()
				if ls.form != 0 || ls.foreign == nil || ls.needsForm() || ls.refusal("9.9.9") != nil {
					t.Fatalf("form %d, foreign %v, needsForm %v, refusal %v", ls.form, ls.foreign, ls.needsForm(), ls.refusal("9.9.9"))
				}
				d := ls.brokenWarning()
				if d == nil || d.Severity != protocol.SeverityWarning || !strings.Contains(d.Message, fmt.Sprintf("at line %d (%s)", c.at, c.line)) ||
					!strings.Contains(d.Message, "resolve it or run jk lock") || strings.Contains(d.Message, "form 1") {
					t.Fatalf("warning %+v", d)
				}
				plan := &pack.Plan{Locks: map[string]json.RawMessage{"java": json.RawMessage(`{"a":1}`)}}
				p := &Pipeline{}
				p.settleLock(context.Background(), dir, ls, plan, true, func(d protocol.Diagnostic) { t.Errorf("diagnostic %+v", d) }, func() { t.Errorf("wrote a lock") })
				if got, _ := os.ReadFile(file); string(got) != c.text {
					t.Fatalf("the lock was written:\n%s", got)
				}
				ls.replace = true
				if ls.brokenWarning() != nil {
					t.Errorf("jk lock warns of the lock it replaces")
				}
				if wrote, err := ls.write(plan, true); !wrote || err != nil {
					t.Fatalf("jk lock: wrote %v, %v", wrote, err)
				}
			})
		}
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
	sec := json.RawMessage(`{"members":{"a":{}}}`)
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
			wrote, err := ls.write(c.plan, false)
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

// The section of a pack that builds no member any more goes with the next jk lock, whatever packs
// are left to answer; no other job touches it.
func TestLockDropsThePackOfNoMember(t *testing.T) {
	x, gone := json.RawMessage(`{"a":1}`), json.RawMessage(`{"b":1}`)
	for _, lock := range []bool{true, false} {
		ls := &lockState{replace: lock, inputs: map[string]string{"core": "c", "x": "in"},
			lock: &workspace.Lock{Packs: map[string]json.RawMessage{"x": x, "gone": gone}, Inputs: map[string]string{"x": "in", "gone": "old"}}}
		l, moved := ls.sections(&pack.Plan{Locks: map[string]json.RawMessage{"x": x}})
		if _, held := l.Packs["gone"]; held == lock || moved != lock || l.Inputs["gone"] == "" != lock || len(l.Packs["x"]) == 0 {
			t.Errorf("jk lock %v: packs %s inputs %v moved %v", lock, l.Packs, l.Inputs, moved)
		}
		if len(ls.lock.Packs) != 2 {
			t.Error("the lock as read changed")
		}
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

// The lock's form (docs/design/project-form.md), through settleLock, the one writer: a job brings a
// lock that names an older form or none to this jk's form, and writes a first lock where the root
// has a jk.toml, even when no pack locked anything; a lock of this form that nothing moved is left
// alone; a newer form refuses the job before it plans, wherever its form line is. Where jk may not
// write (CI, or updates off in the environment or the home's config.toml) a record it reads as it
// is runs and nothing is written, with an info note naming the cause, unless the job is the write
// itself (jk lock). The wiring beside the lock moves with it, or neither does.
func TestLockStateForm(t *testing.T) {
	cur := strconv.Itoa(release.Form)
	this := "# h\nform = " + cur + "\n"
	none := "# h\n"
	newer := "# h\nform = " + strconv.Itoa(release.Form+1) + "\n[future]\nx = 1\n"
	newerPast := "# h\n" + strings.Repeat("# padding padding padding padding padding padding padding\n", 30) + "form = " + strconv.Itoa(release.Form+1) + "\n"
	foreign := "version = 1\n\n[[artifact]]\nname = \"a:b:jar:\"\n"
	olderGuide := "# notes\n\n" + agents.BeginPrefix + " -->\nx\n" + agents.End + "\n"
	thisGuide := "# notes\n\n" + agents.Begin + "\nx\n" + agents.End + "\n"
	newerGuide := "# notes\n\n" + agents.BeginAt(release.Form+1) + "\nx\n" + agents.End + "\n"
	unmarked := "# notes\n\nx\n"
	twoBegins := olderGuide + agents.BeginPrefix + " -->\n"
	fenced := "# notes\n\n```\n" + agents.BeginPrefix + " -->\nx\n" + agents.End + "\n```\n"
	badForm := "# notes\n\n" + agents.BeginPrefix + " form=abc -->\nx\n" + agents.End + "\n"
	onCI := map[string]string{"CI": "true"}
	off := map[string]string{"JK_AUTO_UPDATE": "0"}
	type formCase struct {
		name     string
		content  string // "" means no file
		owned    bool   // the root has a jk.toml
		env      map[string]string
		config   string // the jk home's config.toml
		explicit bool   // jk lock
		guide    string // AGENTS.md
		rewire   error  // what the wiring's regeneration fails with
		alone    bool   // the wiring is regenerated with no lock beside it
		busy     bool   // the regeneration leaves the marker older (another jk held the root)
		offNote  bool   // the note is the off switch's notice naming jk agents
		notNote  string // what no note may say
		fact     string // the info fact the job says of a wiring it leaves
		wrote    bool   // the lock was written
		stamped  bool   // at this jk's form
		notice   string // the form notice names
		refused  string
		note     string
		warning  string
	}
	cases := []formCase{
		{name: "this form, nothing moved", content: this, owned: true},
		{name: "no form is brought to this form", content: none, owned: true, wrote: true, stamped: true, notice: "rewrote jk-lock.toml for"},
		{name: "no form without a jk.toml (a pack's lock)", content: none, wrote: true, stamped: true, notice: "rewrote jk-lock.toml for"},
		{name: "no lock, jk.toml: a first lock", owned: true, wrote: true, stamped: true},
		{name: "no lock, no jk.toml: nothing", owned: false},
		{name: "newer form refuses", content: newer, owned: true, refused: "reads form " + cur + " at most"},
		{name: "newer form past the head refuses", content: newerPast, owned: true, refused: "reads form " + cur + " at most"},
		{name: "newer form refuses on CI too", content: newer, env: onCI, refused: "at most"},
		{name: "no form on CI: read as it is, nothing written", content: none, owned: true, env: onCI, note: "names no form; jk reads it as it is and writes nothing by itself here: CI=true"},
		{name: "no form with updates off", content: none, owned: true, env: off, note: "auto-update is off (JK_AUTO_UPDATE)"},
		{name: "no form with updates off in config.toml", content: none, owned: true, config: "[config]\nauto-update = false\n", note: "auto-update is off ("},
		{name: "the environment turns config.toml's off switch on", content: none, owned: true, env: map[string]string{"JK_AUTO_UPDATE": "1"}, config: "[config]\nauto-update = false\n", wrote: true, stamped: true, notice: "jk-lock.toml"},
		{name: "jk lock writes on CI", content: none, owned: true, env: onCI, explicit: true, wrote: true, stamped: true, notice: "jk-lock.toml"},
		{name: "jk lock writes with updates off", owned: true, env: off, explicit: true, wrote: true, stamped: true},
		{name: "no lock on CI: nothing written", owned: true, env: onCI, note: "is missing, and jk writes none by itself here: CI=true"},
		{name: "this form on CI is fine", content: this, owned: true, env: onCI},
		{name: "no lock and no jk.toml on CI is fine", env: onCI},
		{name: "foreign stays foreign", content: foreign, owned: true},
		{name: "the wiring moves with the lock", content: none, owned: true, guide: olderGuide, wrote: true, stamped: true, notice: "rewrote jk-lock.toml, AGENTS.md for"},
		// V1: a regeneration that left the marker older moved nothing: the lock keeps its form.
		{name: "a wiring another jk held past the wait keeps the lock's form", content: none, owned: true, guide: olderGuide, busy: true, fact: agents.BusyFact},
		{name: "no lock, no jk.toml: a wiring another jk held stays", guide: olderGuide, busy: true, fact: agents.BusyFact},
		{name: "a wiring that cannot be written keeps the lock too", content: none, owned: true, guide: olderGuide, rewire: errors.New(".claude/settings.json cannot be written (its directory: permission denied)"),
			warning: ".claude/settings.json cannot be written (its directory: permission denied): fix it, then build", fact: "jk changed .mcp.json (wrote or removed) before the write that failed"},
		{name: "on CI the wiring stays too", content: none, owned: true, guide: olderGuide, env: onCI, note: "names no form", notNote: agents.GuideFile},
		{name: "with updates off the wiring stays, and jk agents is named", content: none, owned: true, guide: olderGuide, env: off, note: "AGENTS.md is at form 0 and auto-update is off (JK_AUTO_UPDATE): jk agents brings the wiring to form", offNote: true},
		{name: "a lock of this form vouches: an older marker beside it is not read", content: this, owned: true, guide: olderGuide},
		{name: "with updates off a lock of this form vouches too: no notice of the marker", content: this, owned: true, guide: olderGuide, env: off},
		{name: "no lock, jk.toml, on CI: the lock's note alone", owned: true, guide: olderGuide, env: onCI, note: "is missing", notNote: agents.GuideFile},
		// A root with no lock and no jk.toml (a go.mod or a package.json alone): the marker is the
		// record, and an older wiring moves alone; no lock is made to carry the form.
		{name: "no lock, no jk.toml: an older wiring moves alone", guide: olderGuide, alone: true, notice: "rewrote AGENTS.md for"},
		{name: "no lock, no jk.toml: a wiring that cannot be written stays", guide: olderGuide, rewire: errors.New(".claude/settings.json cannot be written (its directory: permission denied)"),
			warning: ".claude/settings.json cannot be written (its directory: permission denied): fix it, then build", fact: "jk changed .mcp.json (wrote or removed) before the write that failed"},
		{name: "no lock, no jk.toml: on CI the wiring stays", guide: olderGuide, env: onCI, note: "AGENTS.md is at form 0; jk reads it as it is and writes nothing by itself here: CI=true"},
		{name: "no lock, no jk.toml: with updates off the wiring stays, and jk agents is named", guide: olderGuide, env: off, note: "AGENTS.md is at form 0 and auto-update is off (JK_AUTO_UPDATE): jk agents brings the wiring to form", offNote: true},
		{name: "no lock, no jk.toml: CI with the off switch is CI's: an info fact naming the switch", guide: olderGuide, env: map[string]string{"CI": "true", "JK_AUTO_UPDATE": "0"}, note: "writes nothing by itself here: auto-update is off (JK_AUTO_UPDATE)", notNote: "jk agents"},
		{name: "jk.toml, CI with the off switch: nothing of the wiring", content: none, owned: true, guide: olderGuide, env: map[string]string{"CI": "true", "JK_AUTO_UPDATE": "0"}, note: "names no form", notNote: agents.GuideFile},
		{name: "no lock, no jk.toml: another CI's variable freezes too", guide: olderGuide, env: map[string]string{"TF_BUILD": "True"}, note: "writes nothing by itself here: TF_BUILD=True"},
		{name: "no lock, no jk.toml: a wiring of this form on CI says nothing", guide: thisGuide, env: onCI},
		{name: "no lock, no jk.toml: two begin markers are left, a fact", guide: twoBegins, fact: "holds 2 <!-- BEGIN:jumpkick --> and 1"},
		{name: "no lock, no jk.toml: a marker quoted in a code block is left, a fact", guide: fenced, fact: "quotes jk's marker at line 4"},
		{name: "no lock, no jk.toml: a form that is not a number is left, a fact", guide: badForm, fact: `names form "abc"`},
		{name: "no lock, no jk.toml: a newer wiring is left, a fact", guide: newerGuide, fact: "newer than this jk's"},
		{name: "no lock, no jk.toml: jk lock moves the wiring on CI", guide: olderGuide, env: onCI, explicit: true, alone: true, notice: "rewrote AGENTS.md for"},
		{name: "no lock, no jk.toml: a wiring of this form stays", guide: thisGuide},
		{name: "no lock, no jk.toml: a newer wiring is left alone on CI, unsaid", guide: newerGuide, env: onCI},
		{name: "no lock, no jk.toml: markers taken out are no wiring", guide: unmarked},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir, home := t.TempDir(), t.TempDir()
			if c.config != "" {
				writeFiles(t, home, map[string]string{"config.toml": c.config})
			}
			if c.guide != "" {
				writeFiles(t, dir, map[string]string{agents.GuideFile: c.guide})
			}
			file := filepath.Join(dir, workspace.LockName)
			if c.content != "" {
				writeFiles(t, dir, map[string]string{workspace.LockName: c.content})
			}
			p := &Pipeline{cfg: Config{Version: "test"}}
			var rewired []string
			p.SetRewire(func(_ context.Context, root string) (Rewired, error) {
				rewired = append(rewired, root)
				if c.rewire != nil {
					// Written before the failed write: a fact for agents, never the notice's (Y1).
					return Rewired{Files: []string{".mcp.json"}, Facts: []string{agents.WrittenFact([]string{".mcp.json"})}, Wrote: []protocol.FileWrite{{Path: ".mcp.json"}}}, c.rewire
				}
				if c.busy {
					return Rewired{Facts: []string{agents.BusyFact}}, nil // the marker stays older
				}
				return Rewired{Files: stampWiring(t, root)}, nil
			})
			frozen, _ := release.UpdatesOff(home, func(k string) (string, bool) { v, ok := c.env[k]; return v, ok })
			ls := &lockState{file: file, owned: c.owned, explicit: c.explicit, frozen: frozen, ci: ci.Name(func(k string) string { return c.env[k] })}
			ls.readFile()
			err := ls.refusal("test")
			if c.refused != "" {
				if err == nil || !strings.Contains(err.Error(), c.refused) {
					t.Fatalf("refusal %v, want it to say %q", err, c.refused)
				}
				return
			}
			if err != nil {
				t.Fatalf("refused: %v", err)
			}
			wn, notice := ls.wiringNote(dir)
			if n := ls.absentNote() + wn; c.note == "" && n != "" || !strings.Contains(n, c.note) || c.notNote != "" && strings.Contains(n, c.notNote) {
				t.Fatalf("note %q, want %q", n, c.note)
			}
			if notice != c.offNote {
				t.Errorf("the wiring's note is a notice: %v, want %v", notice, c.offNote)
			}
			var diags []protocol.Diagnostic
			first := false
			wrote, _ := p.settleLock(context.Background(), dir, ls, &pack.Plan{}, true, func(d protocol.Diagnostic) { diags = append(diags, d) }, func() { first = true })
			if wrote != c.wrote {
				t.Fatalf("wrote %v, want %v (%v)", wrote, c.wrote, diags)
			}
			var notices, warnings, infos []string
			for _, d := range diags {
				switch d.Severity {
				case protocol.SeverityNotice:
					notices = append(notices, d.Message)
				case protocol.SeverityWarning:
					warnings = append(warnings, d.Message)
				case protocol.SeverityInfo:
					infos = append(infos, d.Message)
				}
			}
			if c.fact == "" && len(infos) > 0 || c.fact != "" && (len(infos) != 1 || !strings.Contains(infos[0], c.fact) || strings.Contains(infos[0], "AGENTS.md: AGENTS.md")) {
				t.Errorf("facts %q, want one saying %q", infos, c.fact)
			}
			if c.notice == "" && len(notices) > 0 || c.notice != "" && (len(notices) != 1 || !strings.Contains(notices[0], c.notice)) {
				t.Errorf("notices %q, want one saying %q", notices, c.notice)
			}
			if c.warning == "" && len(warnings) > 0 || c.warning != "" && (len(warnings) != 1 || !strings.Contains(warnings[0], c.warning)) {
				t.Errorf("warnings %q, want one saying %q", warnings, c.warning)
			}
			if first != (c.wrote && c.content == "") {
				t.Errorf("first-lock note %v", first)
			}
			if (len(rewired) > 0) != (c.guide != "" && (c.stamped || c.rewire != nil || c.alone || c.busy)) {
				t.Errorf("rewired %v", rewired)
			}
			got, _ := os.ReadFile(file)
			// The outcome's list: what the regeneration wrote, one that failed too, and the lock with
			// its bytes before and after.
			var want []protocol.FileWrite
			if c.rewire != nil {
				want = append(want, protocol.FileWrite{Path: ".mcp.json"})
			}
			if string(got) != c.content {
				w := protocol.FileWrite{Path: file, After: sumHex(got)}
				if c.content != "" {
					w.Before = sumHex([]byte(c.content))
				}
				want = append(want, w)
			}
			if !slices.Equal(ls.wrote, want) {
				t.Errorf("wrote %v, want %v", ls.wrote, want)
			}
			switch {
			case c.stamped:
				if form, _, _ := workspace.ReadForm(file); form != release.Form {
					t.Fatalf("written at form %d:\n%s", form, got)
				}
			case c.content != "" && string(got) != c.content:
				t.Fatalf("the lock changed:\n%s", got)
			case c.content == "" && len(got) > 0:
				t.Fatalf("a lock was written:\n%s", got)
			}
		})
	}
}

// The one writer never puts a lower form over a higher one, whoever asks.
func TestWriteLockFileKeepsAHigherForm(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, workspace.LockName)
	higher := "# h\n" + strings.Repeat("# padding padding padding padding padding padding padding\n", 30) + "form = " + strconv.Itoa(release.Form+1) + "\n"
	writeFiles(t, dir, map[string]string{workspace.LockName: higher})
	if err := writeLockFile("", file, &workspace.Lock{Form: release.Form}); err == nil || !strings.Contains(err.Error(), "left as it is") {
		t.Fatalf("wrote over a higher form: %v", err)
	}
	if got, _ := os.ReadFile(file); string(got) != higher {
		t.Fatalf("the lock changed:\n%s", got)
	}
}

// The lock's write is noted as jk's own (ownwrite) only when it lands: a refusal (a higher form)
// and a write that fails leave no record for a watch to excuse a later edit with.
func TestWriteLockFileNotesOnlyALandedWrite(t *testing.T) {
	higher := "form = " + strconv.Itoa(release.Form+1) + "\n"
	for _, tc := range []struct {
		name   string
		before func(t *testing.T, file string)
		landed bool
	}{
		{"a higher form is left", func(t *testing.T, file string) {
			if err := os.WriteFile(file, []byte(higher), 0o644); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"the write fails", func(t *testing.T, file string) {
			if err := os.MkdirAll(filepath.Join(file, "in-the-way"), 0o755); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"the write lands", func(*testing.T, string) {}, true},
		{"the write lands, its directory's sync fails", func(t *testing.T, _ string) {
			keep := writeDurable
			t.Cleanup(func() { writeDurable = keep })
			writeDurable = func(path string, data []byte, perm os.FileMode) error {
				if err := cas.WriteFileAtomic(path, data, perm); err != nil {
					return err
				}
				return errors.New("sync failed")
			}
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, dir := t.TempDir(), t.TempDir()
			file := filepath.Join(dir, workspace.LockName)
			tc.before(t, file)
			err := writeLockFile(home, file, &workspace.Lock{Form: release.Form})
			if (err == nil) != tc.landed && !strings.Contains(fmt.Sprint(err), "sync failed") {
				t.Fatalf("write: %v", err)
			}
			recs, _ := os.ReadDir(filepath.Join(home, ownwrite.Dir))
			if !tc.landed && len(recs) != 0 {
				t.Errorf("%d records left for a write that did not land", len(recs))
			}
			if tc.landed && !ownwrite.Mine(home, file) {
				t.Error("a landed write has no record")
			}
		})
	}
}

// stampWiring is a regeneration's write, for a test's Rewire: root's AGENTS.md marker brought to
// this jk's form; the files it rewrote.
func stampWiring(t *testing.T, root string) []string {
	t.Helper()
	path := filepath.Join(root, agents.GuideFile)
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	text := string(b)
	if i := strings.Index(text, agents.BeginPrefix); i >= 0 {
		j := strings.Index(text[i:], "-->")
		text = text[:i] + agents.Begin + text[i+j+len("-->"):]
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return []string{agents.GuideFile}
}

// The warning of a wiring jk could not rewrite is read on every job until the person acts on it:
// it fits a hint's width.
func TestRewireFailedFitsAHint(t *testing.T) {
	msg := rewireFailed(errors.New("AGENTS.md cannot be written (permission denied)"), "build")
	if !tui.HintFits(msg) {
		t.Errorf("%q is wider than a hint", msg)
	}
}

// A stopped regeneration warns a person once per daemon and root: the same stop again is info
// (the agents' channels carry it every time), another file or cause is a warning again, and so is
// the same stop after a regeneration ran (Z1).
func TestRewireStopWarnsOncePerCause(t *testing.T) {
	dir := t.TempDir()
	p := &Pipeline{cfg: Config{Version: "test"}}
	var stop error
	p.SetRewire(func(_ context.Context, root string) (Rewired, error) {
		if stop == nil {
			return Rewired{Files: stampWiring(t, root)}, nil
		}
		return Rewired{}, stop
	})
	job := func(cause error) protocol.Severity {
		t.Helper()
		writeFiles(t, dir, map[string]string{agents.GuideFile: "# n\n\n" + agents.BeginPrefix + " -->\nx\n" + agents.End + "\n"})
		stop = cause
		var sev protocol.Severity
		ls := &lockState{file: filepath.Join(dir, workspace.LockName)}
		ls.readFile()
		p.settleLock(context.Background(), dir, ls, &pack.Plan{}, true, func(d protocol.Diagnostic) {
			if d.Code == FormCode && strings.HasSuffix(d.Message, ": fix it, then build") {
				sev = d.Severity
			}
		}, func() {})
		return sev
	}
	ro := errors.New(".mcp.json cannot be written (permission denied)")
	for i, tc := range []struct {
		cause error
		want  protocol.Severity
	}{
		{ro, protocol.SeverityWarning},
		{ro, protocol.SeverityInfo},
		{errors.New(".mcp.json: not strict JSON (x); edit it by hand"), protocol.SeverityWarning},
		{errors.New(".mcp.json: not strict JSON (x); edit it by hand"), protocol.SeverityInfo},
		{nil, ""},
		// The stop the daemon warned of last: after a regeneration ran it is news again (M10).
		{errors.New(".mcp.json: not strict JSON (x); edit it by hand"), protocol.SeverityWarning},
	} {
		if got := job(tc.cause); got != tc.want {
			t.Errorf("job %d: %q, want %q", i+1, got, tc.want)
		}
	}
	if msg := rewireFailed(errors.New(".mcp.json: not strict JSON (x); edit it by hand"), "build"); msg != ".mcp.json: not strict JSON (x): fix it, then build" {
		t.Errorf("%q", msg)
	}
	two := errors.Join(errors.New(".mcp.json: not strict JSON (x); edit it by hand"), errors.New(".claude/settings.json: not strict JSON (y); edit it by hand"))
	if msg := rewireFailed(two, "build"); msg != ".mcp.json: not strict JSON (x): fix it, then build\n.claude/settings.json: not strict JSON (y): fix it, then build" {
		t.Errorf("two files: %q", msg)
	}
	if msg := rewireFailed(two, "run jk lock"); msg != ".mcp.json: not strict JSON (x): fix it, then run jk lock\n.claude/settings.json: not strict JSON (y): fix it, then run jk lock" {
		t.Errorf("two files, for jk lock: %q", msg)
	}
	// A message carrying its own remedy keeps it (a listed file holding jk's entry jk cannot take out).
	own := "conf/x.jsonc: it holds jk's entry, which jk cannot take out (not strict JSON (x)); take jk's entry out by hand, or take the file out of the files= list in AGENTS.md's begin marker, then build"
	if msg := rewireFailed(errors.New(own), "build"); msg != own {
		t.Errorf("own remedy: %q", msg)
	}
	if msg := rewireFailed(errors.New(own), "run jk lock"); !strings.HasSuffix(msg, "begin marker, then run jk lock") {
		t.Errorf("own remedy, for jk lock: %q", msg)
	}
}

// staleLock is a lock of a form before release.ReadsSince, as such a jk wrote it: a toolchain a
// verb pinned, a git dependency's commit, and a pack's section.
func staleLock() string {
	return "form = " + strconv.Itoa(release.ReadsSince-1) + "\n\n[inputs]\nx = \"sha256:" + strings.Repeat("a", 64) + "\"\n\n" +
		"[[toolchain]]\nkind = \"acmert\"\ntoolchain = \"toolchain:acmert:3.1\"\nversion = \"3.1\"\n\n" +
		"[[source]]\nname = \"lib\"\ngit = \"file:///r/lib\"\nref = \"tag:v1\"\ncommit = \"" + strings.Repeat("a", 40) + "\"\n\n" +
		"[pack.x.members]\n\"a\" = \"\"\"\nversion = 1\n\"\"\"\n"
}

// A job that writes a lock over one it did not read says so in one warning, whichever verb it is:
// nothing of the old one is kept, a toolchain pinned by hand included. jk lock that cannot write
// it fails naming the file in the way; any other job goes on, naming jk lock.
func TestALockNotReadIsSaid(t *testing.T) {
	stale := staleLock()
	older := "# n\n\n" + agents.BeginPrefix + " -->\nx\n" + agents.End + "\n"
	strict := errors.New(".mcp.json: not strict JSON (a // comment); edit it by hand")
	was := fmt.Sprintf("jk-lock.toml was at form %d, which this jk does not read: every version was chosen anew; run jk toolchain pin again for what it pinned", release.ReadsSince-1)
	unread := fmt.Sprintf("the lock was not written: jk-lock.toml is at form %d, older than any this jk reads, so jk resolved without it: run jk lock", release.ReadsSince-1)
	for _, c := range []struct {
		name     string
		content  string
		explicit bool
		noMove   bool
		rewire   error // what stops the wiring's regeneration
		busy     bool  // it leaves the marker older
		full     bool  // the lock cannot be written
		wrote    bool
		warnings []string
		err      string
	}{
		{name: "a build", content: stale, wrote: true, warnings: []string{was}},
		{name: "jk lock", content: stale, explicit: true, wrote: true, warnings: []string{was}},
		{name: "jk lock over a lock that does not parse", content: "<<<<<<< HEAD\n" + stale, explicit: true, wrote: true,
			warnings: []string{strings.Replace(was, was[len("jk-lock.toml "):strings.Index(was, ":")], "did not parse", 1)}},
		{name: "a build, the old lock holding a form line and inputs", content: "form = " + strconv.Itoa(release.ReadsSince-1) + "\n\n[inputs]\nx = \"sha256:0\"\n", wrote: true},
		{name: "a lock of this form", content: "form = " + strconv.Itoa(release.Form) + "\n", wrote: true},
		{name: "no lock", wrote: true},
		{name: "the IDE sync", content: stale, noMove: true, warnings: []string{unread}},
		{name: "a build, a wiring file in the way", content: stale, rewire: strict,
			warnings: []string{".mcp.json: not strict JSON (a // comment): fix it, then build", unread}},
		{name: "jk lock, a wiring file in the way", content: stale, explicit: true, rewire: strict,
			err: "jk-lock.toml was not written: .mcp.json: not strict JSON (a // comment): fix it, then run jk lock"},
		{name: "jk lock, another jk rewriting the wiring", content: stale, explicit: true, busy: true,
			err: "jk-lock.toml was not written: " + agents.BusyFact + "; the agent wiring in AGENTS.md stays at an older form: run jk agents, then jk lock"},
		{name: "jk lock, a full disk", content: stale, explicit: true, full: true, err: "jk-lock.toml was not written: no space left"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{agents.GuideFile: older}
			if c.content != "" {
				files[workspace.LockName] = c.content
			}
			writeFiles(t, dir, files)
			if c.full {
				keep := writeDurable
				t.Cleanup(func() { writeDurable = keep })
				writeDurable = func(string, []byte, os.FileMode) error { return errors.New("no space left") }
			}
			p := &Pipeline{cfg: Config{Version: "test"}}
			p.SetRewire(func(_ context.Context, root string) (Rewired, error) {
				if c.rewire != nil {
					return Rewired{}, c.rewire
				}
				if c.busy {
					return Rewired{Facts: []string{agents.BusyFact}}, nil
				}
				return Rewired{Files: stampWiring(t, root)}, nil
			})
			ls := &lockState{home: t.TempDir(), file: filepath.Join(dir, workspace.LockName), owned: true, explicit: c.explicit, replace: c.explicit,
				inputs: map[string]string{"x": "sha256:" + strings.Repeat("b", 64)}, packMembers: map[string][]string{}}
			ls.readFile()
			var warnings []string
			wrote, err := p.settleLock(context.Background(), dir, ls, &pack.Plan{Locks: map[string]json.RawMessage{"x": json.RawMessage(`{"a":1}`)}}, !c.noMove,
				func(d protocol.Diagnostic) {
					if d.Severity == protocol.SeverityWarning {
						warnings = append(warnings, d.Message)
					}
				}, func() {})
			if wrote != c.wrote || (err == nil) != (c.err == "") || err != nil && err.Error() != c.err {
				t.Fatalf("wrote %v, %v; want %v, %q", wrote, err, c.wrote, c.err)
			}
			if !slices.Equal(warnings, c.warnings) {
				t.Errorf("warnings\n%q, want\n%q", warnings, c.warnings)
			}
			got, _ := os.ReadFile(ls.file)
			if (string(got) == c.content) == c.wrote {
				t.Errorf("the lock:\n%s", got)
			}
			if c.wrote {
				if l, err := workspace.ReadLock(ls.file); err != nil || l.Form != release.Form || len(l.Toolchains)+len(l.Sources) > 0 {
					t.Errorf("the lock written (%v):\n%s", err, got)
				}
			}
		})
	}
}

// The pins of a lock no job reads bind nothing, for a shell or a question about them either, and
// where they are asked for a note says why there are none.
func TestReadLockAsJob(t *testing.T) {
	row := "[[toolchain]]\nkind = \"acmert\"\ntoolchain = \"toolchain:acmert:3.1\"\nversion = \"3.1\"\n"
	for _, c := range []struct {
		name, text string
		pins, form int
		bad        bool
	}{
		{"none", "", 0, 0, false},
		{"this form", "form = " + strconv.Itoa(release.Form) + "\n" + row, 1, 0, false},
		{"no form", row, 1, 0, false},
		{"older, its rows still of a known shape", "form = " + strconv.Itoa(release.ReadsSince-1) + "\n" + row, 0, release.ReadsSince - 1, false},
		{"older, of a shape unknown now", "form = " + strconv.Itoa(release.ReadsSince-1) + "\nmystery = 1\n" + row, 0, release.ReadsSince - 1, false},
		{"newer", "form = " + strconv.Itoa(release.Form+1) + "\n" + row, 0, release.Form + 1, false},
		{"broken", "<<<<<<< HEAD\n" + row, 0, 0, true},
	} {
		file := filepath.Join(t.TempDir(), workspace.LockName)
		if c.text != "" {
			writeFiles(t, filepath.Dir(file), map[string]string{workspace.LockName: c.text})
		}
		l, form, err := readLockAsJob(file)
		pins := 0
		if l != nil {
			pins = len(l.Toolchains)
		}
		if pins != c.pins || form != c.form || (err != nil) != c.bad {
			t.Errorf("%s: %d pins, form %d, %v", c.name, pins, form, err)
		}
		if form > 0 && !tui.HintFits(unreadPinsNote(form)) {
			t.Errorf("%q does not fit a hint", unreadPinsNote(form))
		}
	}
	if !tui.HintFits(brokenPinsNote) {
		t.Errorf("%q does not fit a hint", brokenPinsNote)
	}
}

// The warning of a replaced lock says what is lost and no more: every version only where every
// member was resolved, a few of the others by name, all of them in its data.
func TestReplacedWarning(t *testing.T) {
	members := func(ids ...string) map[string]pack.PlannedMember {
		out := map[string]pack.PlannedMember{}
		for _, id := range ids {
			out[id] = pack.PlannedMember{}
		}
		return out
	}
	five := []string{"a", "b", "c", "d", "e"}
	for _, c := range []struct {
		name       string
		rows, pins bool
		planned    []string
		want       string
	}{
		{"nothing held", false, false, five, ""},
		{"rows, every member", true, false, five, "every version was chosen anew"},
		{"rows, some members", true, false, five[:4], "each version of a, b, c and 1 more was chosen anew, and the other members' will be"},
		{"rows, one member", true, true, five[:1], "each version of a was chosen anew, and the other members' will be; run jk toolchain pin again for what it pinned"},
		{"pins alone", false, true, five, "run jk toolchain pin again for what it pinned"},
	} {
		ls := &lockState{stale: true, form: 1, lostRows: c.rows, lostPins: c.pins, packMembers: map[string][]string{"x": five}}
		d := ls.replacedWarning(&pack.Plan{Locks: map[string]json.RawMessage{"x": json.RawMessage(`{}`)}, Members: members(c.planned...)})
		if c.want == "" {
			if d != nil {
				t.Errorf("%s: %+v", c.name, d)
			}
			continue
		}
		if d == nil || d.Message != "jk-lock.toml was at form 1, which this jk does not read: "+c.want {
			t.Errorf("%s: %+v, want %q", c.name, d, c.want)
			continue
		}
		if c.rows && !slices.Equal(d.Members(), c.planned) {
			t.Errorf("%s: its data has %v", c.name, d.Members())
		}
	}
}

// A job of two passes (jk guard formats first) says each thing about the lock once.
func TestSaidOnce(t *testing.T) {
	var got []string
	emit := saidOnce(func(e protocol.JobEvent) { got = append(got, e.(*protocol.DiagnosticEvent).Diagnostic.Message) })
	for _, d := range []protocol.Diagnostic{{Code: LockCode, Message: "broken"}, {Code: "x", Message: "twice"}, {Code: LockCode, Message: "broken"},
		{Code: "x", Message: "twice"}, {Code: LockCode, Message: "moved"}} {
		emit(&protocol.DiagnosticEvent{Diagnostic: d})
	}
	if want := []string{"broken", "twice", "twice", "moved"}; !slices.Equal(got, want) {
		t.Errorf("said %q, want %q", got, want)
	}
}

// What stops a manifest's edit, and jk update: a lock the job after it would not write over.
func TestEditableLock(t *testing.T) {
	broken := "jk-lock.toml does not parse at line 1 (<<<<<<< HEAD): resolve it, or run jk lock (for the whole workspace) to write it again"
	for _, c := range []struct {
		name, text, frozen string
		update             bool
		want               string
	}{
		{name: "none"},
		{name: "this form", text: "form = " + strconv.Itoa(release.Form) + "\n"},
		{name: "older", text: staleLock()},
		{name: "older, updates off", text: staleLock(), frozen: "auto-update is off (JK_AUTO_UPDATE)", want: "Run jk lock with jk test"},
		{name: "older, updates off, jk update", text: staleLock(), frozen: "auto-update is off (JK_AUTO_UPDATE)", update: true},
		{name: "older, on a CI", text: staleLock(), frozen: "CI=true", want: "Run jk lock with jk test"},
		{name: "older, on a CI, jk update", text: staleLock(), frozen: "CI=true", update: true},
		{name: "newer, jk update", text: "form = " + strconv.Itoa(release.Form+1) + "\n", update: true, want: "reads form"},
		{name: "a merge's", text: "<<<<<<< HEAD\n", want: broken},
		{name: "a merge's, jk update", text: "<<<<<<< HEAD\n", update: true, want: broken},
	} {
		ls := &lockState{file: filepath.Join(t.TempDir(), workspace.LockName), frozen: c.frozen}
		if c.text != "" {
			writeFiles(t, filepath.Dir(ls.file), map[string]string{workspace.LockName: c.text})
		}
		ls.readFile()
		err := ls.editable("test", c.update)
		if (err == nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// An IDE sync (settleLock without move) never regenerates the wiring, with or without a lock.
func TestSettleLockWithoutMoveLeavesTheWiring(t *testing.T) {
	for _, owned := range []bool{false, true} {
		dir := t.TempDir()
		writeFiles(t, dir, map[string]string{agents.GuideFile: "# n\n\n" + agents.BeginPrefix + " -->\nx\n" + agents.End + "\n"})
		p := &Pipeline{cfg: Config{Version: "test"}}
		p.SetRewire(func(context.Context, string) (Rewired, error) {
			t.Errorf("owned %v: rewired", owned)
			return Rewired{}, nil
		})
		ls := &lockState{file: filepath.Join(dir, workspace.LockName), owned: owned}
		ls.readFile()
		p.settleLock(context.Background(), dir, ls, &pack.Plan{}, false, func(d protocol.Diagnostic) { t.Errorf("diagnostic %+v", d) }, func() {})
	}
}

// A root with no jk.toml whose pack locks something (a native project alone) gets its first lock at this
// form in the job that regenerates its wiring: one job, one notice, no second move.
func TestFirstPackLockWithoutJkTomlIsAtThisForm(t *testing.T) {
	for _, wired := range []bool{false, true} {
		dir := t.TempDir()
		if wired {
			writeFiles(t, dir, map[string]string{agents.GuideFile: "# n\n\n" + agents.BeginPrefix + " -->\nx\n" + agents.End + "\n"})
		}
		p := &Pipeline{cfg: Config{Version: "test"}}
		p.SetRewire(func(_ context.Context, root string) (Rewired, error) {
			return Rewired{Files: stampWiring(t, root)}, nil
		})
		file := filepath.Join(dir, workspace.LockName)
		ls := &lockState{file: file, inputs: map[string]string{"x": "in"}, packMembers: map[string][]string{}}
		ls.readFile()
		var notices []string
		wrote, _ := p.settleLock(context.Background(), dir, ls, &pack.Plan{Locks: map[string]json.RawMessage{"x": json.RawMessage(`{"a":1}`)}}, true,
			func(d protocol.Diagnostic) {
				if d.Severity == protocol.SeverityNotice {
					notices = append(notices, d.Message)
				}
			}, func() {})
		if form, _, _ := workspace.ReadForm(file); !wrote || form != release.Form {
			t.Errorf("wired %v: wrote %v at form %d", wired, wrote, form)
		}
		if want := map[bool]int{false: 0, true: 1}[wired]; len(notices) != want {
			t.Errorf("wired %v: notices %q", wired, notices)
		}
	}
}

// The updates-off notice is said to a person once per daemon and root, then at info level.
func TestOffNoticeOncePerRoot(t *testing.T) {
	p := &Pipeline{}
	for i, want := range []protocol.Severity{protocol.SeverityNotice, protocol.SeverityInfo, protocol.SeverityInfo} {
		if got := p.offNotice("/w/a"); got != want {
			t.Errorf("%d: %s, want %s", i, got, want)
		}
	}
	if got := p.offNotice("/w/b"); got != protocol.SeverityNotice {
		t.Errorf("another root: %s", got)
	}
}

// A form move that took out what the wiring's list named and this jk no longer writes says so on
// its one notice line (a deleted file by its path, an entry by its file, what it left with why);
// the regeneration's fact naming every one reaches the agents' channels at info level.
func TestFormNoticeNamesWhatWasTakenOut(t *testing.T) {
	retired := []agents.FileChange{{File: ".old/jk.md", Change: agents.Deleted}, {File: ".old/mcp.json", Change: agents.Updated}}
	left := []string{".older/jk.md (edited by hand)"}
	fact := agents.RetiredFact(retired, left)
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{agents.GuideFile: "# n\n\n" + agents.BeginPrefix + " -->\nx\n" + agents.End + "\n"})
	p := &Pipeline{cfg: Config{Version: "test"}}
	p.SetRewire(func(_ context.Context, root string) (Rewired, error) {
		return Rewired{Files: stampWiring(t, root), Retired: retired, Left: left, Facts: []string{fact}}, nil
	})
	ls := &lockState{file: filepath.Join(dir, workspace.LockName), inputs: map[string]string{}, packMembers: map[string][]string{}}
	ls.readFile()
	var got []protocol.Diagnostic
	p.settleLock(context.Background(), dir, ls, &pack.Plan{}, true, func(d protocol.Diagnostic) { got = append(got, d) }, func() {})
	want := []protocol.Diagnostic{
		{Severity: protocol.SeverityInfo, Code: FormCode, Message: fact},
		{Severity: protocol.SeverityNotice, Code: FormCode, Message: "rewrote AGENTS.md for form " + strconv.Itoa(release.Form) +
			" (jk test), removed .old/jk.md, jk's entry in .old/mcp.json, left .older/jk.md (edited by hand): commit them"},
	}
	if fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
		t.Errorf("diagnostics\n%+v\nwant\n%+v", got, want)
	}
	if !strings.Contains(fact, ".old/jk.md") || !strings.Contains(fact, "jk's entry in .old/mcp.json") || !strings.Contains(fact, ".older/jk.md (edited by hand)") {
		t.Errorf("the fact does not name every one: %s", fact)
	}
}

// On a CI a job never writes the lock by itself, whatever moved (a pack's section or its inputs, a
// git pin) or with no lock at all: it warns once, naming the file and jk lock, and the file stays as
// it is. jk lock, jk update and --update-lock write there; the updates-off switch alone changes
// nothing of this, and a lock nothing moved is no warning.
// What a job may do with a lock that moved (lockState.held): on a CI it writes none, and one that
// ships or builds a release ends with the error; off a CI one that ships a release from a git
// checkout ends with it too, asked for a fresh lock or not, while any other writes.
func TestShippingNeedsACommittedLock(t *testing.T) {
	moved := &pack.Plan{Locks: map[string]json.RawMessage{"x": json.RawMessage(`{"a":2}`)}}
	same := &pack.Plan{Locks: map[string]json.RawMessage{"x": json.RawMessage(`{"a":1}`)}}
	lock := func() *workspace.Lock {
		return &workspace.Lock{Inputs: map[string]string{"x": "in"}, Packs: map[string]json.RawMessage{"x": json.RawMessage(`{"a":1}`)}}
	}
	const refused = "jk writes no lock by itself on a CI (CI is set) nor uploads what it made from another: run jk lock and commit the file, or pass --update-lock"
	const release = "a release is made only from the lock its commit holds: run jk lock, commit the file, move the tag v1 there and run this again"
	const snapshot = "; to make a snapshot instead, run jk lock and run this again"
	yes, no := func() error { return nil }, func() error { return releasetree.ErrNotHeld }
	broken := func() error { return errors.New("git: smudge filter x failed") }
	for _, c := range []struct {
		name string
		ls   lockState
		plan *pack.Plan
		want string // "" when the job may write
	}{
		{"a CI ships, a stale lock", lockState{lock: lock(), exists: true, ci: "CI", ships: true}, moved, "jk-lock.toml is out of date, and " + refused},
		{"a CI ships, no lock", lockState{ci: "CI", ships: true}, moved, "jk-lock.toml is missing, and " + refused},
		{"a CI ships, a lock that does not parse", lockState{exists: true, foreign: errors.New("x"), ci: "CI", ships: true}, moved, "jk-lock.toml does not parse, and " + refused},
		{"a CI ships, a current lock", lockState{lock: lock(), exists: true, ci: "CI", ships: true}, same, ""},
		{"a CI uploads, a fresh lock asked for", lockState{lock: lock(), exists: true, ci: "CI", ships: true, asked: true}, moved, ""},
		{"a CI builds", lockState{lock: lock(), exists: true, ci: "CI"}, moved, "this run went on with what it resolved"},
		{"a release, a stale lock", lockState{lock: lock(), exists: true, ships: true, release: true, tag: "v1", verb: "build"}, moved, release + snapshot},
		{"a publish, a stale lock", lockState{lock: lock(), exists: true, ships: true, release: true, tag: "v1", verb: "publish"}, moved, release},
		{"jk release's own job, a stale lock", lockState{lock: lock(), exists: true, ships: true, release: true, cut: true, tag: "v1", verb: "install"}, moved,
			"its commit holds: run jk lock, commit the file and run jk release again"},
		{"a release, a fresh lock asked for", lockState{lock: lock(), exists: true, ships: true, release: true, asked: true, tag: "v1", verb: "build"}, moved, release + snapshot},
		{"a release, a current lock", lockState{lock: lock(), exists: true, ships: true, release: true, atHead: yes}, same, ""},
		{"a release, a current lock its commit does not hold", lockState{lock: lock(), exists: true, ships: true, release: true, tag: "v1", verb: "build", atHead: no}, same,
			"jk-lock.toml is not committed, and a release is made only from the lock its commit holds: commit the file (out of .gitignore, if a line there names it), move the tag v1 there and run this again"},
		{"a release whose git cannot say", lockState{lock: lock(), exists: true, ships: true, release: true, tag: "v1", verb: "build", atHead: broken}, same,
			"jk-lock.toml cannot be compared with the one HEAD holds (git: smudge filter x failed), and a release is made only from the lock its commit holds: fix what git names and run this again"},
		{"a release that locks nothing", lockState{exists: true, ships: true, release: true, atHead: no}, &pack.Plan{}, ""},
		{"an upload that is no release of a checkout", lockState{lock: lock(), exists: true, ships: true}, moved, ""},
		{"jk lock", lockState{lock: lock(), exists: true, ci: "CI", explicit: true}, moved, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.ls.inputs = map[string]string{"x": "in"}
			err := c.ls.held(c.plan)
			if c.want == "" && err != nil || c.want != "" && (err == nil || c.ls.release && !strings.HasSuffix(err.Error(), c.want) || !strings.Contains(err.Error(), c.want)) {
				t.Errorf("held: %v, want %q", err, c.want)
			}
			if err != nil {
				c.ls.file = filepath.Join(t.TempDir(), workspace.LockName)
				if wrote, werr := c.ls.write(c.plan, false); wrote || werr == nil {
					t.Errorf("wrote %v, %v", wrote, werr)
				}
			}
		})
	}
	push := &pack.Plan{Actions: map[string]*pack.PlannedAction{"i": {Action: protocol.Action{Stage: "publish"}}}}
	local := &pack.Plan{Actions: map[string]*pack.PlannedAction{"i": {Action: protocol.Action{Stage: "package"}}}}
	for _, c := range []struct {
		verb string
		plan *pack.Plan
		want bool
	}{{"publish", local, true}, {"image", push, true}, {"image", local, false}, {"install", push, false}, {"build", local, false}} {
		if got := shipping(c.verb, c.plan); got != c.want {
			t.Errorf("shipping(%s) = %v, want %v", c.verb, got, c.want)
		}
	}
}

// The first lock an upload writes (a publish outside git, a pushed snapshot image) is made at this
// jk's form, so the next build has nothing to rewrite; beside wiring of an older form, whose move
// is the next build's, it names none, nor where jk may not write the form.
func TestAnUploadsFirstLockNamesItsForm(t *testing.T) {
	plan := &pack.Plan{Locks: map[string]json.RawMessage{"x": json.RawMessage(`{"a":1}`)}}
	for _, c := range []struct {
		name, guide, frozen string
		ships               bool
		want                int
	}{
		{"an upload", "", "", true, release.Form},
		{"an upload beside wiring of this form", agents.BeginAt(release.Form), "", true, release.Form},
		{"an upload beside older wiring", agents.BeginPrefix + " -->", "", true, 0},
		{"an upload with updates off", "", "off", true, 0},
		{"any other job that moves nothing", "", "", false, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if c.guide != "" {
				writeFiles(t, dir, map[string]string{agents.GuideFile: c.guide + "\nx\n" + agents.End + "\n"})
			}
			ls := &lockState{home: t.TempDir(), file: filepath.Join(dir, workspace.LockName), owned: true, ships: c.ships, frozen: c.frozen,
				inputs: map[string]string{"x": "in"}, packMembers: map[string][]string{}}
			p := &Pipeline{cfg: Config{Version: "test"}}
			if wrote, err := p.settleLock(context.Background(), dir, ls, plan, false, func(d protocol.Diagnostic) { t.Errorf("said %+v", d) }, func() {}); !wrote || err != nil {
				t.Fatal("wrote no lock")
			}
			if form, _, err := workspace.ReadForm(ls.file); err != nil || form != c.want {
				t.Errorf("form %d (%v), want %d", form, err, c.want)
			}
		})
	}
}

// Every verb jkd plans says what it leaves for others: one added without an effect fails here, and
// one placed is pinned here, as what may run at a release tag without its commit's lock.
func TestEveryVerbIsPlaced(t *testing.T) {
	got := map[verbEffect][]string{}
	for _, v := range Verbs() {
		got[effectOf(v)] = append(got[effectOf(v)], v)
	}
	want := map[verbEffect][]string{
		makesArtifacts: {"build", "package", "dist", "install", "publish", "native", "docs", "assemble", "image"},
		checksOnly:     {"test", "run", "compile", "check", "vet", "lint", "format", "lock", "guard", "audit", "deny"},
		takesBack:      {"uninstall"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("verbs by effect %v, want %v (0: a verb of plannables with no effect)", got, want)
	}
}

func TestCIWritesNoLockByItself(t *testing.T) {
	form := "form = " + strconv.Itoa(release.Form) + "\n"
	const in = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	held := "# h\n" + form + "\n[inputs]\nx = \"" + in + "\"\n\n[pack.x]\na = 1\n"
	same := map[string]json.RawMessage{"x": json.RawMessage(`{"a":1}`)}
	moved := map[string]json.RawMessage{"x": json.RawMessage(`{"a":2}`)}
	pin := workspace.SourcePin{Name: "lib", Git: "file:///r/lib", Ref: "tag:v1", Commit: strings.Repeat("a", 40), Tree: strings.Repeat("f", 40)}
	const ciNow, off = "CI", "auto-update is off (JK_AUTO_UPDATE)"
	for _, c := range []struct {
		name            string
		content         string // "" for no file
		locks           map[string]json.RawMessage
		inputs          string
		sources         []workspace.SourcePin
		ci, frozen      string
		explicit, asked bool
		wrote           bool
		warning         string
	}{
		{name: "nothing moved", content: held, locks: same, inputs: in, ci: ciNow, frozen: "CI=true"},
		{name: "a section moved", content: held, locks: moved, inputs: in, ci: ciNow, frozen: "CI=true", warning: "jk-lock.toml is out of date"},
		{name: "the inputs moved alone", content: held, locks: same, inputs: strings.Replace(in, "a", "b", 1), ci: ciNow, frozen: "CI=true", warning: "jk-lock.toml is out of date"},
		{name: "a git pin moved", content: held, locks: same, inputs: in, sources: []workspace.SourcePin{pin}, ci: ciNow, frozen: "CI=true", warning: "jk-lock.toml is out of date"},
		{name: "no lock", locks: moved, inputs: in, ci: ciNow, frozen: "CI=true", warning: "jk-lock.toml is missing"},
		{name: "no lock and nothing to lock", ci: ciNow, frozen: "CI=true"},
		{name: "a CI with the off switch is a CI", content: held, locks: moved, inputs: in, ci: ciNow, frozen: off, warning: "(CI is set)"},
		{name: "jk lock writes", content: held, locks: moved, inputs: in, ci: ciNow, frozen: "CI=true", explicit: true, wrote: true},
		{name: "--update-lock writes", content: held, locks: moved, inputs: in, ci: ciNow, frozen: "CI=true", asked: true, wrote: true},
		{name: "the off switch alone writes", content: held, locks: moved, inputs: in, frozen: off, wrote: true},
		{name: "no CI writes", content: held, locks: moved, inputs: in, wrote: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, workspace.LockName)
			if c.content != "" {
				writeFiles(t, dir, map[string]string{workspace.LockName: c.content})
			}
			ls := &lockState{file: file, inputs: map[string]string{"x": c.inputs}, packMembers: map[string][]string{}, sources: c.sources,
				owned: true, ci: c.ci, frozen: c.frozen, explicit: c.explicit, asked: c.asked}
			ls.readFile()
			if ls.foreign != nil {
				t.Fatal(ls.foreign)
			}
			var warnings []string
			// Not the form's own move (move false): the lock's sections alone.
			wrote, _ := (&Pipeline{}).settleLock(context.Background(), dir, ls, &pack.Plan{Locks: c.locks}, false,
				func(d protocol.Diagnostic) {
					if d.Severity != protocol.SeverityWarning || d.Code != "core:lock" {
						t.Errorf("diagnostic %+v", d)
					}
					warnings = append(warnings, d.Message)
				}, func() {})
			if wrote != c.wrote {
				t.Errorf("wrote %v, want %v", wrote, c.wrote)
			}
			if c.warning == "" && len(warnings) > 0 || c.warning != "" && (len(warnings) != 1 || !strings.Contains(warnings[0], c.warning) || !strings.Contains(warnings[0], "run jk lock and commit the file")) {
				t.Errorf("warnings %q, want one saying %q", warnings, c.warning)
			}
			if got, _ := os.ReadFile(file); (string(got) != c.content) != c.wrote {
				t.Errorf("the lock:\n%s", got)
			}
		})
	}
}
