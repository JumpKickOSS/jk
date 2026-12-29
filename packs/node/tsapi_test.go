package nodepack

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The names of the compiler the extractor reads, and a program that says which of them a compiler
// lacks. For the native compiler that compiler is native.cjs's view of it, which the extractor
// reads: a function facts.cjs starts to use and the view does not supply is lacking here, on the
// version whose API lacks it, whatever code the tests' fixtures reach.
var (
	tsNameRe      = regexp.MustCompile(`\bts\.([A-Za-z]\w*)`)
	checkerNameRe = regexp.MustCompile(`\bchecker\.([A-Za-z]\w*)`)
	kindNameRe    = regexp.MustCompile(`\b(?:SK|K|SyntaxKind)\.([A-Z]\w*)`)
	flagNameRe    = regexp.MustCompile(`\b(SymbolFlags|NodeFlags|ModifierFlags|DiagnosticCategory)\.([A-Z]\w*)`)
	commentRe     = regexp.MustCompile(`(?m)^\s*//.*$| // .*$`)
)

const tsAPIScript = `
const path = require('node:path');
const fs = require('node:fs');
const [native, root, dir, names] = [process.argv[1], process.argv[2], process.argv[3], JSON.parse(process.argv[4])];
const pkg = JSON.parse(fs.readFileSync(path.join(root, 'package.json'), 'utf8'));
(async () => {
  let ts, checker, close = () => {};
  if (parseInt(pkg.version, 10) >= 7) {
    const n = require(native);
    const s = new n.Session(root, pkg.version, n.apiEntries(root, pkg));
    await s.load();
    const { proj } = s.project(dir, path.join(dir, 'tsconfig.json'));
    const v = n.view(s.mods, pkg.version, proj);
    ts = v.ts;
    checker = v.builder.getProgram().getTypeChecker();
    close = () => s.close();
  } else {
    ts = require(path.join(root, 'lib', 'typescript.js'));
    checker = ts.createProgram([], {}).getTypeChecker();
  }
  const lacks = [];
  for (const k of names.ts) if (ts[k] === undefined) lacks.push('ts.' + k);
  for (const k of names.checker) if (typeof checker[k] !== 'function') lacks.push('checker.' + k);
  for (const k of names.kinds) if (ts.SyntaxKind[k] === undefined) lacks.push('SyntaxKind.' + k);
  for (const k of names.flags) if (ts[k.split('.')[0]][k.split('.')[1]] === undefined) lacks.push(k);
  close();
  process.stdout.write(JSON.stringify(lacks), () => process.exit(0));
})().catch((e) => { console.error(e); process.exit(1); });
`

// maybeLacking are the names the extractor asks for before it uses them, so a compiler may lack
// them: each with the test in the source that says so.
func maybeLacking(source, object, name string) bool {
	switch name {
	case "canHaveModifiers", "canHaveDecorators":
		name = strings.Replace(name, "canHave", "get", 1) // the two came together, and that one is asked for
	}
	q := regexp.QuoteMeta(object + "." + name)
	return regexp.MustCompile(`(!|typeof |if \()(this\.)?` + q + `\b(\)| !==| ===)|\b` + q + ` (\?|&&) |&& (this\.)?` + q + ` &&`).MatchString(source)
}

// kindsOfSome are syntax kinds only some compilers have: a node of one is met only where it is.
var kindsOfSome = []string{"SatisfiesExpression", "JSDocSignature", "JSDocImportTag"}

func TestTSHostFactsAskOnlyWhatACompilerHas(t *testing.T) {
	t.Parallel()
	forEachCompiler(t, testAsksOnlyWhatACompilerHas)
}

// extractorNames are the names the extractor uses of a compiler, by where it finds them. Read once for
// every compiler: the source is long, and each name is looked for in all of it.
var extractorNames = sync.OnceValue(func() map[string][]string {
	source := commentRe.ReplaceAllString(tsFactsSource+tsContextualSource, "")
	names := map[string][]string{}
	seen := map[string]bool{}
	add := func(k, name string, has func() bool) {
		if key := k + " " + name; !seen[key] {
			seen[key] = true
			if has() {
				names[k] = append(names[k], name)
			}
		}
	}
	always := func() bool { return true }
	for _, m := range tsNameRe.FindAllStringSubmatch(source, -1) {
		add("ts", m[1], func() bool { return !maybeLacking(source, "ts", m[1]) })
	}
	for _, m := range checkerNameRe.FindAllStringSubmatch(source, -1) {
		add("checker", m[1], func() bool { return !maybeLacking(source, "checker", m[1]) })
	}
	for _, m := range kindNameRe.FindAllStringSubmatch(source, -1) {
		add("kinds", m[1], func() bool { return !slices.Contains(kindsOfSome, m[1]) })
	}
	for _, m := range flagNameRe.FindAllStringSubmatch(source, -1) {
		add("flags", m[1]+"."+m[2], always)
	}
	return names
})

