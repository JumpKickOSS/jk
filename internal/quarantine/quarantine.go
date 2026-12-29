// Package quarantine holds the test containers a workspace keeps in quarantine, checked in as
// .jk/test/quarantine.toml under its root. A failure in a quarantined container does not fail the
// run; the container still runs and its failures are still reported. jkd adds a container that
// failed and then passed on a re-run with nothing changed as often as the root's [test]
// quarantine says (Policy); deleting its entry, or `jk flaky release`, releases it.
//
// Each entry is a [[test]] table: container (the outermost test container, as the pack names it),
// member (the member's id; absent holds it in every member), reason, since (a date) and an
// optional issue (its id) and issue-url. The earlier engine's file named the same things
// [[class]], name and module; this one is spelled for any language.
package quarantine

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pelletier/go-toml/v2"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/secrets"
)

// File is the quarantine's path under the workspace root, as messages name it.
const File = ".jk/test/quarantine.toml"

const header = `# Test containers in quarantine: a failure in one does not fail the run, and each still runs.
# jk adds a container that fails and then passes on a re-run with nothing changed as often as
# [test] quarantine in jk.toml says. Delete an entry, or run jk flaky release, to release it.
`

// Entry is one quarantined test container. Member is empty when the entry holds it in every
// member.
type Entry struct {
	Container string `toml:"container" json:"container"`
	Member    string `toml:"member,omitempty" json:"member,omitempty"`
	Reason    string `toml:"reason,omitempty" json:"reason,omitempty"`
	Since     string `toml:"since,omitempty" json:"since,omitempty"`
	Issue     string `toml:"issue,omitempty" json:"issue,omitempty"`
	IssueURL  string `toml:"issue-url,omitempty" json:"issueUrl,omitempty"`
}

// Holds reports whether the entry holds container of member.
func (e Entry) Holds(member, container string) bool {
	return e.Container == container && (e.Member == "" || e.Member == member)
}

// Quarantine is a workspace's quarantine file, its entries sorted by member then container.
type Quarantine struct {
	Entries []Entry
}

// Path is the quarantine file of the workspace at root.
func Path(root string) string { return filepath.Join(root, ".jk", "test", "quarantine.toml") }

// Read reads root's quarantine; an empty one when there is no file. A malformed file is an error
// naming File.
func Read(root string) (Quarantine, error) {
	b, err := readFile(root)
	if err != nil {
		return Quarantine{}, err
	}
	return Parse(b)
}

// Parse reads a quarantine file's text.
func Parse(b []byte) (Quarantine, error) {
	var doc struct {
		Test []map[string]any `toml:"test"`
	}
	if err := toml.Unmarshal(b, &doc); err != nil {
		return Quarantine{}, fmt.Errorf("%s: %v", File, err)
	}
	var q Quarantine
	for i, t := range doc.Test {
		e := Entry{
			Container: text(t["container"]), Member: text(t["member"]), Reason: text(t["reason"]),
			Since: text(t["since"]), Issue: text(t["issue"]), IssueURL: text(t["issue-url"]),
		}
		if e.Container == "" {
			return Quarantine{}, fmt.Errorf("%s: [[test]] %d has no container", File, i+1)
		}
		for k := range t {
			if !slices.Contains([]string{"container", "member", "reason", "since", "issue", "issue-url"}, k) {
				return Quarantine{}, fmt.Errorf("%s: [[test]] %s: unknown key %q (container, member, reason, since, issue, issue-url)", File, e.Container, k)
			}
		}
		q.Entries = append(q.Entries, e)
	}
	return q, nil
}

