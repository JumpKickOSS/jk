package buildstamp

import (
	"runtime/debug"
	"testing"
)

func TestCommit(t *testing.T) {
	const rev = "0123456789abcdef0123456789abcdef01234567"
	set := func(kv ...string) (out []debug.BuildSetting) {
		for i := 0; i < len(kv); i += 2 {
			out = append(out, debug.BuildSetting{Key: kv[i], Value: kv[i+1]})
		}
		return out
	}
	for _, tc := range []struct {
		name string
		in   []debug.BuildSetting
		want string
	}{
		{"clean tree", set("vcs.revision", rev, "vcs.modified", "false"), "0123456789ab"},
		{"dirty tree", set("vcs.modified", "true", "vcs.revision", rev), "0123456789ab+dirty"},
		{"short revision", set("vcs.revision", "abc123"), "abc123"},
		{"no revision", set("GOOS", "linux"), ""},
		{"dirty without a revision", set("vcs.modified", "true"), ""},
	} {
		if got := commit(tc.in); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
