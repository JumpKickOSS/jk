package transport

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestHomeOf(t *testing.T) {
	user := t.TempDir()
	uv := UserHomeVar()
	for _, tt := range []struct {
		name string
		env  map[string]string
		want string // "" is ErrNoHome
	}{
		{"the user's home", map[string]string{uv: user}, filepath.Join(user, ".jk")},
		{"JK_HOME wins", map[string]string{EnvHome: filepath.Join(user, "jk"), uv: user}, filepath.Join(user, "jk")},
		{"JK_HOME alone", map[string]string{EnvHome: filepath.Join(user, "jk")}, filepath.Join(user, "jk")},
		{"nothing", nil, ""},
		{"empty values", map[string]string{EnvHome: "", uv: ""}, ""},
		{"a blank JK_HOME", map[string]string{EnvHome: " ", uv: user}, filepath.Join(user, ".jk")},
		{"a relative user's home", map[string]string{uv: "somewhere"}, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := HomeOf(func(k string) (string, bool) { v, ok := tt.env[k]; return v, ok })
			if got != tt.want || errors.Is(err, ErrNoHome) != (tt.want == "") {
				t.Fatalf("HomeOf = %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestSettleUserHome(t *testing.T) {
	home := Paths(t.TempDir()).Home
	own := t.TempDir()
	for _, tt := range []struct{ name, set, want string }{
		{"named", own, own},
		{"unset or empty", "", filepath.Join(home, StandInUserHome)},
		{"relative", "somewhere", filepath.Join(home, StandInUserHome)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(UserHomeVar(), tt.set)
			if err := SettleUserHome(home); err != nil {
				t.Fatal(err)
			}
			if got, _ := os.UserHomeDir(); got != tt.want {
				t.Errorf("the user's home is %q, want %q", got, tt.want)
			}
			if ents, _ := os.ReadDir(home); len(ents) != 0 {
				t.Errorf("settling wrote %v", ents)
			}
		})
	}
}

// No home named is no path at all: nothing falls back to the working directory.
func TestNoHomeHasNoPaths(t *testing.T) {
	if p := Paths(""); p != (DaemonPaths{}) {
		t.Errorf("Paths(\"\") = %+v", p)
	}
	if _, _, err := Dial(t.Context(), DialOptions{Version: "1", Spawn: true}); err == nil {
		t.Error("Dial without a home succeeded")
	}
	if _, err := Listen(ListenOptions{}); err == nil {
		t.Error("Listen without a home succeeded")
	}
}
