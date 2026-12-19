package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// No test hands tar a path: on a Windows machine whose first tar is GNU tar (Git's), C:\… reads as
// a remote host and the unpack fails. A release archive is unpacked with release.UnpackFile, as an
// install does. The files named here may: they run tar on Unix only, or in the directory itself.
func TestNoTestHandsTarAPath(t *testing.T) {
	may := map[string]string{
		"install_test.go":    "the installer tests skip on Windows",
		"graphbench_test.go": "runs tar in the destination, with no path",
		"notar_test.go":      "this test",
	}
	files, err := filepath.Glob("*_test.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no test files found: %v", err)
	}
	for _, f := range files {
		if may[f] != "" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(b), "\n") {
			if strings.Contains(line, `exec.Command("tar"`) {
				t.Errorf("%s:%d runs tar: unpack with release.UnpackFile, or name the file here with its reason", f, i+1)
			}
		}
	}
}
