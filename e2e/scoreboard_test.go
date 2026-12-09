package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/transport"
	"jumpkick.build/jk/packs/java/javatest"
	"jumpkick.build/jk/protocol"
)

// The real-projects scoreboard (docs/scoreboard.md): open-source projects of every shape the first
// release claims, each pinned to a tag or commit, cloned once into a work directory and copied fresh
// for every system that builds it. For each, from a fresh private home (empty stores, nothing
// seeded): the Go jk imports it (a Maven or Gradle build; a Go module needs nothing), builds it
// without tests, tests it, answers one `jk code usages` question on a well-known symbol and runs
// `jk guard`; then, opted in, the project's own tool (Maven, the Gradle wrapper, go) builds and
// tests it, and the Java-only jk 0.60.0 (the release packs/java/build-home.sh pins) imports, builds
// and tests it. Each step's exit, wall, the peak resident memory of every process the step's
// system started (summed, sampled every 250 ms; Linux only) and test counts go to
// <work>/results/<project>.json and a table row in the log.
//
//	JK_E2E_SCOREBOARD=<work dir> JK_E2E_NETWORK=1 go test ./e2e -count=1 -timeout 0 -v \
//	    -run 'TestRealProjects$'            (or 'TestRealProjects/commons-text$')
//	JK_E2E_SCOREBOARD_REF=1   also the project's own tool (JK_E2E_MAVEN=<a Maven home>, else mvn on PATH)
//	JK_E2E_SCOREBOARD_OLD=1   also the Java-only jk 0.60.0 (Maven and Gradle projects)
//	JK_E2E_SCOREBOARD_M2_SETTINGS=<file> a Maven settings.xml put in the Go jk's private home (a mirror, say)
//	JK_E2E_SCOREBOARD_REF_MIRROR=0 the project's own tool asks Maven Central itself; by default Maven gets
//	                          a private settings.xml (-s) whose mirror of central is Google's copy of it, and
//	                          the Gradle wrapper an init script (in its private Gradle home) that sends the
//	                          repositories at Central's URLs there, so reference timings do not depend on
//	                          Central's rate limit; the Java-only jk keeps its own behaviour (it asks the
//	                          mirror first for release files and once Central refuses)
//	JK_E2E_SCOREBOARD_JK=0    leave the Go jk out (a reference-only run)
//	JK_E2E_SCOREBOARD_RETEST=1 both jks test a second time (--rerun, same home): step "retest"
//	JK_E2E_SCOREBOARD_REPLAY=1 the Go jk tests once more as asked (same home and tree): step "replay"
//	JK_E2E_SCOREBOARD_SECOND=1 the second run, Go rows, the Go jk and the reference alike: steps
//	                          "build2" (nothing changed), "test2" and "test3" (again: a suite that writes
//	                          into its own tree starts the second from another tree), "edit-test" (one body edit)
//	JK_E2E_SCOREBOARD_TEST=0  the Go jk's test step left out: the graph question asked after the build
//	                          (what a graph re-measure needs: jkd's background compile builds the tests)
//	JK_E2E_SCOREBOARD_AFTER_TEST=0 the Go jk's graph question and guard left out (a test-step measurement)
//	JK_E2E_SCOREBOARD_TEST_JDK=21 sets the imported `[java.test] jdk` of every member (the tests' JDK alone)
//	JK_E2E_SCOREBOARD_JK_TEST="-m a,b" replaces the arguments of the Go jk's `jk test` (a narrower measurement)
//	JK_E2E_SCOREBOARD_JK_TEST_ENV="A=1;B=2" variables for the Go jk's test steps (a test JVM's GC log
//	                          through JAVA_TOOL_OPTIONS, say); jkd's memory.json and log are kept beside the logs
//	JK_E2E_JDKS=<dir>         where the reference tools' JDKs are found (default ~/.jdks)
//	JK_E2E_SCOREBOARD_UNTIL=build every system stops after its build step (no test, usages or guard):
//	                          alternating build-only runs of two jk trees on one machine
//	JK_E2E_SCOREBOARD_WARM=1  both jks start their timed steps from a home whose stores already hold
//	                          the project's dependencies: an untimed `import` and `build -S` in another
//	                          copy first, then the daemon (engine) stopped and the action records
//	                          removed, so neither side's timed import or build measures a cold
//	                          download the other's does not (the stores keep what was fetched)
//	JK_E2E_SCOREBOARD_JK_IMPORT=<file> the build file the Go jk's timed `jk import` reads (by default the
//	                          first one its packs recognise: spock-example's pom.xml, where the Java-only
//	                          jk is given its Gradle settings file)
//	JK_E2E_SCOREBOARD_TRACE=1 also every sample's processes, per step, to <work>/logs/<project>/<system>-<step>.trace:
//	                          "<ms> <pid> <ppid> <rss KiB> <comm> <cpu ms>" lines, a "# <ms> <pid> <cmdline>" line on a
//	                          process's first sample (the process tree over time: what is alive at the peak)
//
// A record, not a gate: a project's failures are its row; a subtest fails only when its harness
// could not run it (a clone that failed, a home the checks refused).
func TestRealProjects(t *testing.T) {
	work := os.Getenv("JK_E2E_SCOREBOARD")
	if work == "" {
		t.Skip("JK_E2E_SCOREBOARD=<work dir> JK_E2E_NETWORK=1 builds the scoreboard's real projects (docs/scoreboard.md)")
	}
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("the scoreboard clones projects and fetches their dependencies: JK_E2E_NETWORK=1")
	}
	if runtime.GOOS == "windows" {
		t.Skip("the scoreboard's reference runs and peak sampling are written for Unix")
	}
	work, err := filepath.Abs(work)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range realProjects {
		t.Run(p.name, func(t *testing.T) { scoreProject(t, work, p) })
	}
}

// realProject is one row of the scoreboard.
type realProject struct {
	name  string
	repo  string // https://github.com/<repo>
	ref   string // a tag, or a full commit
	sub   string // the project's directory in the clone ("" for its root)
	shape string
	tool  string // maven, gradle or go
	// usages is the `jk code usages` question: a well-known symbol of the project.
	usages string
	// java is the JDK feature release the project's own tool runs on (0: the newest JDK 25+ found).
	java int
	// refTest replaces the reference test command's arguments (after the tool), for a project
	// whose full suite needs a service (Docker) the scoreboard does not start.
	refTest []string
	// jkTest are the arguments of `jk test` beside -O jsonl (the same scope as refTest).
	jkTest []string
	// refBuild replaces the reference build command's arguments, jkBuild are `jk build -S`'s
	// (a scope every system builds alike).
	refBuild, jkBuild []string
	// main is the program's class, declared ([java.application] main) when the build refuses to
	// package without one: the Java-only jk found it by scanning the classes, the pack does not.
	main string
	// limit bounds one command (30 minutes when zero).
	limit time.Duration
	// edit is a source file (relative to the project) the second-run steps change in the body
	// only (JK_E2E_SCOREBOARD_SECOND=1): an unexported, unused function appended, so the package
	// and what links it compile again and their tests run again, the same edit on every system.
	edit string
}

var realProjects = []realProject{
	{name: "commons-lang", repo: "apache/commons-lang", ref: "rel/commons-lang-3.21.0", shape: "Maven, one module, 96k test cases", tool: "maven", usages: "CharSequenceUtils.indexOf", java: 17},
	{name: "commons-text", repo: "apache/commons-text", ref: "rel/commons-text-1.15.0", shape: "Maven, one module", tool: "maven", usages: "StringSubstitutor.replace", java: 17},
	{name: "commons-io", repo: "apache/commons-io", ref: "rel/commons-io-2.22.0", shape: "Maven, one module", tool: "maven", usages: "IOUtils.copy", java: 17},
	{name: "commons-collections", repo: "apache/commons-collections", ref: "rel/commons-collections-4.6.0", shape: "Maven, one module", tool: "maven", usages: "CollectionUtils.isEmpty", java: 17},
	{name: "gson", repo: "google/gson", ref: "gson-parent-2.13.2", shape: "Maven, multi-module (5)", tool: "maven", usages: "Gson.toJson", java: 17},
	{name: "jackson-core", repo: "FasterXML/jackson-core", ref: "jackson-core-2.20.0", shape: "Maven, one module, Java 8 target", tool: "maven", usages: "JsonParser.nextToken", java: 17},
	{name: "assertj", repo: "assertj/assertj", ref: "assertj-build-3.27.6", shape: "Maven, multi-module, large", tool: "maven", usages: "Assertions.assertThat", java: 21},
	{name: "guava", repo: "google/guava", ref: "v33.5.0", shape: "Maven, multi-module, large (without guava-gwt)", tool: "maven", usages: "ImmutableList.of", java: 21, limit: 90 * time.Minute,
		// guava-gwt unpacks guava-tests' test sources, which a plain `mvn package` cannot resolve
		// (they must be installed first): left out everywhere.
		refBuild: []string{"-pl", "!guava-gwt", "-DskipTests", "package"}, refTest: []string{"-pl", "!guava-gwt", "test"},
		jkBuild: []string{"-m", "guava,guava-testlib,guava-tests"}, jkTest: []string{"-m", "guava,guava-testlib,guava-tests"}},
	{name: "spring-petclinic", repo: "spring-projects/spring-petclinic", ref: "6b2ad3e46f086bcafdb102314a605e837f582e1e", shape: "Maven, Spring Boot application", tool: "maven", usages: "OwnerRepository.findById", java: 25,
		main: "org.springframework.samples.petclinic.PetClinicApplication",
		// Its MySQL and Postgres integration tests start Testcontainers (Docker); the H2 suite runs.
		refTest: []string{"test", "-Dtest=!MySqlIntegrationTests,!PostgresIntegrationTests", "-Dsurefire.failIfNoSpecifiedTests=false"}},
	{name: "quarkus-getting-started", repo: "quarkusio/quarkus-quickstarts", ref: "28076cfc10b3c179a92157dc98580550b1dfbed7", sub: "getting-started", shape: "Maven, Quarkus application", tool: "maven", usages: "GreetingService.greeting", java: 21},
	{name: "mockito", repo: "mockito/mockito", ref: "v5.20.0", shape: "Gradle Kotlin DSL, multi-project (Java, Kotlin and Groovy tests)", tool: "gradle", usages: "Mockito.mock", java: 17,
		// The core alone: the extensions' and integration tests' builds read mockito-core's test
		// fixtures, which the pack refuses in a jkd workspace (docs/scoreboard.md, ticket 7).
		refTest: []string{":mockito-core:test", "--continue"},
		jkTest:  []string{"-m", "mockito-core", "--continue"},
		jkBuild: []string{"-m", "mockito-core"}},
	{name: "hoplite", repo: "sksamuel/hoplite", ref: "v2.9.0", shape: "Gradle Kotlin DSL, multi-project, Kotlin", tool: "gradle", usages: "ConfigLoaderBuilder.addSource", java: 17,
		// Some modules' tests start Testcontainers (Vault, Consul, LocalStack); the core's run.
		refTest: []string{":hoplite-core:test", ":hoplite-yaml:test", ":hoplite-json:test", ":hoplite-toml:test", "--continue"},
		jkTest:  []string{"-m", "hoplite-core,hoplite-yaml,hoplite-json,hoplite-toml", "--continue"},
		jkBuild: []string{"-m", "hoplite-core,hoplite-yaml,hoplite-json,hoplite-toml"}},
	{name: "spock-example", repo: "spockframework/spock-example", ref: "1b75e0e0d274406afa43fbcda8855de46b41262e", shape: "Gradle Groovy DSL, Groovy (Spock)", tool: "gradle", usages: "Publisher.send", java: 17},
	{name: "cobra", repo: "spf13/cobra", ref: "v1.10.1", shape: "Go, one module", tool: "go", usages: "Command.Execute", edit: "command.go"},
	{name: "go-sqlite3", repo: "mattn/go-sqlite3", ref: "v1.14.32", shape: "Go, cgo", tool: "go", usages: "SQLiteConn.Exec", edit: "sqlite3.go"},
	{name: "sentry-go", repo: "getsentry/sentry-go", ref: "v0.35.3", shape: "Go, go.work of 18 modules", tool: "go", usages: "Client.CaptureException", edit: "client.go"},
	{name: "caddy", repo: "caddyserver/caddy", ref: "v2.10.2", shape: "Go, one large module", tool: "go", usages: "Context.LoadModule", edit: "caddyconfig/httpcaddyfile/options.go"},
	{name: "helm", repo: "helm/helm", ref: "v3.19.0", shape: "Go, Kubernetes client CLI", tool: "go", usages: "Configuration.Init", edit: "pkg/action/install.go"},
}

