// Command scratch keeps a host's scratch space to the three-day rule: a folder jk's builds, tests or
// agents made under /var/tmp goes three days after its last use, unless someone renewed it.
//
// What is looked at: each folder of /var/tmp/jk (where new scratch goes, one <who>-<what> each), and
// the older names of patterns. Nothing else in /var/tmp is touched or named.
//
// A folder stays, whatever its age, when
//   - it is a link, belongs to another user, or has a file system mounted in it: nothing is ever
//     reached through a link;
//   - it is, holds or lies in the home directory's .jk, .m2 or .gradle, or a home directory itself;
//   - the keep list renews it, something in it or a folder around it. The list is this host's
//     (~/.local/state/jk-scratch/<host>/keep.toml, since hosts may share a home): "keep" adds to it, for three days at most, and the
//     host's owner may write a later date by hand. A list that cannot be read stops the sweep;
//   - a running process has something in it open, or the system does not say;
//   - a git checkout in it has uncommitted, stashed or unpushed work, or git cannot say.
//
// Its age is read from the newest use inside it: when a file or folder was last written, and when a
// file was last read (but git's own, which this command reads).
//
// "sweep" deletes, and is refused until the host's owner has read a list and made the file it names
// (approved, beside the keep list). Every deletion is logged there with its size and reason.
//
// "gocache" is another rule: Go's build cache, which has no limit of its own, is held to a size
// (gocache.go). The merge gate runs it.
package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/osfile"
)

// unused is how long after its last use a folder goes, and the longest renewal "keep" writes.
const (
	unusedDays = 3
	unused     = unusedDays * 24 * time.Hour
)

// patterns are the names scratch had before /var/tmp/jk: jk's scripts, homes and daemons, the
// orchestrator's folder, the ticket tracks' (075-ci), and what a killed go build or go test left.
var patterns = []string{"jk/*", "jk-*", "jkd-*", "jkb*", "orch/*", "[0-9][0-9][0-9]-*", "go-build[0-9]*", "go-link-[0-9]*", "Test[A-Z]*"}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "scratch:", err)
		os.Exit(1)
	}
}

const usage = "usage: scratch.sh [list] | keep PATH --why TEXT [--days N] | sweep | gocache [--max GIB]"

func run(args []string, out io.Writer) error {
	h, err := thisHost()
	if err != nil {
		return err
	}
	if len(args) > 1 && args[0] == "-from" {
		h.from, args = args[1], args[2:]
	}
	verb := "list"
	if len(args) > 0 {
		verb, args = args[0], args[1:]
	}
	switch verb {
	case "keep":
		return h.keep(args, out)
	case "gocache":
		return h.goCache(args, out)
	case "list", "sweep":
		if len(args) > 0 {
			return errors.New(usage)
		}
		return h.sweep(verb == "sweep", out)
	}
	return errors.New(usage)
}

// host is the machine as the rule sees it; a test makes its own.
type host struct {
	root  string   // the scratch space
	state string   // where the keep list, the approval and the log are
	homes []string // home directories: this user's, and $HOME when it names another
	from  string   // the caller's working directory, for a relative path
	now   func() time.Time
	// inUse are the paths under root that running processes have open; an error when the system
	// does not say.
	inUse func(root string) ([]string, error)
}

func thisHost() (*host, error) {
	u, err := user.Current() // the account's home: an agent's private HOME is not where the list is
	if err != nil {
		return nil, err
	}
	h := &host{root: "/var/tmp", homes: []string{u.HomeDir}, now: time.Now, inUse: openPaths}
	if runtime.GOOS == "windows" {
		h.root = osfile.LongPath(os.TempDir())
	}
	name, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	h.state = filepath.Join(u.HomeDir, ".local", "state", "jk-scratch", name)
	if e := os.Getenv("HOME"); e != "" && e != u.HomeDir {
		h.homes = append(h.homes, e)
	}
	return h, nil
}

// kept is one renewal.
type kept struct {
	Path  string    `toml:"path"`
	Who   string    `toml:"who"`
	Why   string    `toml:"why"`
	Until time.Time `toml:"until"`
}

func (h *host) keepList() string { return filepath.Join(h.state, "keep.toml") }

func (h *host) readKeeps() ([]kept, error) {
	b, err := os.ReadFile(h.keepList())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f struct {
		Keep []kept `toml:"keep"`
	}
	if err := toml.Unmarshal(b, &f); err != nil {
		return nil, fmt.Errorf("%s: %w (nothing is deleted until it can be read)", h.keepList(), err)
	}
	for _, k := range f.Keep {
		if !filepath.IsAbs(k.Path) || k.Until.IsZero() {
			return nil, fmt.Errorf("%s: an entry needs an absolute path and an until date: %+v (nothing is deleted until it has them)", h.keepList(), k)
		}
	}
	return f.Keep, nil
}

