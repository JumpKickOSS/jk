package release

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// workflowJobs splits a workflow's text by job: the keys two spaces under `jobs:`, comments cut.
func workflowJobs(text string) map[string]string {
	jobs, name, in := map[string]string{}, "", false
	key := regexp.MustCompile(`^  ([\w-]+):\s*$`)
	comment := regexp.MustCompile(`(^|\s)#.*$`)
	for line := range strings.Lines(strings.ReplaceAll(text, "\r\n", "\n")) {
		line = comment.ReplaceAllString(strings.TrimRight(line, "\n"), "")
		switch {
		case line == "jobs:":
			in = true
		case !in || line == "":
		case key.MatchString(line):
			name = key.FindStringSubmatch(line)[1]
			jobs[name] = "\n"
		case line[0] != ' ':
			in = false
		default:
			jobs[name] += line + "\n"
		}
	}
	return jobs
}

// usesCache reports whether a step of text restores or saves an Actions cache: the cache action,
// setup-go without `cache: false`, or an action of this repository (under top) that does.
func usesCache(t *testing.T, top, text string) bool {
	t.Helper()
	if strings.Contains(text, "actions/cache") ||
		strings.Count(text, "actions/setup-go@") > strings.Count(text, "cache: false") {
		return true
	}
	for _, m := range regexp.MustCompile(`uses: \./(\.github/actions/[\w-]+)`).FindAllStringSubmatch(text, -1) {
		b, err := os.ReadFile(filepath.Join(top, filepath.FromSlash(m[1]), "action.yml"))
		if err != nil {
			t.Fatal(err)
		}
		if usesCache(t, top, string(b)) {
			return true
		}
	}
	return false
}

// isolationFaults is where a release workflow could let third-party test code, or what a cache
// holds, reach the files it signs and publishes. The jobs that ship are those that hand something
// on (an artifact, an output) or act in a protected environment: none may use a cache or run the
// tests or what seeds them, and the build waits for the job that does.
func isolationFaults(t *testing.T, top, text string) []string {
	t.Helper()
	jobs := workflowJobs(text)
	runsTests := regexp.MustCompile(`checks\.sh|test-seed\.sh|java-pack\.sh(\s*\n|\s+[^-\s])|go test|e2e\.sh|gate\.sh`)
	var faults, checks []string
	for _, name := range slices.Sorted(maps.Keys(jobs)) {
		job := jobs[name]
		if strings.Contains(job, "checks.sh") {
			checks = append(checks, name)
		}
		if !strings.Contains(job, "actions/upload-artifact") && !strings.Contains(job, "\n    outputs:") && !strings.Contains(job, "\n    environment:") {
			continue
		}
		if usesCache(t, top, job) {
			faults = append(faults, name+" uses a cache")
		}
		if m := runsTests.FindString(job); m != "" {
			faults = append(faults, name+" runs "+strings.TrimSpace(m))
		}
	}
	if len(checks) != 1 || !regexp.MustCompile(`\n    needs: \[?`+strings.Join(checks, "|")+`\b`).MatchString(jobs["build"]) {
		faults = append(faults, "build does not wait for the checks")
	}
	return faults
}

// A release's binaries are built on a runner that has run no third-party test code and restored no
// cache: the later jobs sign whatever that runner made, and building twice there and comparing
// cannot see a toolchain changed before both.
func TestReleaseIsolation(t *testing.T) {
	top := filepath.Join("..", "..")
	b, err := os.ReadFile(filepath.Join(top, ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	if jobs := workflowJobs(text); len(jobs) < 4 || jobs["build"] == "" || jobs["publish"] == "" {
		t.Fatalf("the jobs were not read: %v", slices.Sorted(maps.Keys(jobs)))
	}
	for _, f := range isolationFaults(t, top, text) {
		t.Error(f)
	}

	const step = "      - name: Assemble the Java pack\n        shell: bash\n        run: scripts/ci/java-pack.sh --no-seed\n"
	for _, c := range []struct{ name, old, new, want string }{
		{"the seed in the build", step, step + "      - uses: ./.github/actions/node-seed\n", "build uses a cache"},
		{"a cache in the build", step, step + "      - uses: actions/cache/restore@0 # v6\n", "build uses a cache"},
		{"the checks in the build", step, step + "      - run: scripts/ci/checks.sh\n", "build runs checks.sh"},
		{"the Java seed in the build", "java-pack.sh --no-seed", "java-pack.sh", "build runs java-pack.sh"},
		{"an artifact out of the checks", "        run: scripts/ci/checks.sh\n", "        run: scripts/ci/checks.sh\n      - uses: actions/upload-artifact@0\n", "checks uses a cache"},
		{"a build that does not wait", "    needs: checks", "", "build does not wait for the checks"},
	} {
		if strings.Count(text, c.old) != 1 {
			t.Errorf("%s: release.yml holds %q %d times", c.name, c.old, strings.Count(text, c.old))
			continue
		}
		if got := isolationFaults(t, top, strings.Replace(text, c.old, c.new, 1)); !slices.Contains(got, c.want) {
			t.Errorf("%s: found %q, want %q", c.name, got, c.want)
		}
	}
}
