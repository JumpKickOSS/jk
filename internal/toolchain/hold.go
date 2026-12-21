package toolchain

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// A store install in use is held on disk, so that no process sharing the store (another jkd on
// the same home, of the same version or not) removes it: a holder keeps a shared lock on the
// install's hold file (<root>/.locks/<kind>/<id>.hold) for as long as it runs from the install,
// and removal (Evict, GC) first takes that lock exclusive without waiting, skipping the install
// when it cannot. The install lock (<id>.lock) is apart from it: installing, uninstalling and
// removal still serialise on it, and a hold never blocks them.

// UseStampEvery is how often a use of an install is written to its use stamp (<id>.used): at
// most once in it, so that a build pays a stat and no write for a toolchain it used today.
const UseStampEvery = 24 * time.Hour

// What Hold and InstallAt report.
var (
	// ErrInstallGone: the path is an install's place in the store, but no complete install is
	// there (removed, or never finished).
	ErrInstallGone = errors.New("the install is no longer in jk's store")
	// ErrHoldBusy: a removal still had the install's hold file when Hold stopped waiting; the
	// install was there then, but is not held.
	ErrHoldBusy = errors.New("a removal is deciding on the install")
	// ErrInUse: another running jk holds the install (Uninstall).
	ErrInUse = errors.New("another running jk is using it")
)

// holdWait is how long Hold waits for a removal that has the hold file to finish deciding.
const holdWait = 2 * time.Second

func (st *store) holdPath(kind, id string) (string, error) {
	dir, err := st.mkdir(locksDir, kind)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, id+".hold"), nil
}

// InstallAt is the store install whose tree holds path (its home, its root or a file under it).
// A path outside the store, or not in an install's place in it, is ErrNotManaged (a discovered
// toolchain); one in an install's place with no complete install there is ErrInstallGone.
func (s *Service) InstallAt(path string) (Installed, error) {
	rel, err := filepath.Rel(s.store.root, filepath.Clean(path))
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return Installed{}, ErrNotManaged
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 2 || !ValidKind(parts[0]) || strings.HasPrefix(parts[1], ".") || ValidIdentity(parts[1]) != nil {
		return Installed{}, ErrNotManaged
	}
	m := s.store.marker(parts[0], parts[1])
	if m == nil {
		return Installed{}, ErrInstallGone
	}
	return s.fromMarker(*m), nil
}

// Hold records a use of a store install and holds it on disk until release: Evict, GC and
// Uninstall leave a held install alone, in this process or any other. It waits up to holdWait for
// a removal deciding on the install. It fails with ErrInstallGone when the install is gone by then,
// and with ErrHoldBusy when a removal still has the hold file (the install was there; it is not
// held, and a caller tries again at its next use). Any other error leaves it not held either.
func (s *Service) Hold(i Installed) (release func(), err error) {
	if !i.Managed {
		return nil, ErrNotManaged
	}
	s.Touch(i)
	p, err := s.store.holdPath(i.Kind, i.Identity)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(holdWait)
	for {
		got, err := tryLockShared(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if got {
			break
		}
		if time.Now().After(deadline) {
			f.Close()
			if s.store.marker(i.Kind, i.Identity) == nil {
				return nil, ErrInstallGone
			}
			return nil, ErrHoldBusy
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s.store.marker(i.Kind, i.Identity) == nil { // a removal won the race
		unlock(f)
		f.Close()
		return nil, ErrInstallGone
	}
	return func() { unlock(f); f.Close() }, nil
}

// Claim takes an install's hold file exclusive without waiting, as a removal does: false while
// anyone holds the install. Hold waits on it (up to holdWait), and no removal takes the install
// while it is claimed; release lets go.
func (s *Service) Claim(i Installed) (release func(), ok bool) {
	return s.store.claimForRemoval(i.Kind, i.Identity)
}

// claimForRemoval takes an install's hold file exclusive without waiting: false while anyone
// holds the install. The caller removes the install, then calls release.
func (st *store) claimForRemoval(kind, id string) (release func(), ok bool) {
	p, err := st.holdPath(kind, id)
	if err != nil {
		return nil, false
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false
	}
	if got, err := tryLock(f); err != nil || !got {
		f.Close()
		return nil, false
	}
	return func() { unlock(f); f.Close() }, true
}

// TouchHomes records a use of the store installs (under root, the store's directory) that hold
// homes, at most once in UseStampEvery each, without a Service: for a reader that hands homes on
// without a daemon (a shell's cached activation). It costs a stat per home.
func TouchHomes(root string, homes []string, now time.Time) {
	st := &store{root: root, now: func() time.Time { return now }}
	for _, h := range homes {
		rel, err := filepath.Rel(root, filepath.Clean(h))
		if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			continue
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) < 2 || !ValidKind(parts[0]) || strings.HasPrefix(parts[1], ".") {
			continue
		}
		if fi, err := os.Stat(st.usedPath(parts[0], parts[1])); err == nil {
			if d := now.Sub(fi.ModTime()); d >= 0 && d < UseStampEvery {
				continue // stamped today: one stat, no read of the marker
			}
		}
		if st.marker(parts[0], parts[1]) != nil {
			st.touch(parts[0], parts[1])
		}
	}
}