// keep appends one entry: what others wrote, the owner's by hand too, is never rewritten.
func (h *host) keep(args []string, out io.Writer) error {
	var path string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		path, args = args[0], args[1:]
	}
	f := flag.NewFlagSet("keep", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	why := f.String("why", "", "")
	days := f.Int("days", unusedDays, "")
	if err := f.Parse(args); err != nil || path == "" || f.NArg() > 0 {
		return errors.New(usage)
	}
	if strings.TrimSpace(*why) == "" {
		return errors.New("say what it is still for: --why TEXT")
	}
	if *days < 1 || *days > unusedDays {
		return fmt.Errorf("a renewal is for 1 to %d days; for longer, the owner writes the date in %s", unusedDays, h.keepList())
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(h.from, path)
	}
	if _, err := os.Lstat(path); err != nil {
		return err
	}
	if _, err := h.readKeeps(); err != nil {
		return err
	}
	who := cmp.Or(os.Getenv("KA_ACTOR"), os.Getenv("USER"), os.Getenv("USERNAME"))
	until := h.now().Add(time.Duration(*days) * 24 * time.Hour).UTC().Truncate(time.Second)
	entry, err := toml.Marshal(struct {
		Keep []kept `toml:"keep"`
	}{[]kept{{Path: filepath.Clean(path), Who: who, Why: *why, Until: until}}})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(h.state, 0o700); err != nil {
		return err
	}
	if err := appendTo(h.keepList(), "\n"+string(entry)); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s is kept until %s\n", path, until.Format(time.RFC3339))
	return nil
}

func appendTo(path, text string) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(text)
	return errors.Join(werr, f.Close())
}

// folder is one candidate and what the rule says of it.
type folder struct {
	path string
	size int64
	used time.Time
	stay string // why it stays; "" when it goes
}

func (h *host) sweep(del bool, out io.Writer) error {
	approved := filepath.Join(h.state, "approved")
	if _, err := os.Stat(approved); del && err != nil {
		return fmt.Errorf("nothing is deleted on this host yet: its owner reads what `scratch.sh list` says, then makes the file %s", approved)
	}
	keeps, err := h.readKeeps()
	if err != nil {
		return err
	}
	paths, err := h.candidates()
	if err != nil {
		return err
	}
	var gone, stays, failed int
	var freed int64
	for _, p := range paths {
		// Judged at its turn, not in a pass before: a process may have started in it since.
		f := h.judge(p, keeps)
		if f.stay != "" {
			stays++
			fmt.Fprintf(out, "stays   %8s  %s: %s\n", size(f.size), f.path, f.stay)
			continue
		}
		reason := "last used " + ago(h.now().Sub(f.used)) + " ago, and not renewed"
		if !del {
			gone++
			freed += f.size
			fmt.Fprintf(out, "goes    %8s  %s: %s\n", size(f.size), f.path, reason)
			continue
		}
		if err := remove(p); refusedAsOpen(err) {
			// What openPaths missed: a program whose current folder it is.
			stays++
			fmt.Fprintf(out, "stays   %8s  %s: in use by a program Windows does not name\n", size(f.size), f.path)
			continue
		} else if err != nil {
			failed++
			fmt.Fprintf(out, "failed  %8s  %s: %v\n", size(f.size), f.path, err)
			continue
		}
		gone++
		freed += f.size
		fmt.Fprintf(out, "deleted %8s  %s: %s\n", size(f.size), f.path, reason)
		if err := appendTo(filepath.Join(h.state, "sweep.log"), fmt.Sprintf("%s deleted %d bytes %s: %s\n", h.now().UTC().Format(time.RFC3339), f.size, f.path, reason)); err != nil {
			return fmt.Errorf("stopped after %s: its deletion could not be logged: %w", f.path, err)
		}
	}
	if del {
		fmt.Fprintf(out, "%d deleted (%s), %d stay\n", gone, size(freed), stays)
	} else {
		fmt.Fprintf(out, "%d would go (%s), %d stay; nothing was deleted\n", gone, size(freed), stays)
	}
	if failed > 0 {
		return fmt.Errorf("%d could not be deleted", failed)
	}
	return nil
}

