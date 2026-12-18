package dist

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"jumpkick.build/jk/internal/release"
)

// IndexChange is what one signing of the release index changes (docs/design/release.md, "The
// release index"): a release published, a release withdrawn, a form tombstoned. Each is a
// deliberate step: nothing here derives a withdrawal or a tombstone from anything else.
type IndexChange struct {
	// Version, when set, is a release just published: the line of Form names it.
	Version string
	// Form is the form Version writes (release.Form as built into this jk-dist), and ReadsSince
	// the oldest it reads as it is (release.ReadsSince).
	Form, ReadsSince int
	// Withdraw are releases withdrawn, each with the one its users move to.
	Withdraw []release.Withdrawal
	// Defunct are forms tombstoned, each with its day.
	Defunct map[int]time.Time
}

// ReadIndex reads and verifies the index a site serves (get), against keys, and the digest of its
// bytes (what the next index names as its previous).
func ReadIndex(ctx context.Context, get Fetcher, keys release.Keys) (*release.Index, string, error) {
	b, err := get(ctx, release.IndexFile)
	if err != nil {
		return nil, "", err
	}
	sig, err := get(ctx, release.IndexSigFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", fmt.Errorf("%s: %w: no %s", release.IndexFile, errUnverified, release.IndexSigFile)
	}
	if err != nil {
		return nil, "", err
	}
	if err := keys.Verify(b, sig); err != nil {
		return nil, "", fmt.Errorf("%s: %w: %w", release.IndexFile, errUnverified, err)
	}
	ix, err := release.ParseIndex(b)
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", errUnverified, err)
	}
	return ix, release.IndexDigest(b), nil
}

// errUnverified marks a served index that does not verify against its signature, or does not parse.
var errUnverified = errors.New("does not verify")

// UpdateIndex is prev (nil: a first, empty index) with ch applied, issued at now. A form's line
// never moves to an older release, a defunct form takes no release, a release published gets its
// release line, a withdrawal's successor is a release the index names (published with the
// updater), of the withdrawn release's form when the index names that, and of a live form; and the
// new index is issued after prev and names it (prevDigest, the digest of the bytes prev was read
// from) as its previous. That a successor is served and signed is checked by the caller, which
// reads the site (CheckPublished).
func UpdateIndex(prev *release.Index, prevDigest string, ch IndexChange, now time.Time) (*release.Index, error) {
	ix := &release.Index{Issued: now.Truncate(time.Second)}
	if prev != nil {
		if prevDigest == "" {
			return nil, errors.New("the index changed is not named by its digest: an index names the one it was made from")
		}
		ix.Previous = prevDigest
		if !ix.Issued.After(prev.Issued) {
			return nil, fmt.Errorf("the served index was issued %s, not before now (%s): is this clock right?",
				prev.Issued.UTC().Format(time.RFC3339), ix.Issued.UTC().Format(time.RFC3339))
		}
		ix.Forms = slices.Clone(prev.Forms)
		ix.Releases = slices.Clone(prev.Releases)
		ix.Withdrawn = slices.Clone(prev.Withdrawn)
		ix.Other = slices.Clone(prev.Other) // what a newer jk-dist said goes on
	}
	formAt := func(n int) int {
		return slices.IndexFunc(ix.Forms, func(f release.FormLine) bool { return f.Form == n })
	}
	if ch.Version != "" {
		if _, err := release.ParseLatest([]byte("version " + ch.Version + "\nissued 0\n")); err != nil {
			return nil, fmt.Errorf("-version %q is not a version", ch.Version)
		}
		if _, w := ix.Successor(ch.Version); w {
			return nil, fmt.Errorf("%s is withdrawn: it is no form's newest release", ch.Version)
		}
		switch i := formAt(ch.Form); {
		case i < 0:
			ix.Forms = append(ix.Forms, release.FormLine{Form: ch.Form, Newest: ch.Version})
		case !ix.Forms[i].Defunct.IsZero():
			return nil, fmt.Errorf("form %d is defunct since %s: no release reads it any more", ch.Form, ix.Forms[i].Defunct.Format(time.DateOnly))
		case release.CompareVersions(ch.Version, ix.Forms[i].Newest) < 0:
			return nil, fmt.Errorf("form %d's newest release is %s, newer than %s: the index never moves back", ch.Form, ix.Forms[i].Newest, ch.Version)
		default:
			ix.Forms[i].Newest = ch.Version
		}
		if f, ok := ix.ReleaseForm(ch.Version); ok && f != ch.Form {
			return nil, fmt.Errorf("the index names %s as a release of form %d, not %d", ch.Version, f, ch.Form)
		}
		if !slices.ContainsFunc(ix.Releases, func(r release.Release) bool { return r.Version == ch.Version }) {
			if ch.ReadsSince < 0 || ch.ReadsSince > ch.Form {
				return nil, fmt.Errorf("%s reads forms %d to %d: not a range", ch.Version, ch.ReadsSince, ch.Form)
			}
			ix.Releases = append(ix.Releases, release.Release{Version: ch.Version, Form: ch.Form, ReadsSince: ch.ReadsSince})
		}
	}
	for _, w := range ch.Withdraw {
		if w.Version == w.Successor {
			return nil, fmt.Errorf("%s cannot be its own successor", w.Version)
		}
		if slices.ContainsFunc(ix.Withdrawn, func(o release.Withdrawal) bool { return o.Version == w.Version }) {
			return nil, fmt.Errorf("%s is withdrawn already", w.Version)
		}
		sf, ok := ix.ReleaseForm(w.Successor)
		if !ok {
			return nil, fmt.Errorf("the successor %s is not a release the index names: only a release published with the updater is one a client moves to", w.Successor)
		}
		if vf, ok := ix.ReleaseForm(w.Version); ok && vf != sf {
			return nil, fmt.Errorf("the successor %s reads form %d, and %s form %d: a withdrawal moves to a release of the same form", w.Successor, sf, w.Version, vf)
		}
		if ix.Defunct(sf) {
			return nil, fmt.Errorf("the successor %s reads form %d, which is defunct", w.Successor, sf)
		}
		ix.Withdrawn = append(ix.Withdrawn, w)
		if s, _ := ix.Successor(w.Version); s == "" {
			return nil, fmt.Errorf("withdrawing %s for %s makes a cycle of withdrawn releases", w.Version, w.Successor)
		}
	}
	for n, day := range ch.Defunct {
		i := formAt(n)
		if i < 0 {
			return nil, fmt.Errorf("the index has no form %d to tombstone", n)
		}
		if !ix.Forms[i].Defunct.IsZero() {
			return nil, fmt.Errorf("form %d is defunct already (since %s)", n, ix.Forms[i].Defunct.Format(time.DateOnly))
		}
		ix.Forms[i].Defunct = day
	}
	// Through the wire format and back: what is signed is what a client parses.
	return release.ParseIndex(ix.Bytes())
}