func testAsksOnlyWhatACompilerHas(t *testing.T, dir, _ string) {
	names := extractorNames()
	for _, k := range []string{"ts", "checker", "kinds", "flags"} {
		if len(names[k]) < 5 {
			t.Fatalf("the extractor's %s names were not found: %v", k, names[k])
		}
	}
	asked, err := json.Marshal(names)
	if err != nil {
		t.Fatal(err)
	}
	host := t.TempDir()
	for _, f := range tsHostFiles() {
		if err := os.WriteFile(filepath.Join(host, f[0]), []byte(f[1]), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	node, err := exec.LookPath("node")
	if err != nil {
		nodeMissing(t, "no node on PATH")
	}
	root, err := filepath.EvalSymlinks(filepath.Join(dir, "node_modules", "typescript"))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "-e", tsAPIScript, "--", filepath.Join(host, "native.cjs"), root, dir, string(asked))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v\n%s", err, stderr.String())
	}
	var lacks []string
	if err := json.Unmarshal(out, &lacks); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if len(lacks) > 0 {
		t.Errorf("the extractor uses what this compiler does not have: %v", lacks)
	}
}

// Every minor of TypeScript the pack says it reads, by its newest release in the registry: what a
// seed cannot hold, a release after the seed's among them.
func TestTSHostFactsNewestReleases(t *testing.T) {
	if os.Getenv("JK_E2E_NETWORK") != "1" {
		t.Skip("reads npm's registry: JK_E2E_NETWORK=1")
	}
	npm, err := exec.LookPath("npm")
	if err != nil {
		nodeMissing(t, "no npm on PATH")
	}
	home := t.TempDir()
	run := func(dir string, args ...string) []byte {
		t.Helper()
		cmd := exec.Command(npm, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home, "npm_config_cache="+filepath.Join(home, "cache"),
			"npm_config_userconfig="+filepath.Join(home, ".npmrc"), "npm_config_update_notifier=false")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("npm %v: %v", args, err)
		}
		return out
	}
	var versions []string
	if err := json.Unmarshal(run(home, "view", "typescript", "versions", "--json"), &versions); err != nil {
		t.Fatal(err)
	}
	newest := map[string]string{} // by minor; the registry lists them in order
	var minors []string
	for _, v := range versions {
		var major, minor, patch int
		if n, _ := fmt.Sscanf(v, "%d.%d.%d", &major, &minor, &patch); n != 3 || strings.Contains(v, "-") || major < 3 || major == 3 && minor < 9 {
			continue
		}
		k := fmt.Sprintf("%d.%d", major, minor)
		if newest[k] == "" {
			minors = append(minors, k)
		}
		newest[k] = v
	}
	if len(minors) < 10 {
		t.Fatalf("the registry's minors: %v", minors)
	}
	for _, k := range minors {
		t.Run(newest[k], func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, map[string]string{"package.json": `{"name":"x","private":true}`})
			run(dir, "install", "--no-audit", "--no-fund", "typescript@"+newest[k])
			write(t, dir, map[string]string{"tsconfig.json": `{"compilerOptions":{"strict":true,"target":"ES2022","module":"NodeNext","moduleResolution":"NodeNext","types":[]},"include":["src"]}`,
				"src/a.ts": "export const a = 1;\n"})
			t.Run("asks", func(t *testing.T) { testAsksOnlyWhatACompilerHas(t, dir, "") })
			t.Run("facts", func(t *testing.T) { testTSHostFacts(t, dir, "typescript "+newest[k]) })
			for name, test := range map[string]func(*testing.T, string, string){"contextual": testTSHostFactsContextualProperties, "built": testTSHostFactsAwaitABuild} {
				if err := os.RemoveAll(filepath.Join(dir, "src")); err != nil {
					t.Fatal(err)
				}
				t.Run(name, func(t *testing.T) { test(t, dir, "") })
			}
		})
	}
}