// sbStep is how one command of one system ended.
type sbStep struct {
	OK      bool    `json:"ok"`
	Exit    int     `json:"exit"`
	WallS   float64 `json:"wallS"`
	PeakMiB int64   `json:"peakMiB,omitempty"`
	AtPeak  string  `json:"atPeak,omitempty"` // the largest holders at the peak, by process name
	// NotBuilt are the members a green jk run left unbuilt, with why (its "not built" warnings).
	NotBuilt []string `json:"notBuilt,omitempty"`
	Load     float64  `json:"load"`
	Passed   int      `json:"passed,omitempty"`
	Failed   int      `json:"failed,omitempty"`
	Skipped  int      `json:"skipped,omitempty"`
	Error    string   `json:"error,omitempty"`
	Note     string   `json:"note,omitempty"`
	// TestJDKs are the runtimes the plan said ran the tests ("tests run on <identity>: <members>").
	TestJDKs []string `json:"testJdks,omitempty"`
	// Verdict is the Java-only jk's usages answer judged by sbGraphVerdict (step "usages").
	Verdict string `json:"verdict,omitempty"`
	// Network is the Go jk's registry traffic for the step, by host (its job outcome's network):
	// requests, HTTP 429s, requests not sent while a host cooled down, and time waited.
	Network []protocol.HostTraffic `json:"network,omitempty"`
}

// sbGraph is the answer to the project's usages question: the first, and the last of the asks
// made while it was not yet exact (the exact pass starts at the first question).
type sbGraph struct {
	Query     string         `json:"query"`
	OK        bool           `json:"ok"`
	Asks      int            `json:"asks"`
	FirstTier string         `json:"firstTier,omitempty"`
	Tier      string         `json:"tier,omitempty"`
	Sites     int            `json:"sites"`
	Tally     map[string]int `json:"tally,omitempty"`
	Complete  bool           `json:"complete"`
	Files     int            `json:"files,omitempty"`
	Note      string         `json:"note,omitempty"`
	// Why is the answer's completeness line: what it lacks, by file and member.
	Why string `json:"why,omitempty"`
	// Verdict is sbGraphVerdict's judgment of the answer, the rule both jks are judged by.
	Verdict string  `json:"verdict,omitempty"`
	Error   string  `json:"error,omitempty"`
	WallS   float64 `json:"wallS"`
	// PeakMiB is the largest sum of the run's resident sets while it was asked (a background
	// compile the question started included), JkdPeakMiB jkd's own; sampled every 250 ms.
	PeakMiB    int64 `json:"peakMiB,omitempty"`
	JkdPeakMiB int64 `json:"jkdPeakMiB,omitempty"`
}

// sampleJkd samples, every 250 ms until stop is closed, the summed resident set of the processes
// markers name and jkd's own; the peaks of each, in bytes, on done.
func sampleJkd(markers []string, stop <-chan struct{}, done chan<- [2]int64) {
	var tree, jkd int64
	tk := time.NewTicker(250 * time.Millisecond)
	defer tk.Stop()
	for {
		var sum int64
		for _, pid := range markedPIDs(markers) {
			rss := pidRSS(pid)
			sum += rss
			if procName(pid) == "jkd" {
				jkd = max(jkd, rss)
			}
		}
		tree = max(tree, sum)
		select {
		case <-stop:
			done <- [2]int64{tree, jkd}
			return
		case <-tk.C:
		}
	}
}

type sbResult struct {
	Project string             `json:"project"`
	Repo    string             `json:"repo"`
	Ref     string             `json:"ref"`
	Commit  string             `json:"commit"`
	Shape   string             `json:"shape"`
	Tool    string             `json:"tool"`
	Machine string             `json:"machine"`
	CPUs    int                `json:"cpus"`
	When    string             `json:"when"`
	JK      map[string]*sbStep `json:"jk,omitempty"`
	Graph   *sbGraph           `json:"graph,omitempty"`
	RefTool map[string]*sbStep `json:"reference,omitempty"`
	RefJDK  string             `json:"referenceJdk,omitempty"`
	Old     map[string]*sbStep `json:"javaOnlyJk,omitempty"`
}

func scoreProject(t *testing.T, work string, p realProject) {
	src := sbClone(t, work, p)
	host, _ := os.Hostname()
	res := &sbResult{Project: p.name, Repo: p.repo, Ref: p.ref, Commit: sbCommit(src), Shape: p.shape, Tool: p.tool,
		Machine: host, CPUs: runtime.NumCPU(), When: time.Now().UTC().Format(time.RFC3339)}
	logs := filepath.Join(work, "logs", p.name)
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	// A run of some systems replaces their logs and keeps the others'.
	clearLogs := func(prefix string) {
		old, _ := filepath.Glob(filepath.Join(logs, prefix+"-*"))
		for _, f := range old {
			_ = os.RemoveAll(f)
		}
	}
	out := filepath.Join(work, "results", p.name+".json")
	if b, err := os.ReadFile(out); err == nil {
		// A run of one system keeps the others' last results.
		var old sbResult
		if json.Unmarshal(b, &old) == nil {
			res.JK, res.Graph, res.RefTool, res.Old = old.JK, old.Graph, old.RefTool, old.Old
		}
	}
	save := func() {
		b, _ := json.MarshalIndent(res, "", "  ")
		_ = os.MkdirAll(filepath.Dir(out), 0o755)
		if err := os.WriteFile(out, append(b, '\n'), 0o644); err != nil {
			t.Error(err)
		}
	}
	limit := p.limit
	if limit == 0 {
		limit = 30 * time.Minute
	}
	if os.Getenv("JK_E2E_SCOREBOARD_JK") != "0" {
		res.JK, res.Graph = map[string]*sbStep{}, nil
		clearLogs("jk")
		scoreJK(t, src, logs, p, limit, res)
		save()
	}
	if os.Getenv("JK_E2E_SCOREBOARD_REF") == "1" {
		res.RefTool = map[string]*sbStep{}
		clearLogs("ref")
		jdk := jdkRelease(p.java)
		if jdk == "" {
			jdk = jdkHome()
		}
		res.RefJDK = filepath.Base(jdk)
		scoreReference(t, work, src, logs, p, limit, res.RefTool)
		save()
	}
	if os.Getenv("JK_E2E_SCOREBOARD_OLD") == "1" && p.tool != "go" {
		res.Old = map[string]*sbStep{}
		clearLogs("old")
		scoreOldJK(t, work, src, logs, p, limit, res.Old)
		save()
	}
	t.Log(sbRow(res))
}

// sbClone is the project's clone at its ref under <work>/src (made once), and the project's
// directory in it.
func sbClone(t *testing.T, work string, p realProject) string {
	t.Helper()
	dir := filepath.Join(work, "src", p.name)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		_ = os.RemoveAll(dir)
		git := func(d string, args ...string) {
			cmd := exec.Command("git", args...)
			cmd.Dir = d
			// No user's or system's git configuration: a clone in a home of its own.
			gh := filepath.Join(work, "gituser")
			_ = os.MkdirAll(gh, 0o700)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + gh, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
			if b, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, b)
			}
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		url := "https://github.com/" + p.repo
		if regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(p.ref) {
			git(dir, "init", "-q")
			git(dir, "fetch", "-q", "--depth", "1", url, p.ref)
			git(dir, "-c", "advice.detachedHead=false", "checkout", "-q", "FETCH_HEAD")
		} else {
			git(filepath.Dir(dir), "-c", "advice.detachedHead=false", "clone", "-q", "--depth", "1", "--branch", p.ref, url, p.name)
		}
	}
	return filepath.Join(dir, p.sub)
}

func sbCommit(dir string) string {
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1"}
	b, _ := cmd.Output()
	return strings.TrimSpace(string(b))
}

// sbCopy copies the project (no .git, no build output) to a new directory under parent.
func sbCopy(t *testing.T, src, parent string) string {
	t.Helper()
	dir := filepath.Join(parent, "src")
	copyScenario(t, src, dir)
	return dir
}

// ---- the Go jk ----

