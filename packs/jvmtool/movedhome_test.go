package jvmtool

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMovedHome(t *testing.T) {
	account, private := t.TempDir(), t.TempDir()
	link := filepath.Join(t.TempDir(), "home")
	linked := os.Symlink(account, link) == nil
	for _, tt := range []struct{ name, home, account, want string }{
		{"the account's", account, account, ""},
		{"private", private, account, private},
		{"no home", "", account, ""},
		{"relative", "home", account, ""},
		{"an account nothing is known of", private, "", private},
	} {
		if got := movedHome(tt.home, tt.account); got != tt.want {
			t.Errorf("%s: movedHome = %q, want %q", tt.name, got, tt.want)
		}
	}
	if got := movedHome(link, account); linked && got != "" {
		t.Errorf("a link to the account's home counts as another: %q", got)
	}
}
