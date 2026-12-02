//go:build windows

package osfile

import (
	"errors"
	"fmt"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Access masks for [OpenToOthers].
const (
	// WriteAccess is every right that lets a principal change what a file holds or what a
	// directory lists: write or append data (add a file or a subdirectory), delete it or a child,
	// change its ACL or owner, and the generic write and all rights. Extended attributes and
	// attributes (read-only, hidden) are left out: they change no content.
	WriteAccess uint32 = 0x2 | 0x4 | 0x40 | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER |
		windows.GENERIC_WRITE | windows.GENERIC_ALL
	// ReadAccess is every right that lets a principal read what a file holds or what a directory
	// lists: read data (list a directory), and the generic read and all rights.
	ReadAccess uint32 = 0x1 | windows.GENERIC_READ | windows.GENERIC_ALL
)

// OwnedByMe fails unless path's owner is this user or the owner this process's token gives what
// it makes: an elevated administrator's (every ssh session of one) is BUILTIN\Administrators, so
// a directory it just made belongs to that group, not to the user.
func OwnedByMe(path string) error {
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

// MakeOwnerOnly makes this user path's owner and gives it a protected DACL granting this user,
// and no one else, full access (a directory's inherited by what is made inside it): nothing it
// would have inherited from its parent (C:\ grants Authenticated Users modify on what is made
// under it) applies any more. The user becomes the owner too: an elevated process makes
// BUILTIN\Administrators the owner of what it creates, and the same user's jk without elevation
// then refused the directory as another user's.
func MakeOwnerOnly(path string, dir bool) error {
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	inherit := uint32(windows.NO_INHERITANCE)
	if dir {
		inherit = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
	}
	acl, err := ownerOnlyACL(sid, inherit)
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, sid, nil, acl, nil)
}

// RestrictFile gives path a protected DACL that grants the current user, and no one else, full
// access, so a secret written into it next is owner-only whatever its directory inherits. The
// owner is left as it is.
func RestrictFile(path string) error {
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

// OpenToOthers is what the POSIX checks of a mode's group and other bits are on Windows: nil when
// path's owner is this user (or the token's default owner), BUILTIN\Administrators or SYSTEM, and
// no entry of its DACL that applies to it allows any right of mask to another principal; otherwise
// an error naming the file and the owner or principal. A null DACL (everyone, everything) fails.
// Administrators and SYSTEM may do anything on the machine whatever an ACL says, so their entries
// are no one else's.
func OpenToOthers(path string, mask uint32) error {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return openToOthers(sd, path, mask)
}

// OpenedToOthers is [OpenToOthers] of the file f is open on, read through its handle: what was
// checked is what f reads, whatever is renamed over its path meanwhile.
func OpenedToOthers(f *os.File, mask uint32) error {
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return openToOthers(sd, f.Name(), mask)
}

func openToOthers(sd *windows.SECURITY_DESCRIPTOR, path string, mask uint32) error {
	ok, err := trustedSIDs()
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if owner == nil || !ok.has(owner) {
		return &OpenError{Path: path, Principal: principalName(owner), Owner: true}
	}
	dacl, _, err := sd.DACL()
	if errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) || err == nil && dacl == nil {
		return &OpenError{Path: path, Principal: "Everyone (S-1-1-0), a null DACL"}
	}
	if err != nil {
		return err
	}
	if who := allowedOthers(dacl, mask, ok); who != nil {
		return &OpenError{Path: path, Principal: principalName(who)}
	}
	return nil
}

// Ace types and flags x/sys/windows does not declare.
const (
	aceAllowed               = 0x0
	aceAllowedObject         = 0x5
	aceAllowedCallback       = 0x9
	aceAllowedCallbackObject = 0xB
	aceInheritOnly           = 0x8
	aceObjectTypePresent     = 0x1
	aceInheritedTypePresent  = 0x2
)

// allowedOthers is the first principal outside ok an applying allow entry of acl grants any right
// of mask, or nil.
func allowedOthers(acl *windows.ACL, mask uint32, ok sidSet) *windows.SID {
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil {
			continue
		}
		if ace.Header.AceFlags&aceInheritOnly != 0 {
			continue // applies to what is made inside, not to this object
		}
		var sid *windows.SID
		switch ace.Header.AceType {
		case aceAllowed, aceAllowedCallback:
			sid = (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		case aceAllowedObject, aceAllowedCallbackObject:
			// Mask, Flags, then each GUID the flags say is present, then the SID.
			p := unsafe.Pointer(&ace.SidStart) // where Flags is in this layout
			flags := *(*uint32)(p)
			off := uintptr(4)
			if flags&aceObjectTypePresent != 0 {
				off += 16
			}
			if flags&aceInheritedTypePresent != 0 {
				off += 16
			}
			sid = (*windows.SID)(unsafe.Add(p, off))
		default:
			continue // a deny or an audit entry grants nothing
		}
		if uint32(ace.Mask)&mask == 0 || ok.has(sid) {
			continue
		}
		return sid
	}
	return nil
}

type sidSet []*windows.SID

func (s sidSet) has(sid *windows.SID) bool {
	for _, t := range s {
		if t != nil && windows.EqualSid(t, sid) {
			return true
		}
	}
	return false
}

// trustedSIDs are the principals whose ownership or access is not another's: this user, the
// owner the token gives what it makes, SYSTEM, the Administrators, and CREATOR OWNER and OWNER
// RIGHTS, which stand for the owner.
func trustedSIDs() (sidSet, error) {
	me, err := currentUserSID()
	if err != nil {
		return nil, err
	}
	out := sidSet{me}
	if def, err := tokenDefaultOwner(); err == nil {
		out = append(out, def)
	}
	for _, s := range []string{"S-1-5-18", "S-1-5-32-544", "S-1-3-0", "S-1-3-4"} {
		if sid, err := windows.StringToSid(s); err == nil {
			out = append(out, sid)
		}
	}
	return out, nil
}

// principalName is "DOMAIN\name (S-1-…)", or the SID alone when it names no account here.
func principalName(sid *windows.SID) string {
	if sid == nil {
		return "no one (no owner)"
	}
	account, domain, _, err := sid.LookupAccount("")
	if err != nil || account == "" {
		return sid.String()
	}
	if domain != "" {
		account = domain + `\` + account
	}
	return account + " (" + sid.String() + ")"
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
	return tu.User.Sid.Copy()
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

// MkdirPrivate makes dir (and parents) and, when this user owns it and anyone else has access,
// makes it owner-only ([MakeOwnerOnly]): what MkdirAll's 0700 is on POSIX. A directory someone
// else owns is left as it is (the check that reads it refuses it); one already private is not
// rewritten (a DACL set on a directory is propagated to everything under it).
func MkdirPrivate(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if OwnedByMe(dir) != nil || OpenToOthers(dir, ReadAccess|WriteAccess) == nil {
		return nil
	}
	return MakeOwnerOnly(dir, true)
}

// OwnerOnlyAdvice is the command that makes path owner-only, for a refusal's message.
func OwnerOnlyAdvice(path string) string {
	user := "%USERNAME%"
	if sid, err := currentUserSID(); err == nil {
		if a, d, _, err := sid.LookupAccount(""); err == nil && a != "" {
			user = a
			if d != "" {
				user = d + `\` + a
			}
		}
	}
	grant := user + ":F"
	if fi, err := os.Stat(path); err == nil && fi.IsDir() {
		grant = user + ":(OI)(CI)F"
	}
	return `icacls "` + path + `" /inheritance:r /grant:r "` + grant + `"`
}
