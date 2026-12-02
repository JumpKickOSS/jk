//go:build windows

package transport

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const defaultTransport = transportTCP

// tryLock takes an exclusive lock on path without blocking. ok is false when another process
// holds it.
func tryLock(path string) (f *os.File, ok bool, err error) {
	f, err = os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	ol := new(windows.Overlapped)
	err = windows.LockFileEx(windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, ol)
	if err != nil {
		f.Close()
		if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return f, true, nil
}

func unlock(f *os.File) {
	ol := new(windows.Overlapped)
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, ol)
	_ = f.Close()
}

// ensurePrivateDir makes dir and checks it is a real directory this user owns, then gives it a
// protected DACL granting this user alone full access, inherited by what is made inside: on a
// drive other users can write, a directory they planted (or opened) would let them plant an
// endpoint and token and answer this user's clients.
func ensurePrivateDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if err := ownedByMe(dir); err != nil {
		return err
	}
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	acl, err := ownerOnlyACL(sid, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
	if err != nil {
		return err
	}
	// The user becomes the owner too: an elevated process (an administrator's elevated terminal,
	// every ssh session of one) makes BUILTIN\Administrators the owner of what it creates, and the
	// same user's jkd without elevation (a Task Scheduler unit, a plain terminal) then refused
	// the directory as another user's.
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, sid, nil, acl, nil)
}

// checkPrivateDir fails unless dir is a real directory (not a link) this user owns. It creates and
// changes nothing: a client's check.
func checkPrivateDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is not a directory", dir)
	}
	return ownedByMe(dir)
}

// ownedByMe fails unless path's owner is this user or the owner this process's token gives what
// it makes: an elevated administrator's (every ssh session of one) is BUILTIN\Administrators, so
// a directory it just made belongs to that group, not to the user.
func ownedByMe(path string) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if owner == nil {
		return fmt.Errorf("%s has no owner", path)
	}
	me, err := currentUserSID()
	if err != nil {
		return err
	}
	if windows.EqualSid(owner, me) {
		return nil
	}
	if def, err := tokenDefaultOwner(); err == nil && windows.EqualSid(owner, def) {
		return nil
	}
	return fmt.Errorf("%s belongs to another user (%s); if that is S-1-5-32-544, the Administrators group, an elevated jk made it: run jk once from an elevated terminal to give it back, or remove the directory", path, owner)
}

// tokenOwner is TOKEN_OWNER, which x/sys/windows does not declare.
type tokenOwner struct{ Owner *windows.SID }

// tokenDefaultOwner is the owner this process's token puts on the objects it creates.
func tokenDefaultOwner() (*windows.SID, error) {
	t := windows.GetCurrentProcessToken()
	n := uint32(64)
	for {
		buf := make([]byte, n)
		err := windows.GetTokenInformation(t, windows.TokenOwner, &buf[0], n, &n)
		if err == nil {
			return (*tokenOwner)(unsafe.Pointer(&buf[0])).Owner.Copy()
		}
		if !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER) {
			return nil, err
		}
	}
}

func currentUserSID() (*windows.SID, error) {
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	return tu.User.Sid, nil
}

// ownerOnlyACL grants sid, and no one else, full access.
func ownerOnlyACL(sid *windows.SID, inherit uint32) (*windows.ACL, error) {
	return windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       inherit,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}, nil)
}

func restrictSocket(string) error { return nil }

const (
	detachedProcess       = 0x00000008
	createNewProcessGroup = 0x00000200
)

// detach starts the daemon without a console and in its own process group, so Ctrl-C in the
// spawning console does not reach it.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup, HideWindow: true}
}

func isRefused(err error) bool {
	return errors.Is(err, windows.WSAECONNREFUSED) || errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, os.ErrNotExist)
}

// restrictFile gives path a protected DACL that grants the current user, and no one else, full
// access, so a secret written into it next is owner-only whatever its directory inherits.
func restrictFile(path string) error {
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	acl, err := ownerOnlyACL(sid, windows.NO_INHERITANCE)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}
