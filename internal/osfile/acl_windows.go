//go:build windows

package osfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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
	return ownerIsMe(sd, path)
}

// OpenedByMe is [OwnedByMe] of the file f is open on, read through its handle: what was checked is
// what f reads, whatever is renamed over or deleted from its path meanwhile.
func OpenedByMe(f *os.File) error {
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return ownerIsMe(sd, f.Name())
}

func ownerIsMe(sd *windows.SECURITY_DESCRIPTOR, path string) error {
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
	if owner.String() == "S-1-5-32-544" {
		return fmt.Errorf("%s belongs to BUILTIN\\Administrators (S-1-5-32-544), left by an elevated process; stop any elevated jkd from an elevated terminal (jk daemon stop) and remove the file or directory", path)
	}
	return fmt.Errorf("%s belongs to another user (%s)", path, owner)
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
	// The DACL first: an owner may always rewrite it, and it then grants the right to take
	// ownership, which what a file inherits need not (Modify does not). The owner is written only
	// when it is someone else, so a file this user already owns needs no more than that.
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	if owner, _, err := sd.Owner(); err == nil && owner != nil && windows.EqualSid(owner, sid) {
		return nil
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, sid, nil, nil, nil)
}

// MkdirAllMine is os.MkdirAll whose new directories this user owns: an elevated process makes
// BUILTIN\Administrators the owner of what it creates, and a jk home an elevated terminal made on
// its first run would stay the group's. Their DACLs are left as they inherit.
func MkdirAllMine(dir string) error {
	var made []string
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if _, err := os.Lstat(d); err == nil || filepath.Dir(d) == d {
			break
		}
		made = append(made, d)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if len(made) == 0 || !IsElevated() {
		return nil
	}
	me, err := currentUserSID()
	if err != nil {
		return err
	}
	for _, d := range made {
		if err := windows.SetNamedSecurityInfo(d, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, me, nil, nil, nil); err != nil {
			return fmt.Errorf("%s: owner: %w", d, err)
		}
	}
	return nil
}

// IsElevated reports whether this process runs with an elevated Windows token (e.g., an elevated
// terminal, an administrator's OpenSSH session, or a CI runner).
func IsElevated() bool { return windows.GetCurrentProcessToken().IsElevated() }

const (
	labelSecurityInformation = 0x00000010
	luaToken                 = 0x4
)

var (
	modadvapi32             = windows.NewLazySystemDLL("advapi32.dll")
	procCreateRestrictedTok = modadvapi32.NewProc("CreateRestrictedToken")
)

// RestrictToElevated makes path owner-only ([MakeOwnerOnly]) and adds a High Mandatory Integrity
// Label with NO_READ_UP (S:(ML;;NR;;;HI)) so the Windows kernel blocks any unelevated
// (Medium-integrity) process of this user from reading it or its security descriptor, while still
// letting High-integrity processes of this user read it and an unelevated successor delete a stale
// copy after a crash.
func RestrictToElevated(path string) error {
	if err := MakeOwnerOnly(path, false); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("S:(ML;;NR;;;HI)")
	if err != nil {
		return err
	}
	sacl, _, err := sd.SACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		labelSecurityInformation, nil, nil, nil, sacl)
}

// ElevatedOnly fails unless the file f is open on carries the label [RestrictToElevated] gives:
// High (or System) Mandatory Integrity with NO_READ_UP. A process below High integrity can put
// no such label on a file, so one that has it was written by an elevated process.
func ElevatedOnly(f *os.File) error {
	sd, err := windows.GetSecurityInfo(windows.Handle(f.Fd()), windows.SE_FILE_OBJECT, labelSecurityInformation)
	if err != nil {
		return err
	}
	sacl, _, err := sd.SACL()
	if err != nil && !errors.Is(err, windows.ERROR_OBJECT_NOT_FOUND) {
		return err
	}
	if sacl != nil {
		for i := uint32(0); i < uint32(sacl.AceCount); i++ {
			var ace *windows.ACCESS_ALLOWED_ACE
			if windows.GetAce(sacl, i, &ace) != nil || ace.Header.AceType != aceMandatoryLabel {
				continue
			}
			// The level is read from the SID's text (S-1-16-<level>): the calls that return a
			// pointer into a SID fail the race build's pointer checks.
			sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
			level, isLabel := strings.CutPrefix(sid.String(), mandatoryLabelPrefix)
			rid, err := strconv.ParseUint(level, 10, 32)
			if isLabel && err == nil && rid >= mandatoryHighRID && uint32(ace.Mask)&mandatoryNoReadUp != 0 {
				return nil
			}
		}
	}
	return fmt.Errorf("%s lacks the High integrity label with no read-up that an elevated process gives it", f.Name())
}

const (
	aceMandatoryLabel = 0x11   // SYSTEM_MANDATORY_LABEL_ACE_TYPE
	mandatoryNoReadUp = 0x2    // SYSTEM_MANDATORY_LABEL_NO_READ_UP
	mandatoryHighRID  = 0x3000 // SECURITY_MANDATORY_HIGH_RID

	mandatoryLabelPrefix = "S-1-16-" // SECURITY_MANDATORY_LABEL_AUTHORITY, one sub-authority
)

