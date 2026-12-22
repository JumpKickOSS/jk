package daemoncmd

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/release"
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

// A check whose release site the home's config.toml does not give (it does not read, or the site
// carries a login) fails as one of an unreachable site does: logged and recorded, so jk self status
// shows it, with no other site asked and the login not repeated.
func TestCheckWithoutASite(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		config     func(p string) error
	}{
		{"a directory", "config.toml", func(p string) error { return os.Mkdir(p, 0o755) }},
		{"a login", "carries a login", func(p string) error {
			return os.WriteFile(p, []byte("[release]\nsite = \"http://bob:hunter2@127.0.0.1:9\"\n"), 0o644)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			bin := filepath.Join(home, "bin")
			if err := os.Mkdir(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := tc.config(filepath.Join(home, "config.toml")); err != nil {
				t.Fatal(err)
			}
			exe := filepath.Join(bin, "jk")
			if runtime.GOOS == "windows" {
				exe += ".exe"
			}
			own, err := release.Own(home, exe)
			if err != nil {
				t.Fatal(err)
			}
			var log bytes.Buffer
			u := &updates{home: own.Dir(), own: own, version: "1.0.0", log: slog.New(slog.NewTextHandler(&log, nil))}
			err = u.check(context.Background())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("check: %v", err)
			}
			last := release.LastCheck(home, time.Now())
			if last.OK || last.At.IsZero() || !strings.Contains(log.String(), tc.want) {
				t.Errorf("recorded %+v, logged %q", last, log.String())
			}
			if strings.Contains(err.Error()+log.String(), "hunter2") {
				t.Errorf("the login is repeated: %v, %q", err, log.String())
			}
		})
	}
}
