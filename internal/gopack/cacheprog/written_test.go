package cacheprog

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWrittenSumsWhatHelpersRecorded(t *testing.T) {
	for _, c := range []struct {
		name   string
		record []int64
		junk   bool
		want   int64
		files  int
	}{
		{"none", nil, false, 0, 0},
		{"nothing new is not recorded", []int64{0, -3}, false, 0, 0},
		{"two helpers", []int64{100, 23}, false, 123, 2},
		{"a torn file counts nothing and is forgotten too", []int64{7}, true, 7, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, n := range c.record {
				RecordWritten(dir, n)
			}
			if c.junk {
				os.MkdirAll(filepath.Join(dir, writtenDir), 0o700)
				os.WriteFile(filepath.Join(dir, writtenDir, "torn"), []byte("1x"), 0o600)
			}
			n, files := Written(dir)
			if n != c.want || len(files) != c.files {
				t.Fatalf("Written = %d over %d files, want %d over %d", n, len(files), c.want, c.files)
			}
			ForgetWritten(files)
			if n, files := Written(dir); n != 0 || len(files) != 0 {
				t.Fatalf("after ForgetWritten: %d over %v", n, files)
			}
		})
	}
}
