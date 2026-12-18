package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The release index, <base>/latest/INDEX and its signature INDEX.sig (docs/design/release.md,
// "Updates without asking"): beside LATEST, what is new about the releases as a whole. LF lines:
//
//	issued <unix-seconds>
//	previous <sha256 of the served index this one was made from>
//	form <n> <newest version reading form n> live
//	form <n> <newest version reading form n> defunct <YYYY-MM-DD>
//	release <version> <form> <reads-since>
//	withdrawn <version> <successor>
//
// issued first, previous next (absent in the first index a site serves), then the forms by number,
// then the releases and the withdrawals, each by version. A release line names a release published
// with the updater, the form it writes and the oldest form it reads as it is (ReadsSince): only
// such a release is ever a successor a client moves to, and a CI selects its release by them. The
// previous line chains the indexes: one made from an index the site no longer serves (two changes
// signed at once) is refused at upload, so neither drops the other's withdrawal. A line of a kind
// this jk does not know (one a newer jk-dist writes) is skipped wherever it stands, so an older
// client still learns the withdrawals; a known kind that is malformed refuses the file. It is signed and
// replay-protected as LATEST is; the client keeps the newest copy it verified in
// <home>/versions/INDEX.

// IndexFile and IndexSigFile are the index's paths under the site.
const (
	IndexFile    = "latest/INDEX"
	IndexSigFile = "latest/INDEX.sig"
)

// keptIndex is the newest verified index, in <home>/versions, kept in one file with the signature
// it was served with ("sig <n>\n", the n bytes of INDEX.sig, then INDEX's bytes) and written whole
// by a rename: a reader never meets one index beside another's signature. It is verified again at
// every read.
const keptIndex = "INDEX"

// keptBytes is the kept file of index b signed by sig.
func keptBytes(b, sig []byte) []byte {
	k := append([]byte("sig "+strconv.Itoa(len(sig))+"\n"), sig...)
	return append(k, b...)
}

// splitKept is the index and signature of a kept file (ok false: not of that shape).
func splitKept(k []byte) (b, sig []byte, ok bool) {
	head, rest, found := bytes.Cut(k, []byte("\n"))
	num, isSig := bytes.CutPrefix(head, []byte("sig "))
	n, err := strconv.Atoi(string(num))
	if !found || !isSig || err != nil || n < 0 || n > len(rest) {
		return nil, nil, false
	}
	return rest[n:], rest[:n], true
}

// FormLine is one form of the index.
type FormLine struct {
	Form int
	// Newest is the newest release that reads the form.
	Newest string
	// Defunct is the day the form stopped being served (zero: live).
	Defunct time.Time
}

// Withdrawal is a withdrawn release and the one its users move to.
type Withdrawal struct {
	Version, Successor string
}

// Index is the parsed release index.
type Index struct {
	Issued time.Time
	// Previous is the sha256 (hex) of the index this one was made from ("" the first).
	Previous  string
	Forms     []FormLine
	Releases  []Release
	Withdrawn []Withdrawal
	// Other are the lines of kinds this jk does not know, as they were, written last.
	Other []string
}

// Release is a release the index names: the form it writes, and the oldest it reads as it is.
type Release struct {
	Version    string
	Form       int
	ReadsSince int
}

// knownIndexKind says kind is a line this jk reads; one of these that is malformed refuses the
// index, while a line of another kind is skipped.
func knownIndexKind(kind string) bool {
	switch kind {
	case "issued", "previous", "form", "release", "withdrawn":
		return true
	}
	return false
}

var kindRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[a-z][a-z0-9-]*$`) })

// IndexDigest is the sha256 (hex) of an index's bytes: what the next index's previous line names.
func IndexDigest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ParseIndex reads an index, strictly: a line of another shape, out of order or twice refuses it.
func ParseIndex(b []byte) (*Index, error) {
	if len(b) == 0 || b[len(b)-1] != '\n' {
		return nil, errors.New("INDEX: must end in a newline")
	}
	lines := strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	s, ok := strings.CutPrefix(lines[0], "issued ")
	n, err := strconv.ParseInt(s, 10, 64)
	if !ok || err != nil || n < 0 {
		return nil, fmt.Errorf("INDEX: bad issued line %q", lines[0])
	}
	ix := &Index{Issued: time.Unix(n, 0)}
	rest := lines[1:]
	if len(rest) > 0 {
		if d, ok := strings.CutPrefix(rest[0], "previous "); ok {
			if len(d) != 64 || strings.Trim(d, "0123456789abcdef") != "" {
				return nil, fmt.Errorf("INDEX: bad previous line %q", rest[0])
			}
			ix.Previous, rest = d, rest[1:]
		}
	}
	for _, l := range rest {
		f := strings.Split(l, " ")
		switch {
		case f[0] == "form" && (len(f) == 4 && f[3] == "live" || len(f) == 5 && f[3] == "defunct"):
			num, err := strconv.Atoi(f[1])
			if err != nil || num < 0 || strconv.Itoa(num) != f[1] || !versionRE().MatchString(f[2]) {
				return nil, fmt.Errorf("INDEX: bad form line %q", l)
			}
			fl := FormLine{Form: num, Newest: f[2]}
			if len(f) == 5 {
				d, err := time.Parse(time.DateOnly, f[4])
				if err != nil {
					return nil, fmt.Errorf("INDEX: bad date in %q", l)
				}
				fl.Defunct = d
			}
			if len(ix.Withdrawn) > 0 || len(ix.Releases) > 0 {
				return nil, fmt.Errorf("INDEX: form line %q after a release or a withdrawal", l)
			}
			if k := len(ix.Forms); k > 0 && ix.Forms[k-1].Form >= num {
				return nil, fmt.Errorf("INDEX: form %d out of order or twice", num)
			}
			ix.Forms = append(ix.Forms, fl)
		case f[0] == "release" && len(f) == 4:
			num, err := strconv.Atoi(f[2])
			since, serr := strconv.Atoi(f[3])
			if err != nil || serr != nil || num < 0 || since < 0 || since > num || strconv.Itoa(num) != f[2] || strconv.Itoa(since) != f[3] || !versionRE().MatchString(f[1]) {
				return nil, fmt.Errorf("INDEX: bad release line %q", l)
			}
			if len(ix.Withdrawn) > 0 {
				return nil, fmt.Errorf("INDEX: release line %q after a withdrawal", l)
			}
			if k := len(ix.Releases); k > 0 && CompareVersions(ix.Releases[k-1].Version, f[1]) >= 0 {
				return nil, fmt.Errorf("INDEX: release %s out of order or twice", f[1])
			}
			ix.Releases = append(ix.Releases, Release{Version: f[1], Form: num, ReadsSince: since})
		case f[0] == "withdrawn" && len(f) == 3:
			if !versionRE().MatchString(f[1]) || !versionRE().MatchString(f[2]) || f[1] == f[2] {
				return nil, fmt.Errorf("INDEX: bad withdrawn line %q", l)
			}
			if k := len(ix.Withdrawn); k > 0 && CompareVersions(ix.Withdrawn[k-1].Version, f[1]) >= 0 {
				return nil, fmt.Errorf("INDEX: withdrawn %s out of order or twice", f[1])
			}
			ix.Withdrawn = append(ix.Withdrawn, Withdrawal{Version: f[1], Successor: f[2]})
		case !knownIndexKind(f[0]) && kindRE().MatchString(f[0]):
			// A kind a newer jk-dist writes: skipped, so this jk still learns the withdrawals of an
			// index that also says something it does not know (the signature covers the whole file).
			// Kept, so an index made from this one carries it on.
			ix.Other = append(ix.Other, l)
		default:
			return nil, fmt.Errorf("INDEX: bad line %q", l)
		}
	}
	return ix, nil
}

// Bytes is the index as it is signed and served, sorted as ParseIndex wants it.
func (ix *Index) Bytes() []byte {
	forms := slices.Clone(ix.Forms)
	slices.SortFunc(forms, func(a, b FormLine) int { return a.Form - b.Form })
	rs := slices.Clone(ix.Releases)
	slices.SortFunc(rs, func(a, b Release) int { return CompareVersions(a.Version, b.Version) })
	wd := slices.Clone(ix.Withdrawn)
	slices.SortFunc(wd, func(a, b Withdrawal) int { return CompareVersions(a.Version, b.Version) })
	var b strings.Builder
	fmt.Fprintf(&b, "issued %d\n", ix.Issued.Unix())
	if ix.Previous != "" {
		fmt.Fprintf(&b, "previous %s\n", ix.Previous)
	}
	for _, f := range forms {
		if f.Defunct.IsZero() {
			fmt.Fprintf(&b, "form %d %s live\n", f.Form, f.Newest)
		} else {
			fmt.Fprintf(&b, "form %d %s defunct %s\n", f.Form, f.Newest, f.Defunct.UTC().Format(time.DateOnly))
		}
	}
	for _, r := range rs {
		fmt.Fprintf(&b, "release %s %d %d\n", r.Version, r.Form, r.ReadsSince)
	}
	for _, w := range wd {
		fmt.Fprintf(&b, "withdrawn %s %s\n", w.Version, w.Successor)
	}
	for _, l := range ix.Other {
		b.WriteString(l + "\n")
	}
	return []byte(b.String())
}

// Successor is the release a user of v moves to when v is withdrawn (followed while that one is
// withdrawn too), and whether v is withdrawn at all. A nil index withdraws nothing.
func (ix *Index) Successor(v string) (string, bool) {
	if ix == nil {
		return "", false
	}
	cur, withdrawn := v, false
	for range len(ix.Withdrawn) + 1 {
		i := slices.IndexFunc(ix.Withdrawn, func(w Withdrawal) bool { return w.Version == cur })
		if i < 0 {
			return cur, withdrawn
		}
		cur, withdrawn = ix.Withdrawn[i].Successor, true
	}
	return "", true // a cycle: every release on it is withdrawn, none is a successor
}

// FormOf is form n's line, if the index has one.
func (ix *Index) FormOf(n int) (FormLine, bool) {
	if ix == nil {
		return FormLine{}, false
	}
	i := slices.IndexFunc(ix.Forms, func(f FormLine) bool { return f.Form == n })
	if i < 0 {
		return FormLine{}, false
	}
	return ix.Forms[i], true
}

// ReleaseForm is the form release v reads, when the index names v: by its release line, else as
// the newest release of a form. ok false: v is not a release the index knows, so not one published
// with the updater.
func (ix *Index) ReleaseForm(v string) (form int, ok bool) {
	if ix == nil {
		return 0, false
	}
	if i := slices.IndexFunc(ix.Releases, func(r Release) bool { return r.Version == v }); i >= 0 {
		return ix.Releases[i].Form, true
	}
	if i := slices.IndexFunc(ix.Forms, func(f FormLine) bool { return f.Newest == v }); i >= 0 {
		return ix.Forms[i].Form, true
	}
	return 0, false
}

// Defunct reports whether the index names form n defunct.
func (ix *Index) Defunct(n int) bool {
	f, ok := ix.FormOf(n)
	return ok && !f.Defunct.IsZero()
}

// KeptIndex is the newest index home verified, verified again against the home's keys
// (HomeRelease) at every read: nil when none, when the kept copy or its signature does not verify
// (a home's files are not trusted by being there), or when it does not parse; the next check
// fetches it again.
func KeptIndex(home string) *Index {
	ix, _ := keptIndexAt(home)
	return ix
}

// WithdrawalsChecked is when this home last fetched and verified the release index (the kept
// copy is written at every one), zero when it keeps none that verifies: the time up to which the
// withdrawals it knows are the site's.
func WithdrawalsChecked(home string) time.Time {
	_, at := keptIndexAt(home)
	return at
}

// keptIndexAt is KeptIndex and when the copy was written.
func keptIndexAt(home string) (*Index, time.Time) {
	if home == "" {
		return nil, time.Time{}
	}
	p := filepath.Join(versionsDir(home), keptIndex)
	fi, err := os.Stat(p)
	if err != nil {
		return nil, time.Time{}
	}
	k, err := os.ReadFile(p)
	if err != nil {
		return nil, time.Time{}
	}
	b, sig, ok := splitKept(k)
	if !ok {
		return nil, time.Time{}
	}
	_, keys, err := HomeRelease(home)
	if err != nil || keys.Verify(b, sig) != nil {
		return nil, time.Time{}
	}
	ix, err := ParseIndex(b)
	if err != nil {
		return nil, time.Time{}
	}
	return ix, fi.ModTime()
}

// FetchIndex reads the site's index, verifies its signature, and returns the newest the home
// knows: the served one when it is issued at or after the kept copy (it is kept in its place), else
// the kept copy with an error saying why the served one was not taken. An index the site does not
// serve (404) is no error: the kept copy (perhaps nil) stands.
func FetchIndex(ctx context.Context, c Config) (*Index, error) {
	ix, keep, err := fetchIndex(ctx, c)
	keep()
	return ix, err
}

// fetchIndex is FetchIndex with the keeping of the served index left to the caller (keep), so that
// what the index makes it record is written first: a reader that sees the index kept sees that too.
func fetchIndex(ctx context.Context, c Config) (ix *Index, keep func(), err error) {
	keep = func() {}
	ix, b, sig, err := servedIndex(ctx, c)
	if b != nil {
		keep = func() {
			// Never over a copy issued later, which another process may have kept since this one
			// read it: read again just before the write. What remains is the window between this
			// read and the rename (the temporary file's write and sync), in which another may keep
			// a newer copy that this one then replaces. Harmless: both copies verified, an index
			// replaces an older one only when issued after it, so the next check (at most
			// FormCheckEvery later) keeps the site's newest again, and the older copy said nothing
			// a site did not sign.
			if k := KeptIndex(c.Home.dir); k != nil && ix.Issued.Before(k.Issued) {
				return
			}
			_ = writeFile(c.Home, "versions/"+keptIndex, keptBytes(b, sig))
		}
	}
	return ix, keep, err
}

// floorFor reports whether a jk of version v holds a served index to naming its own release: every
// release but a development build (a "-dev" version, or none) is published with the updater, so
// an index that does not list it was signed before it: a stale or replayed one.
func floorFor(v string) bool {
	return ValidVersion(v) && !strings.HasSuffix(v, "-dev")
}

// servedIndex is FetchIndex's reading and verifying: the index, and the bytes and signature to
// keep when it is newer than the kept copy (nil when there is nothing to keep). A served index is
// refused (the kept copy stands) when it does not verify, was issued before the kept copy, or does
// not name the running jk's own release (c.Running, floorFor): an index older than this jk cannot
// list it, so a fresh home has its floor at the release it runs.
func servedIndex(ctx context.Context, c Config) (*Index, []byte, []byte, error) {
	c.fill()
	kept := KeptIndex(c.Home.dir)
	b, status, err := c.getStatus(ctx, IndexFile, 1<<20)
	if status == http.StatusNotFound {
		return kept, nil, nil, nil
	}
	if err != nil {
		return kept, nil, nil, err
	}
	sig, err := c.get(ctx, IndexSigFile, 4096)
	if err != nil {
		return kept, nil, nil, err
	}
	if err := c.Keys.Verify(b, sig); err != nil {
		return kept, nil, nil, fmt.Errorf("INDEX: %w", err)
	}
	ix, err := ParseIndex(b)
	if err != nil {
		return kept, nil, nil, err
	}
	if kept != nil && ix.Issued.Before(kept.Issued) {
		return kept, nil, nil, fmt.Errorf("INDEX was issued %s, before the one this jk already saw (%s): a stale or replayed release index; keeping the one it has",
			ix.Issued.UTC().Format(time.RFC3339), kept.Issued.UTC().Format(time.RFC3339))
	}
	if floorFor(c.Running) && !slices.ContainsFunc(ix.Releases, func(r Release) bool { return r.Version == c.Running }) {
		return kept, nil, nil, fmt.Errorf("INDEX (issued %s) names no release %s, the jk running: an index older than this release, stale or replayed; keeping the one it has",
			ix.Issued.UTC().Format(time.RFC3339), c.Running)
	}
	// Kept again when issued the same second too: the kept copy's write time is when the home last
	// verified the site's withdrawals (WithdrawalsChecked).
	if !c.Home.IsZero() {
		return ix, b, sig, nil
	}
	return ix, nil, nil, nil
}