// DeElevatedToken returns a primary token for this user without elevation when this process runs
// elevated, or 0 when it does not (and for SYSTEM, which has no unelevated self to drop to): what
// a test runs a child with to stand for the same user's unelevated processes beside an elevated
// one. jk itself starts every process with the token it has (an elevated jk's daemon is elevated).
// It is what UAC gives the same user's unelevated processes: a LUA token (CreateRestrictedToken's
// LUA_TOKEN: the Administrators group deny-only, the administrative privileges gone) at Medium
// integrity, owning what it creates as the user, and with a default DACL granting the user and
// SYSTEM: an elevated token's default DACL grants Administrators and SYSTEM only, so a process
// started with it could not open by pid the processes it starts itself (a job object's
// assignment, a kill), nor could the user's other unelevated processes open it. The caller passes
// it as SysProcAttr.Token (CreateProcessAsUser: a restricted copy of the caller's own token needs
// no privilege an elevated administrator lacks) and Closes it once the child has started.
func DeElevatedToken() (windows.Token, error) {
	if !IsElevated() {
		return 0, nil
	}
	me, err := currentUserSID()
	if err != nil {
		return 0, err
	}
	if me.IsWellKnown(windows.WinLocalSystemSid) {
		return 0, nil
	}
	var cur windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(),
		windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_ADJUST_DEFAULT, &cur); err != nil {
		return 0, fmt.Errorf("open process token: %w", err)
	}
	defer cur.Close()

	var lua windows.Token
	if r1, _, e1 := procCreateRestrictedTok.Call(uintptr(cur), luaToken, 0, 0, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&lua))); r1 == 0 {
		return 0, fmt.Errorf("CreateRestrictedToken: %w", e1)
	}
	if err := deElevate(lua, me); err != nil {
		lua.Close()
		return 0, err
	}
	return lua, nil
}

// deElevate gives the LUA token t Medium integrity, the user as default owner, and a default DACL
// granting the user and SYSTEM full access.
func deElevate(t windows.Token, me *windows.SID) error {
	medium, err := windows.CreateWellKnownSid(windows.WinMediumLabelSid)
	if err != nil {
		return err
	}
	tml := windows.Tokenmandatorylabel{Label: windows.SIDAndAttributes{Sid: medium, Attributes: windows.SE_GROUP_INTEGRITY}}
	if err := windows.SetTokenInformation(t, windows.TokenIntegrityLevel,
		(*byte)(unsafe.Pointer(&tml)), tml.Size()); err != nil {
		return fmt.Errorf("token integrity level: %w", err)
	}
	to := tokenOwner{Owner: me}
	if err := windows.SetTokenInformation(t, windows.TokenOwner,
		(*byte)(unsafe.Pointer(&to)), uint32(unsafe.Sizeof(to))); err != nil {
		return fmt.Errorf("token owner: %w", err)
	}
	system, err := windows.CreateWellKnownSid(windows.WinLocalSystemSid)
	if err != nil {
		return err
	}
	full := func(sid *windows.SID, kind windows.TRUSTEE_TYPE) windows.EXPLICIT_ACCESS {
		return windows.EXPLICIT_ACCESS{AccessPermissions: windows.GENERIC_ALL, AccessMode: windows.GRANT_ACCESS,
			Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: kind, TrusteeValue: windows.TrusteeValueFromSID(sid)}}
	}
	dacl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{full(me, windows.TRUSTEE_IS_USER), full(system, windows.TRUSTEE_IS_WELL_KNOWN_GROUP)}, nil)
	if err != nil {
		return err
	}
	td := tokenDefaultDacl{DefaultDacl: dacl}
	if err := windows.SetTokenInformation(t, windows.TokenDefaultDacl,
		(*byte)(unsafe.Pointer(&td)), uint32(unsafe.Sizeof(td))); err != nil {
		return fmt.Errorf("token default DACL: %w", err)
	}
	return nil
}

// tokenDefaultDacl is TOKEN_DEFAULT_DACL, which x/sys/windows does not declare.
type tokenDefaultDacl struct{ DefaultDacl *windows.ACL }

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

// OwnerOf is path's owner as a person reads it ("DOMAIN\name (S-1-…)"), and whether OwnedByMe
// accepts it: this user, or the owner this process's token gives what it makes.
func OwnerOf(path string) (owner string, mine bool, err error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return "", false, err
	}
	o, _, err := sd.Owner()
	if err != nil {
		return "", false, err
	}
	if o == nil {
		return principalName(nil), false, nil
	}
	me, err := currentUserSID()
	if err != nil {
		return "", false, err
	}
	if windows.EqualSid(o, me) {
		return principalName(o), true, nil
	}
	if def, err := tokenDefaultOwner(); err == nil && windows.EqualSid(o, def) {
		return principalName(o), true, nil
	}
	return principalName(o), false, nil
}

// GiveToMe makes this user path's owner when it is owned by the owner this process's token gives
// what it makes and that is not the user: what an elevated administrator made belongs to
// BUILTIN\Administrators, which the same user's jk without elevation refuses as another's. Any
// other owner is left as it is.
func GiveToMe(path string) error {
	me, err := currentUserSID()
	if err != nil {
		return err
	}
	def, err := tokenDefaultOwner()
	if err != nil || windows.EqualSid(def, me) {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	if o, _, err := sd.Owner(); err != nil || o == nil || !windows.EqualSid(o, def) {
		return err
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, me, nil, nil, nil)
}