func scoreJK(t *testing.T, src, logs string, p realProject, limit time.Duration, res *sbResult) {
	var e *env
	if p.tool == "go" {
		e = newEnv(t)
		tmp := filepath.Dir(e.home)
		// A fresh module cache, and the module proxy (the harness's default is the machine's
		// cache, read only).
		e.vars = append(e.vars, "GOMODCACHE="+filepath.Join(tmp, "gomod"), "GOPATH="+filepath.Join(tmp, "gopath"),
			"GOPROXY=https://proxy.golang.org,direct", "GOSUMDB=sum.golang.org", "GOFLAGS=-modcacherw",
			// The project's go.work as the go command finds it, as in the reference run (the
			// harness's default, GOWORK=off, built sentry-go's 18 modules each on its own).
			"GOWORK=")
	} else {
		// A fresh home: empty stores, as a new user's.
		e = javaEnvWith(t, func(dir string) javatest.Stores {
			s := javatest.Stores{Home: filepath.Join(dir, "jkhome"), Store: filepath.Join(dir, "store"), M2: filepath.Join(dir, "m2")}
			for _, d := range []string{s.Home, s.Store, s.M2} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			return s
		})
	}
	e.timeout = limit
	if p.tool != "go" {
		sbLinkJDKs(t, e.user)
		if f := os.Getenv("JK_E2E_SCOREBOARD_M2_SETTINGS"); f != "" {
			// A Maven settings.xml in the Go jk's private home (a corporate mirror, say): what the
			// lock records and which hosts are asked under it.
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(e.user, ".m2"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(e.user, ".m2", "settings.xml"), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	tmp := filepath.Dir(e.home)
	dir := sbCopy(t, src, t.TempDir())
	markers := []string{tmp, filepath.Dir(filepath.Dir(dir))}
	for _, kv := range e.vars {
		if v, ok := strings.CutPrefix(kv, "JK_STORE_DIR="); ok {
			markers = append(markers, filepath.Dir(v))
		}
	}
	// jkd (and its pack host, still indexing for an answer that was not complete) stops with this
	// system's turn: it would otherwise take the cores of the reference and Java-only jk runs.
	defer func() { e.stopDaemon(); killMarked(markers) }()
	step := func(name string, args ...string) (*sbStep, result) {
		load := load1()
		s := sampleMarked(markers, sbTrace(logs, "jk-"+name))
		r := e.jk(dir, args...)
		peak := s.stop()
		_ = os.WriteFile(filepath.Join(logs, "jk-"+name+".log"), []byte(r.String()), 0o644)
		st := &sbStep{OK: r.code == 0, Exit: r.code, WallS: r.wall.Seconds(), PeakMiB: peak >> 20, Load: load, AtPeak: s.atPeak,
			NotBuilt: notBuilt(r.stdout), Network: jobNetwork(r.stdout)}
		if w := sbWaiting(st.Network); w != "" {
			t.Logf("%s %s: %s", p.name, name, w)
		}
		if r.code != 0 {
			st.Error = firstError(r)
		}
		res.JK[name] = st
		return st, r
	}
	importArgs := append([]string{"import"}, strings.Fields(os.Getenv("JK_E2E_SCOREBOARD_JK_IMPORT"))...)
	if sbWarm() && p.tool != "go" {
		// The stores warmed in another copy, untimed; the timed steps start with no daemon and no
		// action records, as the Java-only jk's do.
		warm := sbCopy(t, src, t.TempDir())
		r := e.jk(warm, importArgs...)
		_ = os.WriteFile(filepath.Join(logs, "jk-warm-import.log"), []byte(r.String()), 0o644)
		r = e.jk(warm, append([]string{"-O", "jsonl", "build", "-S"}, p.jkBuild...)...)
		_ = os.WriteFile(filepath.Join(logs, "jk-warm-build.log"), []byte(r.String()), 0o644)
		e.stopDaemon()
		killMarked(markers)
		if err := os.RemoveAll(filepath.Join(e.home, "cache", "actions")); err != nil {
			t.Fatal(err)
		}
	}
	if p.tool != "go" {
		st, r := step("import", importArgs...)
		st.Note = importNote(r.stdout + r.stderr)
		keepManifests(dir, filepath.Join(logs, "jk-manifests"))
		if !st.OK {
			return
		}
		if v := os.Getenv("JK_E2E_SCOREBOARD_TEST_JDK"); v != "" {
			st.Note = joinNote(st.Note, fmt.Sprintf("[java.test] jdk set to %s in %d manifests", v, setTestJDK(t, dir, v)))
		}
	}
	buildArgs := append([]string{"-O", "jsonl", "build", "-S"}, p.jkBuild...)
	st, r := step("build", buildArgs...)
	// The lock the build wrote, kept: its rows' source says which repository identity it records.
	if b, err := os.ReadFile(filepath.Join(dir, "jk-lock.toml")); err == nil {
		_ = os.WriteFile(filepath.Join(logs, "jk-lock.toml"), b, 0o644)
	}
	if !st.OK && strings.Contains(r.stdout+r.stderr, "[lint]: no installed plugin reads this table") {
		// jk import wrote [java.lint] (the POM's Checkstyle, SpotBugs or PMD), which the pack does
		// not build: recorded, then built without it, so the rest of the row says something.
		n := dropTable(t, dir, "java.lint")
		res.JK["build-as-imported"] = st
		st, _ = step("build", buildArgs...)
		st.Note = joinNote(st.Note, fmt.Sprintf("after dropping [java.lint] from %d manifests (refused as imported)", n))
	}
	if !st.OK && lintFailed(r.stdout) && res.JK["build-as-imported"] == nil {
		// [java.lint] (the POM's Checkstyle, SpotBugs or PMD) failed the build where Maven runs
		// them only at verify, or not at all: recorded, then built without it, as the Java-only
		// jk's row is.
		n := dropTable(t, dir, "java.lint")
		res.JK["build-as-imported"] = st
		st, r = step("build", buildArgs...)
		st.Note = joinNote(st.Note, fmt.Sprintf("after dropping [java.lint] from %d manifests (failed as imported)", n))
	}
	if !st.OK && p.main != "" && strings.Contains(r.stdout+r.stderr, "no main class for the Boot jar") {
		// The pack hands the Boot packager only a declared main: recorded, then declared.
		f := filepath.Join(dir, "jk.toml")
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, append(b, []byte("\n[java.application]\nmain = \""+p.main+"\"\n")...), 0o644); err != nil {
			t.Fatal(err)
		}
		res.JK["build-as-imported"] = st
		st, _ = step("build", buildArgs...)
		st.Note = joinNote(st.Note, "after declaring [java.application] main (refused as imported: no main class for the Boot jar)")
	}
	if !st.OK {
		return
	}
	if sbBuildOnly() {
		if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
			_ = os.WriteFile(filepath.Join(logs, "jk-jkd.log"), b, 0o644)
		}
		return
	}
	if os.Getenv("JK_E2E_SCOREBOARD_TEST") == "0" {
		res.Graph = askUsages(e, dir, logs, p.usages, markers)
		return
	}
	// Every system runs every test it can: jk's --continue (it stops a member's other test steps
	// after one fails), Maven's -fae, Gradle's --continue; go test runs every package anyway.
	jkTest := p.jkTest
	if v := os.Getenv("JK_E2E_SCOREBOARD_JK_TEST"); v != "" {
		jkTest = strings.Fields(v)
	}
	testArgs := append([]string{"-O", "jsonl", "test"}, jkTest...)
	if !slices.Contains(testArgs, "--continue") {
		testArgs = append(testArgs, "--continue")
	}
	// The test steps' events go to a file and are counted from it, line by line: guava's 1.7
	// million cases held as text and maps took this test binary past 9 GiB.
	events := filepath.Join(logs, "jk-test.events.jsonl")
	e.stdoutTo = events
	if v := os.Getenv("JK_E2E_SCOREBOARD_JK_TEST_ENV"); v != "" {
		// Variables for the test steps' client and the jobs it sends (a test JVM's GC log through
		// JAVA_TOOL_OPTIONS, which jk passes to test JVMs keyed): a measurement's, never a default.
		// JAVA_TOOL_OPTIONS joins the harness's own (its private user.home).
		for _, kv := range strings.Split(v, ";") {
			if extra, ok := strings.CutPrefix(kv, "JAVA_TOOL_OPTIONS="); ok {
				for i, old := range e.vars {
					if strings.HasPrefix(old, "JAVA_TOOL_OPTIONS=") {
						e.vars[i], kv = old+" "+extra, ""
					}
				}
			}
			if kv != "" {
				e.vars = append(e.vars, kv)
			}
		}
	}
	defer keepMemory(filepath.Dir(e.home), logs)
	st, r = step("test", testArgs...)
	st.Passed, st.Failed, st.Skipped, st.TestJDKs = jkCasesFile(events)
	if !st.OK {
		st.Error = firstErrorFile(events, r)
	}
	if st.OK && st.Passed+st.Failed+st.Skipped == 0 {
		st.Note = joinNote(st.Note, "exit 0, no case ran")
	}
	if os.Getenv("JK_E2E_SCOREBOARD_RETEST") == "1" {
		// The same tests again on the same home: what a second run starts from (a remembered heap).
		events = filepath.Join(logs, "jk-retest.events.jsonl")
		e.stdoutTo = events
		st, r = step("retest", append(slices.Clone(testArgs), "--rerun")...)
		st.Passed, st.Failed, st.Skipped, st.TestJDKs = jkCasesFile(events)
		if !st.OK {
			st.Error = firstErrorFile(events, r)
		}
	}
	if os.Getenv("JK_E2E_SCOREBOARD_REPLAY") == "1" {
		// The same tests again on the same home and tree, as asked: a replay of the test step's result.
		events = filepath.Join(logs, "jk-replay.events.jsonl")
		e.stdoutTo = events
		st, r = step("replay", testArgs...)
		st.Passed, st.Failed, st.Skipped, st.TestJDKs = jkCasesFile(events)
		if !st.OK {
			st.Error = firstErrorFile(events, r)
		}
	}
	if sbSecond(p) {
		// The second run, as a user's next commands on the same home and tree: a build with
		// nothing changed, the tests again, then one body edit and the tests.
		e.stdoutTo = ""
		step("build2", buildArgs...)
		for _, name := range []string{"test2", "test3", "edit-test"} {
			if name == "edit-test" {
				sbEdit(t, dir, p.edit)
			}
			events = filepath.Join(logs, "jk-"+name+".events.jsonl")
			e.stdoutTo = events
			st, r = step(name, testArgs...)
			st.Passed, st.Failed, st.Skipped, st.TestJDKs = jkCasesFile(events)
			if !st.OK {
				st.Error = firstErrorFile(events, r)
			}
		}
	}
	e.stdoutTo = ""
	if os.Getenv("JK_E2E_SCOREBOARD_AFTER_TEST") == "0" {
		return
	}
	res.Graph = askUsages(e, dir, logs, p.usages, markers)
	st, _ = step("guard", "-O", "jsonl", "guard")
	// jkd's log beside the steps', for what a row's figures came from.
	if b, err := os.ReadFile(transport.Paths(e.home).Log); err == nil {
		_ = os.WriteFile(filepath.Join(logs, "jk-jkd.log"), b, 0o644)
	}
	if _, err := os.Stat(filepath.Join(dir, "jk-guards.toml")); err != nil {
		st.Note = joinNote(st.Note, "the project declares no guards")
	}
}

// keepMemory copies what jkd remembered of the run's memory (every memory.json under root) and its
// log into logs: the reservations and ceilings a row's test steps ran under.
func keepMemory(root, logs string) {
	n := 0
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() && (d.Name() == "memory.json" || d.Name() == "jkd.log") {
			if b, err := os.ReadFile(p); err == nil {
				n++
				_ = os.WriteFile(filepath.Join(logs, fmt.Sprintf("jk-kept-%d-%s", n, d.Name())), b, 0o644)
			}
		}
		return nil
	})
}