// candidates are the folders of the scratch space the rule is for, in order.
func (h *host) candidates() ([]string, error) {
	var out []string
	for _, p := range patterns {
		m, err := filepath.Glob(filepath.Join(h.root, filepath.FromSlash(p)))
		if err != nil {
			return nil, err
		}
		for _, f := range m {
			if parent := filepath.Dir(f); parent != h.root && isLink(parent) {
				continue // jk or orch is itself a link: what is behind it is not scratch space
			}
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func isLink(p string) bool {
	fi, err := os.Lstat(p)
	return err != nil || !(fi.IsDir() || fi.Mode().IsRegular())
}

func (h *host) judge(p string, keeps []kept) folder {
	f := folder{path: p}
	fi, err := os.Lstat(p)
	if err != nil {
		f.stay = err.Error()
		return f
	}
	if isLink(p) {
		f.stay = "a link or no plain folder: not followed"
		return f
	}
	if !ours(fi) {
		f.stay = "it belongs to another user"
		return f
	}
	for _, home := range h.homes {
		for _, guarded := range []string{"", ".jk", ".m2", ".gradle", "src"} {
			if d := filepath.Join(home, guarded); touches(p, d) {
				f.stay = "it is, holds or lies in " + d
				return f
			}
		}
	}
	var checkouts []string
	f.size, f.used, checkouts, err = look(p)
	if err != nil {
		f.stay = "not read whole: " + err.Error()
		return f
	}
	for _, k := range keeps {
		if h.now().Before(k.Until) && touches(p, k.Path) {
			f.stay = fmt.Sprintf("renewed until %s by %s: %s", k.Until.Local().Format("2006-01-02 15:04"), k.Who, k.Why)
			return f
		}
	}
	if age := h.now().Sub(f.used); age < unused {
		f.stay = "used " + ago(age) + " ago"
		return f
	}
	if m, err := mountIn(p); err != nil || m != "" {
		f.stay = "a file system is mounted in it: " + m
		if err != nil {
			f.stay = "whether a file system is mounted in it is not known: " + err.Error()
		}
		return f
	}
	open, err := h.inUse(p)
	if err != nil {
		f.stay = "whether a process has it open is not known: " + err.Error()
		return f
	}
	if len(open) > 0 {
		f.stay = "in use by " + open[0]
		return f
	}
	for _, c := range checkouts {
		if why := unsaved(c); why != "" {
			f.stay = c + " " + why
			return f
		}
	}
	return f
}

// touches reports whether one of two paths is or holds the other, as written or by their real paths.
func touches(a, b string) bool {
	for _, x := range [][2]string{{a, b}, {osfile.RealPath(a), osfile.RealPath(b)}} {
		if x[0] == "" || x[1] == "" {
			continue
		}
		if holds(x[0], x[1]) || holds(x[1], x[0]) {
			return true
		}
	}
	return false
}

// holds is osfile.Holds with the case folded where a file system may: what it protects is kept from a
// deletion, so a doubt counts as held.
func holds(dir, p string) bool {
	if runtime.GOOS != "linux" {
		dir, p = strings.ToLower(dir), strings.ToLower(p)
	}
	return osfile.Holds(dir, p)
}

// look walks p without following a link: the disk space it takes, its newest use, and the git
// checkouts and repositories in it.
func look(p string) (bytes int64, used time.Time, checkouts []string, err error) {
	err = filepath.WalkDir(p, func(at string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			used = time.Now() // it went under us: someone is at work here
			return nil
		}
		if err != nil {
			return err
		}
		bytes += osfile.DiskBytes(fi)
		inGit := d.Name() == ".git" || strings.Contains(at, string(filepath.Separator)+".git"+string(filepath.Separator))
		if t := lastUse(fi, !d.IsDir() && !inGit); t.After(used) {
			used = t
		}
		if d.Name() == ".git" {
			checkouts = append(checkouts, filepath.Dir(at))
		} else if d.IsDir() && isBare(at) {
			checkouts = append(checkouts, at)
		}
		return nil
	})
	return bytes, used, checkouts, err
}

// isBare reports whether dir is a git repository with no checkout.
func isBare(dir string) bool {
	if filepath.Base(dir) == ".git" {
		return false
	}
	for _, n := range []string{"HEAD", "objects", "refs"} {
		if _, err := os.Lstat(filepath.Join(dir, n)); err != nil {
			return false
		}
	}
	return true
}

// remove deletes p and nothing a link in it names. It is renamed first, which Windows refuses while
// a process has a file in it open, so a folder in use is never half deleted.
func remove(p string) error {
	aside := p + ".swept-" + strconv.Itoa(os.Getpid())
	if err := os.Rename(p, aside); err != nil {
		return err
	}
	err := os.RemoveAll(aside)
	if errors.Is(err, fs.ErrPermission) {
		// A module cache's folders are read-only, and their entries cannot be removed until they are not.
		_ = filepath.WalkDir(aside, func(at string, d fs.DirEntry, err error) error {
			if d != nil && d.IsDir() {
				return os.Chmod(at, 0o700)
			}
			return nil
		})
		err = os.RemoveAll(aside)
	}
	return err
}

func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%d MiB", n>>20)
	}
	return fmt.Sprintf("%d KiB", (n+1023)>>10)
}

func ago(d time.Duration) string {
	if d < 48*time.Hour {
		return fmt.Sprintf("%d hours", max(0, int(d.Hours())))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}
