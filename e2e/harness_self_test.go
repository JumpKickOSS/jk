package e2e

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// What a failed test's home leaves for its reader: every log's end by its path, nothing else.
func TestKeepLogs(t *testing.T) {
	home, to := t.TempDir(), t.TempDir()
	long := strings.Repeat("early\n", keptLogBytes/6) + "the end\n"
	writeFile(t, filepath.Join(home, "daemon", "jkd.log"), long)
	writeFile(t, filepath.Join(home, "hs_err_pid7.log"), "SIGSEGV\n")
	writeFile(t, filepath.Join(home, "daemon", "jkd.http-token"), "a token\n")
	writeFile(t, filepath.Join(home, "empty.log"), "")
	if err := keepLogsOf(home, to); err != nil {
		t.Fatal(err)
	}
	var kept []string
	_ = filepath.WalkDir(to, func(p string, d os.DirEntry, _ error) error {
		if !d.IsDir() {
			rel, _ := filepath.Rel(to, p)
			kept = append(kept, filepath.ToSlash(rel))
		}
		return nil
	})
	if !slices.Equal(kept, []string{"daemon/jkd.log", "hs_err_pid7.log"}) {
		t.Fatalf("kept %q", kept)
	}
	if got := read(t, filepath.Join(to, "daemon", "jkd.log")); len(got) != keptLogBytes || !strings.HasSuffix(got, "early\nthe end\n") {
		t.Errorf("kept %d bytes ending %q, want the last %d", len(got), got[max(0, len(got)-20):], keptLogBytes)
	}
}

func TestDownloadedToolchains(t *testing.T) {
	home := t.TempDir()
	for id, url := range map[string]string{
		"found": "", "served-here": "http://127.0.0.1:4711/a.tar.gz", "served-here-6": "http://[::1]:4711/a.tar.gz",
		"by-name": "http://localhost:9/a.tar.gz", "from-disk": "file:///a.tar.gz", "outside": "https://builds.example/a.tar.gz",
	} {
		writeFile(t, filepath.Join(home, "toolchains", "kind", id, ".jk-toolchain.json"), `{"kind":"kind","identity":"`+id+`","url":"`+url+`"}`)
	}
	if got := downloadedToolchains(home); !slices.Equal(got, []string{"https://builds.example/a.tar.gz"}) {
		t.Errorf("from outside: %q", got)
	}
}
