package osfile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// grant gives path a protected DACL: this user full access, and sid the access and inheritance
// flags given.
func grant(t *testing.T, path string, sid string, mask uint32, mode windows.ACCESS_MODE, inherit uint32) {
	t.Helper()
	me, err := currentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	other, err := windows.StringToSid(sid)
	if err != nil {
		t.Fatal(err)
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{
		{AccessPermissions: windows.GENERIC_ALL, AccessMode: windows.GRANT_ACCESS, Inheritance: windows.NO_INHERITANCE,
			Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_USER, TrusteeValue: windows.TrusteeValueFromSID(me)}},
		{AccessPermissions: windows.ACCESS_MASK(mask), AccessMode: mode, Inheritance: inherit,
			Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_WELL_KNOWN_GROUP, TrusteeValue: windows.TrusteeValueFromSID(other)}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

const (
	everyone           = "S-1-1-0"
	authenticatedUsers = "S-1-5-11"
	fileModify         = 0x1301BF // what Explorer's "Modify" grants
	fileRead           = 0x120089 // "Read"
)

// A file whose ACL lets another principal write it is open to others, and the refusal names the
// file and the principal; read access counts only when every right does.
func TestOpenToOthersNamesThePrincipal(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "list.toml")
	if err := os.WriteFile(f, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := MakeOwnerOnly(f, false); err != nil {
		t.Fatal(err)
	}
	if err := OpenToOthers(f, ReadAccess|WriteAccess); err != nil {
		t.Fatalf("an owner-only file: %v", err)
	}

	grant(t, f, everyone, fileModify, windows.GRANT_ACCESS, windows.NO_INHERITANCE)
	err := OpenToOthers(f, WriteAccess)
	var oe *OpenError
	if !errors.As(err, &oe) || oe.Owner || !strings.Contains(oe.Principal, everyone) || oe.Path != f {
		t.Fatalf("Everyone: Modify: %v", err)
	}
	if !strings.Contains(err.Error(), f) || !strings.Contains(err.Error(), everyone) {
		t.Errorf("message: %v", err)
	}

	grant(t, f, authenticatedUsers, fileRead, windows.GRANT_ACCESS, windows.NO_INHERITANCE)
	if err := OpenToOthers(f, WriteAccess); err != nil {
		t.Errorf("Authenticated Users: Read is no write: %v", err)
	}
	if err := OpenToOthers(f, ReadAccess|WriteAccess); err == nil || !strings.Contains(err.Error(), authenticatedUsers) {
		t.Errorf("Authenticated Users: Read is access: %v", err)
	}

	// A deny entry grants nothing.
	grant(t, f, everyone, fileModify, windows.DENY_ACCESS, windows.NO_INHERITANCE)
	if err := OpenToOthers(f, ReadAccess|WriteAccess); err != nil {
		t.Errorf("a deny entry: %v", err)
	}
}

// An inherit-only entry applies to what is made inside a directory, not to the directory; once a
// file is made there it applies to the file.
func TestOpenToOthersInheritOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	grant(t, dir, authenticatedUsers, fileModify, windows.GRANT_ACCESS, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT|windows.INHERIT_ONLY)
	if err := OpenToOthers(dir, WriteAccess); err != nil {
		t.Errorf("an inherit-only entry: %v", err)
	}
	f := filepath.Join(dir, "list.toml")
	if err := os.WriteFile(f, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := OpenToOthers(f, WriteAccess); err == nil || !strings.Contains(err.Error(), authenticatedUsers) {
		t.Errorf("a file inheriting Authenticated Users: Modify: %v", err)
	}
}

// MkdirPrivate leaves a directory nothing else can reach, and a directory under one that grants
// Authenticated Users modify (as C:\ does what is made under it) inherits none of it.
func TestMkdirPrivate(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "home")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	grant(t, parent, authenticatedUsers, fileModify, windows.GRANT_ACCESS, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT)
	state := filepath.Join(parent, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := OpenToOthers(state, WriteAccess); err == nil {
		t.Fatal("the test's parent passes nothing on")
	}
	if err := MkdirPrivate(state); err != nil {
		t.Fatal(err)
	}
	if err := OpenToOthers(state, ReadAccess|WriteAccess); err != nil {
		t.Errorf("after MkdirPrivate: %v", err)
	}
	if err := OwnedByMe(state); err != nil {
		t.Error(err)
	}
	f := filepath.Join(state, "list.toml")
	if err := os.WriteFile(f, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := OpenToOthers(f, ReadAccess|WriteAccess); err != nil {
		t.Errorf("a file made in it: %v", err)
	}
	if adv := OwnerOnlyAdvice(state); !strings.Contains(adv, "icacls") || !strings.Contains(adv, "(OI)(CI)F") {
		t.Errorf("advice %q", adv)
	}
}
