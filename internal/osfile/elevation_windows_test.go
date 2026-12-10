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

// homeChild is the unelevated child of TestHomeSharedAcrossElevations. In each home its elevated
// parent filled it reads, replaces (a rename over the file, as every atomic write of jk's is),
// deletes and adds files, follows the parent's junction, and says what ElevatedOwner says of the
// directories the parent made; one line each, key=value, "ok" when it went.
func homeChild() int {
	say := func(k string, err error) {
		v := "ok"
		if err != nil {
			v = err.Error()
		}
		fmt.Printf("%s=%s\n", k, v)
	}
	fmt.Printf("elevated=%v\n", IsElevated())
	for _, name := range []string{"profile", "private"} {
		home := filepath.Join(os.Getenv("JK_OSFILE_TEST_DIR"), name)
		_, err := os.ReadFile(filepath.Join(home, "elevated.txt"))
		say(name+".read", err)
		tmp := filepath.Join(home, "replace.txt.tmp")
		err = os.WriteFile(tmp, []byte("child\n"), 0o600)
		if err == nil {
			err = os.Rename(tmp, filepath.Join(home, "replace.txt"))
		}
		say(name+".replace", err)
		say(name+".delete", os.Remove(filepath.Join(home, "delete.txt")))
		say(name+".add-in-dir", os.WriteFile(filepath.Join(home, "dir", "child.txt"), []byte("child\n"), 0o600))
		say(name+".own", os.WriteFile(filepath.Join(home, "child-own.txt"), []byte("child\n"), 0o600))
		_, err = os.ReadDir(filepath.Join(home, "link"))
		say(name+".follow", err)
	}
	dir := os.Getenv("JK_OSFILE_TEST_DIR")
	own := filepath.Join(dir, "own")
	if err := os.Mkdir(own, 0o755); err != nil {
		fmt.Println("mkdir:", err)
		return 2
	}
	fmt.Printf("parent's=%s\n", ElevatedOwner(filepath.Join(dir, "profile", "dir")))
	fmt.Printf("admins'=%s\n", ElevatedOwner(filepath.Join(dir, "admins")))
	fmt.Printf("own=%s\n", ElevatedOwner(own))
	return 0
}

// A jk home is used by an elevated daemon and an unelevated one of the same user (Windows), and
// what the one writes the other reads, replaces and deletes: jk's home files keep the owner the
// writing token gives (BUILTIN\Administrators from a UAC elevated terminal or ssh login, the user
// on a hosted runner) and every one of them inherits a DACL entry granting the user full control,
// which both tokens hold, from the profile under which the home lies or from the owner-only DACL
// jk gives its private directories (MakeOwnerOnly). No label above Medium is put on what a High
// process makes, so the unelevated child may write it. In both kinds of home the unelevated child
// reads, replaces and deletes what this elevated process made, adds files in the directory it
// made, and this process in turn replaces and deletes what the child made.
//
// The junction this elevated process makes (as an elevated npm makes a workspace's links) this
// process follows, also where redirection trust is enforced (an ssh login, which follows only an
// administrator's junctions): the elevated daemon of an elevated ssh login follows its own tools'
// junctions. The child follows it too, since an administrator made it.
//
// ElevatedOwner names to the unelevated child, with the icacls remedy, a directory that belongs to
// BUILTIN\Administrators (git refuses such a repository to an unelevated process), and to the
// elevated parent nothing. Whether what this process makes is such a directory is its token's
// default owner (TokenOwner): the parent gives one directory to Administrators itself, which the
// child must name in every shape, and holds the one it made to what its default owner says.
func TestHomeSharedAcrossElevations(t *testing.T) {
	if !IsElevated() {
		t.Skip("requires an elevated Windows session")
	}
	dir := t.TempDir()
	profile, private := filepath.Join(dir, "profile"), filepath.Join(dir, "private")
	for _, d := range []string{profile, private} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := MakeOwnerOnly(private, true); err != nil {
		t.Fatal(err)
	}
	for _, home := range []string{profile, private} {
		for _, f := range []string{"elevated.txt", "replace.txt", "delete.txt"} {
			if err := os.WriteFile(filepath.Join(home, f), []byte("parent\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(home, "dir", "target"), 0o755); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(home, "link")
		if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", link, filepath.Join(home, "dir", "target")).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v %s", err, out)
		}
		if _, err := os.ReadDir(link); err != nil {
			t.Errorf("this elevated process does not follow the junction it made (redirection trust enforced: %v): %v", RedirectionTrustEnforced(), err)
		}
	}
	admins := filepath.Join(dir, "admins")
	if err := os.Mkdir(admins, 0o755); err != nil {
		t.Fatal(err)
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
	made := filepath.Join(profile, "elevated.txt")
	if owner := ownerOf(t, made); !windows.EqualSid(owner, def) {
		t.Fatalf("%s belongs to %s, not to this token's default owner %s", made, principalName(owner), principalName(def))
	}
	madeByAdmins := def.IsWellKnown(windows.WinBuiltinAdministratorsSid)
	for _, d := range []string{filepath.Join(profile, "dir"), admins} {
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
	cmd.Env = append(os.Environ(), testChildEnv+"=home", "JK_OSFILE_TEST_DIR="+dir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(tok)}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("unelevated child: %v\n%s", err, out)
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
		t.Fatalf("the child of DeElevatedToken runs elevated:\n%s", got)
	}
	for _, home := range []string{"profile", "private"} {
		for _, k := range []string{"read", "replace", "delete", "add-in-dir", "own", "follow"} {
			if v := said[home+"."+k]; v != "ok" {
				t.Errorf("the unelevated child in the %s home: %s: %s", home, k, v)
			}
		}
		h := filepath.Join(dir, home)
		if b, err := os.ReadFile(filepath.Join(h, "dir", "child.txt")); err != nil || string(b) != "child\n" {
			t.Errorf("the %s home: what the child added: %q %v", home, b, err)
		}
		tmp := filepath.Join(h, "child-own.txt.tmp")
		if err := os.WriteFile(tmp, []byte("parent\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, filepath.Join(h, "child-own.txt")); err != nil {
			t.Errorf("the %s home: replacing what the child made: %v", home, err)
		}
		if err := os.Remove(filepath.Join(h, "child-own.txt")); err != nil {
			t.Errorf("the %s home: deleting what the child made: %v", home, err)
		}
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
		named("parent's", filepath.Join(profile, "dir"))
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

// ElevatedOnly passes the label RestrictToElevated gives, which only an elevated process can give,
// and fails a file without it, whoever wrote it.
func TestElevatedOnly(t *testing.T) {
	dir := t.TempDir()
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	check := func(path string) error {
		f, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		return ElevatedOnly(f)
	}
	if err := check(plain); err == nil || !strings.Contains(err.Error(), "High integrity label") {
		t.Errorf("ElevatedOnly of a plain file: %v", err)
	}
	if !IsElevated() {
		return
	}
	labelled := filepath.Join(dir, "labelled")
	if err := os.WriteFile(labelled, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RestrictToElevated(labelled); err != nil {
		t.Fatal(err)
	}
	if err := check(labelled); err != nil {
		t.Errorf("ElevatedOnly of a file RestrictToElevated labelled: %v", err)
	}
}