// sbSecond says whether the second-run steps run (JK_E2E_SCOREBOARD_SECOND=1, a project with an
// edit): "build2" (nothing changed), "test2" and "test3" (the same tests again), "edit-test"
// (after sbEdit).
func sbSecond(p realProject) bool {
	return os.Getenv("JK_E2E_SCOREBOARD_SECOND") == "1" && p.edit != ""
}

// sbEdit changes a Go source file's body only: an unexported function nothing calls, appended.
// The package compiles again, its export data does not change.
func sbEdit(t *testing.T, dir, rel string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, filepath.FromSlash(rel)), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("\nfunc jkScoreboardEdit() int { return 1 }\n"); err != nil {
		t.Fatal(err)
	}
}

// sbBuildOnly says whether every system stops after its build step (JK_E2E_SCOREBOARD_UNTIL=build).
func sbBuildOnly() bool { return os.Getenv("JK_E2E_SCOREBOARD_UNTIL") == "build" }

// sbWarm says whether both jks warm their stores in another copy before the timed steps
// (JK_E2E_SCOREBOARD_WARM=1).
func sbWarm() bool { return os.Getenv("JK_E2E_SCOREBOARD_WARM") == "1" }

// sbLinkJDKs gives the Go jk's private user home the machine's JDKs in its ~/.jdks, linked: the
// ones in ~/.jdks, which the Java-only jk finds there whatever HOME says (its JVM's user.home is
// the account's), and the reference tools' ($JK_E2E_JDKS). A JDK either jk would download is
// then a JDK neither has to: the same work.
func sbLinkJDKs(t *testing.T, user string) {
	t.Helper()
	dirs := []string{os.Getenv("JK_E2E_JDKS")}
	if u, err := os.UserHomeDir(); err == nil {
		dirs = append(dirs, filepath.Join(u, ".jdks"))
	}
	to := filepath.Join(user, ".jdks")
	if err := os.MkdirAll(to, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if d == "" {
			continue
		}
		hs, _ := filepath.Glob(filepath.Join(d, "*"))
		for _, h := range hs {
			if _, err := os.Stat(filepath.Join(h, "release")); err != nil {
				continue
			}
			link := filepath.Join(to, filepath.Base(h))
			if _, err := os.Lstat(link); err == nil {
				continue
			}
			if err := os.Symlink(h, link); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// lintFailed reports whether a jk -O jsonl build failed in a lint step of the pack's lint plugin
// bridge (a step "<member>:java:plugin:lint-<tool>").
func lintFailed(out string) bool {
	for _, ev := range looseEvents(out) {
		step, _ := ev["step"].(string)
		if ev["type"] == "step-finished" && ev["status"] == "failed" && strings.Contains(step, ":plugin:lint-") {
			return true
		}
	}
	return false
}

// testRuntimes are the runtimes a jk -O jsonl test run's plan says ran its tests: the identity of
// each "tests run on <identity>: <members>" line, once each.
func testRuntimes(out string) []string {
	var got []string
	for _, ev := range looseEvents(out) {
		d, ok := ev["diagnostic"].(map[string]any)
		if !ok || ev["type"] != "diagnostic" {
			continue
		}
		msg, _ := d["message"].(string)
		if rest, ok := strings.CutPrefix(msg, "tests run on "); ok {
			if id, _, ok := strings.Cut(rest, ": "); ok && !slices.Contains(got, id) {
				got = append(got, id)
			}
		}
	}
	return got
}

// notBuilt are a jk -O jsonl run's "<member>: not built: <why>" warnings, once each.
func notBuilt(out string) []string {
	var got []string
	for _, ev := range looseEvents(out) {
		d, ok := ev["diagnostic"].(map[string]any)
		if !ok || ev["type"] != "diagnostic" {
			continue
		}
		if msg, _ := d["message"].(string); strings.Contains(msg, ": not built: ") && !slices.Contains(got, msg) {
			got = append(got, msg)
		}
	}
	return got
}

// importNote counts the import report's items and those it could not map.
func importNote(out string) string {
	items, skipped := 0, 0
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "jk: ! Import > ") { // each issue is a warning (plain output)
			items++
			if regexp.MustCompile(`(?i)skipped|by hand|not imported|not written|not ported|unsupported|no equivalent`).MatchString(l) {
				skipped++
			}
		}
	}
	if items == 0 {
		return ""
	}
	return fmt.Sprintf("report: %d items, %d not mapped", items, skipped)
}

// keepManifests copies every jk.toml under dir to the same relative path under to: what an
// import wrote, for the row's ticket.
func keepManifests(dir, to string) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "jk.toml" {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		if b, err := os.ReadFile(p); err == nil {
			_ = os.MkdirAll(filepath.Join(to, filepath.Dir(rel)), 0o755)
			_ = os.WriteFile(filepath.Join(to, rel), b, 0o644)
		}
		return nil
	})
}

