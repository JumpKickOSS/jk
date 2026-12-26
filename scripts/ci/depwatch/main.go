// Command depwatch reports on everything jk is made of, in every ecosystem it ships: the packages
// with a published advisory (osv.dev over go.mod, the Java tree's lock and the npm locks) and the
// versions behind the latest stable (those manifests, the workflows' actions, and pins.toml: the
// tools' default versions and what the scripts fetch).
//
//	go run ./scripts/ci/depwatch [-advisories]
//
// It prints one report in Markdown and exits 1 only for an advisory on a package that reaches what
// is shipped: a jar in the pack's main scope, or an npm package the dashboard is built from. A Go
// module's is reported here and judged by scripts/ci/vuln.sh, which knows what jk calls. A version
// behind never fails it. -advisories leaves the versions out: what a release asks.
//
// It exits 2 when a service did not answer: no answer is not a clean one. $GITHUB_TOKEN, when set,
// goes to api.github.com alone, whose limit without it is 60 requests an hour.
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

func main() {
	only := flag.Bool("advisories", false, "report the advisories alone")
	root := flag.String("root", ".", "the repository")
	flag.Parse()
	w := watch{root: *root, client: &http.Client{Timeout: time.Minute}, sites: public, token: os.Getenv("GITHUB_TOKEN")}
	shipped, err := w.report(os.Stdout, *only)
	switch {
	case err != nil:
		fmt.Fprintln(os.Stderr, "depwatch:", err)
		os.Exit(2)
	case shipped > 0:
		fmt.Fprintf(os.Stderr, "depwatch: FAILED: %d packages jk ships have an advisory\n", shipped)
		os.Exit(1)
	}
}

// sites are the services asked; a test serves its own.
type sites struct{ osv, npm, central, google, proxy, github, godev string }

var public = sites{
	osv: "https://api.osv.dev", npm: "https://registry.npmjs.org", central: "https://repo.maven.apache.org/maven2",
	google: "https://dl.google.com/dl/android/maven2", proxy: "https://proxy.golang.org", github: "https://api.github.com",
	godev: "https://go.dev",
}

type watch struct {
	root   string
	client *http.Client
	sites  sites
	token  string
}

// dep is one package at one version.
type dep struct {
	ecosystem string // osv.dev's name: Go, Maven, npm
	name      string
	version   string
	file      string // where it is named
	shipped   bool   // it is in what users install (never said of Go's: see the package comment)
}

// report writes the report and counts the shipped packages that have an advisory.
func (w *watch) report(out io.Writer, advisoriesOnly bool) (shipped int, err error) {
	deps, err := w.packages()
	if err != nil {
		return 0, err
	}
	found, err := w.advisories(deps)
	if err != nil {
		return 0, err
	}
	fmt.Fprintf(out, "## Advisories\n\n%d packages looked up (%s).\n\n", len(deps), counts(deps))
	if len(found) == 0 {
		fmt.Fprintln(out, "None.")
	} else {
		fmt.Fprint(out, "| Package | Shipped | Advisories | Fixed in | Named in |\n|---|---|---|---|---|\n")
	}
	for _, f := range found {
		reach := "no"
		switch {
		case f.dep.ecosystem == "Go":
			reach = "vuln.sh says"
		case f.dep.shipped:
			reach = "**yes**"
			shipped++
		}
		fmt.Fprintf(out, "| %s %s | %s | %s | %s | %s |\n", f.dep.name, f.dep.version, reach, strings.Join(f.said, "; "), cmp.Or(strings.Join(f.fixed, ", "), "-"), f.dep.file)
	}
	if advisoriesOnly {
		return shipped, nil
	}
	pins, err := w.pins()
	if err != nil {
		return shipped, err
	}
	late, err := w.behind(pins)
	if err != nil {
		return shipped, err
	}
	fmt.Fprintf(out, "\n## Behind the latest stable\n\n%d versions compared.\n\n", len(pins))
	if len(late) == 0 {
		fmt.Fprintln(out, "None.")
		return shipped, nil
	}
	fmt.Fprint(out, "| What | Here | Latest | Named in | Held |\n|---|---|---|---|---|\n")
	for _, l := range late {
		fmt.Fprintf(out, "| %s | %s | %s | %s | %s |\n", l.from, l.version, l.latest, l.file, l.held)
	}
	return shipped, nil
}

func counts(deps []dep) string {
	n := map[string]int{}
	for _, d := range deps {
		n[d.ecosystem]++
	}
	var out []string
	for _, e := range []string{"Go", "Maven", "npm"} {
		out = append(out, fmt.Sprintf("%s %d", e, n[e]))
	}
	return strings.Join(out, ", ")
}

// eight runs f over 0..n-1, eight at a time, and joins what failed.
func eight(n int, f func(i int) error) error {
	errs := make([]error, n)
	slots := make(chan struct{}, 8)
	done := make(chan struct{})
	for i := range n {
		go func() {
			slots <- struct{}{}
			errs[i] = f(i)
			<-slots
			done <- struct{}{}
		}()
	}
	for range n {
		<-done
	}
	return errors.Join(errs...)
}

func sortDeps(d []dep) []dep {
	slices.SortFunc(d, func(a, b dep) int {
		return cmp.Or(cmp.Compare(a.ecosystem, b.ecosystem), cmp.Compare(a.name, b.name), cmp.Compare(a.version, b.version), cmp.Compare(a.file, b.file))
	})
	return d
}
