package trust

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"jumpkick.build/jk/internal/osfile"
)

// setACL gives path a protected DACL: this user full access and sid the access given (inherited
// by what is made inside when inherit).
func setACL(t *testing.T, path, sid string, mask uint32, inherit bool) {
	t.Helper()
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	other, err := windows.StringToSid(sid)
	if err != nil {
		t.Fatal(err)
	}
	inh := uint32(windows.NO_INHERITANCE)
	if inherit {
		inh = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{
		{AccessPermissions: windows.GENERIC_ALL, AccessMode: windows.GRANT_ACCESS, Inheritance: inh,
			Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_USER, TrusteeValue: windows.TrusteeValueFromSID(tu.User.Sid)}},
		{AccessPermissions: windows.ACCESS_MASK(mask), AccessMode: windows.GRANT_ACCESS, Inheritance: inh,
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

const modify = 0x1301BF // Explorer's "Modify"

// On Windows a trust list (or its directory) whose ACL lets another principal write it trusts
// nothing, and the refusal names the file and the principal; a list jk saved under a home that
// grants Authenticated Users modify (a home outside the profile inherits that from C:\) is
// owner-only and trusted (ticket JK-7K5F2).
func TestTrustListsOthersCouldWriteAreRefusedWindows(t *testing.T) {
	home := t.TempDir()
	setACL(t, home, "S-1-5-11", modify, true) // Authenticated Users, as C:\ passes it on
	state := filepath.Join(home, "state")

	p, err := LoadPlugins(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Add("sha256:" + hexA); err != nil {
		t.Fatal(err)
	}
	s, err := Load(state)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add("https://example.com/"); err != nil {
		t.Fatal(err)
	}
	if p, err := LoadPlugins(state); err != nil || !p.Trusted("sha256:"+hexA) {
		t.Fatalf("a list jk saved under a broad home: %v", err)
	}
	if _, err := Load(state); err != nil {
		t.Fatalf("a source list jk saved under a broad home: %v", err)
	}

	// Everyone: Modify on the list itself.
	for _, name := range []string{PluginsFileName, FileName} {
		setACL(t, filepath.Join(state, name), "S-1-1-0", modify, false)
	}
	for name, load := range map[string]func() error{
		PluginsFileName: func() error { _, err := LoadPlugins(state); return err },
		FileName:        func() error { _, err := Load(state); return err },
	} {
		err := load()
		if err == nil || !strings.Contains(err.Error(), filepath.Join(state, name)) || !strings.Contains(err.Error(), "S-1-1-0") ||
			!strings.Contains(err.Error(), "jk trusts nothing") || !strings.Contains(err.Error(), "icacls") {
			t.Errorf("%s granted Everyone: Modify: %v", name, err)
		}
	}

	// The list private again, its directory open.
	for _, name := range []string{PluginsFileName, FileName} {
		if err := os.Remove(filepath.Join(state, name)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Add("sha256:" + strings.Repeat("b", 64)); err != nil { // saved again
		t.Fatal(err)
	}
	setACL(t, state, "S-1-5-11", modify, false)
	// The list's access was inherited and went with the directory's: it gets its own.
	if err := osfile.MakeOwnerOnly(filepath.Join(state, PluginsFileName), false); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPlugins(state); err == nil || !strings.Contains(err.Error(), "S-1-5-11") || !strings.Contains(err.Error(), state) {
		t.Errorf("a list in a directory Authenticated Users may write: %v", err)
	}
}
