package transport

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// The daemon directory belongs to the user even when an elevated process made it (whose objects
// the Administrators group owns by default): the same user's jkd without elevation must accept it.
// Run elevated (an administrator's ssh session, CI's runner) this is the case that failed.
func TestPrivateDirOwnedByTheUser(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "daemon")
	if err := ensurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	tu, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	if me := tu.User.Sid; !windows.EqualSid(owner, me) {
		t.Fatalf("owner %v, want the user %v", owner, me)
	}
	if err := checkPrivateDir(dir); err != nil {
		t.Fatal(err)
	}
}
