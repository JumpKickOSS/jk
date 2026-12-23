package daemoncmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"jumpkick.build/jk/internal/transport"
)

// The daemon leaves both homes in its environment, where the pack hosts it starts take them.
func TestSettleHome(t *testing.T) {
	user := t.TempDir()
	named := transport.Paths(filepath.Join(t.TempDir(), "jk")).Home
	for _, tt := range []struct {
		name                 string
		flag, env, userHome  string
		wantHome, wantUserAt string
	}{
		{"named by --home", named, "", user, named, user},
		{"--home over JK_HOME", named, filepath.Join(user, "other"), user, named, user},
		{"the environment's JK_HOME", "", named, user, named, user},
		{"the user's", "", "", user, transport.Paths(filepath.Join(user, ".jk")).Home, user},
		{"no user's home", named, "", "", named, filepath.Join(named, transport.StandInUserHome)},
		{"no home at all", "", "", "", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(transport.EnvHome, tt.env)
			t.Setenv(transport.UserHomeVar(), tt.userHome)
			got, err := settleHome(tt.flag)
			if tt.wantHome == "" {
				if !errors.Is(err, transport.ErrNoHome) {
					t.Fatalf("settleHome = %q, %v", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.wantHome || os.Getenv(transport.EnvHome) != tt.wantHome {
				t.Errorf("home %q, JK_HOME %q; want %q", got, os.Getenv(transport.EnvHome), tt.wantHome)
			}
			if u := os.Getenv(transport.UserHomeVar()); u != tt.wantUserAt {
				t.Errorf("the user's home is %q, want %q", u, tt.wantUserAt)
			} else if fi, err := os.Stat(u); err != nil || !fi.IsDir() {
				t.Errorf("the user's home %s: %v", u, err)
			}
		})
	}
}

func TestDaemonRunRefusesWithoutAHome(t *testing.T) {
	t.Setenv(transport.EnvHome, "")
	t.Setenv(transport.UserHomeVar(), "")
	t.Chdir(t.TempDir())
	var stderr bytes.Buffer
	if code := run(nil, "1.0.0-test", &stderr); code != 2 || !bytes.Contains(stderr.Bytes(), []byte(transport.ErrNoHome.Error())) {
		t.Fatalf("exit %d, stderr %q", code, stderr.String())
	}
	if ents, _ := os.ReadDir("."); len(ents) != 0 {
		t.Errorf("it wrote %v", ents)
	}
}