// CheckPublished fails unless the site get reads serves version v: its SHA256SUMS, signed by keys.
func CheckPublished(ctx context.Context, get Fetcher, keys release.Keys, v string) error {
	sums, err := get(ctx, v+"/SHA256SUMS")
	if err != nil {
		return fmt.Errorf("%s is not published: %w", v, err)
	}
	sig, err := get(ctx, v+"/SHA256SUMS.sig")
	if err != nil {
		return fmt.Errorf("%s has no signature: %w", v, err)
	}
	if err := keys.Verify(sums, sig); err != nil {
		return fmt.Errorf("%s/SHA256SUMS: %w", v, err)
	}
	return nil
}

// ErrServedUnverified is a site whose INDEX and INDEX.sig do not verify together (an upload cut
// between the two files, or INDEX.sig without INDEX): no index follows it until the operator
// repairs it from the kept copy of the last served index that verified (FollowsKept).
var ErrServedUnverified = errors.New("the site serves an INDEX and INDEX.sig that do not verify: a half-finished upload")

// FollowsServed fails unless ix may replace the index the site get reads serves: made from it (its
// previous line names the served index's digest) and issued after it, or the very same index
// (served already). An index made from another (two changes signed at once, or one signed before
// a withdrawal was uploaded) is refused, so neither drops the other's change. A site that serves
// none takes a first index (one with no previous line) only. A served pair that does not verify
// is ErrServedUnverified.
func FollowsServed(ctx context.Context, get Fetcher, keys release.Keys, ix *release.Index) error {
	served, digest, err := ReadIndex(ctx, get, keys)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if _, serr := get(ctx, release.IndexSigFile); serr == nil {
			// INDEX.sig without INDEX: an upload cut short.
			return ErrServedUnverified
		}
		if ix.Previous != "" {
			return fmt.Errorf("this index was made from an index (sha256 %s) the site does not serve: sign it again from the served one", ix.Previous)
		}
		return nil
	case errors.Is(err, errUnverified):
		return fmt.Errorf("%w (%v)", ErrServedUnverified, err)
	case err != nil:
		return fmt.Errorf("the served index: %w", err)
	}
	return follows(ix, served, digest, "the one the site serves")
}

// FollowsKept is FollowsServed against the kept copy of the last served index that verified
// (kept, keptSig: <scratch>/served/INDEX and INDEX.sig, written at every successful upload), for
// the repair of a site whose served pair does not verify.
func FollowsKept(kept, keptSig []byte, keys release.Keys, ix *release.Index) error {
	if err := keys.Verify(kept, keptSig); err != nil {
		return fmt.Errorf("the kept index: %w", err)
	}
	k, err := release.ParseIndex(kept)
	if err != nil {
		return fmt.Errorf("the kept index: %w", err)
	}
	return follows(ix, k, release.IndexDigest(kept), "the kept one")
}

func follows(ix, served *release.Index, digest, what string) error {
	switch {
	case bytes.Equal(served.Bytes(), ix.Bytes()):
		return nil
	case !ix.Issued.After(served.Issued):
		return fmt.Errorf("this index was issued %s, not after %s (%s): a stale index never replaces a newer one; sign it again from the served one",
			ix.Issued.UTC().Format(time.RFC3339), what, served.Issued.UTC().Format(time.RFC3339))
	case ix.Previous != digest:
		return fmt.Errorf("this index was made from another index (sha256 %s) than %s (sha256 %s, issued %s): another change was signed meanwhile; sign it again from the served one",
			orNone(ix.Previous), what, digest, served.Issued.UTC().Format(time.RFC3339))
	}
	return nil
}

func orNone(s string) string {
	if s == "" {
		return "none: a first index"
	}
	return s
}

// WriteIndex writes site's latest/INDEX and its signature by priv.
func WriteIndex(site string, ix *release.Index, priv ed25519.PrivateKey) error {
	if ix == nil {
		return errors.New("no index to write")
	}
	dir := filepath.Join(site, "latest")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b := ix.Bytes()
	if err := os.WriteFile(filepath.Join(site, filepath.FromSlash(release.IndexFile)), b, 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(site, filepath.FromSlash(release.IndexSigFile)), release.Sign(priv, b), 0o644)
}
