package osfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// openOwnChild starts a child of this test binary and opens it by pid with the rights a process
// tree needs (a job object's assignment, a kill): a de-elevated token whose default DACL still
// granted only the Administrators group (deny-only in it) would make the process it starts
// unreachable by pid to itself.
func openOwnChild() int {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), testChildEnv+"=sleep")
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "start:", err)
		return 6
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
	if err != nil {
		fmt.Fprintln(os.Stderr, "OpenProcess(own child):", err)
		return 7
	}
	windows.CloseHandle(h)
	return 0
}

const testChildEnv = "JK_OSFILE_TEST_CHILD"

func TestMain(m *testing.M) {
	switch os.Getenv(testChildEnv) {
	case "probe":
	case "sleep":
		time.Sleep(20 * time.Second)
		os.Exit(0)
	case "open-child":
		os.Exit(openOwnChild())
	case "elevation":
		os.Exit(elevationChild())
	default:
		os.Exit(m.Run())
	}
	if IsElevated() {
		fmt.Fprintln(os.Stderr, "child is still elevated")
		os.Exit(2)
	}
	secret := os.Getenv("JK_OSFILE_TEST_SECRET")
	outFile := os.Getenv("JK_OSFILE_TEST_OUT")
	if _, err := os.ReadFile(secret); !errors.Is(err, fs.ErrPermission) {
		fmt.Fprintf(os.Stderr, "ReadFile(%s) = %v, want permission error\n", secret, err)
		os.Exit(3)
	}
	if err := os.Remove(secret); err != nil {
		fmt.Fprintf(os.Stderr, "Remove(%s) = %v, want nil\n", secret, err)
		os.Exit(4)
	}
	if err := os.WriteFile(outFile, []byte("ok\n"), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "WriteFile(%s) = %v\n", outFile, err)
		os.Exit(5)
	}
	os.Exit(0)
}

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

// When running elevated (an administrator's OpenSSH session, elevated terminal or CI runner),
// RestrictToElevated keeps ownership on the user SID while blocking Medium-integrity reads via
// High NO_READ_UP (yet still allowing stale cleanup), and DeElevatedToken spawns a Medium-integrity
// child whose new files belong to the user rather than BUILTIN\Administrators.
func TestDeElevatedTokenAndHighLabel(t *testing.T) {
	if !IsElevated() {
		t.Skip("requires an elevated Windows session")
	}
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	if err := os.WriteFile(secret, []byte("top-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RestrictToElevated(secret); err != nil {
		t.Fatal(err)
	}
	me, err := currentUserSID()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(secret, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	owner, _, err := sd.Owner()
	if err != nil || !windows.EqualSid(owner, me) {
		t.Fatalf("secret owner %v (%v), want user %v", owner, err, me)
	}
	if b, err := os.ReadFile(secret); err != nil || string(b) != "top-secret\n" {
		t.Fatalf("elevated parent ReadFile: %q %v", b, err)
	}

	tok, err := DeElevatedToken()
	if err != nil {
		t.Fatal(err)
	}
	if tok == 0 {
		t.Fatal("DeElevatedToken returned 0 while elevated")
	}
	defer tok.Close()

	outFile := filepath.Join(dir, "child.txt")
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(),
		testChildEnv+"=probe",
		"JK_OSFILE_TEST_SECRET="+secret,
		"JK_OSFILE_TEST_OUT="+outFile,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(tok)}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("de-elevated child failed: %v\n%s", err, out)
	}
	sd2, err := windows.GetNamedSecurityInfo(outFile, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	childOwner, _, err := sd2.Owner()
	if err != nil || !windows.EqualSid(childOwner, me) {
		t.Fatalf("child file owner %v (%v), want user %v", childOwner, err, me)
	}
}

// A process started with the de-elevated token can open by pid the processes it starts itself
// (jkd puts each child in a job object that way, and a client stops jkd by pid).
func TestDeElevatedChildOpensItsOwnChildren(t *testing.T) {
	if !IsElevated() {
		t.Skip("requires an elevated Windows session")
	}
	tok, err := DeElevatedToken()
	if err != nil {
		t.Fatal(err)
	}
	defer tok.Close()
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), testChildEnv+"=open-child")
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(tok)}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("de-elevated child: %v\n%s", err, out)
	}
}
