package cacheprog

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// writtenDir holds one small file per helper process that stored new blobs: the bytes it added
// to the CAS. A helper runs in the go command's process tree, not jkd's, so this is how jkd's
// running estimate of the cache's size hears of what the go command stored (WrittenSince).
const writtenDir = "written"

// RecordWritten notes that a helper over dir added n bytes of new blobs; nothing for n <= 0.
func RecordWritten(dir string, n int64) {
	if n <= 0 {
		return
	}
	d := filepath.Join(dir, writtenDir)
	if os.MkdirAll(d, 0o700) != nil {
		return
	}
	// A name of its own whatever the clock's step: two records in one tick of a coarse clock
	// must not share a file.
	f, err := os.CreateTemp(d, strconv.Itoa(os.Getpid())+"-*")
	if err != nil {
		return
	}
	_, _ = f.WriteString(strconv.FormatInt(n, 10) + "\n")
	_ = f.Close()
}

// Written sums what the helpers over dir recorded (RecordWritten) and returns the files read, for
// the caller to remove once a retention pass has measured the cache (ForgetWritten).
func Written(dir string) (n int64, files []string) {
	d := filepath.Join(dir, writtenDir)
	ents, err := os.ReadDir(d)
	if err != nil {
		return 0, nil
	}
	for _, e := range ents {
		if !e.Type().IsRegular() {
			continue
		}
		p := filepath.Join(d, e.Name())
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		v, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if err == nil && v > 0 {
			n += v
		}
		files = append(files, p)
	}
	return n, files
}

// ForgetWritten removes the record files a pass has accounted for.
func ForgetWritten(files []string) {
	for _, f := range files {
		_ = os.Remove(f)
	}
}
