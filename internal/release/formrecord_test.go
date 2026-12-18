package release

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Which release reads a project's form: its release line's range, else a form's newest line.
func TestIndexReads(t *testing.T) {
	ix := &Index{
		Forms:    []FormLine{{Form: 1, Newest: "1.0.0"}, {Form: 2, Newest: "2.0.0"}},
		Releases: []Release{{Version: "2.0.0", Form: 2, ReadsSince: 1}, {Version: "2.1.0", Form: 3, ReadsSince: 3}},
	}
	for _, tc := range []struct {
		v    string
		form int
		want bool
	}{
		{"2.0.0", 2, true},
		{"2.0.0", 1, true},
		{"2.0.0", 3, false},
		{"2.1.0", 2, false},
		{"2.1.0", 3, true},
		{"1.0.0", 1, true}, // a form's newest, with no release line
		{"1.0.0", 2, false},
		{"9.9.9", 1, false}, // not a release the index names
	} {
		if got := ix.Reads(tc.v, tc.form); got != tc.want {
			t.Errorf("Reads(%s, %d) = %v, want %v", tc.v, tc.form, got, tc.want)
		}
	}
	if (*Index)(nil).Reads("2.0.0", 2) {
		t.Error("no index vouches for a release")
	}
}

// The one reading of the off switch: the switch first (the environment over the home's
// config.toml), then CI; a refusal's remedy follows the cause.
func TestUpdatesOff(t *testing.T) {
	for _, tc := range []struct {
		name, file string
		env        map[string]string
		why        string
		ci         bool
	}{
		{"on", "", nil, "", false},
		{"env off", "", map[string]string{"JK_AUTO_UPDATE": "0"}, "auto-update is off (JK_AUTO_UPDATE)", false},
		{"config off", "[config]\nauto-update = false\n", nil, "auto-update is off (", false},
		{"env over config", "[config]\nauto-update = false\n", map[string]string{"JK_AUTO_UPDATE": "1"}, "", false},
		{"CI", "", map[string]string{"CI": "true"}, "CI=true", true},
		{"the switch before CI", "", map[string]string{"CI": "true", "JK_AUTO_UPDATE": "0"}, "auto-update is off", false},
		{"CI=false", "", map[string]string{"CI": "false"}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if tc.file != "" {
				if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tc.file), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			why, ci := UpdatesOff(home, func(k string) (string, bool) { v, ok := tc.env[k]; return v, ok })
			if ci != tc.ci || (tc.why == "") != (why == "") || !strings.Contains(why, tc.why) {
				t.Fatalf("UpdatesOff = %q, ci %v; want %q, ci %v", why, ci, tc.why, tc.ci)
			}
			if why == "" {
				return
			}
			remedy := FrozenRefusal("jk-lock.toml", 0, why, "1.0.0") + NewerFrozen("jk-lock.toml", 9, "1.0.0", why)
			if onCI := strings.Contains(remedy, "Pin a jk") && strings.Contains(remedy, "developer's machine"); onCI != ci {
				t.Errorf("the remedies do not follow the cause (%q):\n%s", why, remedy)
			}
			if strings.Contains(remedy, "turn updates on") == ci {
				t.Errorf("turning updates on is a remedy only off CI (%q):\n%s", why, remedy)
			}
		})
	}
}
