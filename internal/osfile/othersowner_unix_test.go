//go:build unix

package osfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestForeignUID(t *testing.T) {
	const me, other, third = 4_000_001, 4_000_002, 4_000_003
	for _, c := range []struct {
		name                 string
		link, target, beside int
		want                 string
	}{
		{"mine", me, me, me, ""},
		{"root's", 0, 0, me, ""},
		{"another's above my directory", other, other, me, "uid 4000002"},
		{"another's, in a tree that is all theirs", other, other, other, ""},
		{"another's above a third user's directory", other, other, third, "uid 4000002"},
		{"another's link to my file", other, me, me, "uid 4000002"},
		{"my link to another's file", me, other, me, "uid 4000002"},
		{"no owner to read", -1, -1, me, ""},
	} {
		if got := foreignUID(me, c.link, c.target, c.beside); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if got := foreignUID(0, other, other, 0); got == "" {
		t.Error("root takes another user's file above its own directory")
	}
	dir := t.TempDir()
	f := filepath.Join(dir, "f")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ForeignOwner(f, dir); got != "" {
		t.Errorf("a file this test made belongs to %q", got)
	}
}
