package daemoncmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The off switch: JK_AUTO_UPDATE or [config] auto-update in the home's config.toml; offline stops
// the check too.
func TestAutoUpdate(t *testing.T) {
	for _, tc := range []struct {
		name, file string
		env        map[string]string
		on, ci     bool
		why        string
	}{
		{"default", "", nil, true, false, ""},
		{"env off", "", map[string]string{"JK_AUTO_UPDATE": "0"}, false, false, "JK_AUTO_UPDATE"},
		{"config off", "[config]\nauto-update = false\n", nil, false, false, "config.toml"},
		{"env over config", "[config]\nauto-update = false\n", map[string]string{"JK_AUTO_UPDATE": "true"}, true, false, ""},
		{"offline", "", map[string]string{"JK_OFFLINE": "1"}, false, false, "offline"},
		{"offline in config", "[config]\noffline = true\n", nil, false, false, "offline"},
		{"CI", "", map[string]string{"CI": "true"}, false, true, "CI=true"},
		{"CI and the switch off: the switch", "", map[string]string{"CI": "true", "JK_AUTO_UPDATE": "0"}, false, false, "JK_AUTO_UPDATE"},
		{"CI=1", "", map[string]string{"CI": "1"}, false, true, "CI=1"},
		{"CI=false", "", map[string]string{"CI": "false"}, true, false, ""},
		{"CI=off", "", map[string]string{"CI": "off"}, true, false, ""},
		{"JENKINS_URL alone: a CI, updates off", "", map[string]string{"JENKINS_URL": "http://ci/"}, false, true, "JENKINS_URL=http://ci/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if tc.file != "" {
				if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tc.file), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			on, why, ci := autoUpdate(home, func(k string) (string, bool) { v, ok := tc.env[k]; return v, ok })
			if on != tc.on || ci != tc.ci || !strings.Contains(why, tc.why) {
				t.Errorf("autoUpdate = %v, %q, ci %v; want %v, %q, ci %v", on, why, ci, tc.on, tc.why, tc.ci)
			}
		})
	}
}