// dropTable removes [<name>] and its subtables from every jk.toml under dir; the files changed.
func dropTable(t *testing.T, dir, name string) int {
	t.Helper()
	re := regexp.MustCompile(`(?m)^\[` + regexp.QuoteMeta(name) + `(\.[^\]]*)?\]\s*\n(?:[^\[\n].*\n|\s*\n)*`)
	n := 0
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "jk.toml" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if out := re.ReplaceAll(b, nil); len(out) != len(b) {
			n++
			if err := os.WriteFile(p, out, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	return n
}

// setTestJDK sets every imported `[java.test] jdk = <n>` under dir to jdk (a measurement of the
// tests' JDK alone); the files changed.
func setTestJDK(t *testing.T, dir, jdk string) int {
	t.Helper()
	re := regexp.MustCompile(`(?m)^(\[java\.test\]\s*\n)jdk = \d+$`)
	n := 0
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "jk.toml" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		if out := re.ReplaceAll(b, []byte("${1}jdk = "+jdk)); string(out) != string(b) {
			n++
			if err := os.WriteFile(p, out, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	return n
}

// setJavadocLenient turns every top-level javadoc = "strict" under dir (the Java-only jk's
// manifests) into "lenient"; the files changed.
func setJavadocLenient(t *testing.T, dir string) int {
	t.Helper()
	re := regexp.MustCompile(`(?m)^javadoc(\s*)=(\s*)"strict"`)
	n := 0
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Name() != "jk.toml" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil || !re.Match(b) {
			return nil
		}
		n++
		if err := os.WriteFile(p, re.ReplaceAll(b, []byte(`javadoc$1=$2"lenient"`)), 0o644); err != nil {
			t.Fatal(err)
		}
		return nil
	})
	return n
}

// jkCases counts the test-case events of a jk -O jsonl run by outcome.
// jkCasesFile is jkCases and testRuntimes over a file of events, read line by line.
func jkCasesFile(path string) (passed, failed, skipped int, jdks []string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := sc.Bytes()
		switch {
		case bytes.Contains(line, []byte(`"type":"test-case"`)):
			var ev struct {
				Result struct {
					Outcome string `json:"outcome"`
				} `json:"result"`
			}
			if json.Unmarshal(line, &ev) != nil {
				continue
			}
			switch ev.Result.Outcome {
			case "passed":
				passed++
			case "failed", "error":
				failed++
			case "skipped", "ignored", "aborted":
				skipped++
			}
		case bytes.Contains(line, []byte(`"type":"diagnostic"`)) && bytes.Contains(line, []byte("tests run on ")):
			for _, id := range testRuntimes(string(line)) {
				if !slices.Contains(jdks, id) {
					jdks = append(jdks, id)
				}
			}
		}
	}
	return passed, failed, skipped, jdks
}

// firstErrorFile is firstError over a run whose events went to a file (the result keeps only their
// last MiB, its first line cut): the file's first error diagnostic and first failed case, read line
// by line, else the result's own.
func firstErrorFile(path string, r result) string {
	f, err := os.Open(path)
	if err != nil {
		return firstError(r)
	}
	defer f.Close()
	var diag, failed string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() && (diag == "" || failed == "") {
		line := sc.Text()
		switch {
		case diag == "" && strings.Contains(line, `"type":"diagnostic"`) && strings.Contains(line, `"severity":"error"`):
			diag = line
		case failed == "" && strings.Contains(line, `"type":"test-case"`) && strings.Contains(line, `"outcome":"failed"`):
			failed = line
		}
	}
	if diag == "" && failed == "" {
		return firstError(r)
	}
	return firstError(result{stdout: diag + "\n" + failed + "\n", stderr: r.stderr})
}

func jkCases(out string) (passed, failed, skipped int) {
	for _, ev := range looseEvents(out) {
		res, ok := ev["result"].(map[string]any)
		if !ok || ev["type"] != "test-case" {
			continue
		}
		switch res["outcome"] {
		case "passed":
			passed++
		case "failed", "error":
			failed++
		case "skipped", "ignored", "aborted":
			skipped++
		}
	}
	return
}

// askUsages asks the usages question, and again every 5 s for up to two minutes while the answer
// is neither exact nor complete (the exact pass a first question starts).
//
// After each ask the graph's status (jk code status: each member's files, exact files, pass state
// and error) and every process of the run (name, CPU time, resident set) go beside the answer:
// what an answer that stayed incomplete was waiting for.
func askUsages(e *env, dir, logs, query string, markers []string) *sbGraph {
	g := &sbGraph{Query: query}
	t0 := time.Now()
	stop, peaks := make(chan struct{}), make(chan [2]int64, 1)
	go sampleJkd(markers, stop, peaks)
	defer func() {
		close(stop)
		p := <-peaks
		g.PeakMiB, g.JkdPeakMiB = p[0]>>20, p[1]>>20
	}()
	for {
		g.Asks++
		r := e.jk(dir, "-O", "jsonl", "code", "usages", query)
		_ = os.WriteFile(filepath.Join(logs, fmt.Sprintf("jk-usages-%d.log", g.Asks)), []byte(r.String()), 0o644)
		st := e.jk(dir, "-O", "jsonl", "code", "status")
		var procs strings.Builder
		for _, pid := range markedPIDs(markers) {
			fmt.Fprintf(&procs, "%d %s cpu=%.1fs rss=%dMiB\n", pid, procName(pid), pidCPU(pid).Seconds(), pidRSS(pid)>>20)
		}
		_ = os.WriteFile(filepath.Join(logs, fmt.Sprintf("jk-status-%d.log", g.Asks)), []byte(st.String()+"\n---- processes\n"+procs.String()), 0o644)
		var ans map[string]any
		for _, ev := range looseEvents(r.stdout) {
			if ev["type"] == "graph-usages" {
				ans = ev
			}
		}
		if r.code != 0 || ans == nil {
			g.OK, g.Error = false, firstError(r)
		} else {
			g.OK, g.Error = true, ""
			g.Tier, _ = ans["tier"].(string)
			if g.FirstTier == "" {
				g.FirstTier = g.Tier
			}
			g.Sites = intOf(ans["sites"])
			g.Complete, _ = ans["complete"].(bool)
			g.Note, _ = ans["note"].(string)
			g.Why, _ = ans["completeness"].(string)
			g.Tally = map[string]int{}
			if m, ok := ans["tally"].(map[string]any); ok {
				for k, v := range m {
					g.Tally[k] = intOf(v)
				}
			}
			if c, ok := ans["coverage"].(map[string]any); ok {
				g.Files = intOf(c["files"])
			}
			g.Verdict = sbGraphVerdict(g.Complete, g.Why)
		}
		g.WallS = time.Since(t0).Seconds()
		if (g.OK && (g.Complete || g.Tier == "exact")) || time.Since(t0) > 2*time.Minute {
			if !g.Complete {
				// The plain answer's completeness line names the files and members it lacks.
				r := e.jk(dir, "code", "usages", query)
				_ = os.WriteFile(filepath.Join(logs, "jk-usages-text.log"), []byte(r.String()), 0o644)
			}
			return g
		}
		time.Sleep(5 * time.Second)
	}
}

func intOf(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}

// ---- the project's own tool ----

func scoreReference(t *testing.T, work, src, logs string, p realProject, limit time.Duration, out map[string]*sbStep) {
	root := t.TempDir()
	dir := sbCopy(t, src, root)
	user := filepath.Join(root, "user")
	vars := append(sbBaseEnv(t, root, user, p.java), "JK_HOME="+filepath.Join(root, "jkhome"))
	var build, test []string
	var counts func() (int, int, int)
	switch p.tool {
	case "maven":
		mvn := "mvn"
		if h := os.Getenv("JK_E2E_MAVEN"); h != "" {
			mvn = filepath.Join(h, "bin", "mvn")
		}
		repo := "-Dmaven.repo.local=" + filepath.Join(root, "m2")
		// No build scan and no Quarkus build analytics: nothing about this machine leaves it.
		quiet := []string{"-Dscan=false", "-Dquarkus.analytics.disabled=true"}
		if sbRefMirror() {
			quiet = append(quiet, "-s", sbMavenMirrorSettings(t, root))
		}
		build = append(append([]string{mvn, "-B", "-ntp", repo}, quiet...), orArgs(p.refBuild, []string{"-DskipTests", "package"})...)
		test = append(append([]string{mvn, "-B", "-ntp", "-fae", repo}, quiet...), orArgs(p.refTest, []string{"test"})...)
		counts = nil // from Maven's own summaries (mavenCounts): its XML reports undercount
	case "gradle":
		// --no-scan: a Develocity build scan the project configures (mockito's) is published otherwise.
		gw := []string{"./gradlew", "--console=plain", "--no-configuration-cache", "--no-scan"}
		build = append(gw, orArgs(p.refBuild, []string{"assemble"})...)
		test = append(gw, orArgs(p.refTest, []string{"test", "--continue"})...)
		counts = func() (int, int, int) { return junitReports(dir, "test-results") }
		vars = append(vars, "GRADLE_USER_HOME="+filepath.Join(user, ".gradle"))
		if sbRefMirror() {
			sbGradleMirrorInit(t, filepath.Join(user, ".gradle"))
		}
		// The Gradle daemon (and Kotlin's compile daemon) outlive the build: stopped at the end.
		t.Cleanup(func() { killMarked([]string{root}) })
	case "go":
		vars = append(vars, "GOMODCACHE="+filepath.Join(root, "gomod"), "GOPATH="+filepath.Join(root, "gopath"),
			"GOCACHE="+filepath.Join(root, "gocache"), "GOFLAGS=-modcacherw", "GOTOOLCHAIN=local")
		build = []string{"go", "build", "./..."}
		test = []string{"go", "test", "-json", "./..."}
		counts = nil
	}
	run := func(name string, argv []string) (*sbStep, string) {
		load := load1()
		s := sampleMarked([]string{root}, sbTrace(logs, "ref-"+name))
		code, wall, text := sbExec(t, dir, vars, limit, argv)
		peak := s.stop()
		_ = os.WriteFile(filepath.Join(logs, "ref-"+name+".log"), []byte(text), 0o644)
		st := &sbStep{OK: code == 0, Exit: code, WallS: wall.Seconds(), PeakMiB: peak >> 20, Load: load, AtPeak: s.atPeak}
		if code != 0 {
			st.Error = lastErrorLine(text)
		}
		out[name] = st
		return st, text
	}
	if st, _ := run("build", build); !st.OK || sbBuildOnly() {
		return
	}
	runTest := func(name string) {
		st, text := run(name, test)
		switch {
		case counts != nil:
			st.Passed, st.Failed, st.Skipped = counts()
		case p.tool == "maven":
			st.Passed, st.Failed, st.Skipped = mavenCounts(text)
		default:
			st.Passed, st.Failed, st.Skipped = goTestCounts(text)
		}
	}
	runTest("test")
	if sbSecond(p) {
		run("build2", build)
		runTest("test2")
		runTest("test3")
		sbEdit(t, dir, p.edit)
		runTest("edit-test")
	}
}

// sbBaseEnv is a private environment for a reference or Java-only jk run under root: PATH with
// the JDK (feature release java, 0 for the newest), Maven and go; HOME and every user directory
// in user; TMPDIR under root.
func sbBaseEnv(t *testing.T, root, user string, java int) []string {
	t.Helper()
	jdk := jdkRelease(java)
	if jdk == "" {
		jdk = jdkHome()
	}
	path := []string{}
	if jdk != "" {
		path = append(path, filepath.Join(jdk, "bin"))
	}
	if h := os.Getenv("JK_E2E_MAVEN"); h != "" {
		path = append(path, filepath.Join(h, "bin"))
	}
	if g, err := exec.LookPath("go"); err == nil {
		path = append(path, filepath.Dir(g))
	}
	path = append(path, "/usr/local/bin", "/usr/bin", "/bin")
	tmp := filepath.Join(root, "tmp")
	_ = os.MkdirAll(tmp, 0o755)
	// Quarkus's build-time analytics stays off in every reference run (Maven's plugin, jk 0.60.0's).
	vars := []string{"PATH=" + strings.Join(path, ":"), "TMPDIR=" + tmp, "JK_FORGE_CLI=0", "NO_COLOR=1", "LANG=C.UTF-8", "QUARKUS_ANALYTICS_DISABLED=true"}
	if jdk != "" {
		vars = append(vars, "JAVA_HOME="+jdk)
	}
	return append(vars, privateUserEnv(t, user)...)
}

// jdkRelease is a JDK home of feature release n under $JK_E2E_JDKS, else ~/.jdks (read only), or "".
func jdkRelease(n int) string {
	if n == 0 {
		return ""
	}
	dir := os.Getenv("JK_E2E_JDKS")
	if dir == "" {
		u, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(u, ".jdks")
	}
	hs, _ := filepath.Glob(filepath.Join(dir, "*"))
	slices.Sort(hs)
	slices.Reverse(hs)
	for _, h := range hs {
		b, err := os.ReadFile(filepath.Join(h, "release"))
		if err != nil {
			continue
		}
		if m := releaseMajor.FindSubmatch(b); m != nil && string(m[1]) == strconv.Itoa(n) {
			return h
		}
	}
	return ""
}

// sbExec runs argv in dir with exactly vars (checked as every e2e child is) and returns its exit
// code, wall and combined output.
func sbExec(t *testing.T, dir string, vars []string, limit time.Duration, argv []string) (int, time.Duration, string) {
	t.Helper()
	if err := javatest.Check(vars); err != nil {
		t.Fatalf("%v: %v", argv, err)
	}
	user := ""
	for _, kv := range vars {
		if v, ok := strings.CutPrefix(kv, "HOME="); ok {
			user = v
		}
	}
	if err := checkUserHome(vars, user); err != nil {
		t.Fatalf("%v: %v", argv, err)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = dir, vars
	f, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cmd.Stdout, cmd.Stderr = f, f
	t0 := time.Now()
	unlock := dieWithTest(cmd) // held until the child ends: it dies with the test binary
	defer unlock()
	if err := cmd.Start(); err != nil {
		return -1, 0, err.Error()
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var werr error
	select {
	case werr = <-done:
	case <-time.After(limit):
		_ = cmd.Process.Kill()
		werr = <-done
		_, _ = fmt.Fprintf(f, "\n(killed after %v)\n", limit)
	}
	wall := time.Since(t0)
	b, _ := os.ReadFile(f.Name())
	code := 0
	if ee, ok := werr.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if werr != nil {
		code = -1
	}
	return code, wall, string(b)
}

// junitReports sums the JUnit XML reports (TEST-*.xml) under dir whose path has a part named kind
// (surefire-reports, test-results).
func junitReports(dir, kind string) (passed, failed, skipped int) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasPrefix(d.Name(), "TEST-") || !strings.HasSuffix(d.Name(), ".xml") ||
			!strings.Contains(filepath.ToSlash(p), "/"+kind+"/") {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		var s struct {
			Tests    int `xml:"tests,attr"`
			Failures int `xml:"failures,attr"`
			Errors   int `xml:"errors,attr"`
			Skipped  int `xml:"skipped,attr"`
		}
		if xml.NewDecoder(f).Decode(&s) == nil {
			failed += s.Failures + s.Errors
			skipped += s.Skipped
			passed += s.Tests - s.Failures - s.Errors - s.Skipped
		}
		return nil
	})
	return
}

// mavenSummary is Surefire's summary of one module's run ("Tests run: 1838, Failures: 0, Errors:
// 0, Skipped: 5", without a class): its TEST-*.xml reports undercount, one file per nested class
// name, which every subclass of an abstract test with @Nested classes overwrites.
var mavenSummary = regexp.MustCompile(`(?m)^\[(?:INFO|WARNING|ERROR)\] Tests run: (\d+), Failures: (\d+), Errors: (\d+), Skipped: (\d+)\s*$`)

// mavenCounts sums the summaries of every module Maven tested.
func mavenCounts(out string) (passed, failed, skipped int) {
	for _, m := range mavenSummary.FindAllStringSubmatch(out, -1) {
		n, _ := strconv.Atoi(m[1])
		f, _ := strconv.Atoi(m[2])
		e, _ := strconv.Atoi(m[3])
		s, _ := strconv.Atoi(m[4])
		passed += n - f - e - s
		failed += f + e
		skipped += s
	}
	return
}

// goTestCounts counts the test results of go test -json output (subtests included).
func goTestCounts(out string) (passed, failed, skipped int) {
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var ev struct{ Action, Test string }
		if json.Unmarshal(sc.Bytes(), &ev) != nil || ev.Test == "" {
			continue
		}
		switch ev.Action {
		case "pass":
			passed++
		case "fail":
			failed++
		case "skip":
			skipped++
		}
	}
	return
}

