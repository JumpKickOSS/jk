package release

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"jumpkick.build/jk/internal/osfile"
)

// An entry point is a release's own jk run outside a home: the one a package manager installs
// (Homebrew keeps the archive in libexec and links its bin/jk into the prefix, Scoop shims bin\jk.exe,
// winget unpacks the zip). Its archive carries EntryFile beside bin/, which makes it one; its job is
// to start the home's jk (JK_HOME, else ~/.jk: the installers' choice), after installing one there
// the way the installers do when the home has none. It writes only what the installers write
// (versions/<v>, versions/latest-issued) and the record of its last attempt (versions/last-check),
// never bin, packs or the pointer files: making a version current is the unpacked jk's own
// activation (jk self activate <v>), under the activation lock.

// EntryFile is the file at a release archive's root that makes its jk an entry point.
const EntryFile = "ENTRY"

// IsEntry reports whether realExe, the running executable's real path (links resolved), is an
// entry point: <root>/bin/jk (jkx, .exe) with EntryFile a regular file at <root>, and <root> not a
// version unpacked under a home's versions/ (the installers, the background update and a CI's
// release choice run those; they are never entry points). A binary built without the archive
// (a development build, a test's) has no EntryFile beside it and never is.
func IsEntry(realExe string) bool {
	name := strings.TrimSuffix(strings.ToLower(filepath.Base(realExe)), ".exe")
	bin := filepath.Dir(realExe)
	if (name != "jk" && name != "jkx") || filepath.Base(bin) != "bin" {
		return false
	}
	root := filepath.Dir(bin)
	if filepath.Base(filepath.Dir(root)) == "versions" && ValidVersion(filepath.Base(root)) {
		return false
	}
	fi, err := os.Lstat(filepath.Join(root, EntryFile))
	return err == nil && fi.Mode().IsRegular()
}

// EntryHome is the home an entry point hands over to and installs into, as the installers choose
// it: JK_HOME when set, else .jk in the user's home directory (HOME; USERPROFILE on Windows), both
// read through lookup. "" with no error when there is neither: the entry point has no home and
// runs as itself. A relative JK_HOME is refused: it would name a home under whatever directory the
// command runs in, and a repository could carry .jk/bin/jk.
func EntryHome(lookup func(string) (string, bool)) (string, error) {
	if v, ok := lookup("JK_HOME"); ok && v != "" {
		if !filepath.IsAbs(v) {
			return "", refuse("JK_HOME (%s) is not an absolute path: a package manager's jk runs and installs only a home named by one; give JK_HOME as an absolute path", v)
		}
		return filepath.Clean(v), nil
	}
	name := "HOME"
	if runtime.GOOS == "windows" {
		name = "USERPROFILE"
	}
	if h, ok := lookup(name); ok && filepath.IsAbs(h) {
		return filepath.Join(h, ".jk"), nil
	}
	return "", nil
}

// Runnable is the home's jk an entry point hands over to: <real home>/bin/jk when the home is
// installed (versions/current names a version and bin/jk is there), "" with no error when it is
// not (no home, nothing current, or bin/jk missing: a first run installs it). An installed home
// must pass every check, or the error says which failed and how to fix it, and nothing of the home
// runs:
//   - the directories above the home are each owned by the effective user or root and writable by
//     no one else unless sticky (checkAncestors; ssh's StrictModes rule; nothing on Windows);
//   - bin, versions, packs and pack-payloads are its own directories (CheckLayout);
//   - bin/jk is a regular file, and not itself an entry point (EntryFile at the home's root: the
//     entry point would run itself);
//   - the home, bin and bin/jk are the user's (checkOwned): on Unix owned by the effective user
//     (root never runs another user's home) and writable by no one else; on Windows owned by the
//     process token's user (or its default owner, BUILTIN\Administrators for an elevated
//     administrator) and no reparse point.
//
// Only the effective user (or root) can then change what runs between this check and the start.
func Runnable(home string) (string, error) {
	if !filepath.IsAbs(home) {
		return "", refuse("the jk home %s is not an absolute path", home)
	}
	if err := checkHomeLink(home); err != nil {
		return "", err
	}
	real, err := RealHome(home)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if err := CheckLayout(real); err != nil {
		return "", err
	}
	exe := filepath.Join(real, "bin", exeName("jk"))
	fi, err := os.Lstat(exe)
	if errors.Is(err, os.ErrNotExist) || err == nil && State(real).Current == "" {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if err := checkAncestors(filepath.Dir(real), real); err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		what := "not a regular file"
		if t, err := os.Readlink(exe); err == nil {
			what = "a link to " + t
		}
		return "", refuse("%s is %s: a home's jk must be the file its activation placed; remove it and run jk self update (or the installer) to place it again", exe, what)
	}
	if IsEntry(exe) {
		return "", refuse("%s is itself a package manager's jk (%s is there, as in an unpacked release archive), so handing over to it would run it again: set JK_HOME to the home the installer made, or, if this directory is meant to be that home, move %s out of it",
			exe, filepath.Join(real, EntryFile), filepath.Join(real, EntryFile))
	}
	if err := checkOwned(real, filepath.Join(real, "bin"), exe); err != nil {
		return "", err
	}
	return exe, nil
}

