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
)

// elevationChild is the de-elevated child of TestElevationFactsInTheDeElevatedChild: it makes a
// directory junction as itself (through cmd's mklink, as a tool would) and reports, one per
// line, whether it may follow only an administrator's junctions, what following its own junction
// gave, and what ElevatedOwner says of the directory its elevated parent made and of its own.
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
	fmt.Printf("follows-only-admin=%v\n", FollowsOnlyAdminJunctions())
	fmt.Printf("untrusted=%v err=%v\n", UntrustedJunction(err), err)
	fmt.Printf("parent's=%s\n", ElevatedOwner(filepath.Join(dir, "target")))
	fmt.Printf("own=%s\n", ElevatedOwner(own))
	return 0
}

// What an elevated client's unelevated jkd meets (transport's spawn): in an ssh login, which
// enforces redirection trust and passes it on, it may follow only the junctions an administrator
// made, so its own junction is refused with ERROR_UNTRUSTED_MOUNT_POINT; outside one (a desktop
// terminal, a hosted runner) it follows it. A directory the elevated parent made belongs to
// BUILTIN\Administrators, which ElevatedOwner names to the child with the icacls remedy and to
// the elevated parent not at all; the child's own directory is its own.
func TestElevationFactsInTheDeElevatedChild(t *testing.T) {
	if !IsElevated() {
		t.Skip("requires an elevated Windows session")
	}
	if FollowsOnlyAdminJunctions() {
		t.Error("an elevated process follows an administrator's junctions, which are its own")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if why := ElevatedOwner(target); why != "" {
		t.Errorf("ElevatedOwner in the elevated parent: %q", why)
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
	t.Logf("redirection trust enforced here: %v; the child said:\n%s", RedirectionTrustEnforced(), got)
	if RedirectionTrustEnforced() {
		if !strings.Contains(got, "follows-only-admin=true\n") || !strings.Contains(got, "untrusted=true ") {
			t.Errorf("in an ssh login the child may not follow its own junction, and says so:\n%s", got)
		}
	} else if !strings.Contains(got, "follows-only-admin=false\n") || !strings.Contains(got, "untrusted=false err=<nil>\n") {
		t.Errorf("outside an ssh login the child follows its own junction:\n%s", got)
	}
	for _, w := range []string{`parent's=` + target + ` belongs to BUILTIN\Administrators`, "jkd runs unelevated", `icacls "` + target + `" /setowner "`, "/t /c /q\n", "own=\n"} {
		if !strings.Contains(got, w) {
			t.Errorf("the child's ElevatedOwner lacks %q:\n%s", w, got)
		}
	}
}
