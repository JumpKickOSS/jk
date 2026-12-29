// Package javatest keeps the Java pack's tests away from the owner's package stores.
//
// The Java pack host resolves packages from a jk store (JK_STORE_DIR, default <JK_HOME>/store)
// and a Maven local repository (JK_M2_LOCAL, default ~/.m2/repository). Tests run offline, so the
// fixtures' packages must be on this machine already; but a test must never be able to write or
// delete the real store (one once wiped it). So a test gets a private store and a private Maven
// repository under its temporary directory, seeded by copying (never linking) just the files of
// the packages the fixtures need from the real ones, and the child processes it starts see only
// the private paths: [Env] removes every variable and PATH entry that names the real jk home,
// store or Maven repository, and [Check] fails a test whose child environment still names one.
package javatest

import (
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// FixturePackages are the package directories (Maven layout, relative to a repository root) the
// tests' fixtures resolve: commons-lang3 3.21.0, JUnit Jupiter 6.1.3 with the platform launcher,
// Lombok 1.18.48, the parents and BOMs their POMs name, and jspecify 1.0.1, which the plugin SDK's
// jk-host names (a project that names only the SDK resolves it).
var FixturePackages = []string{
	"org/apache/apache/39",
	"org/apache/commons/commons-lang3/3.21.0",
	"org/apache/commons/commons-parent/105",
	"org/apiguardian/apiguardian-api/1.1.2",
	"org/jspecify/jspecify/1.0.0",
	"org/jspecify/jspecify/1.0.1",
	"org/junit/junit-bom/5.14.4",
	"org/junit/junit-bom/6.1.3",
	"org/junit/jupiter/junit-jupiter/6.1.3",
	"org/junit/jupiter/junit-jupiter-api/6.1.3",
	"org/junit/jupiter/junit-jupiter-engine/6.1.3",
	"org/junit/jupiter/junit-jupiter-params/6.1.3",
	"org/junit/platform/junit-platform-commons/6.1.3",
	"org/junit/platform/junit-platform-engine/6.1.3",
	"org/junit/platform/junit-platform-launcher/6.1.3",
	"org/mockito/mockito-bom/4.11.0",
	"org/opentest4j/opentest4j/1.3.0",
	"org/projectlombok/lombok/1.18.48",
}

// storeFiles are the store's own files the host reads besides package records: the library
// registry (short names such as junit-jupiter to coordinates).
var storeFiles = []string{"libs.global.toml"}

// Real are the owner's directories a test must never hand a child process.
type Real struct {
	Home  string // the jk home: $JK_HOME, else ~/.jk
	Store string // the jk store: $JK_STORE_DIR, else <Home>/store
	M2    string // the Maven local repository: $JK_M2_LOCAL, else ~/.m2/repository
	// M2Dir is ~/.m2, which holds settings.xml (a <localRepository> there would move M2) and
	// its secrets: no child may name it either.
	M2Dir string
}

// RealPaths are the owner's jk home, store and Maven repository as this process sees them.
func RealPaths() Real {
	u, _ := os.UserHomeDir()
	r := Real{Home: os.Getenv("JK_HOME"), Store: os.Getenv("JK_STORE_DIR"), M2: os.Getenv("JK_M2_LOCAL")}
	if r.Home == "" && u != "" {
		r.Home = filepath.Join(u, ".jk")
	}
	if r.Store == "" && r.Home != "" {
		r.Store = filepath.Join(r.Home, "store")
	}
	if r.M2 == "" && u != "" {
		r.M2 = filepath.Join(u, ".m2", "repository")
	}
	if u != "" {
		r.M2Dir = filepath.Join(u, ".m2")
	}
	return r
}

func (r Real) paths() []string {
	var out []string
	for _, p := range []string{r.Home, r.Store, r.M2, r.M2Dir} {
		if p != "" {
			out = append(out, filepath.Clean(p))
		}
	}
	return out
}

// jkdFetches reports whether this is an e2e run that lets jkd fetch what a build needs
// (JK_E2E_NETWORK=1). The pack's own tests resolve packages through local files only, so their
// JK_PACK_JAVA_NETWORK lets no package that is missing here be fetched.
func jkdFetches() bool {
	return os.Getenv("JK_E2E_NETWORK") == "1"
}

// Stores are a test's private jk home, store and Maven local repository.
type Stores struct {
	Home, Store, M2 string
}

// Seed makes private stores under dir holding copies of packages (FixturePackages when nil): each
// package directory's files from the real Maven repository (jars, POMs, checksums), its records
// from the real store's central repository when present, and the store's library registry. It
// skips t, naming them, when packages are not on this machine (an offline test could not resolve
// them; under CI it fails), unless JK_E2E_NETWORK=1 lets jkd fetch them. A package that is not in the Maven repository
// is taken from the store's repositories (repos/<id>/), where jk keeps what it fetched. Nothing is linked: the private copies share no file with the real stores.
func Seed(t testing.TB, dir string, packages []string) Stores {
	t.Helper()
	return seed(t, dir, packages, jkdFetches())
}

// SeedLocal is Seed for the pack's own tests (packs/java), which resolve through local files
// unless JK_PACK_JAVA_NETWORK=1: it skips when packages are missing whatever JK_E2E_NETWORK says.
// CI's network job sets JK_E2E_NETWORK=1 for the e2e suite and runs these beside it; under Seed
// the JUnit 4 tests went on and failed to resolve junit:junit offline.
func SeedLocal(t testing.TB, dir string, packages []string) Stores {
	t.Helper()
	return seed(t, dir, packages, os.Getenv("JK_PACK_JAVA_NETWORK") == "1")
}

func seed(t testing.TB, dir string, packages []string, fetches bool) Stores {
	t.Helper()
	if packages == nil {
		packages = FixturePackages
	}
	for _, v := range []string{"JK_HOME", "JK_STORE_DIR", "JK_M2_LOCAL"} {
		if strings.ContainsAny(os.Getenv(v), "\r\n") {
			// zsh does not split an unquoted parameter: `seed=$(packs/java/test-seed.sh …); env $seed
			// go test …` sets JK_HOME to every line the seed printed, the store and Maven repository
			// fall back to ~/.jk and ~/.m2, and with packages in ~/.m2 but no jk store every fixture
			// riding the JUnit launcher at latest failed to resolve (JK-PJXMG).
			t.Fatalf("%s holds a line break: the seed's variables reached the test as one value (zsh does not split an unquoted parameter); run env $(packs/java/test-seed.sh <build home>) go test …, or env ${=seed} in zsh", v)
		}
	}
	real := RealPaths()
	s := Stores{Home: filepath.Join(dir, "jkhome"), Store: filepath.Join(dir, "store"), M2: filepath.Join(dir, "m2")}
	for _, d := range []string{s.Home, s.Store, s.M2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var missing []string
	for _, p := range packages {
		from := filepath.Join(real.M2, filepath.FromSlash(p))
		n, err := copyFiles(from, filepath.Join(s.M2, filepath.FromSlash(p)), func(name string) bool {
			return !strings.HasSuffix(name, ".lock") && name != "_remote.repositories"
		})
		if err != nil {
			t.Fatal(err)
		}
		if !hasPOM(filepath.Join(s.M2, filepath.FromSlash(p))) && real.Store != "" {
			// jk keeps what it fetches in its store, under repos/<id>/ in Maven's layout, and
			// writes no Maven repository: a directory there holding a POM is copied as the local one is.
			dirs, _ := filepath.Glob(filepath.Join(real.Store, "repos", "*", filepath.FromSlash(p)))
			for _, d := range dirs {
				if !hasPOM(d) {
					continue
				}
				if _, err := copyFiles(d, filepath.Join(s.M2, filepath.FromSlash(p)), func(name string) bool {
					return !strings.HasSuffix(name, ".lock")
				}); err != nil {
					t.Fatal(err)
				}
				break
			}
		}
		if !hasPOM(filepath.Join(s.M2, filepath.FromSlash(p))) {
			missing = append(missing, p+" (no POM in "+from+" or the store's repositories)")
			continue
		}
		_ = n
		records := filepath.Join(s.Store, "repos", "central", filepath.FromSlash(p))
		if real.Store != "" {
			if _, err := copyFiles(filepath.Join(real.Store, "repos", "central", filepath.FromSlash(p)), records, func(string) bool { return true }); err != nil {
				t.Fatal(err)
			}
		}
		if slices.Contains(listedPackages, p) && !hasRecord(records) {
			missing = append(missing, p+" (no record in "+filepath.Join(real.Store, "repos", "central")+": offline, a version listing is the store's records)")
		}
	}
	if len(missing) > 0 {
		if !fetches {
			// A CI job without its seed skipped 215 of its 233 tests and passed.
			stop := t.Skipf
			if os.Getenv("CI") != "" {
				stop = t.Fatalf
			}
			stop("the fixtures' packages are not all on this machine (offline tests cannot fetch them; `env $(packs/java/test-seed.sh <build home>) go test …` seeds them); missing:\n  %s", strings.Join(missing, "\n  "))
		}
		// An e2e run that may reach the network (a clean machine, a fresh CI runner): jkd fetches them.
		t.Logf("the fixtures' packages not on this machine are fetched by jkd:\n  %s", strings.Join(missing, "\n  "))
	}
	// What a lock row's POM names besides itself, its parents and imported BOMs, which a POM read
	// in a test JVM (a sibling worker's, PomRuntimeClasspath) walks, as jk's own store holds them.
	seedPOMChains(real, s)
	for _, f := range storeFiles {
		if real.Store == "" {
			break
		}
		if err := copyFile(filepath.Join(real.Store, f), filepath.Join(s.Store, f)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	seedMetadata(t, real, s)
	return s
}

// seedMetadata copies the real store's repository metadata cache (version listings the resolver
// read before, keyed by URL) and stamps the copies fresh, as jk's own test-store seed does
// (TestStoreSeed): the cache holds a listing for a day by its time, and without a fresh one a first
// lock in a private store asks Maven Central for every package's maven-metadata.xml, where
// Central's rate limit (HTTP 429) skips or fails the test.
func seedMetadata(t testing.TB, real Real, s Stores) {
	t.Helper()
	if real.Store == "" {
		return
	}
	to := filepath.Join(s.Store, "metadata")
	if _, err := copyFiles(filepath.Join(real.Store, "metadata"), to, func(string) bool { return true }); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(to)
	now := time.Now()
	for _, e := range ents {
		_ = os.Chtimes(filepath.Join(to, e.Name()), now, now)
	}
}

// listedPackages are the fixtures' packages a resolve finds by listing versions rather than by
// one: the JUnit launcher, which rides latest when a module declares no Jupiter (JupiterLine). An
// offline resolve lists a package's versions from the store's records (repos/central/<package>/
// *.jk), not from the Maven repository, so a launcher in the Maven repository with no record in
// the store failed ten Java e2e tests with "junit-platform-launcher ... latest ... not found in
// any repository" (JK-PJXMG): it is a missing package, which skips naming the seed.
var listedPackages = []string{"org/junit/platform/junit-platform-launcher/6.1.3"}

// hasRecord reports whether dir holds a store record (a .jk file) of a package version.
func hasRecord(dir string) bool {
	m, _ := filepath.Glob(filepath.Join(dir, "*.jk"))
	return len(m) > 0
}

func hasPOM(dir string) bool {
	m, _ := filepath.Glob(filepath.Join(dir, "*.pom"))
	return len(m) > 0
}

// copyFiles copies the regular files of from (not its subdirectories) that keep accepts into to;
// how many. A missing from copies nothing.
func copyFiles(from, to string, keep func(name string) bool) (int, error) {
	ents, err := os.ReadDir(from)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range ents {
		if !e.Type().IsRegular() || !keep(e.Name()) {
			continue
		}
		if err := copyFile(filepath.Join(from, e.Name()), filepath.Join(to, e.Name())); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// redirected are the variables that point jk and the host at a home, store, cache or Maven
// repository: always replaced or removed in a child's environment.
var redirected = []string{"JK_HOME", "JK_STORE_DIR", "JK_M2_LOCAL", "JK_CACHE_DIR", "MAVEN_OPTS"}

// Env is base (KEY=VALUE pairs) for a child process of a test: the variables that redirect jk's
// home, store or Maven repository removed where s replaces them or they name the real ones (a
// JK_HOME the caller set to a private home stays when s.Home is empty), PATH entries inside the real jk home, store or Maven
// repository dropped, every other variable whose value names one of them removed, then JK_HOME, JK_STORE_DIR and JK_M2_LOCAL set to s (an empty field is
// left unset: the caller sets it, as the e2e harness sets JK_HOME).
func (s Stores) Env(base []string) []string {
	real := RealPaths().paths()
	out := make([]string, 0, len(base)+3)
	for _, kv := range base {
		k, v, _ := strings.Cut(kv, "=")
		if slices.ContainsFunc(redirected, func(r string) bool { return sameKey(k, r) }) && (s.replaces(k) || slices.ContainsFunc(real, func(p string) bool { return Mentions(v, p) })) {
			continue
		}
		if sameKey(k, "PATH") {
			var keep []string
			for _, d := range filepath.SplitList(v) {
				if !slices.ContainsFunc(real, func(p string) bool { return Mentions(d, p) }) {
					keep = append(keep, d)
				}
			}
			kv = k + "=" + strings.Join(keep, string(os.PathListSeparator))
		} else if slices.ContainsFunc(real, func(p string) bool { return Mentions(v, p) }) {
			continue // any other variable naming them (a launcher's own path, a tool's home)
		}
		out = append(out, kv)
	}
	for _, kv := range [][2]string{{"JK_HOME", s.Home}, {"JK_STORE_DIR", s.Store}, {"JK_M2_LOCAL", s.M2}} {
		if kv[1] != "" {
			out = append(out, kv[0]+"="+kv[1])
		}
	}
	return out
}

// replaces reports whether s sets the variable k.
func (s Stores) replaces(k string) bool {
	switch {
	case sameKey(k, "JK_HOME"):
		return s.Home != ""
	case sameKey(k, "JK_STORE_DIR"):
		return s.Store != ""
	case sameKey(k, "JK_M2_LOCAL"):
		return s.M2 != ""
	}
	return true // JK_CACHE_DIR, MAVEN_OPTS: always dropped
}

func sameKey(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// Check fails when env (KEY=VALUE pairs a child process is about to get) names the real jk home,
// store or Maven repository anywhere in a value, or sets no JK_HOME (jk, jkd and the pack host
// then default to the real ~/.jk).
func Check(env []string) error {
	home := ""
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); sameKey(k, "JK_HOME") {
			home = v // the last one wins, as in exec
		}
	}
	if home == "" {
		return fmt.Errorf("a child process would get no JK_HOME: it would use the real %s", RealPaths().Home)
	}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		for _, p := range RealPaths().paths() {
			if Mentions(v, p) {
				return fmt.Errorf("a child process would get %s naming the real %s", k, p)
			}
		}
	}
	return nil
}

// foldCase: the platform's file systems ignore case by default.
const foldCase = runtime.GOOS == "windows" || runtime.GOOS == "darwin"

// Mentions reports whether value names path p or something inside it: p followed by the end, a
// path separator, a path-list separator or a quote (so ~/.jk does not match ~/.jdks).
//
// On Windows and macOS, whose file systems ignore case by default, case is folded: C:\Users\U\.jk
// is the same directory as c:\users\u\.JK. On Windows / and \ are one separator.
func Mentions(value, p string) bool {
	if p == "" {
		return false
	}
	if foldCase {
		value, p = strings.ToLower(value), strings.ToLower(p)
	}
	if runtime.GOOS == "windows" {
		// Windows takes either separator: C:\Users\u/.m2 is C:\Users\u\.m2.
		value, p = strings.ReplaceAll(value, "/", `\`), strings.ReplaceAll(p, "/", `\`)
	}
	for i := 0; ; {
		j := strings.Index(value[i:], p)
		if j < 0 {
			return false
		}
		end := i + j + len(p)
		if end == len(value) || strings.ContainsRune(`/\"'`+string(os.PathListSeparator), rune(value[end])) {
			return true
		}
		i = i + j + 1
	}
}

// LockRow is one artifact row of a lock's Java section: its package name
// (group:artifact:type:classifier), version and sha256 checksum (hex).
type LockRow struct {
	Name, Version, SHA256 string
}

// MavenDir is the row's directory in a Maven repository, relative and /-separated.
func (r LockRow) MavenDir() string {
	parts := strings.SplitN(r.Name, ":", 3)
	if len(parts) < 2 {
		return ""
	}
	return strings.ReplaceAll(parts[0], ".", "/") + "/" + parts[1] + "/" + r.Version
}

// lockField is a line of a lock row that says which file it pins.
var lockField = regexp.MustCompile(`^(name|version|checksum) *= *"([^"]*)"$`)

// LockRows reads the packages a jk-lock.toml's Java section pins, by the lines of its artifact rows
// alone: the Java tree's own lock is the released jk's that builds it, whose section is laid out as
// that release lays it out, and what a store is seeded with is the same three facts in any.
func LockRows(lockFile string) ([]LockRow, error) {
	b, err := os.ReadFile(lockFile)
	if err != nil {
		return nil, err
	}
	var out []LockRow
	var row LockRow
	for line := range strings.Lines(string(b)) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			row = LockRow{} // another table: a row that pins no file ends here
		}
		m := lockField.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		switch m[1] {
		case "name":
			row = LockRow{Name: m[2]}
		case "version":
			row.Version = m[2]
		case "checksum":
			row.SHA256 = strings.TrimPrefix(m[2], "sha256:")
			if row.Name != "" {
				out = append(out, row)
			}
			row = LockRow{}
		}
	}
	return out, nil
}

// SeedLock makes private stores under dir holding copies of every package a jk workspace lock
// names: each row's Maven directory from the real Maven repository when it is there, else the
// row's file from the packages the real home's jk fetched (<home>/cache/packages/aa/<checksum>/),
// plus the store's library registry. It returns the rows found in neither form, which
// a build must fetch (an offline one cannot). Nothing is linked.
func SeedLock(t testing.TB, dir, lockFile string) (Stores, []string) {
	t.Helper()
	rows, err := LockRows(lockFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"JK_HOME", "JK_STORE_DIR", "JK_M2_LOCAL"} {
		if strings.ContainsAny(os.Getenv(v), "\r\n") {
			// zsh does not split an unquoted parameter: `seed=$(packs/java/test-seed.sh …); env $seed
			// go test …` sets JK_HOME to every line the seed printed, the store and Maven repository
			// fall back to ~/.jk and ~/.m2, and with packages in ~/.m2 but no jk store every fixture
			// riding the JUnit launcher at latest failed to resolve (JK-PJXMG).
			t.Fatalf("%s holds a line break: the seed's variables reached the test as one value (zsh does not split an unquoted parameter); run env $(packs/java/test-seed.sh <build home>) go test …, or env ${=seed} in zsh", v)
		}
	}
	real := RealPaths()
	s := Stores{Home: filepath.Join(dir, "jkhome"), Store: filepath.Join(dir, "store"), M2: filepath.Join(dir, "m2")}
	for _, d := range []string{s.Home, s.Store, s.M2} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var missing []string
	seen := map[string]bool{}
	for _, r := range rows {
		md := r.MavenDir()
		if md == "" || r.SHA256 == "" || seen[md+"@"+r.SHA256] {
			continue
		}
		seen[md+"@"+r.SHA256] = true
		if hasPOM(filepath.Join(real.M2, filepath.FromSlash(md))) {
			if seen[md] { // a classified jar beside the plain one: one directory
				continue
			}
			seen[md] = true
			if _, err := copyFiles(filepath.Join(real.M2, filepath.FromSlash(md)), filepath.Join(s.M2, filepath.FromSlash(md)), func(name string) bool {
				return !strings.HasSuffix(name, ".lock") && name != "_remote.repositories"
			}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if len(r.SHA256) == 64 && real.Home != "" {
			rel := filepath.Join("cache", "packages", r.SHA256[:2], r.SHA256)
			if n, err := copyFiles(filepath.Join(real.Home, rel), filepath.Join(s.Home, rel), func(string) bool { return true }); err == nil && n > 0 {
				continue
			}
		}
		// jk's store keeps each repository's files under repos/<id>/ in Maven's layout (Google's
		// packages among them): a directory there holding a POM is copied as the local one is.
		if real.Store != "" && !seen[md] {
			found := false
			dirs, _ := filepath.Glob(filepath.Join(real.Store, "repos", "*", filepath.FromSlash(md)))
			for _, d := range dirs {
				if !hasPOM(d) {
					continue
				}
				if _, err := copyFiles(d, filepath.Join(s.M2, filepath.FromSlash(md)), func(name string) bool {
					return !strings.HasSuffix(name, ".lock")
				}); err != nil {
					t.Fatal(err)
				}
				seen[md], found = true, true
				break
			}
			if found {
				continue
			}
		}
		missing = append(missing, r.Name+"@"+r.Version)
	}
	// What a lock row's POM names besides itself, its parents and imported BOMs, which a POM read
	// in a test JVM (a sibling worker's, PomRuntimeClasspath) walks, as jk's own store holds them.
	seedPOMChains(real, s)
	for _, f := range storeFiles {
		if real.Store == "" {
			break
		}
		if err := copyFile(filepath.Join(real.Store, f), filepath.Join(s.Store, f)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	return s, missing
}

// pomDoc is as much of a POM as its parent and BOM chain needs.
type pomDoc struct {
	GroupID    string `xml:"groupId"`
	ArtifactID string `xml:"artifactId"`
	Version    string `xml:"version"`
	Parent     struct {
		GroupID    string `xml:"groupId"`
		ArtifactID string `xml:"artifactId"`
		Version    string `xml:"version"`
	} `xml:"parent"`
	Properties struct {
		Entries []struct {
			XMLName xml.Name
			Value   string `xml:",chardata"`
		} `xml:",any"`
	} `xml:"properties"`
	Managed []struct {
		GroupID    string `xml:"groupId"`
		ArtifactID string `xml:"artifactId"`
		Version    string `xml:"version"`
		Type       string `xml:"type"`
		Scope      string `xml:"scope"`
	} `xml:"dependencyManagement>dependencies>dependency"`
}

func seedPOMChains(real Real, s Stores) {
	var queue []string
	_ = filepath.WalkDir(s.M2, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".pom") {
			queue = append(queue, p)
		}
		return nil
	})
	done := map[string]bool{}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var doc pomDoc
		if xml.Unmarshal(b, &doc) != nil {
			continue
		}
		props := map[string]string{}
		for _, e := range doc.Properties.Entries {
			props[e.XMLName.Local] = strings.TrimSpace(e.Value)
		}
		version := doc.Version
		if version == "" {
			version = doc.Parent.Version
		}
		props["project.version"], props["project.parent.version"] = version, doc.Parent.Version
		expand := func(v string) string {
			for i := 0; i < 5 && strings.Contains(v, "${"); i++ {
				a := strings.Index(v, "${")
				z := strings.Index(v[a:], "}")
				if z < 0 {
					break
				}
				val, ok := props[v[a+2:a+z]]
				if !ok {
					return ""
				}
				v = v[:a] + val + v[a+z+1:]
			}
			if strings.Contains(v, "${") {
				return ""
			}
			return strings.TrimSpace(v)
		}
		var refs [][3]string
		if doc.Parent.ArtifactID != "" {
			refs = append(refs, [3]string{doc.Parent.GroupID, doc.Parent.ArtifactID, doc.Parent.Version})
		}
		for _, m := range doc.Managed {
			if m.Type == "pom" && m.Scope == "import" {
				refs = append(refs, [3]string{expand(m.GroupID), expand(m.ArtifactID), expand(m.Version)})
			}
		}
		for _, r := range refs {
			if r[0] == "" || r[1] == "" || r[2] == "" {
				continue
			}
			rel := filepath.Join(filepath.FromSlash(strings.ReplaceAll(r[0], ".", "/")), r[1], r[2], r[1]+"-"+r[2]+".pom")
			if done[rel] {
				continue
			}
			done[rel] = true
			to := filepath.Join(s.M2, rel)
			if _, err := os.Stat(to); err == nil {
				queue = append(queue, to)
				continue
			}
			var froms []string
			if real.M2 != "" {
				froms = append(froms, filepath.Join(real.M2, rel))
			}
			if real.Store != "" {
				froms = append(froms, filepath.Join(real.Store, "repos", "central", rel))
			}
			for _, from := range froms {
				if copyFile(from, to) == nil {
					queue = append(queue, to)
					break
				}
			}
		}
	}
}

// FormatterPackages are the Maven directories of what jk format resolves on jk's own tree (Java
// with palantir-java-format and google-java-format's unused-import pass, Kotlin with ktfmt): the
// pack's formatter versions (FormatPlans: palantir 2.103.0, google-java-format 2.0.0, ktfmt 0.64)
// and their closures, as a first format --check fetched them into a fresh store (2026-12-26).
// A lock names none of them, so SeedLock leaves them out and a first format run fetched them all.
var FormatterPackages = []string{
	"com/facebook/ktfmt/0.64",
	"com/fasterxml/jackson/core/jackson-annotations/2.22",
	"com/fasterxml/jackson/core/jackson-core/2.22.4",
	"com/fasterxml/jackson/core/jackson-databind/2.22.4",
	"com/fasterxml/jackson/datatype/jackson-datatype-guava/2.22.4",
	"com/fasterxml/jackson/datatype/jackson-datatype-jdk8/2.22.4",
	"com/fasterxml/jackson/module/jackson-module-parameter-names/2.22.4",
	"com/google/code/findbugs/jsr305/3.0.2",
	"com/google/errorprone/error_prone_annotations/2.41.0",
	"com/google/errorprone/error_prone_annotations/2.47.0",
	"com/google/errorprone/error_prone_annotations/2.50.0",
	"com/google/googlejavaformat/google-java-format/1.23.0",
	"com/google/googlejavaformat/google-java-format/2.0.0",
	"com/google/guava/failureaccess/1.0.3",
	"com/google/guava/guava/33.5.0-jre",
	"com/google/guava/guava/33.6.0-jre",
	"com/google/guava/guava/33.7.2-jre",
	"com/google/guava/listenablefuture/9999.0-empty-to-avoid-conflict-with-guava",
	"com/google/j2objc/j2objc-annotations/3.1",
	"com/palantir/javaformat/palantir-java-format-spi/2.103.0",
	"com/palantir/javaformat/palantir-java-format/2.103.0",
	"net/java/dev/jna/jna/4.2.2",
	"org/commonmark/commonmark-ext-gfm-tables/0.29.0",
	"org/commonmark/commonmark/0.29.0",
	"org/ec4j/core/ec4j-core/1.2.0",
	"org/functionaljava/functionaljava/5.0",
	"org/jetbrains/annotations/23.0.0",
	"org/jetbrains/kotlin/kotlin-compiler-embeddable/2.3.20",
	"org/jetbrains/kotlin/kotlin-daemon-embeddable/2.3.20",
	"org/jetbrains/kotlin/kotlin-reflect/1.6.10",
	"org/jetbrains/kotlin/kotlin-script-runtime/2.3.20",
	"org/jetbrains/kotlin/kotlin-stdlib/2.3.20",
	"org/jetbrains/kotlinx/kotlinx-coroutines-core-jvm/1.8.0",
	"org/jspecify/jspecify/1.0.0",
	"org/jspecify/jspecify/1.0.1",
}

// BootPackages are what e2e/testdata/javaboot resolves on Spring Boot 4.1.2 (with the JUnit its BOM
// pins), its packager's tools, and what tests add: devtools, and commons-lang3 at the BOM's version. packs/java/test-seed.sh seeds them.
var BootPackages = []string{
	"commons-logging/commons-logging/1.3.6",
	"io/micrometer/micrometer-commons/1.17.2",
	"io/micrometer/micrometer-observation/1.17.2",
	"org/apache/apache/35",
	"org/apache/commons/commons-lang3/3.20.0",
	"org/apache/commons/commons-parent/92",
	"org/apiguardian/apiguardian-api/1.1.2",
	"org/jspecify/jspecify/1.0.1",
	"org/junit/jupiter/junit-jupiter/6.0.3",
	"org/junit/jupiter/junit-jupiter-api/6.0.3",
	"org/junit/jupiter/junit-jupiter-engine/6.0.3",
	"org/junit/jupiter/junit-jupiter-params/6.0.3",
	"org/junit/platform/junit-platform-commons/6.0.3",
	"org/junit/platform/junit-platform-engine/6.0.3",
	"org/junit/platform/junit-platform-launcher/6.0.3",
	"org/opentest4j/opentest4j/1.3.0",
	"org/springframework/spring-aop/7.0.10",
	"org/springframework/spring-beans/7.0.10",
	"org/springframework/spring-context/7.0.10",
	"org/springframework/spring-core/7.0.10",
	"org/springframework/spring-expression/7.0.10",
	"org/springframework/boot/spring-boot/4.1.2",
	"org/springframework/boot/spring-boot-autoconfigure/4.1.2",
	"org/springframework/boot/spring-boot-dependencies/4.1.2",
	"org/springframework/boot/spring-boot-devtools/4.1.2",
	"org/springframework/boot/spring-boot-jarmode-tools/4.1.2",
	"org/springframework/boot/spring-boot-loader/4.1.2",
}

// ProcessorPackages are what e2e/testdata/javaprocessors resolves beside FixturePackages: common
// annotation processors, and the libraries whose annotations they read. packs/java/test-seed.sh seeds
// them.
var ProcessorPackages = []string{
	"com/fasterxml/classmate/1.7.0",
	"com/fasterxml/jackson/jackson-bom/2.18.3",
	"com/fasterxml/jackson/jackson-parent/2.18.1",
	"com/fasterxml/oss-parent/56",
	"com/fasterxml/oss-parent/61",
	"com/github/javaparser/javaparser-core/3.27.0",
	"com/github/javaparser/javaparser-parent/3.27.0",
	"com/github/javaparser/javaparser-symbol-solver-core/3.27.0",
	"com/google/auto/auto-common/1.2.1",
	"com/google/auto/service/auto-service-aggregator/1.1.1",
	"com/google/auto/service/auto-service-annotations/1.1.1",
	"com/google/auto/service/auto-service/1.1.1",
	"com/google/auto/value/auto-value-annotations/1.11.1",
	"com/google/auto/value/auto-value-parent/1.11.1",
	"com/google/auto/value/auto-value/1.11.1",
	"com/google/code/findbugs/jsr305/3.0.2",
	"com/google/dagger/dagger-compiler/2.57.2",
	"com/google/dagger/dagger-spi/2.57.2",
	"com/google/dagger/dagger/2.57.2",
	"com/google/devtools/ksp/symbol-processing-api/2.1.21-2.0.2",
	"com/google/errorprone/error_prone_annotations/2.18.0",
	"com/google/errorprone/error_prone_annotations/2.23.0",
	"com/google/errorprone/error_prone_parent/2.18.0",
	"com/google/errorprone/error_prone_parent/2.23.0",
	"com/google/errorprone/javac-shaded/9-dev-r4023-3",
	"com/google/googlejavaformat/google-java-format-parent/1.5",
	"com/google/googlejavaformat/google-java-format/1.5",
	"com/google/guava/failureaccess/1.0.1",
	"com/google/guava/failureaccess/1.0.2",
	"com/google/guava/guava-parent/26.0-android",
	"com/google/guava/guava-parent/32.0.1-jre",
	"com/google/guava/guava-parent/33.0.0-jre",
	"com/google/guava/guava/32.0.1-jre",
	"com/google/guava/guava/33.0.0-jre",
	"com/google/guava/listenablefuture/9999.0-empty-to-avoid-conflict-with-guava",
	"com/google/j2objc/j2objc-annotations/2.8",
	"com/squareup/javapoet/1.13.0",
	"com/squareup/kotlinpoet/1.11.0",
	"com/sun/istack/istack-commons-runtime/4.1.2",
	"com/sun/istack/istack-commons/4.1.2",
	"com/sun/xml/bind/jaxb-bom-ext/4.0.5",
	"com/sun/xml/bind/mvn/jaxb-parent/4.0.5",
	"com/sun/xml/bind/mvn/jaxb-runtime-parent/4.0.5",
	"com/sun/xml/bind/mvn/jaxb-txw-parent/4.0.5",
	"commons-logging/commons-logging/1.3.5",
	"io/micrometer/micrometer-commons/1.16.8",
	"io/micrometer/micrometer-observation/1.16.8",
	"io/micronaut/micronaut-aop/4.10.12",
	"io/micronaut/micronaut-core-bom/4.9.1",
	"io/micronaut/micronaut-core-processor/4.10.12",
	"io/micronaut/micronaut-core-reactive/4.10.12",
	"io/micronaut/micronaut-core/4.10.12",
	"io/micronaut/micronaut-inject-java/4.10.12",
	"io/micronaut/micronaut-inject/4.10.12",
	"io/micronaut/sourcegen/micronaut-sourcegen-bom/1.7.10",
	"io/micronaut/sourcegen/micronaut-sourcegen-bytecode-writer/1.8.2",
	"io/micronaut/sourcegen/micronaut-sourcegen-model/1.8.2",
	"io/netty/netty-bom/4.2.2.Final",
	"io/smallrye/jandex-parent/3.3.1",
	"io/smallrye/jandex/3.3.1",
	"io/smallrye/smallrye-build-parent/46",
	"jakarta/activation/jakarta.activation-api/2.1.3",
	"jakarta/annotation/jakarta.annotation-api/2.1.1",
	"jakarta/annotation/jakarta.annotation-api/3.0.0",
	"jakarta/inject/jakarta.inject-api/2.0.1",
	"jakarta/persistence/jakarta.persistence-api/3.2.0",
	"jakarta/transaction/jakarta.transaction-api/2.0.1",
	"jakarta/validation/jakarta.validation-api/3.1.1",
	"jakarta/xml/bind/jakarta.xml.bind-api-parent/4.0.2",
	"jakarta/xml/bind/jakarta.xml.bind-api/4.0.2",
	"javax/inject/javax.inject/1",
	"net/bytebuddy/byte-buddy-parent/1.17.6",
	"net/bytebuddy/byte-buddy/1.17.6",
	"net/ltgt/gradle/incap/incap/0.2",
	"org/antlr/antlr4-master/4.13.2",
	"org/antlr/antlr4-runtime/4.13.2",
	"org/apache/apache/33",
	"org/apache/commons/commons-parent/81",
	"org/apache/groovy/groovy-bom/4.0.27",
	"org/checkerframework/checker-compat-qual/2.5.3",
	"org/checkerframework/checker-qual/3.33.0",
	"org/checkerframework/checker-qual/3.41.0",
	"org/checkerframework/checker-qual/3.49.4",
	"org/eclipse/angus/angus-activation-project/2.0.2",
	"org/eclipse/angus/angus-activation/2.0.2",
	"org/eclipse/ee4j/project/1.0.6",
	"org/eclipse/ee4j/project/1.0.7",
	"org/eclipse/ee4j/project/1.0.9",
	"org/glassfish/jaxb/jaxb-bom/4.0.5",
	"org/glassfish/jaxb/jaxb-core/4.0.5",
	"org/glassfish/jaxb/jaxb-runtime/4.0.5",
	"org/glassfish/jaxb/txw2/4.0.5",
	"org/hibernate/models/hibernate-models/1.0.1",
	"org/hibernate/orm/hibernate-core/7.1.11.Final",
	"org/hibernate/orm/hibernate-processor/7.1.11.Final",
	"org/immutables/immutables/2.11.7",
	"org/immutables/value/2.11.7",
	"org/jboss/jboss-parent/42",
	"org/jboss/logging/jboss-logging/3.6.1.Final",
	"org/jboss/logging/logging-parent/1.0.3.Final",
	"org/jetbrains/annotations/13.0",
	"org/jetbrains/kotlin/kotlin-bom/1.9.25",
	"org/jetbrains/kotlin/kotlin-metadata-jvm/2.1.21",
	"org/jetbrains/kotlin/kotlin-reflect/1.6.10",
	"org/jetbrains/kotlin/kotlin-stdlib-jdk7/1.8.0",
	"org/jetbrains/kotlin/kotlin-stdlib-jdk8/1.8.0",
	"org/jetbrains/kotlin/kotlin-stdlib/2.1.21",
	"org/jetbrains/kotlinx/kotlinx-coroutines-bom/1.8.1",
	"org/junit/junit-bom/5.11.0",
	"org/junit/junit-bom/5.11.4",
	"org/junit/junit-bom/5.13.1",
	"org/mapstruct/mapstruct-parent/1.6.3",
	"org/mapstruct/mapstruct-processor/1.6.3",
	"org/mapstruct/mapstruct/1.6.3",
	"org/ow2/asm/asm-analysis/9.8",
	"org/ow2/asm/asm-commons/9.8",
	"org/ow2/asm/asm-tree/9.8",
	"org/ow2/asm/asm-util/9.8",
	"org/ow2/asm/asm/9.8",
	"org/ow2/ow2/1.5.1",
	"org/projectlombok/lombok-mapstruct-binding/0.2.0",
	"org/projectlombok/lombok/1.18.38",
	"org/reactivestreams/reactive-streams/1.0.4",
	"org/slf4j/slf4j-api/2.0.17",
	"org/slf4j/slf4j-bom/2.0.17",
	"org/slf4j/slf4j-parent/2.0.17",
	"org/sonatype/oss/oss-parent/7",
	"org/sonatype/oss/oss-parent/9",
	"org/springframework/boot/spring-boot-configuration-processor/4.1.2",
	"org/springframework/boot/spring-boot/4.1.2",
	"org/springframework/spring-aop/7.0.10",
	"org/springframework/spring-beans/7.0.10",
	"org/springframework/spring-context/7.0.10",
	"org/springframework/spring-core/7.0.10",
	"org/springframework/spring-expression/7.0.10",
}

// SeedPackages copies into s the Maven directories pkgs (FormatterPackages, say) from the real
// Maven repository, else from the real store's Central tree, with their parents and BOMs, and
// returns those found in neither with their jar (a first run fetches them). Copies, never links.
func SeedPackages(t testing.TB, s Stores, pkgs []string) (missing []string) {
	t.Helper()
	real := RealPaths()
	keep := func(name string) bool { return !strings.HasSuffix(name, ".lock") && name != "_remote.repositories" }
	hasJar := func(dir string) bool {
		m, _ := filepath.Glob(filepath.Join(dir, "*.jar"))
		return len(m) > 0
	}
	for _, p := range pkgs {
		m2 := filepath.Join(real.M2, filepath.FromSlash(p))
		if hasPOM(m2) && hasJar(m2) {
			if _, err := copyFiles(m2, filepath.Join(s.M2, filepath.FromSlash(p)), keep); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if real.Store != "" {
			st := filepath.Join(real.Store, "repos", "central", filepath.FromSlash(p))
			if hasJar(st) {
				if _, err := copyFiles(st, filepath.Join(s.Store, "repos", "central", filepath.FromSlash(p)), keep); err != nil {
					t.Fatal(err)
				}
				continue
			}
		}
		missing = append(missing, p)
	}
	seedPOMChains(real, s)
	return missing
}

var javaVersion = regexp.MustCompile(`(?m)^JAVA_VERSION="(\d+)`)

// JDKMajor is the feature release of the JDK at home, by its release file; 0 when home is none: no
// such file, or no javac beside its java (a system's runtime under /usr/lib/jvm names its version
// as a JDK does, and every compile on it fails).
func JDKMajor(home string) int {
	b, err := os.ReadFile(filepath.Join(home, "release"))
	if err != nil {
		return 0
	}
	exe := ""
	if runtime.GOOS == "windows" {
		exe = ".exe"
	}
	for _, tool := range []string{"java", "javac"} {
		if _, err := os.Stat(filepath.Join(home, "bin", tool+exe)); err != nil {
			return 0
		}
	}
	m := javaVersion.FindSubmatch(b)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(string(m[1]))
	return n
}
