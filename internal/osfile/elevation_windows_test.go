//go:build windows

package osfile

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

// elevationChild is the de-elevated child of TestElevationFactsInTheDeElevatedChild: it makes a
// directory junction as itself (through cmd's mklink, as a tool would) and reports, one per
// line, whether it runs elevated, whether it may follow only an administrator's junctions, what
// following its own junction gave, and what ElevatedOwner says of the directory its elevated
// parent made, of the one the parent gave to BUILTIN\Administrators, and of its own.
func elevationChild() int {
	dir := os.Getenv("JK_OSFILE_TEST_DIR")
	link, own := filepath.Join(dir, "own-junction"), filepath.Join(dir, "own")
	if err := os.Mkdir(own, 0o755); err != nil {
		fmt.Println("mkdir:", err)
		return 2
	}
	if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", link, filepath.Join(dir, "target")).CombinedOutput(); err != nil {
		fmt.Printf("mklink: %v %s\n", err, out)
		return 3
	}
	_, err := os.ReadDir(link)
	fmt.Printf("elevated=%v\n", IsElevated())
	fmt.Printf("follows-only-admin=%v\n", FollowsOnlyAdminJunctions())
	fmt.Printf("untrusted=%v err=%v\n", UntrustedJunction(err), err)
	fmt.Printf("parent's=%s\n", ElevatedOwner(filepath.Join(dir, "target")))
	fmt.Printf("admins'=%s\n", ElevatedOwner(filepath.Join(dir, "admins")))
	fmt.Printf("own=%s\n", ElevatedOwner(own))
	return 0
}

// What an elevated client's unelevated jkd meets (transport's spawn), in every elevated shape: an
// ssh login (redirection trust enforced, passed on), a desktop terminal and a hosted runner (not
// enforced). Where it is enforced the child may follow only the junctions an administrator made,
// so its own junction is refused with ERROR_UNTRUSTED_MOUNT_POINT; elsewhere it follows it.
//
// ElevatedOwner names to the unelevated child, with the icacls remedy, a directory that belongs to
// BUILTIN\Administrators (what an elevated terminal of a UAC desktop makes), and to the elevated
// parent nothing. Whether what this elevated process makes is such a directory is its token's
// default owner (TokenOwner): BUILTIN\Administrators in a UAC elevated terminal or ssh login, the
// user on a hosted runner, whose directory git and ElevatedOwner then take as the user's. So the
// parent gives one directory to Administrators itself, which the child must name in every shape,
// and holds the one it made as it is to what its default owner says. The child's own directory is
// its own.
func TestElevationFactsInTheDeElevatedChild(t *testing.T) {
	if !IsElevated() {
		t.Skip("requires an elevated Windows session")
	}
	if FollowsOnlyAdminJunctions() {
		t.Error("an elevated process follows an administrator's junctions, which are its own")
	}
	dir := t.TempDir()
	target, admins := filepath.Join(dir, "target"), filepath.Join(dir, "admins")
	for _, d := range []string{target, admins} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(admins, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, administrators, nil, nil, nil); err != nil {
		t.Fatalf("give %s to BUILTIN\\Administrators: %v", admins, err)
	}
	def, err := tokenDefaultOwner()
	if err != nil {
		t.Fatal(err)
	}
	if owner := ownerOf(t, target); !windows.EqualSid(owner, def) {
		t.Fatalf("%s belongs to %s, not to this token's default owner %s", target, principalName(owner), principalName(def))
	}
	madeByAdmins := def.IsWellKnown(windows.WinBuiltinAdministratorsSid)
	for _, d := range []string{target, admins} {
		if why := ElevatedOwner(d); why != "" {
			t.Errorf("ElevatedOwner in the elevated parent: %q", why)
		}
	}
	tok, err := DeElevatedToken()
	if err != nil || tok == 0 {
		t.Fatalf("DeElevatedToken: %v %v", tok, err)
	}
	defer tok.Close()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), testChildEnv+"=elevation", "JK_OSFILE_TEST_DIR="+dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(tok)}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("de-elevated child: %v\n%s", err, out)
	}
	got := strings.ReplaceAll(string(out), "\r", "")
	said := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(got, "\n"), "\n") {
		k, v, _ := strings.Cut(line, "=")
		said[k] = v
	}
	t.Logf("redirection trust enforced here: %v; this token's default owner: %s; the child said:\n%s",
		RedirectionTrustEnforced(), principalName(def), got)

	if said["elevated"] != "false" {
		t.Errorf("the child of DeElevatedToken runs elevated:\n%s", got)
	}
	if RedirectionTrustEnforced() {
		if said["follows-only-admin"] != "true" || !strings.HasPrefix(said["untrusted"], "true ") {
			t.Errorf("where redirection trust is enforced the child may not follow its own junction, and says so:\n%s", got)
		}
	} else if said["follows-only-admin"] != "false" || said["untrusted"] != "false err=<nil>" {
		t.Errorf("where redirection trust is not enforced the child follows its own junction:\n%s", got)
	}
	named := func(line, path string) {
		t.Helper()
		for _, w := range []string{path + ` belongs to BUILTIN\Administrators`, "jkd runs unelevated", `icacls "` + path + `" /setowner "`} {
			if !strings.Contains(said[line], w) {
				t.Errorf("the child's ElevatedOwner of %s lacks %q:\n%s", path, w, got)
			}
		}
		if !strings.HasSuffix(said[line], "/t /c /q") {
			t.Errorf("the child's ElevatedOwner of %s does not end with the remedy's flags:\n%s", path, got)
		}
	}
	named("admins'", admins)
	if madeByAdmins {
		named("parent's", target)
	} else if said["parent's"] != "" {
		t.Errorf("what this elevated process made belongs to %s, not Administrators, yet the child's ElevatedOwner names it:\n%s", principalName(def), got)
	}
	if said["own"] != "" {
		t.Errorf("the child's ElevatedOwner names its own directory:\n%s", got)
	}
}

// ownerOf is path's owner.
func ownerOf(t *testing.T, path string) *windows.SID {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		t.Fatal(err)
	}
	return owner
}
