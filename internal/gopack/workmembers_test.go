package gopack

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"jumpkick.build/jk/protocol"
)

func TestWorkspaceMembers(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		work string
		want []string
		diag bool
	}{
		{"go 1.25\n\nuse (\n\t./app\n\t./lib/core\n\t.\n)\n", []string{"app", "lib/core", "."}, false},
		{"go 1.25\nuse ./a\nuse ../outside\nuse ./a/\n", []string{"a"}, false},
		{"go 1.25\nuse (\n", nil, true},
	}
	for _, c := range cases {
		if err := os.WriteFile(filepath.Join(dir, "go.work"), []byte(c.work), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := workspaceMembers(context.Background(), protocol.WorkspaceMembersParams{Root: dir, File: "go.work"})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(r.Members, c.want) || (len(r.Diagnostics) > 0) != c.diag {
			t.Errorf("%q: members %v diagnostics %v", c.work, r.Members, r.Diagnostics)
		}
	}
	if _, err := workspaceMembers(context.Background(), protocol.WorkspaceMembersParams{Root: dir, File: "package.json"}); err == nil {
		t.Error("another file was taken")
	}
	if !slices.Contains(New(Options{}).Descriptor().Methods, "workspace/members") {
		t.Error("the descriptor does not declare workspace/members")
	}
}