// HomeRefusal is a home failing one of an entry point's checks: a directory above it others can
// change, an owner or mode, a link where a file or directory must be, its bin/jk an entry point,
// its config.toml. Any other error (a home that cannot be read or made: permission, a read-only
// file system, a file where a directory would be) is no HomeRefusal: the entry point has no home then,
// and runs as itself.
type HomeRefusal struct{ err error }

func (r *HomeRefusal) Error() string { return r.err.Error() }
func (r *HomeRefusal) Unwrap() error { return r.err }

func refuse(format string, a ...any) error { return &HomeRefusal{fmt.Errorf(format, a...)} }

// IsHomeRefusal reports whether err is (or wraps) a HomeRefusal.
func IsHomeRefusal(err error) bool {
	var r *HomeRefusal
	return errors.As(err, &r)
}

// Target is a home an install writes a version into: an entry point's (PrepareInstall), or the
// home a jk is installed in (an Owned's). Every write goes through the home's real directory,
// opened and checked again for each (checkLayout): a directory swapped for a link after the check
// cannot carry a write out of the home. The zero Target writes nothing.
type Target struct {
	dir  string
	open func() (*homeFS, error)
	// entry is an entry point's home (PrepareInstall): a LATEST older than Config.Installed is
	// older than the entry point, not than an installed version.
	entry bool
}

// Dir is the home's real path ("" for the zero Target).
func (t Target) Dir() string { return t.dir }

// IsZero reports whether t is no home.
func (t Target) IsZero() bool { return t.dir == "" }

// target is the home o owns as a Target (zero when o is).
func (o Owned) target() Target {
	if o.IsZero() {
		return Target{}
	}
	return Target{dir: o.dir, open: func() (*homeFS, error) { return ownFS(o) }}
}

// PrepareInstall readies home (an absolute path) for an entry point's install. Before anything is
// made, the home passes CheckEntryHome's checks. Then the home and its versions directory are made when
// absent (0755; on Windows this user their owner) and checked again as Runnable checks an
// installed home (the directories above its real path, its layout its own; the home and versions
// the user's): a directory swapped in meanwhile is refused before anything is written through it.
// Nothing else is written. A home that fails a check is a HomeRefusal; one that cannot be read or
// made is the file system's error.
func PrepareInstall(home string) (Target, error) {
	if _, err := checkBeforeMake(home); err != nil {
		return Target{}, err
	}
	beforeMake()
	if err := mkdirHome(home); err != nil {
		return Target{}, err
	}
	real, err := RealHome(home)
	if err != nil {
		return Target{}, err
	}
	if err := checkAncestors(filepath.Dir(real), real); err != nil {
		return Target{}, err
	}
	if err := checkOwned(real); err != nil {
		return Target{}, err
	}
	open := func() (*homeFS, error) {
		h, err := openHome(real)
		if err != nil {
			return nil, err
		}
		if err := h.checkLayout(); err != nil {
			h.close()
			return nil, err
		}
		return h, nil
	}
	h, err := open()
	if err != nil {
		return Target{}, err
	}
	defer h.close()
	if err := h.mkdirAll("versions"); err != nil {
		return Target{}, err
	}
	if err := h.checkLayout(); err != nil {
		return Target{}, err
	}
	versions := filepath.Join(real, "versions")
	if err := checkOwned(real, versions); err != nil {
		return Target{}, err
	}
	if err := GiveHomeToUser(versions); err != nil {
		return Target{}, err
	}
	return Target{dir: real, open: open, entry: true}, nil
}

