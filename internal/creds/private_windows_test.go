package creds

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"jumpkick.build/jk/internal/osfile"
)

// On Windows a login file another principal may read is refused, as a POSIX file with group or
// other bits is (ticket JK-7K5F2); an owner-only one is read.
func TestLoginReadableByOthersIsRefusedWindows(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "repo.example")
	if err := os.WriteFile(f, []byte("bearer\nsecret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := osfile.MakeOwnerOnly(f, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err := (Store{Dir: dir}).read(f, "", ""); errors.Is(err, ErrInsecure) {
		t.Fatalf("an owner-only login: %v", err)
	}
	if _, _, err := (ForgeStore{Dir: dir}).Read("repo.example"); errors.Is(err, ErrInsecure) {
		t.Fatalf("an owner-only forge login: %v", err)
	}
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	users, _ := windows.StringToSid("S-1-5-32-545") // BUILTIN\Users
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{
		{AccessPermissions: windows.GENERIC_ALL, AccessMode: windows.GRANT_ACCESS,
			Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_USER, TrusteeValue: windows.TrusteeValueFromSID(tu.User.Sid)}},
		{AccessPermissions: 0x120089, AccessMode: windows.GRANT_ACCESS, // Read
			Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_ALIAS, TrusteeValue: windows.TrusteeValueFromSID(users)}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(f, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := (Store{Dir: dir}).read(f, "", ""); !errors.Is(err, ErrInsecure) || !strings.Contains(err.Error(), "S-1-5-32-545") {
		t.Errorf("a login BUILTIN\\Users may read: %v", err)
	}
	if _, _, err := (ForgeStore{Dir: dir}).Read("repo.example"); !errors.Is(err, ErrInsecure) {
		t.Errorf("a forge login BUILTIN\\Users may read: %v", err)
	}
}
