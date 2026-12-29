package gopack

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// The tests and the programs of another architecture are refused, with the reason, where this machine is
// known not to run them, and left to go test, which starts them and says what the system answered, where
// it may.
func TestAnotherArchitecturesProgramsAreRefusedOrTried(t *testing.T) {
	arm64, linux386 := map[string]string{"GOARCH": "arm64"}, map[string]string{"GOARCH": "386"}
	bench := &protocol.BuildRequest{Packs: map[string]json.RawMessage{"go": json.RawMessage(`{"testFlags":["-bench=.","-run=^$"]}`)}}
	for _, c := range []struct {
		name, verb string
		req        *protocol.BuildRequest
		env        map[string]string
		refused    string // what the reason begins with, "" for a plan
	}{
		{"jk test", "test", nil, arm64, "the tests cannot run on this machine (linux/amd64): GOARCH=arm64 in the environment has them built for linux/arm64"},
		{"benchmarks", "test", bench, arm64, "the tests cannot run on this machine"},
		{"jk run", "run", nil, arm64, "the program cannot run on this machine (linux/amd64): GOARCH=arm64 in the environment has it built for linux/arm64"},
		{"jk build", "build", nil, arm64, "the tests cannot run on this machine"},
		{"jk build -S", "build", &protocol.BuildRequest{SkipTests: true}, arm64, ""},
		{"jk check", "check", nil, arm64, ""},
		{"with -exec", "test", &protocol.BuildRequest{Packs: map[string]json.RawMessage{"go": json.RawMessage(`{"testFlags":["-exec=qemu"]}`)}}, arm64, ""},
		{"386 on amd64", "test", nil, linux386, ""},
		{"386 on amd64, benchmarks", "test", bench, linux386, ""},
		{"386 on amd64, jk run", "run", nil, linux386, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.refused != "" && interpreted(binfmtDir, "arm64") {
				t.Skip("this machine has an interpreter for arm64")
			}
			res, _ := planFixtureEnv(t, c.verb, c.req, "", c.env, c.env)
			i := slices.IndexFunc(res.Diagnostics, func(d protocol.Diagnostic) bool { return d.Severity == protocol.SeverityError })
			if c.refused == "" {
				if i >= 0 || len(res.Actions) == 0 {
					t.Errorf("planned %v, %+v", ids(res), res.Diagnostics)
				}
				return
			}
			if i < 0 || !strings.HasPrefix(res.Diagnostics[i].Message, c.refused) || len(res.Actions) > 0 {
				t.Errorf("planned %v, %+v; want %q", ids(res), res.Diagnostics, c.refused)
			}
		})
	}
}

func TestRunsHere(t *testing.T) {
	empty, qemu := t.TempDir(), t.TempDir()
	writeAll(t, qemu, map[string]string{
		"register": "", "status": "enabled\n",
		"qemu-aarch64": "enabled\ninterpreter /usr/bin/qemu-aarch64-static\nflags: PF\noffset 0\nmagic 7f454c460201010000000000000000000200b700\nmask ffffffffffffff00fffffffffffffffffeffffff\n",
		"qemu-s390x":   "disabled\ninterpreter /usr/bin/qemu-s390x-static\nflags: PF\noffset 0\nmagic 7f454c4602020100000000000000000000020016\nmask ffffffffffffff00fffffffffffffffffffeffff\n",
		"jar":          "enabled\ninterpreter /usr/bin/jexec\nflags: \nextension .jar\n",
	})
	for _, c := range []struct {
		here, target, binfmt string
		want                 bool
	}{
		{"linux/amd64", "linux/amd64", empty, true},
		{"linux/amd64", "linux/386", empty, true},
		{"linux/amd64", "linux/arm64", empty, false},
		{"linux/amd64", "linux/arm64", filepath.Join(empty, "none"), false},
		{"linux/amd64", "linux/arm64", qemu, true},
		{"linux/amd64", "linux/arm", qemu, false},
		{"linux/amd64", "linux/s390x", qemu, false},
		{"linux/arm64", "linux/amd64", empty, false},
		{"linux/arm64", "linux/arm", empty, true},
		{"windows/amd64", "windows/386", empty, true},
		{"windows/amd64", "windows/arm64", empty, false},
		{"windows/arm64", "windows/amd64", empty, true},
		{"windows/arm64", "windows/386", empty, true},
		{"darwin/arm64", "darwin/amd64", empty, true}, // Rosetta
		{"darwin/amd64", "darwin/arm64", empty, false},
		{"darwin/amd64", "darwin/arm64", qemu, false},
		{"linux/amd64", "windows/amd64", qemu, false},
	} {
		h, _ := parseTarget(c.here)
		g, _ := parseTarget(c.target)
		if got := runsHere(h, g, c.binfmt); got != c.want {
			t.Errorf("%s runs %s (%s): %v, want %v", c.here, c.target, filepath.Base(c.binfmt), got, c.want)
		}
	}
}