// beforeMake runs between PrepareInstall's first checks and its making of the home (a test's
// stand-in for another process changing a directory meanwhile).
var beforeMake = func() {}

// CheckEntryHome checks home (an absolute path) as PrepareInstall does before it makes anything, and
// makes nothing: the nearest existing directory at or above the home and every directory above it
// pass checkAncestors (as root: are root's), an existing home is the user's (checkOwned), and its
// config.toml when there is one (CheckConfig).
func CheckEntryHome(home string) error {
	exists, err := checkBeforeMake(home)
	if err != nil || !exists {
		return err
	}
	return CheckConfig(home)
}

// checkBeforeMake is CheckEntryHome's checks but config.toml's, and whether the home exists.
func checkBeforeMake(home string) (exists bool, err error) {
	if !filepath.IsAbs(home) {
		return false, refuse("the jk home %s is not an absolute path", home)
	}
	if err := checkHomeLink(home); err != nil {
		return false, err
	}
	near := home
	for {
		_, err := os.Lstat(near)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		up := filepath.Dir(near)
		if up == near {
			return false, err
		}
		near = up
	}
	realNear, err := osfile.EvalLinks(near)
	if err != nil {
		return false, err
	}
	if near != home {
		return false, checkAncestors(realNear, home)
	}
	if err := checkAncestors(filepath.Dir(realNear), realNear); err != nil {
		return true, err
	}
	return true, checkOwned(realNear)
}

// CheckConfig fails unless home's config.toml, when there is one, is the user's own file: an entry
// point's install takes the release site and the keys it trusts from it. On Unix it must be a
// regular file owned by the effective user and writable by no one else; on Windows owned as the
// home is, and no reparse point.
func CheckConfig(home string) error {
	p := filepath.Join(home, "config.toml")
	fi, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return refuse("%s is not a regular file: an install reads the release site and keys from it only when it is the user's own file; make it one", p)
	}
	if err := checkOwned(p); err != nil {
		if IsHomeRefusal(err) {
			return refuse("an install reads the release site and keys from %s: %w", p, err)
		}
		return err
	}
	return nil
}

// writeLine writes versions/name durably in t (nothing in the zero Target).
func (t Target) writeLine(name, line string) error {
	if t.IsZero() {
		return nil
	}
	h, err := t.open()
	if err != nil {
		return err
	}
	defer h.close()
	return h.writeLine(name, line)
}

// RecordCheck writes versions/last-check in t: at, and whether the attempt failed and why (an
// entry point's install, as the background check records its own).
func (t Target) RecordCheck(at time.Time, err error) {
	line := strconv.FormatInt(at.Unix(), 10) + " ok"
	if err != nil {
		line = strconv.FormatInt(at.Unix(), 10) + " failed " + strings.Join(strings.Fields(err.Error()), " ")
	}
	_ = t.writeLine(lastCheckFile, line)
}

// Resolve is the version an install into t takes: c.Version when set, else LATEST's, verified
// against c.Keys and refused when issued before the newest LATEST t accepted (recorded in t's
// versions/latest-issued once accepted) or naming a version older than c.Installed (for an entry
// point, its own version: the floor).
func (t Target) Resolve(ctx context.Context, c Config) (string, error) {
	c.fill()
	return resolve(ctx, c, t)
}

// InstallFiles is an entry point's install into t: the version resolved (t.Resolve), its archive
// fetched and verified against the signed SHA256SUMS, and unpacked into versions/<v> with its
// record (INSTALLED), unless an intact copy of the same archive is there already (another entry
// point's at the same moment: the first intact copy stays). It writes nothing but versions/<v> and
// versions/latest-issued, and makes nothing current: the caller runs versions/<v>/bin/jk self
// activate <v>, the one activation. It returns the version.
func InstallFiles(ctx context.Context, c Config, t Target) (string, error) {
	if t.IsZero() {
		return "", errors.New("no home to install jk into")
	}
	c.fill()
	v, err := resolve(ctx, c, t)
	if err != nil {
		return "", err
	}
	if err := fetch(ctx, c, t, v); err != nil {
		return "", err
	}
	return v, nil
}