func text(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(x)
	case toml.LocalDate:
		return x.String()
	case time.Time:
		return x.Format(time.DateOnly)
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

var date = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`) })

// Render is the file's text: the header, then one [[test]] table per entry.
func (q Quarantine) Render() string {
	var b strings.Builder
	b.WriteString(header)
	for _, e := range q.Entries {
		b.WriteString("\n[[test]]\n")
		kv := func(k, v string) {
			if v != "" {
				fmt.Fprintf(&b, "%s = %s\n", k, quote(v))
			}
		}
		kv("container", e.Container)
		kv("member", e.Member)
		kv("reason", e.Reason)
		if date().MatchString(e.Since) {
			fmt.Fprintf(&b, "since = %s\n", e.Since)
		} else {
			kv("since", e.Since)
		}
		kv("issue", e.Issue)
		kv("issue-url", e.IssueURL)
	}
	return b.String()
}

func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// errMoved is write's answer when the file is not the one the edit read.
var errMoved = errors.New(File + " changed while jk edited it")

// write replaces root's quarantine file with q while it still holds was (nil for no file), else
// errMoved; no entries deletes it. It is staged under a name nobody can have guessed: a checkout may
// hold a link at any other, and a write would follow it.
func (q Quarantine) write(root string, was []byte) error {
	p := Path(root)
	same := func() error {
		now, err := readFile(root)
		if err != nil {
			return err
		}
		if (now == nil) != (was == nil) || !bytes.Equal(now, was) {
			return errMoved
		}
		return nil
	}
	if len(q.Entries) == 0 {
		if err := same(); err != nil {
			return err
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return cas.WriteFileAtomicIf(p, []byte(q.Render()), 0o644, same)
}

// readFile is the bytes of root's quarantine file, nil when there is none.
func readFile(root string) ([]byte, error) {
	b, err := cas.ReadFile(Path(root))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err == nil && b == nil {
		b = []byte{}
	}
	return b, err
}

// Holds reports whether any entry holds container of member.
func (q Quarantine) Holds(member, container string) bool {
	_, ok := q.Find(member, container)
	return ok
}

// Find is the entry holding container of member.
func (q Quarantine) Find(member, container string) (Entry, bool) {
	for _, e := range q.Entries {
		if e.Holds(member, container) {
			return e, true
		}
	}
	return Entry{}, false
}

// With is q with e added (or replacing the entry of the same container and member), sorted.
func (q Quarantine) With(e Entry) Quarantine {
	out := slices.DeleteFunc(slices.Clone(q.Entries), func(x Entry) bool { return x.Container == e.Container && x.Member == e.Member })
	out = append(out, e)
	slices.SortFunc(out, func(a, b Entry) int {
		if c := strings.Compare(a.Member, b.Member); c != 0 {
			return c
		}
		return strings.Compare(a.Container, b.Container)
	})
	return Quarantine{Entries: out}
}

// Names reports whether name names container: the whole name, or its last part after a '.', '/',
// ':' or '\' (a short name).
func Names(name, container string) bool {
	if name == container {
		return true
	}
	if !strings.HasSuffix(container, name) {
		return false
	}
	c := container[len(container)-len(name)-1]
	return c == '.' || c == '/' || c == ':' || c == '\\'
}

// Shown is how results name the container an entry names: with the secrets in it masked. Nil: as it is.
type Shown func(container string) string

func (s Shown) of(container string) string {
	if s == nil {
		return container
	}
	return s(container)
}

// named is the entries name names, as the file or as results name them; a short name naming two
// containers is an error naming both.
func (q Quarantine) named(name string, shown Shown) ([]Entry, error) {
	var out []Entry
	var containers []string
	for _, e := range q.Entries {
		if Names(name, e.Container) || Names(name, shown.of(e.Container)) {
			out = append(out, e)
			if !slices.Contains(containers, e.Container) {
				containers = append(containers, e.Container)
			}
		}
	}
	if len(containers) > 1 {
		return nil, fmt.Errorf("%s names several quarantined tests: %s", name, strings.Join(containers, ", "))
	}
	return out, nil
}

// IsURL reports whether s is a URL: a scheme, "://", and no space.
func IsURL(s string) bool { return urlRE().MatchString(strings.TrimSpace(s)) }

var urlRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://\S+$`) })

// IssueOf reads the issue given as an id, a URL, or an id then a URL. The URL goes into a file people
// commit, so without a login.
func IssueOf(given []string) (id, url string, err error) {
	switch len(given) {
	case 1:
		v := strings.TrimSpace(given[0])
		if v == "" {
			return "", "", errors.New("an issue needs an id or a URL")
		}
		if IsURL(v) {
			return "", secrets.WithoutLogins(v), nil
		}
		return v, "", nil
	case 2:
		if !IsURL(given[1]) {
			return "", "", fmt.Errorf("not a URL: %s; give the id, then the URL", secrets.URLForMessage(given[1]))
		}
		return strings.TrimSpace(given[0]), secrets.WithoutLogins(strings.TrimSpace(given[1])), nil
	}
	return "", "", errors.New("give the issue's id, its URL, or the id then the URL")
}

