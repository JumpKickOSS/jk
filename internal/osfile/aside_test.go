package osfile

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMoveAside(t *testing.T) {
	tests := []struct {
		name    string
		make    bool // dir exists
		wantErr error
	}{
		{"a directory moves", true, nil},
		{"a missing directory fails at once", false, fs.ErrNotExist},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			dir, aside := filepath.Join(root, "cache"), filepath.Join(root, "cache.aside")
			if tt.make {
				if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "sub", "f"), []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			start := time.Now()
			err := MoveAside(dir, aside, 10*time.Second)
			if tt.wantErr == nil {
				if err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(filepath.Join(aside, "sub", "f")); err != nil {
					t.Fatalf("not moved: %v", err)
				}
				return
			}
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err %v, want %v", err, tt.wantErr)
			}
			var held *HeldError
			if errors.As(err, &held) || time.Since(start) > 5*time.Second {
				t.Fatalf("a failure that is no holder's was waited on: %v after %s", err, time.Since(start))
			}
		})
	}
}

func TestHeldErrorSays(t *testing.T) {
	tests := []struct {
		holders []Holder
		want    string
	}{
		{nil, "denied (for 5s; no process says it holds a file under C:\\h\\cache: a virus scanner does not)"},
		{[]Holder{{PID: 5012, Name: "jk.exe"}, {PID: 7}}, "denied (for 5s; held by jk.exe (pid 5012), pid 7)"},
	}
	for _, tt := range tests {
		e := &HeldError{Err: errors.New("denied"), Dir: `C:\h\cache`, Wait: 5 * time.Second, Holders: tt.holders}
		if got := e.Error(); got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}
