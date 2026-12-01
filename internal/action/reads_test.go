package action

import (
	"fmt"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/cas"
)

func TestWithReadsKeysOverTheStableKey(t *testing.T) {
	base, err := NewKey("x:test").Task("m:test").Producer("1").Env("KEYED", "v").Build()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		inputs map[string]string
		env    map[string]string
	}{
		{"a variable", nil, map[string]string{"A": EnvDigest("1")}},
		{"the variable unset", nil, map[string]string{"A": EnvUnset}},
		{"another value", nil, map[string]string{"A": EnvDigest("2")}},
		{"a file", map[string]string{"read:data/a.txt": "d1"}, nil},
		{"the file edited", map[string]string{"read:data/a.txt": "d2"}, nil},
	}
	seen := map[Key]string{}
	for _, c := range cases {
		s := base.WithReads(c.inputs, c.env)
		if prev, dup := seen[s.Key]; dup {
			t.Errorf("%s keys as %s", c.name, prev)
		}
		seen[s.Key] = c.name
		if !s.HostOnly {
			t.Errorf("%s: shared", c.name)
		}
		if again := base.WithReads(c.inputs, c.env); again.Key != s.Key {
			t.Errorf("%s: not stable", c.name)
		}
	}
	if seen[base.Key] != "" {
		t.Errorf("a read set keys as the stable key")
	}
	// A variable the stable key holds keeps its own token.
	s := base.WithReads(nil, map[string]string{"KEYED": EnvDigest("other")})
	if s.Env["KEYED"] != base.Env["KEYED"] {
		t.Errorf("a keyed variable was keyed again: %v", s.Env)
	}
}

func TestReadSetsNewestFirstAndBounded(t *testing.T) {
	root := t.TempDir()
	store, err := cas.Open(filepath.Join(root, "cas"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := New(filepath.Join(root, "actions"), store)
	if err != nil {
		t.Fatal(err)
	}
	var k Key
	k[0] = 7
	if got := c.ReadSets(k); got != nil {
		t.Fatalf("no sets yet: %s", got)
	}
	for i := range MaxReadSets + 3 {
		if err := c.AddReadSet(k, []byte(fmt.Sprintf(`{"env": ["N%d"]}`, i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.AddReadSet(k, []byte(`{"env":["N5"]}`)); err != nil { // an equal one moves up
		t.Fatal(err)
	}
	got := c.ReadSets(k)
	if len(got) != MaxReadSets || string(got[0]) != `{"env":["N5"]}` || string(got[1]) != `{"env":["N10"]}` {
		t.Errorf("sets %s", got)
	}
	for _, s := range got[1:] {
		if string(s) == `{"env":["N5"]}` {
			t.Errorf("N5 twice: %s", got)
		}
	}
}
