package release

import (
	"fmt"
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

// jobNeeds are the jobs a job waits for.
func jobNeeds(job string) []string {
	m := regexp.MustCompile(`\n    needs: \[?([\w, -]+)`).FindStringSubmatch(job)
	if m == nil {
		return nil
	}
	return strings.FieldsFunc(m[1], func(r rune) bool { return r == ',' || r == ' ' })
}

// isolationFaults is where a release workflow could let third-party test code, or what a cache
// holds, reach the files it signs and publishes. The jobs that ship are those that hand something
// on (an artifact, an output) or act in a protected environment: none may use a cache or run the
// tests or what seeds them, and the build waits for the job that does. Two more kinds of outside
// code have a job each: a tool fetched for the release (govulncheck), whose job reads the built
// files, hands nothing on, and is waited for by every job that acts in an environment; and the npm
// packages that build the dashboard, whose job hands on the files of web/dist and nothing else.
func isolationFaults(t *testing.T, top, text string) []string {
	t.Helper()
	jobs := workflowJobs(text)
	runsTests := regexp.MustCompile(`checks\.sh|test-seed\.sh|java-pack\.sh(\s*\n|\s+[^-\s])|go test|e2e\.sh|gate\.sh`)
	outsideTool := regexp.MustCompile(`vuln\.sh|govulncheck|go install`)
	npm := regexp.MustCompile(`web\.sh|\bnpm\b|\bnpx\b`)
	var faults, checks, vulns, webs []string
	for _, name := range slices.Sorted(maps.Keys(jobs)) {
		job := jobs[name]
		if strings.Contains(job, "checks.sh") {
			checks = append(checks, name)
		}
		if strings.Contains(job, "vuln.sh") {
			vulns = append(vulns, name)
		}
		if npm.MatchString(job) {
			webs = append(webs, name)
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
		if m := outsideTool.FindString(job); m != "" {
			faults = append(faults, name+" hands files on and runs "+m)
		}
	}
	if len(checks) != 1 || !slices.Contains(jobNeeds(jobs["build"]), checks[0]) {
		faults = append(faults, "build does not wait for the checks")
	}

	if len(vulns) != 1 {
		faults = append(faults, "no one job looks for vulnerabilities")
	} else {
		if !regexp.MustCompile(`actions/download-artifact@\S+\s+with:\s+name: unsigned-site\n`).MatchString(jobs[vulns[0]]) {
			faults = append(faults, vulns[0]+" does not read the built files")
		}
		for _, name := range slices.Sorted(maps.Keys(jobs)) {
			if strings.Contains(jobs[name], "\n    environment:") && !slices.Contains(jobNeeds(jobs[name]), vulns[0]) {
				faults = append(faults, name+" does not wait for the vulnerabilities")
			}
		}
	}

	if len(webs) != 1 {
		return append(faults, fmt.Sprintf("npm packages run in the jobs %q, want one", webs))
	}
	web := jobs[webs[0]]
	if !slices.Contains(jobNeeds(jobs["build"]), webs[0]) {
		faults = append(faults, "build does not wait for the dashboard")
	}
	if strings.Count(web, "actions/upload-artifact") != 1 || !strings.Contains(web, "\n          path: web/dist\n") {
		faults = append(faults, webs[0]+" hands on more than web/dist")
	}
	if m := regexp.MustCompile(`\n    (outputs|environment):|: write\b|secrets\.`).FindString(web); m != "" {
		faults = append(faults, webs[0]+" has "+strings.TrimSpace(m))
	}
	if !regexp.MustCompile(`name: web-dist\s+path: web/dist\n`).MatchString(jobs["build"]) {
		faults = append(faults, "build does not put the dashboard into web/dist alone")
	}
	return faults
}

// No release ships its Windows executables unsigned: the job that signs them fails without its
// identity, skips no step, and the publish job waits for it and always takes the signed files.
func TestReleaseSignsWindows(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "release.yml"))
	if err != nil {
		t.Fatal(err)
	}
	jobs := workflowJobs(string(b))
	sign, publish := jobs["authenticode"], jobs["publish"]
	if !regexp.MustCompile(`#missing\[@\]\} -gt 0 \]\]; then\s+echo "::error [^\n]+\s+exit 1\s+fi`).MatchString(sign) {
		t.Error("the authenticode job does not fail when its identity is missing")
	}
	if regexp.MustCompile(`\n(      - |        )(if|continue-on-error):`).MatchString(sign) {
		t.Error("a step of the authenticode job can be skipped or its failure passed over")
	}
	if !slices.Contains(jobNeeds(publish), "authenticode") {
		t.Error("the publish job does not wait for the authenticode job")
	}
	if !regexp.MustCompile(`\n      - uses: actions/download-artifact@\S+\s+with:\s+name: windows-signed\n`).MatchString(publish) ||
		!regexp.MustCompile(`\n      - name: [^\n]+\n        shell: bash\n        env:\n[^\n]+\n        run: \|\n(          [^\n]*\n)*? +go run \S+jk-dist swap-signed`).MatchString(publish) {
		t.Error("the publish job can publish the unsigned executables")
	}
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

	bare := regexp.MustCompile(`(?m)^ +#.*\n`).ReplaceAllString(text, "") // no comment between two steps
	const step = "      - name: Assemble the Java pack\n        shell: bash\n        run: scripts/ci/java-pack.sh --no-seed\n"
	const vuln = "        run: scripts/ci/vuln.sh \"$RUNNER_TEMP/site/$VERSION\"\n"
	const web = "        run: scripts/ci/web.sh\n"
	for _, c := range []struct{ name, old, new, want string }{
		{"the seed in the build", step, step + "      - uses: ./.github/actions/node-seed\n", "build uses a cache"},
		{"a cache in the build", step, step + "      - uses: actions/cache/restore@0 # v6\n", "build uses a cache"},
		{"the checks in the build", step, step + "      - run: scripts/ci/checks.sh\n", "build runs checks.sh"},
		{"the Java seed in the build", "java-pack.sh --no-seed", "java-pack.sh", "build runs java-pack.sh"},
		{"an artifact out of the checks", "        run: scripts/ci/checks.sh\n", "        run: scripts/ci/checks.sh\n      - uses: actions/upload-artifact@0\n", "checks uses a cache"},
		{"a build that does not wait for the checks", "    needs: [checks, web]", "    needs: web", "build does not wait for the checks"},
		{"a build that does not wait for the dashboard", "    needs: [checks, web]", "    needs: checks", "build does not wait for the dashboard"},
		{"the vulnerability check in the build", step, step + "      - run: scripts/ci/vuln.sh site\n", "build hands files on and runs vuln.sh"},
		{"a tool from outside in the build", step, step + "      - run: go install example.com/tool@v1\n", "build hands files on and runs go install"},
		{"an artifact out of the vulnerability check", vuln, vuln + "      - uses: actions/upload-artifact@0\n", "vulnerabilities hands files on and runs vuln.sh"},
		{"no vulnerability check", vuln, "", "no one job looks for vulnerabilities"},
		{"signing that does not wait for it", "    needs: [build, vulnerabilities]", "    needs: build", "authenticode does not wait for the vulnerabilities"},
		{"publishing that does not wait for it", "    needs: [build, vulnerabilities, authenticode]", "    needs: [build, authenticode]", "publish does not wait for the vulnerabilities"},
		{"npm in the build", step, step + "      - run: npm ci\n", `npm packages run in the jobs ["build" "web"], want one`},
		{"a second artifact out of the dashboard's job", web, web + "      - uses: actions/upload-artifact@0\n", "web hands on more than web/dist"},
		{"the whole checkout out of the dashboard's job", "          path: web/dist\n          if-no-files-found", "          path: .\n          if-no-files-found", "web hands on more than web/dist"},
		{"a token in the dashboard's job", web, web + "        env: {T: \"${{ secrets.T }}\"}\n", "web has secrets."},
		{"the dashboard over the checkout", "          path: web/dist\n      - name: Assemble", "          path: .\n      - name: Assemble", "build does not put the dashboard into web/dist alone"},
	} {
		if strings.Count(bare, c.old) != 1 {
			t.Errorf("%s: release.yml holds %q %d times", c.name, c.old, strings.Count(bare, c.old))
			continue
		}
		if got := isolationFaults(t, top, strings.Replace(bare, c.old, c.new, 1)); !slices.Contains(got, c.want) {
			t.Errorf("%s: found %q, want %q", c.name, got, c.want)
		}
	}
}
