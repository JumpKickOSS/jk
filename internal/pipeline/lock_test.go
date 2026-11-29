package pipeline

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/workspace"
)

// A jk-lock.toml jkd cannot read (another tool's format) is never overwritten; a missing one and
// jkd's own are written.
func TestLockStateLeavesForeignLockAlone(t *testing.T) {
	plan := &pack.Plan{Locks: map[string]json.RawMessage{"java": json.RawMessage(`{"members":{"a":"x"}}`)}}
	cases := []struct {
		name    string
		content string // "" means no file
		wrote   bool
		errPart string
	}{
		{name: "missing", wrote: true},
		{name: "foreign", content: "version = 1\n\n[[artifact]]\nname = \"a:b:jar:\"\n", errPart: "is not a lock jkd reads"},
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
			ls := &lockState{file: file, inputs: map[string]string{"java": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}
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
			if c.content != "" {
				got, _ := os.ReadFile(file)
				if string(got) != c.content {
					t.Fatalf("the foreign lock changed:\n%s", got)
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
