package e2e

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/protocol"
)

// templateSeed is what packs/java/test-seed.sh --templates put in the stores TestJavaNewEveryTemplate
// copies offline: JK_E2E_TEMPLATES_SEEDED names the file listing the templates it seeded (CI's
// java job prints it into the job's environment; so does a developer who runs the seed). It
// decides what an offline template whose packages the stores lack is:
//
//   - seeded stores, a template the seed covers: a failure naming the packages and the seed. The
//     seed made that template with this tree's jk and resolved it with the network, so a package
//     missing now is a gap in the seed (a template or the resolver moved and the seed did not
//     follow), which must not pass as a skip (JK-MGM05).
//   - seeded stores, a template the seed does not cover (a framework's, a Node member's, the
//     plugin template's): a skip naming the packages; the network job runs it.
//   - no seed (a developer's own ~/.m2 and jk store, which hold whatever they hold): a skip naming
//     the packages; JK_E2E_NETWORK=1 fetches them.
type templateSeed struct {
	file string
	ids  map[string]bool
}

// readTemplateSeed is the seed JK_E2E_TEMPLATES_SEEDED names; none when unset. A variable naming
// a file that cannot be read fails: a CI job that seeded must not quietly fall back to skips.
func readTemplateSeed(t *testing.T) templateSeed {
	t.Helper()
	f := os.Getenv("JK_E2E_TEMPLATES_SEEDED")
	if f == "" {
		return templateSeed{}
	}
	b, err := os.ReadFile(f)
	if err != nil {
		t.Fatalf("JK_E2E_TEMPLATES_SEEDED names %s, which cannot be read (packs/java/test-seed.sh --templates writes it): %v", f, err)
	}
	s := templateSeed{file: f, ids: map[string]bool{}}
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			s.ids[l] = true
		}
	}
	return s
}

// missRow is the table row of a template whose step failed offline on packages the stores lack.
func (s templateSeed) missRow(id string, pkgs []string) string {
	what := "packages not in the stores"
	if len(pkgs) > 0 {
		what += ": " + strings.Join(pkgs, ", ")
	}
	switch {
	case s.file == "":
		return "skip: " + what + " (this machine's stores; JK_E2E_NETWORK=1 fetches them)"
	case !s.ids[id]:
		return "skip: " + what + " (not a template packs/java/test-seed.sh --templates seeds; the network job runs it)"
	}
	return "seed gap: " + what + ", though packs/java/test-seed.sh --templates seeded this template into them (" + s.file +
		"): the seed did not fetch what the template resolves now; its stderr says why (it seeds again whenever packs/java changes)"
}

var (
	// "package maven:org.jetbrains.kotlin:kotlin-stdlib: ..." (a step fetching a package it lacks)
	missPackage = regexp.MustCompile(`package maven:([\w.\-]+:[\w.\-]+)`)
	// "No versions of com.google.errorprone:error_prone_core match 2.51.0"
	missVersion = regexp.MustCompile(`No versions of ([\w.\-]+:[\w.\-]+) match ([\w.\-]+)`)
	// "org.scala-lang:scala3-compiler_3 3.10.0 is listed but cannot be downloaded"
	missListed = regexp.MustCompile(`([\w.\-]+:[\w.\-]+) ([\w.\-]+) is listed but cannot be downloaded`)
	// Get "https://repo.maven.apache.org/maven2/org/apache/groovy/groovy/6.0.0/groovy-6.0.0.jar"
	missURL = regexp.MustCompile(`Get "https?://[^"]*?/maven2/([^"]+)/([^/"]+)/([^/"]+)/[^/"]+"`)
)

// storeMiss reports whether a step that exited code with output out (offline; requests is how
// many requests the template's steps sent to the recording proxy so far) failed because the
// stores lack packages, and which: a resolution failure, a request that reached the proxy, or a
// message naming a package that could not be had.
func storeMiss(code int, out string, requests int) ([]string, bool) {
	if code == 0 {
		return nil, false
	}
	var pkgs []string
	add := func(p string) {
		if !slices.Contains(pkgs, p) {
			pkgs = append(pkgs, p)
		}
	}
	for _, m := range missURL.FindAllStringSubmatch(out, -1) {
		add(strings.ReplaceAll(m[1], "/", ".") + ":" + m[2] + ":" + m[3])
	}
	for _, m := range missVersion.FindAllStringSubmatch(out, -1) {
		add(m[1] + ":" + m[2])
	}
	for _, m := range missListed.FindAllStringSubmatch(out, -1) {
		add(m[1] + ":" + m[2])
	}
	if len(pkgs) == 0 {
		for _, m := range missPackage.FindAllStringSubmatch(out, -1) {
			add(m[1])
		}
	}
	return pkgs, len(pkgs) > 0 || requests > 0 || code == protocol.ExitResolve
}

// exitOf is the exit code a step's summary ("exit 6: ...", dayOneStep) names; 1 when it names none.
func exitOf(summary string) int {
	var code int
	if n, _ := strings.CutPrefix(summary, "exit "); n != summary {
		for _, c := range n {
			if c < '0' || c > '9' {
				break
			}
			code = code*10 + int(c-'0')
		}
	}
	if code == 0 {
		return 1
	}
	return code
}
