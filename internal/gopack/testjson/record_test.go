package testjson

import (
	"bytes"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var record = flag.Bool("record", false, "re-record testdata/*.jsonl from the fixture module with the real go command")

// recordings are the go invocations whose output the table tests replay. The fixture module is
// testdata/mod (ignored by the main module's ./... because it is under testdata).
var recordings = []struct {
	file string
	args []string
}{
	{"test-all.jsonl", []string{"test", "-json", "-count=1", "./..."}},
	{"test-bench.jsonl", []string{"test", "-json", "-count=1", "-run=.", "-bench=.", "-benchtime=1x", "./benchok"}},
	{"", []string{"test", "-json", "./notests", "./benchok"}}, // warms the test cache
	{"test-pass-cached.jsonl", []string{"test", "-json", "./notests", "./benchok"}},
	{"build.jsonl", []string{"build", "-json", "./..."}},
	{"vet.txt", []string{"vet", "-json", "./..."}},
}

// TestRecord re-records the fixtures: go test ./internal/gopack/testjson -run TestRecord -record.
// Absolute paths are replaced by $MOD and $GOROOT so the files carry nothing of the machine.
func TestRecord(t *testing.T) {
	if !*record {
		t.Skip("run with -record to re-record")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go binary")
	}
	mod, _ := filepath.Abs("testdata/mod")
	gr, _ := exec.Command(goBin, "env", "GOROOT").Output()
	goroot := strings.TrimSpace(string(gr))
	for _, rec := range recordings {
		cmd := exec.Command(goBin, rec.args...)
		cmd.Dir = mod
		cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOPROXY=off", "GOFLAGS=-mod=mod")
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		_ = cmd.Run() // failures are the point
		if rec.file == "" {
			continue
		}
		s := strings.ReplaceAll(out.String(), mod, "$MOD")
		s = strings.ReplaceAll(s, goroot, "$GOROOT")
		if err := os.WriteFile(filepath.Join("testdata", rec.file), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