// lastErrorLine is the first line of a tool's output that reads as its error (Maven's [ERROR],
// Gradle's "What went wrong", go's FAIL), else its last line.
func lastErrorLine(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "[ERROR] ") && !strings.Contains(l, "Tests run:") && strings.TrimSpace(strings.TrimPrefix(l, "[ERROR]")) != "":
			return firstLine(strings.TrimPrefix(l, "[ERROR] "))
		case strings.HasPrefix(l, "* What went wrong:") && i+1 < len(lines):
			return firstLine(strings.TrimSpace(lines[i+1]))
		case strings.HasPrefix(l, "--- FAIL: ") || strings.HasPrefix(l, "FAIL\t"):
			return firstLine(l)
		}
	}
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return firstLine(l)
		}
	}
	return "(no output)"
}

func orArgs(a, b []string) []string {
	if len(a) > 0 {
		return a
	}
	return b
}

// ---- the Java-only jk 0.60.0 ----

func scoreOldJK(t *testing.T, work, src, logs string, p realProject, limit time.Duration, out map[string]*sbStep) {
	repo, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	homeSh := filepath.Join(repo, "packs", "java", "build-home.sh")
	// One download of the pinned release, kept as a seed that is never used itself; each project
	// gets a copy of its client and engine with empty stores.
	seed := filepath.Join(work, "oldjk-seed")
	if _, err := os.Stat(filepath.Join(seed, ".seeded")); err != nil {
		cmd := exec.Command(homeSh, seed)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + filepath.Join(work, "gituser")}
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build-home.sh %s: %v\n%s", seed, err, b)
		}
	}
	root := shortTempDir(t) // the engine's sockets live under its home: a short path
	for _, d := range []string{"m2/repository", "jdks", "user", "tmp", "jkhome"} {
		if err := os.MkdirAll(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"bin", "lib"} {
		if b, err := exec.Command("cp", "-a", filepath.Join(seed, "jkhome", d), filepath.Join(root, "jkhome")).CombinedOutput(); err != nil {
			t.Fatalf("copying the Java-only jk: %v %s", err, b)
		}
	}
	if err := os.WriteFile(filepath.Join(root, ".seeded"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command(homeSh, root).Output()
	if err != nil {
		t.Fatalf("build-home.sh %s: %v", root, err)
	}
	t.Cleanup(func() { _ = exec.Command(homeSh, root, "--stop").Run(); killMarked([]string{root}) })
	vars := sbBaseEnv(t, root, filepath.Join(root, "user"), 0)
	vars = append(vars, strings.Fields(string(b))...)
	jdk := jdkHome()
	vars = append(vars, "PATH="+filepath.Join(root, "jkhome", "bin")+":"+filepath.Join(jdk, "bin")+":/usr/bin:/bin")
	dir := sbCopy(t, src, root)
	run := func(name string, args ...string) (*sbStep, string) {
		load := load1()
		s := sampleMarked([]string{root}, sbTrace(logs, "old-"+name))
		code, wall, text := sbExec(t, dir, vars, limit, append([]string{filepath.Join(root, "jkhome", "bin", "jk")}, args...))
		peak := s.stop()
		_ = os.WriteFile(filepath.Join(logs, "old-"+name+".log"), []byte(text), 0o644)
		st := &sbStep{OK: code == 0, Exit: code, WallS: wall.Seconds(), PeakMiB: peak >> 20, Load: load, AtPeak: s.atPeak}
		if code != 0 {
			st.Error = oldError(text)
		}
		out[name] = st
		return st, text
	}
	file := "pom.xml"
	if p.tool == "gradle" {
		for _, f := range []string{"settings.gradle.kts", "settings.gradle", "build.gradle.kts", "build.gradle"} {
			if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
				file = f
				break
			}
		}
	}
	if sbWarm() {
		// As the Go jk's (JK_E2E_SCOREBOARD_WARM): the stores warmed in another copy, untimed, then
		// the engine stopped and its action records removed.
		warm := sbCopy(t, src, filepath.Join(root, "warm"))
		jkBin := filepath.Join(root, "jkhome", "bin", "jk")
		_, _, text := sbExec(t, warm, vars, limit, []string{jkBin, "import", file})
		_ = os.WriteFile(filepath.Join(logs, "old-warm-import.log"), []byte(text), 0o644)
		_, _, text = sbExec(t, warm, vars, limit, append([]string{jkBin, "-O", "jsonl", "build", "-S"}, p.jkBuild...))
		_ = os.WriteFile(filepath.Join(logs, "old-warm-build.log"), []byte(text), 0o644)
		_ = exec.Command(homeSh, root, "--stop").Run()
		killMarked([]string{root})
		if err := os.RemoveAll(filepath.Join(root, "jkhome", "cache", "actions")); err != nil {
			t.Fatal(err)
		}
	}
	st, _ := run("import", "import", file)
	keepManifests(dir, filepath.Join(logs, "old-manifests"))
	if !st.OK {
		return
	}
	oldBuild := append([]string{"-O", "jsonl", "build", "-S"}, p.jkBuild...)
	st, text := run("build", oldBuild...)
	if !st.OK {
		// Its import turns the POM's Checkstyle, SpotBugs or PMD into [lint], which fails the
		// build where Maven runs them only at verify (or not at all): recorded, then built
		// without, as the Go jk's row is.
		if n := dropTable(t, dir, "lint"); n > 0 {
			out["build-as-imported"] = st
			st, text = run("build", oldBuild...)
			st.Note = fmt.Sprintf("after dropping [lint] from %d manifests (failed as imported)", n)
		}
	}
	if !st.OK && strings.Contains(text, `"task":"package-javadoc"`) {
		// Its import writes a POM's failing javadoc as javadoc = "strict", which the Go jk's import
		// writes lenient (a strict javadoc Maven's `package` does not run): recorded, then built
		// lenient, as the Go jk's row is.
		if n := setJavadocLenient(t, dir); n > 0 {
			if out["build-as-imported"] == nil {
				out["build-as-imported"] = st
			}
			st, _ = run("build", oldBuild...)
			st.Note = joinNote(st.Note, fmt.Sprintf("after javadoc = \"lenient\" in %d manifests (failed as imported)", n))
		}
	}
	if !st.OK || sbBuildOnly() {
		return
	}
	oldTest := append([]string{"-O", "jsonl", "test"}, oldScope(p.jkTest)...)
	if !slices.Contains(oldTest, "-c") {
		oldTest = append(oldTest, "-c")
	}
	st, text = run("test", oldTest...)
	st.Passed, st.Failed, st.Skipped = oldCases(text)
	if os.Getenv("JK_E2E_SCOREBOARD_RETEST") == "1" {
		st, text = run("retest", append(slices.Clone(oldTest), "--rerun")...)
		st.Passed, st.Failed, st.Skipped = oldCases(text)
	}
	// The same graph question as the Go jk's, once, plain: its first lines (the count and whether
	// it is complete) are the note.
	st, text = run("usages", "code", "usages", p.usages)
	st.Note = oldUsagesHead(text)
	if st.OK && strings.Contains(st.Note, "Usages of ") {
		st.Verdict = sbGraphVerdict(strings.Contains(st.Note, " / Complete"), st.Note)
	}
}

// sbGraphVerdict is the rule both jks' usages answers are judged by: "complete"; "not complete:
// dynamic calls named" when the answer says it is not complete because calls a language
// dispatches at run time by name (dynamic Groovy) could not be bound, and lists them as inferred
// (the Java-only jk: "Not complete: dynamic Groovy (…) calls methods by name at run time"; the Go
// jk: "N calls are dynamic Groovy (resolved at run time), listed as inferred"); else "not
// complete". An answer naming its dynamic calls is not complete: such a call may reach the method
// whatever the receiver's type, so no answer that holds one counts every use as bound.
func sbGraphVerdict(complete bool, why string) string {
	switch {
	case complete:
		return "complete"
	case strings.Contains(why, "dynamic Groovy"):
		return "not complete: dynamic calls named"
	}
	return "not complete"
}

// oldUsagesHead is the Java-only jk's usages answer's head: its "Usages of" line and the line
// after it (whether it is complete, and why), joined; its progress lines before them left out.
func oldUsagesHead(text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "Usages of ") {
			head := strings.TrimSpace(l)
			if i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
				head += " / " + strings.TrimSpace(lines[i+1])
			}
			return head
		}
	}
	return sbShort(strings.TrimSpace(text))
}

// oldScope is jkTest in the Java-only jk's flags (-m takes the same list; --continue is -c).
func oldScope(args []string) []string {
	out := slices.Clone(args)
	for i, a := range out {
		if a == "--continue" {
			out[i] = "-c"
		}
	}
	return out
}

// oldCases sums the Java-only jk's class-finish events.
func oldCases(out string) (passed, failed, skipped int) {
	for _, ev := range looseEvents(out) {
		if ev["type"] != "class-finish" {
			continue
		}
		n, f, s := intOf(ev["tests"]), intOf(ev["failed"]), intOf(ev["skipped"])
		passed += n - f - s
		failed += f
		skipped += s
	}
	return
}

// oldError is the Java-only jk's first error event's message, else its output's last line.
func oldError(text string) string {
	for _, ev := range looseEvents(text) {
		if ev["type"] == "error" {
			return firstLine(fmt.Sprint(ev["message"]))
		}
	}
	return lastErrorLine(text)
}

// ---- measuring ----

func load1() float64 {
	load := 0.0
	if b, err := os.ReadFile("/proc/loadavg"); err == nil {
		fmt.Sscan(string(b), &load)
	}
	return load
}

// markSampler sums, every 250 ms, the resident sets of every process whose environment or command
// line names one of its markers (a run's private directories, which every process it starts
// inherits), and keeps the largest sum.
type markSampler struct {
	stopc chan struct{}
	done  chan int64
	// atPeak is the processes at the peak, by name: their summed resident set and count.
	atPeak string
}

func sampleMarked(markers []string, trace string) *markSampler {
	s := &markSampler{stopc: make(chan struct{}), done: make(chan int64, 1)}
	go func() {
		var peak int64
		var byName map[string][2]int64
		var tw *bufio.Writer
		if trace != "" {
			if f, err := os.Create(trace); err == nil {
				defer f.Close()
				tw = bufio.NewWriter(f)
				defer tw.Flush()
			}
		}
		seen := map[int]bool{}
		start := time.Now()
		tk := time.NewTicker(250 * time.Millisecond)
		defer tk.Stop()
		for {
			var sum int64
			names := map[string][2]int64{}
			ms := time.Since(start).Milliseconds()
			for _, pid := range markedPIDs(markers) {
				rss := pidRSS(pid)
				sum += rss
				n := names[procName(pid)]
				names[procName(pid)] = [2]int64{n[0] + rss, n[1] + 1}
				if tw != nil {
					if !seen[pid] {
						seen[pid] = true
						fmt.Fprintf(tw, "# %d %d %s\n", ms, pid, procCmdline(pid))
					}
					fmt.Fprintf(tw, "%d %d %d %d %s %d\n", ms, pid, procPPID(pid), rss>>10, procName(pid), pidCPU(pid).Milliseconds())
				}
			}
			if sum > peak {
				peak, byName = sum, names
			}
			select {
			case <-s.stopc:
				s.atPeak = peakBreakdown(byName)
				s.done <- peak
				return
			case <-tk.C:
			}
		}
	}()
	return s
}

