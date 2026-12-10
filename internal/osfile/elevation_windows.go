//go:build windows

package osfile

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// errorUntrustedMountPoint is ERROR_UNTRUSTED_MOUNT_POINT (448), "The path cannot be traversed
// because it contains an untrusted mount point", which x/sys/windows does not declare.
const errorUntrustedMountPoint = windows.Errno(448)

// processRedirectionTrustPolicy is PROCESS_MITIGATION_POLICY's ProcessRedirectionTrustPolicy;
// bit 0 of its flags is EnforceRedirectionTrust.
const processRedirectionTrustPolicy = 16

var procGetProcessMitigationPolicy = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessMitigationPolicy")

// FollowsOnlyAdminJunctions reports whether this process may follow only the directory junctions
// an administrator made: Windows' redirection trust is enforced in it and it does not run
// elevated, so the junctions it and its own children make (as the user, not as an
// administrator) are refused to it with ERROR_UNTRUSTED_MOUNT_POINT. A process inherits the
// policy from the one that started it: OpenSSH's server enforces it, so every process of an ssh
// login does, the unelevated jkd an elevated jk starts there (transport's spawn) included. A
// desktop terminal's processes, elevated or not, do not.
func FollowsOnlyAdminJunctions() bool { return !IsElevated() && RedirectionTrustEnforced() }

// RedirectionTrustEnforced reports whether Windows enforces redirection trust in this process
// (false where Windows has no such policy): every process of an ssh login, elevated or not.
func RedirectionTrustEnforced() bool {
	if procGetProcessMitigationPolicy.Find() != nil {
		return false
	}
	var flags uint32
	r, _, _ := procGetProcessMitigationPolicy.Call(uintptr(windows.CurrentProcess()), processRedirectionTrustPolicy,
		uintptr(unsafe.Pointer(&flags)), unsafe.Sizeof(flags))
	return r != 0 && flags&1 != 0
}

// UntrustedJunction reports whether err is Windows refusing a directory junction this process may
// not follow (ERROR_UNTRUSTED_MOUNT_POINT; see [FollowsOnlyAdminJunctions]).
func UntrustedJunction(err error) bool { return errors.Is(err, errorUntrustedMountPoint) }

// ElevatedOwner says why this process may not treat path as its own when an elevated process of
// an administrator made it: path belongs to BUILTIN\Administrators (the owner an elevated
// administrator's token gives what it makes) and this process does not run elevated. It names the
// command, run from an elevated terminal, that makes path and everything under it this user's.
// "" when that is not so.
func ElevatedOwner(path string) string {
	if IsElevated() {
		return ""
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return ""
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return ""
	}
	me, err := currentUserSID()
	if err != nil {
		return ""
	}
	user := me.String()
	if account, domain, _, err := me.LookupAccount(""); err == nil && account != "" {
		user = account
		if domain != "" {
			user = domain + `\` + account
		}
	}
	return fmt.Sprintf(`%s belongs to BUILTIN\Administrators, as what an elevated terminal makes does, and jkd runs unelevated; make it yours from an elevated terminal: icacls "%s" /setowner "%s" /t /c /q`, path, path, user)
}
