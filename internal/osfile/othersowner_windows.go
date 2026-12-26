//go:build windows

package osfile

import "golang.org/x/sys/windows"

func foreignOwner(path, beside string) string {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil || ownerIsMe(sd, path) == nil {
		return ""
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil {
		return ""
	}
	for _, known := range []windows.WELL_KNOWN_SID_TYPE{windows.WinBuiltinAdministratorsSid, windows.WinLocalSystemSid} {
		if owner.IsWellKnown(known) {
			return ""
		}
	}
	if owner.String() == trustedInstallerSID {
		return ""
	}
	if bsd, err := windows.GetNamedSecurityInfo(beside, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION); err == nil {
		if o, _, err := bsd.Owner(); err == nil && o != nil && windows.EqualSid(o, owner) {
			return ""
		}
	}
	if account, domain, _, err := owner.LookupAccount(""); err == nil && account != "" {
		if domain != "" {
			return domain + `\` + account
		}
		return account
	}
	return owner.String()
}

// trustedInstallerSID owns what Windows itself installs.
const trustedInstallerSID = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
