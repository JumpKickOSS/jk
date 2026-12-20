package release

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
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
// it: JK_HOME when set (made absolute), else ~/.jk.
func EntryHome(lookup func(string) (string, bool)) (string, error) {
	if v, ok := lookup("JK_HOME"); ok && v != "" {
		return filepath.Abs(v)
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no home directory to install jk into (%v): set JK_HOME", err)
	}
	return filepath.Join(h, ".jk"), nil
}

// Runnable is the home's jk an entry point hands over to: <real home>/bin/jk when the home is
// installed (versions/current names a version and bin/jk is there), "" with no error when it is
// not (no home, nothing current, or bin/jk missing: a first run installs it). An installed home
// must pass every check, or the error says which failed and how to fix it, and nothing of the home
// runs: bin, versions, packs and pack-payloads its own directories (CheckLayout); bin/jk a regular
// file; on Unix the home, bin and bin/jk owned by the effective user (root never runs another user's
// home) and writable by no one else; on Windows none of them a reparse point. Only the effective
// user can then change what runs between this check and the start; the directories above the home
// are not checked.
func Runnable(home string) (string, error) {
	abs, err := filepath.Abs(home)
	if err != nil {
		return "", err
	}
	if err := checkHomeLink(abs); err != nil {
		return "", err
	}
	real, err := RealHome(abs)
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
	if !fi.Mode().IsRegular() {
		what := "not a regular file"
		if t, err := os.Readlink(exe); err == nil {
			what = "a link to " + t
		}
		return "", fmt.Errorf("%s is %s: a home's jk must be the file its activation placed; remove it and run jk self update (or the installer) to place it again", exe, what)
	}
	for _, p := range []string{real, filepath.Join(real, "bin"), exe} {
		if err := checkEntryPath(p); err != nil {
			return "", err
		}
	}
	return exe, nil
}

// Target is a home an install writes a version into: an entry point's (PrepareInstall), or the
// home a jk is installed in (an Owned's). Every write goes through the home's real directory,
// opened and checked again for each (checkLayout): a directory swapped for a link after the check
// cannot carry a write out of the home. The zero Target writes nothing.
type Target struct {
	dir  string
	open func() (*homeFS, error)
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

// PrepareInstall readies home for an entry point's install: the home and its versions directory
// made when absent (0755), then checked as Runnable checks an installed home (its layout its own,
// and on Unix the home and versions owned by the effective user and writable by no one else, on
// Windows no reparse point). Nothing else is written.
func PrepareInstall(home string) (Target, error) {
	abs, err := filepath.Abs(home)
	if err != nil {
		return Target{}, err
	}
	if err := checkHomeLink(abs); err != nil {
		return Target{}, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return Target{}, err
	}
	real, err := RealHome(abs)
	if err != nil {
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
	if err := checkEntryPath(real); err != nil {
		return Target{}, err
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
	if err := checkEntryPath(filepath.Join(real, "versions")); err != nil {
		return Target{}, err
	}
	return Target{dir: real, open: open}, nil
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