// edits serialises this process's read-modify-write of quarantine files.
var edits sync.Mutex

// Edit reads root's quarantine, applies edit and writes the result when it changed. A file another
// process wrote meanwhile (a jkd of another home, a person's editor) is read and edited again, so
// edit may run more than once.
func Edit(root string, edit func(Quarantine) (Quarantine, error)) (Quarantine, error) {
	edits.Lock()
	defer edits.Unlock()
	for tries := 0; ; tries++ {
		was, err := readFile(root)
		if err != nil {
			return Quarantine{}, err
		}
		before, err := Parse(was)
		if err != nil {
			return Quarantine{}, err
		}
		after, err := edit(before)
		if err != nil {
			return before, err
		}
		if after.Render() == before.Render() {
			return after, nil
		}
		if err := after.write(root, was); err == nil {
			return after, nil
		} else if !errors.Is(err, errMoved) || tries == 9 {
			return before, err
		}
	}
}

// Track puts the container name names under issue (id, url: one may be empty) in every member's
// entry, and answers the entries as written; none when no entry holds such a container.
func Track(root, name, id, url string, shown Shown) ([]Entry, error) {
	var changed []Entry
	_, err := Edit(root, func(q Quarantine) (Quarantine, error) {
		changed = nil
		named, err := q.named(name, shown)
		if err != nil {
			return q, err
		}
		out := q
		for _, e := range named {
			e.Issue, e.IssueURL = id, url
			out = out.With(e)
			changed = append(changed, e)
		}
		return out, nil
	})
	return changed, err
}

// Release deletes the entries of the container name names and answers them; none when no entry
// holds such a container.
func Release(root, name string, shown Shown) ([]Entry, error) {
	var released []Entry
	_, err := Edit(root, func(q Quarantine) (Quarantine, error) {
		named, err := q.named(name, shown)
		if err != nil {
			return q, err
		}
		released = named
		return Quarantine{Entries: slices.DeleteFunc(slices.Clone(q.Entries), func(e Entry) bool { return slices.Contains(named, e) })}, nil
	})
	return released, err
}

// Add quarantines container of member with reason, dated today, unless an entry holds it already;
// it answers whether it added one.
func Add(root, member, container, reason string, today time.Time) (bool, error) {
	added := false
	_, err := Edit(root, func(q Quarantine) (Quarantine, error) {
		if added = !q.Holds(member, container); !added {
			return q, nil
		}
		return q.With(Entry{Container: container, Member: member, Reason: reason, Since: today.Format(time.DateOnly)}), nil
	})
	return added, err
}

// Policy is when jkd quarantines a container on its own: one that passed on a re-run Flakes
// times in its last Runs runs. Flakes of 0 is never.
type Policy struct {
	Flakes, Runs int
}

// DefaultPolicy is two re-run passes in a container's last twenty runs.
var DefaultPolicy = Policy{Flakes: 2, Runs: 20}

// Off reports whether jkd quarantines nothing on its own.
func (p Policy) Off() bool { return p.Flakes <= 0 }

// PolicyOf reads the root's [test] quarantine value: false (off), true or absent (the default),
// or a table { flakes = 2, runs = 20 }. A value out of range is the default; another type an
// error.
func PolicyOf(v any) (Policy, error) {
	switch x := v.(type) {
	case nil:
		return DefaultPolicy, nil
	case bool:
		if !x {
			return Policy{Runs: DefaultPolicy.Runs}, nil
		}
		return DefaultPolicy, nil
	case map[string]any:
		p := DefaultPolicy
		for k, val := range x {
			n, ok := val.(int64)
			if !ok {
				return DefaultPolicy, fmt.Errorf("[test] quarantine.%s: want an integer", k)
			}
			switch k {
			case "flakes":
				p.Flakes = int(n)
			case "runs":
				p.Runs = int(n)
			default:
				return DefaultPolicy, fmt.Errorf("[test] quarantine: unknown key %q (flakes, runs)", k)
			}
		}
		if p.Flakes < 1 || p.Runs < p.Flakes {
			return DefaultPolicy, nil
		}
		return p, nil
	}
	return DefaultPolicy, fmt.Errorf("[test] quarantine: want false, true or { flakes, runs }")
}