// sbTrace is the trace file of a step when JK_E2E_SCOREBOARD_TRACE=1 asks for one, else "".
func sbTrace(logs, step string) string {
	if os.Getenv("JK_E2E_SCOREBOARD_TRACE") != "1" {
		return ""
	}
	f := filepath.Join(logs, step+".trace")
	if _, err := os.Stat(f); err == nil {
		// A step run again (a build retried without [java.lint]): the first run's trace is kept.
		_ = os.Rename(f, filepath.Join(logs, step+"-first.trace"))
	}
	return f
}

func (s *markSampler) stop() int64 {
	close(s.stopc)
	return <-s.done
}

// peakBreakdown names the largest holders at the peak: "go 6.1 GiB ×18, java 2.0 GiB ×3".
func peakBreakdown(byName map[string][2]int64) string {
	type holder struct {
		name       string
		rss, count int64
	}
	var hs []holder
	for n, v := range byName {
		hs = append(hs, holder{n, v[0], v[1]})
	}
	slices.SortFunc(hs, func(a, b holder) int { return int(b.rss>>20 - a.rss>>20) })
	var parts []string
	for i, h := range hs {
		if i == 4 || h.rss < 100<<20 {
			break
		}
		parts = append(parts, fmt.Sprintf("%s %.1f GiB ×%d", h.name, float64(h.rss)/(1<<30), h.count))
	}
	return strings.Join(parts, ", ")
}

// killMarked kills the processes left whose environment names a marker (a Gradle or Kotlin daemon,
// an engine the Java-only jk left running): only this test's own.
func killMarked(markers []string) {
	for _, pid := range markedPIDs(markers) {
		if pid != os.Getpid() {
			if p, err := os.FindProcess(pid); err == nil {
				_ = p.Kill()
			}
		}
	}
}

// sbRow is the result as a line of docs/scoreboard.md's table.
func sbRow(r *sbResult) string {
	cell := func(m map[string]*sbStep, k string) string {
		if m == nil {
			return "—"
		}
		s := m[k]
		if s == nil {
			return "—"
		}
		c := ""
		if s.OK {
			c = "pass"
		} else {
			c = fmt.Sprintf("exit %d: %s", s.Exit, s.Error)
		}
		if s.Passed+s.Failed+s.Skipped > 0 {
			c += fmt.Sprintf(" %d/%d/%d", s.Passed, s.Failed, s.Skipped)
		}
		return fmt.Sprintf("%s (%.1f s, %d MiB)", c, s.WallS, s.PeakMiB)
	}
	g := "—"
	if r.Graph != nil {
		g = fmt.Sprintf("%s %d sites %v complete=%v", r.Graph.Tier, r.Graph.Sites, r.Graph.Tally, r.Graph.Complete)
		if !r.Graph.OK {
			g = "error: " + r.Graph.Error
		}
	}
	return strings.Join([]string{"", r.Project, r.Shape, cell(r.JK, "import"), cell(r.JK, "build"), cell(r.JK, "test"), g,
		cell(r.JK, "guard"), cell(r.RefTool, "build"), cell(r.RefTool, "test"), cell(r.Old, "build"), cell(r.Old, "test"), ""}, " | ")
}

func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

// TestRealProjectsTable prints docs/scoreboard.md's table from the results a TestRealProjects run
// left in JK_E2E_SCOREBOARD (no build, no network): per project its import, build and test on the
// Go jk (cases passed/failed/skipped), the graph answer and guard, then the test step's wall and
// peak against the project's own tool and the Java-only jk.
func TestRealProjectsTable(t *testing.T) {
	work := os.Getenv("JK_E2E_SCOREBOARD")
	if work == "" {
		t.Skip("JK_E2E_SCOREBOARD=<work dir> prints the scoreboard's table from its results")
	}
	var rows []string
	for _, p := range realProjects {
		b, err := os.ReadFile(filepath.Join(work, "results", p.name+".json"))
		if err != nil {
			rows = append(rows, "| "+p.name+" | "+p.shape+" | not run |||||||")
			continue
		}
		var r sbResult
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatalf("%s: %v", p.name, err)
		}
		if jt := r.JK["test"]; jt != nil && !jt.OK {
			// A run before the error was read from the events file kept a cut line of their tail.
			if msg := firstErrorFile(filepath.Join(work, "logs", p.name, "jk-test.events.jsonl"), result{}); msg != "(no message)" {
				jt.Error = msg
			}
		}
		rows = append(rows, sbTableRow(&r))
	}
	t.Logf("\n| project | shape | import | build | test: passed/failed/skipped (reference) | graph answer | guard | test wall: jk / reference / Java-only jk (load) | test peak: jk / reference / Java-only jk |\n|---|---|---|---|---|---|---|---|---|\n%s",
		strings.Join(rows, "\n"))
}

func sbTableRow(r *sbResult) string {
	step := func(m map[string]*sbStep, k string) *sbStep {
		if m == nil {
			return nil
		}
		return m[k]
	}
	verdict := func(s *sbStep) string {
		switch {
		case s == nil:
			return "—"
		case s.OK && len(s.NotBuilt) > 0:
			return fmt.Sprintf("**exit 0, %d not built**: %s", len(s.NotBuilt), strings.ReplaceAll(sbShort(s.NotBuilt[0]), "|", "\\|"))
		case s.OK && s.Note != "":
			return "pass (" + s.Note + ")"
		case s.OK:
			return "pass"
		}
		return fmt.Sprintf("**fails**: %s", strings.ReplaceAll(sbShort(s.Error), "|", "\\|"))
	}
	counts := func(s *sbStep) string {
		if s == nil {
			return "—"
		}
		return fmt.Sprintf("%d/%d/%d", s.Passed, s.Failed, s.Skipped)
	}
	jt, rt, ot := step(r.JK, "test"), step(r.RefTool, "test"), step(r.Old, "test")
	test := verdict(jt)
	if jt != nil {
		test += " " + counts(jt)
		if len(jt.TestJDKs) > 0 {
			test += " on " + strings.Join(jt.TestJDKs, ", ")
		}
	}
	if rt != nil {
		ok := "pass"
		if !rt.OK {
			ok = "fails"
		}
		test += fmt.Sprintf(" (%s %s %s)", r.Tool, ok, counts(rt))
	}
	build := verdict(step(r.JK, "build"))
	if s := step(r.JK, "build-as-imported"); s != nil {
		build = "as imported **fails**: " + strings.ReplaceAll(sbShort(s.Error), "|", "\\|") + "; " + build
	}
	g := "—"
	if r.Graph != nil {
		if r.Graph.OK {
			verified := r.Graph.Tally["bound"] // type-checked; a syntactic "declared" is not
			g = fmt.Sprintf("%s: %d sites, %d verified", r.Graph.Tier, r.Graph.Sites, verified)
			switch v := sbGraphVerdict(r.Graph.Complete, r.Graph.Why); v {
			case "complete":
				g += ", complete"
			default:
				g += ", **" + v + "**"
			}
			if r.Graph.FirstTier != r.Graph.Tier {
				g += fmt.Sprintf(" (first answer %s; %d asks, %.0f s)", r.Graph.FirstTier, r.Graph.Asks, r.Graph.WallS)
			}
		} else {
			g = "**error**: " + sbShort(r.Graph.Error)
		}
	}
	if u := step(r.Old, "usages"); u != nil && u.Verdict != "" {
		g += "; Java-only jk: " + u.Verdict
	}
	walls := func(f func(*sbStep) string) string {
		return strings.Join([]string{f(jt), f(rt), f(ot)}, " / ")
	}
	// A failing step's figures are marked †: they measure a different amount of work.
	mark := func(s *sbStep) string {
		if s.OK {
			return ""
		}
		return "†"
	}
	wall := walls(func(s *sbStep) string {
		if s == nil {
			return "—"
		}
		return fmt.Sprintf("%.1f s%s", s.WallS, mark(s))
	})
	peak := walls(func(s *sbStep) string {
		if s == nil {
			return "—"
		}
		return fmt.Sprintf("%.1f GiB%s", float64(s.PeakMiB)/1024, mark(s))
	})
	loads := walls(func(s *sbStep) string {
		if s == nil {
			return "—"
		}
		return fmt.Sprintf("%.0f", s.Load)
	})
	wall += " (" + loads + ")"
	return "| " + strings.Join([]string{r.Project, r.Shape, verdict(step(r.JK, "import")), build, test, g,
		verdict(step(r.JK, "guard")), wall, peak}, " | ") + " |"
}

// sbShort is a message cut to its first 120 characters, the scratch paths dropped and its
// whitespace (a stack trace's tabs and newlines) one space.
func sbShort(s string) string {
	s = regexp.MustCompile(`/\S*/src/`).ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 120 {
		s = s[:117] + "..."
	}
	return s
}

// TestScoreboardParsers checks how the scoreboard reads each tool's output (no build).
func TestScoreboardParsers(t *testing.T) {
	cases := []struct {
		name                    string
		got                     func() (int, int, int)
		passed, failed, skipped int
	}{
		{"maven sums module summaries, not class lines", func() (int, int, int) {
			return mavenCounts("[INFO] Tests run: 7, Failures: 0, Errors: 0, Skipped: 0, Time elapsed: 0.004 s -- in a.BTest\n" +
				"[WARNING] Tests run: 1838, Failures: 0, Errors: 0, Skipped: 5\n" +
				"[ERROR] Tests run: 20, Failures: 1, Errors: 2, Skipped: 3\n")
		}, 1833 + 14, 3, 8},
		{"go test -json counts tests and subtests, not packages", func() (int, int, int) {
			return goTestCounts(`{"Action":"pass","Package":"p","Test":"TestA"}` + "\n" +
				`{"Action":"pass","Package":"p","Test":"TestA/sub"}` + "\n" +
				`{"Action":"fail","Package":"p","Test":"TestB"}` + "\n" +
				`{"Action":"skip","Package":"p","Test":"TestC"}` + "\n" +
				`{"Action":"pass","Package":"p"}` + "\n")
		}, 2, 1, 1},
		{"jk counts test-case events by outcome", func() (int, int, int) {
			return jkCases(`{"type":"test-case","result":{"outcome":"passed"}}` + "\n" +
				`{"type":"test-case","result":{"outcome":"failed"}}` + "\n" +
				`{"type":"test-case","result":{"outcome":"skipped"}}` + "\n" +
				`{"type":"test-container","result":{"outcome":"passed"}}` + "\n")
		}, 1, 1, 1},
		{"the Java-only jk's class-finish events", func() (int, int, int) {
			return oldCases(`{"type":"class-finish","tests":4,"failed":1,"skipped":1}` + "\n" +
				`{"type":"class-finish","tests":3,"failed":0,"skipped":0}` + "\n")
		}, 5, 1, 1},
	}
	for _, c := range cases {
		p, f, s := c.got()
		if p != c.passed || f != c.failed || s != c.skipped {
			t.Errorf("%s: %d/%d/%d, want %d/%d/%d", c.name, p, f, s, c.passed, c.failed, c.skipped)
		}
	}
	dir := t.TempDir()
	toml := "name = \"a\"\n\n[java]\nversion = 17\n\n[java.lint]\nspotbugs = true\nexclude = [\n  \"x\",\n]\n\n[java.lint.pmd]\nr = 1\n\n[java.manifest]\nk = \"v\"\n"
	if err := os.WriteFile(filepath.Join(dir, "jk.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	if n := dropTable(t, dir, "java.lint"); n != 1 {
		t.Errorf("dropTable changed %d manifests, want 1", n)
	}
	if got, want := read(t, filepath.Join(dir, "jk.toml")), "name = \"a\"\n\n[java]\nversion = 17\n\n[java.manifest]\nk = \"v\"\n"; got != want {
		t.Errorf("dropTable left:\n%s\nwant:\n%s", got, want)
	}
	if err := os.WriteFile(filepath.Join(dir, "jk.toml"), []byte("name = \"a\"\njavadoc  = \"strict\"\n[x]\njavadoc = \"strict-ish\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if n := setJavadocLenient(t, dir); n != 1 || read(t, filepath.Join(dir, "jk.toml")) != "name = \"a\"\njavadoc  = \"lenient\"\n[x]\njavadoc = \"strict-ish\"\n" {
		t.Errorf("setJavadocLenient: %d manifests, left %q", n, read(t, filepath.Join(dir, "jk.toml")))
	}
	events := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(events, []byte(`{"type":"test-case","result":{"test":{"container":["a.B"],"case":"ok()"},"outcome":"passed"}}`+"\n"+
		`{"type":"test-case","result":{"test":{"container":["a.B"],"case":"c()"},"outcome":"failed","message":"boom"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := firstErrorFile(events, result{stdout: `mber":"x"}`}); got != "test a.B c() failed: boom" {
		t.Errorf("firstErrorFile: %q", got)
	}
	if got := sbShort("exited 70: \tat a.B(B.java:1) |\n\tat c"); got != "exited 70: at a.B(B.java:1) | at c" {
		t.Errorf("sbShort: %q", got)
	}
	runtimes := testRuntimes(`{"type":"diagnostic","diagnostic":{"severity":"info","code":"java:test-jdk","message":"tests run on temurin-17.0.21.1: a, b"}}` + "\n" +
		`{"type":"diagnostic","diagnostic":{"severity":"info","code":"java:test-jdk","message":"tests run on temurin-25.0.5: c"}}` + "\n" +
		`{"type":"diagnostic","diagnostic":{"severity":"warning","message":"c: no JDK 17; they run on temurin-25.0.5"}}` + "\n")
	if !slices.Equal(runtimes, []string{"temurin-17.0.21.1", "temurin-25.0.5"}) {
		t.Errorf("testRuntimes: %q", runtimes)
	}
	if !lintFailed(`{"type":"step-finished","step":"commons-text:java:plugin:lint-checkstyle","status":"failed"}`+"\n") ||
		lintFailed(`{"type":"step-finished","step":"a:java:compile","status":"failed"}`+"\n") {
		t.Errorf("lintFailed: a failed lint step, and only that, is a lint failure")
	}
	if got := importNote("jk: ! Import > maven-enforcer-plugin not imported\njk: ! Import > lint plugins: became [lint]\njk: ! Import > x: skipped; y\n"); got != "report: 3 items, 2 not mapped" {
		t.Errorf("importNote: %q", got)
	}
	net := jobNetwork(`{"type":"note","text":"x"}` + "\n" +
		`{"type":"job-finished","outcome":{"job":1,"status":"succeeded","exitCode":0,"network":[{"host":"m.example","requests":40},{"host":"c.example","requests":2,"rateLimited":1,"refused":3,"waitedMs":1500}]}}` + "\n")
	if len(net) != 2 || net[1].Refused != 3 {
		t.Fatalf("jobNetwork: %+v", net)
	}
	if got := sbWaiting(net); got != "registries refused: c.example 2 requests, 1 HTTP 429, 3 not sent, 1.5 s waited" {
		t.Errorf("sbWaiting: %q", got)
	}
	if got := sbWaiting(net[:1]); got != "" {
		t.Errorf("sbWaiting of a host that refused nothing: %q", got)
	}
	root := t.TempDir()
	if b := read(t, sbMavenMirrorSettings(t, root)); !strings.Contains(b, "<mirrorOf>central</mirrorOf>") || !strings.Contains(b, "<url>"+sbCentralMirror+"</url>") {
		t.Errorf("Maven's mirror settings:\n%s", b)
	}
	sbGradleMirrorInit(t, filepath.Join(root, "gradle"))
	if b := read(t, filepath.Join(root, "gradle", "init.d", "scoreboard-central-mirror.gradle")); !strings.Contains(b, "def mirror = '"+sbCentralMirror+"'") {
		t.Errorf("Gradle's init script:\n%s", b)
	}
}

// Both jks' usages answers are judged by one rule (sbGraphVerdict): the Java-only jk's and the Go
// jk's words for dynamic Groovy read alike, and an answer naming its dynamic calls is not complete.
func TestScoreboardGraphVerdict(t *testing.T) {
	for _, c := range []struct {
		complete bool
		why      string
		want     string
	}{
		{true, "Complete: a type checker read every file …", "complete"},
		{false, "Usages of Publisher.send(): 0 in main sources, 0 in tests. / Not complete: dynamic Groovy (13 sources that can see it, not @CompileStatic) calls methods by name at run time", "not complete: dynamic calls named"},
		{false, "Not complete: 3 calls are dynamic Groovy (resolved at run time), listed as inferred; 2 files no build compiles …", "not complete: dynamic calls named"},
		{false, "Not complete: 2 of 3242 files have only syntactic facts …", "not complete"},
	} {
		if got := sbGraphVerdict(c.complete, c.why); got != c.want {
			t.Errorf("sbGraphVerdict(%v, %q) = %q, want %q", c.complete, c.why, got, c.want)
		}
	}
}

// sbCentralMirror is Google's mirror of Maven Central (its /maven2/ copy, the live one; never
// /repos/central/data/, a 2019 snapshot), which the reference tools ask instead of Central.
const sbCentralMirror = "https://maven-central.storage-download.googleapis.com/maven2/"

// sbRefMirror says whether the project's own tool is sent to sbCentralMirror
// (JK_E2E_SCOREBOARD_REF_MIRROR=0 turns it off).
func sbRefMirror() bool { return os.Getenv("JK_E2E_SCOREBOARD_REF_MIRROR") != "0" }

// sbMavenMirrorSettings writes a Maven settings.xml under root (the reference run's private
// directory, never ~/.m2) whose one mirror stands in for central, and returns its path for -s.
// Only central is mirrored: a project's other repositories are asked as declared.
func sbMavenMirrorSettings(t *testing.T, root string) string {
	t.Helper()
	f := filepath.Join(root, "settings-central-mirror.xml")
	x := `<settings xmlns="http://maven.apache.org/SETTINGS/1.0.0">
  <mirrors>
    <mirror>
      <id>google-maven-central</id>
      <name>Google's mirror of Maven Central</name>
      <url>` + sbCentralMirror + `</url>
      <mirrorOf>central</mirrorOf>
    </mirror>
  </mirrors>
</settings>
`
	if err := os.WriteFile(f, []byte(x), 0o644); err != nil {
		t.Fatal(err)
	}
	return f
}

// sbGradleMirrorScript is an init script that sends every Maven repository at Central's URLs
// (mavenCentral(), or one declared by URL) to sbCentralMirror: the settings' plugin and
// dependency repositories and every project's, as each is added. The Gradle plugin portal is
// left alone (it may still redirect to Central).
const sbGradleMirrorScript = `// The scoreboard's reference run: Maven Central asked of Google's mirror of it.
def mirror = '` + sbCentralMirror + `'
def central = ['repo.maven.apache.org', 'repo1.maven.org']
def swap = { handler ->
    handler.configureEach { r ->
        if (r instanceof MavenArtifactRepository && central.contains(r.url?.host)) r.url = mirror
    }
}
beforeSettings { s ->
    swap(s.pluginManagement.repositories)
    swap(s.buildscript.repositories)
    try { swap(s.dependencyResolutionManagement.repositories) } catch (Throwable ignored) {}
}
allprojects {
    swap(buildscript.repositories)
    swap(repositories)
}
`

// sbGradleMirrorInit puts sbGradleMirrorScript in the private Gradle home's init.d.
func sbGradleMirrorInit(t *testing.T, gradleHome string) {
	t.Helper()
	dir := filepath.Join(gradleHome, "init.d")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scoreboard-central-mirror.gradle"), []byte(sbGradleMirrorScript), 0o644); err != nil {
		t.Fatal(err)
	}
}

// jobNetwork is a jk -O jsonl run's registry traffic: its job-finished outcome's network.
func jobNetwork(stdout string) []protocol.HostTraffic {
	var out []protocol.HostTraffic
	for _, line := range strings.Split(stdout, "\n") {
		if !strings.Contains(line, `"type":"job-finished"`) {
			continue
		}
		var ev struct {
			Outcome protocol.JobOutcome `json:"outcome"`
		}
		if json.Unmarshal([]byte(line), &ev) == nil {
			out = append(out, ev.Outcome.Network...)
		}
	}
	return out
}

// sbWaiting says what a step waited on registries, or "" when no host refused it: per host its
// 429s, the requests not sent while it cooled down, the time waited and the cooldown's end.
func sbWaiting(ts []protocol.HostTraffic) string {
	var parts []string
	for _, h := range ts {
		if h.RateLimited == 0 && h.Refused == 0 && h.WaitedMs == 0 {
			continue
		}
		p := fmt.Sprintf("%s %d requests, %d HTTP 429, %d not sent, %.1f s waited", h.Host, h.Requests, h.RateLimited, h.Refused, float64(h.WaitedMs)/1000)
		if h.CoolingUntil > 0 {
			p += ", cooling until " + time.UnixMilli(h.CoolingUntil).Format(time.TimeOnly)
		}
		parts = append(parts, p)
	}
	if len(parts) == 0 {
		return ""
	}
	return "registries refused: " + strings.Join(parts, "; ")
}
