package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
)

// spec is a unit with a home, an executable and an environment that need escaping.
func spec(home string) Spec {
	return Spec{
		Home:      home,
		Exe:       "/opt/My Tools/jk",
		Args:      []string{"daemon", "run", "--home", home, "--idle-timeout", "0"},
		Supervise: []string{"daemon", "supervise", "--home", home, "--idle-timeout", "0"},
		Env:       []string{"JK_HOME=" + home, `JK_PACKS=/p/a b`, "PATH=/usr/bin:/bin", `LC_X=50% "q" $V\x`},
		Log:       home + "/daemon/jkd.log",
		User:      `DOM\me`,
	}
}

func manager(t *testing.T, name string, run Runner) *Manager {
	t.Helper()
	m, err := New(name, t.TempDir(), run, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestID(t *testing.T) {
	a, b := ID("/home/u/.jk"), ID("/var/tmp/other home")
	if len(a) != 12 || a == b {
		t.Fatalf("ids %q %q", a, b)
	}
	if ID("/home/u/.jk") != a {
		t.Fatal("not stable")
	}
	for _, name := range []string{Systemd, Launchd, TaskScheduler} {
		m := manager(t, name, nil)
		u1, u2 := m.Unit("/home/u/.jk"), m.Unit("/var/tmp/other home")
		if u1.Name == u2.Name || u1.File == u2.File || !strings.Contains(u1.Name, a) {
			t.Errorf("%s: two homes collide: %+v %+v", name, u1, u2)
		}
	}
}

func TestRenderSystemd(t *testing.T) {
	home := "/var/tmp/my home/.jk"
	got := manager(t, Systemd, nil).Render(spec(home))
	want := `[Unit]
Description=JumpKick daemon (jkd) for /var/tmp/my home/.jk

[Service]
Type=simple
ExecStart="/opt/My Tools/jk" "daemon" "run" "--home" "/var/tmp/my home/.jk" "--idle-timeout" "0"
Environment="JK_HOME=/var/tmp/my home/.jk"
Environment="JK_PACKS=/p/a b"
Environment="PATH=/usr/bin:/bin"
Environment="LC_X=50%% \"q\" $V\\x"
Restart=on-failure
RestartSec=2
KillMode=mixed
TimeoutStopSec=30

[Install]
WantedBy=default.target
`
	if got != want {
		t.Fatalf("unit:\n%s\nwant:\n%s", got, want)
	}
	// In a command line $ and % are expanded by systemd: both are doubled.
	if q := systemdQuote(`a$b%c"d\e`, true); q != `"a$$b%%c\"d\\e"` {
		t.Fatalf("quote %s", q)
	}
}

func TestRenderLaunchd(t *testing.T) {
	home := "/Users/me/my <home>/.jk"
	m := manager(t, Launchd, nil)
	got := m.Render(spec(home))
	// It is well-formed XML, and the values come back as written.
	var plist struct {
		Dict struct {
			Inner []string `xml:",any"`
		} `xml:"dict"`
	}
	if err := xml.Unmarshal([]byte(stripDoctype(got)), &plist); err != nil {
		t.Fatalf("not XML: %v\n%s", err, got)
	}
	for _, want := range []string{
		"<key>Label</key>\n\t<string>" + m.Unit(home).Name + "</string>",
		"<string>/opt/My Tools/jk</string>",
		"<string>daemon</string>\n\t\t<string>run</string>",
		"<string>/Users/me/my &lt;home&gt;/.jk</string>",
		"<key>LC_X</key><string>50% &#34;q&#34; $V\\x</string>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<key>KeepAlive</key>\n\t<dict>\n\t\t<key>SuccessfulExit</key><false/>\n\t</dict>",
		"<key>StandardErrorPath</key>\n\t<string>/Users/me/my &lt;home&gt;/.jk/daemon/jkd.log</string>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("plist lacks %q:\n%s", want, got)
		}
	}
	if !strings.HasPrefix(m.Unit(home).Name, "build.jumpkick.jkd.") || !strings.HasSuffix(m.Unit(home).File, m.Unit(home).Name+".plist") {
		t.Errorf("unit %+v", m.Unit(home))
	}
}

func stripDoctype(s string) string {
	i := strings.Index(s, "<!DOCTYPE")
	j := strings.Index(s[i:], ">")
	return s[:i] + s[i+j+1:]
}

func TestRenderTaskScheduler(t *testing.T) {
	home := `C:\Users\me\my home\.jk`
	s := spec(home)
	s.Exe = `C:\Program Files\JumpKick\jk.exe`
	m := manager(t, TaskScheduler, nil)
	got := m.Render(s)
	var task struct {
		Settings struct {
			Restart struct {
				Interval string
				Count    int
			} `xml:"RestartOnFailure"`
			Limit string `xml:"ExecutionTimeLimit"`
		}
		Triggers struct {
			Logon struct{ UserId string } `xml:"LogonTrigger"`
		}
		Actions struct {
			Exec struct{ Command, Arguments string }
		}
		URI string `xml:"RegistrationInfo>URI"`
	}
	// encoding/xml refuses a UTF-16 declaration on a Go string; the body is what is checked.
	if err := xml.Unmarshal([]byte(strings.Replace(got, `encoding="UTF-16"`, `encoding="UTF-8"`, 1)), &task); err != nil {
		t.Fatalf("not XML: %v\n%s", err, got)
	}
	if task.Settings.Restart.Interval != "PT1M" || task.Settings.Restart.Count != 999 || task.Settings.Limit != "PT0S" {
		t.Errorf("restart settings %+v", task.Settings)
	}
	if task.Triggers.Logon.UserId != `DOM\me` || task.URI != m.Unit(home).Name {
		t.Errorf("trigger %+v uri %q", task.Triggers, task.URI)
	}
	if task.Actions.Exec.Command != `%SystemRoot%\System32\conhost.exe` {
		t.Errorf("command %q", task.Actions.Exec.Command)
	}
	if want := `--headless "C:\Program Files\JumpKick\jk.exe" daemon supervise --home "C:\Users\me\my home\.jk" --idle-timeout 0`; task.Actions.Exec.Arguments != want {
		t.Errorf("arguments %q, want %q", task.Actions.Exec.Arguments, want)
	}
	if strings.Contains(got, "JK_PACKS") {
		t.Error("a task has no environment, yet one was written")
	}
	// The file is UTF-16LE with a BOM.
	b := schtasks{}.encode("<a>é</a>")
	if b[0] != 0xFF || b[1] != 0xFE || len(b) != 2+2*8 {
		t.Fatalf("encoding % x", b)
	}
	u := make([]uint16, (len(b)-2)/2)
	for i := range u {
		u[i] = uint16(b[2+2*i]) | uint16(b[3+2*i])<<8
	}
	if string(utf16.Decode(u)) != "<a>é</a>" {
		t.Fatal("round trip")
	}
}

func TestWinQuote(t *testing.T) {
	for in, want := range map[string]string{
		"plain":          "plain",
		"":               `""`,
		"a b":            `"a b"`,
		`C:\a b\`:        `"C:\a b\\"`,
		`say "hi"`:       `"say \"hi\""`,
		`back\"slash`:    `"back\\\"slash"`,
		`C:\no\spaces\x`: `C:\no\spaces\x`,
	} {
		if got := winQuote(in); got != want {
			t.Errorf("winQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestCommands(t *testing.T) {
	home := "/h/.jk"
	cases := []struct {
		manager string
		verb    string
		want    []string
	}{
		{Systemd, "install", []string{"systemctl --user daemon-reload", "systemctl --user enable --now jkd-" + ID(home) + ".service"}},
		{Systemd, "stop", []string{"systemctl --user stop jkd-" + ID(home) + ".service"}},
		{Systemd, "restart", []string{"systemctl --user restart jkd-" + ID(home) + ".service"}},
		{Systemd, "uninstall", []string{"systemctl --user disable --now jkd-" + ID(home) + ".service", "systemctl --user daemon-reload"}},
		{Launchd, "install", []string{"launchctl bootout gui/501/build.jumpkick.jkd." + ID(home), "launchctl bootstrap gui/501 <file>"}},
		{Launchd, "start", []string{"launchctl bootstrap gui/501 <file>", "launchctl kickstart gui/501/build.jumpkick.jkd." + ID(home)}},
		{Launchd, "stop", []string{"launchctl bootout gui/501/build.jumpkick.jkd." + ID(home)}},
		{Launchd, "restart", []string{"launchctl bootstrap gui/501 <file>", "launchctl kickstart -k gui/501/build.jumpkick.jkd." + ID(home)}},
		{TaskScheduler, "install", []string{`schtasks /Create /TN \JumpKick\jkd-` + ID(home) + ` /XML <file> /F`, `schtasks /End /TN \JumpKick\jkd-` + ID(home), `schtasks /Run /TN \JumpKick\jkd-` + ID(home)}},
		{TaskScheduler, "stop", []string{`schtasks /End /TN \JumpKick\jkd-` + ID(home)}},
		{TaskScheduler, "restart", []string{`schtasks /End /TN \JumpKick\jkd-` + ID(home), `schtasks /Run /TN \JumpKick\jkd-` + ID(home)}},
		{TaskScheduler, "uninstall", []string{`schtasks /End /TN \JumpKick\jkd-` + ID(home), `schtasks /Delete /TN \JumpKick\jkd-` + ID(home) + ` /F`}},
	}
	for _, c := range cases {
		t.Run(c.manager+"/"+c.verb, func(t *testing.T) {
			m := manager(t, c.manager, nil)
			if l, ok := m.b.(launchd); ok {
				l.uid = 501
				m.b = l
			}
			var got []string
			for _, cmd := range m.Commands(home)[c.verb] {
				got = append(got, strings.ReplaceAll(cmd.String(), m.Unit(home).File, "<file>"))
			}
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

func TestParseState(t *testing.T) {
	fail := errors.New("exit 3")
	cases := []struct {
		b    backend
		out  string
		err  error
		want string
	}{
		{systemd{}, "active\n", nil, StateActive},
		{systemd{}, "inactive\n", fail, StateInactive},
		{systemd{}, "failed\n", fail, StateFailed},
		{systemd{}, "activating\n", fail, StateStarting},
		{systemd{}, "", fail, StateUnknown},
		{launchd{}, "gui/501/x = {\n\tactive count = 1\n\tstate = running\n}", nil, StateActive},
		{launchd{}, "gui/501/x = {\n\tstate = not running\n}", nil, StateInactive},
		{launchd{}, "Could not find service", fail, StateInactive},
		{schtasks{}, `"\JumpKick\jkd-1","N/A","Running"` + "\r\n", nil, StateActive},
		{schtasks{}, `"\JumpKick\jkd-1","N/A","Ready"`, nil, StateInactive},
		{schtasks{}, "ERROR: not found", fail, StateUnknown},
	}
	for _, c := range cases {
		if got := c.b.parseState([]byte(c.out), c.err); got != c.want {
			t.Errorf("%s %q: %s, want %s", c.b.manager(), c.out, got, c.want)
		}
	}
}

// fakeRunner records the commands and fails those whose line starts with a prefix in fail.
type fakeRunner struct {
	ran  []string
	fail map[string]bool
}

func (f *fakeRunner) run(_ context.Context, name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	f.ran = append(f.ran, line)
	for p := range f.fail {
		if strings.HasPrefix(line, p) {
			return []byte("boom"), errors.New("exit 1")
		}
	}
	return []byte("active\n"), nil
}

func TestInstallUninstall(t *testing.T) {
	f := &fakeRunner{}
	m := manager(t, Systemd, f.run)
	home := t.TempDir()
	if _, ok := m.Installed(home); ok {
		t.Fatal("installed before install")
	}
	u, err := m.Install(context.Background(), spec(home))
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(u.File)
	// Windows has no mode bits: the file's protection there is its DACL (transport.WriteOwnerOnly).
	if err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("unit file %v %v", fi, err)
	}
	if _, ok := m.Installed(home); !ok {
		t.Fatal("not installed after install")
	}
	if s := m.State(context.Background(), home); s != StateActive {
		t.Fatalf("state %s", s)
	}
	if _, err := m.Uninstall(context.Background(), home); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(u.File); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unit file left: %v", err)
	}
	want := "systemctl --user daemon-reload|systemctl --user enable --now " + u.Name + "|systemctl --user is-active " + u.Name +
		"|systemctl --user disable --now " + u.Name + "|systemctl --user daemon-reload"
	if got := strings.Join(f.ran, "|"); got != want {
		t.Fatalf("ran %s\nwant %s", got, want)
	}

	// A failing command fails the step with its output; a MayFail one does not.
	f2 := &fakeRunner{fail: map[string]bool{"systemctl --user enable": true}}
	m2 := manager(t, Systemd, f2.run)
	if _, err := m2.Install(context.Background(), spec(home)); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("install with a failing enable: %v", err)
	}
	f3 := &fakeRunner{fail: map[string]bool{"launchctl bootout": true}}
	m3 := manager(t, Launchd, f3.run)
	if _, err := m3.Install(context.Background(), spec(home)); err != nil {
		t.Fatalf("a bootout of a job not loaded failed the install: %v", err)
	}
}

// An install the manager refuses leaves what was there: no unit file, or the unit installed before.
func TestFailedInstallIsUndone(t *testing.T) {
	for name, refused := range map[string]string{Systemd: "systemctl --user enable", Launchd: "launchctl bootstrap", TaskScheduler: "schtasks /Create"} {
		t.Run(name, func(t *testing.T) {
			f := &fakeRunner{fail: map[string]bool{refused: true}}
			m, home := manager(t, name, f.run), t.TempDir()
			if _, err := m.Install(t.Context(), spec(home)); err == nil || !strings.Contains(err.Error(), "boom") {
				t.Fatalf("a refused install: %v", err)
			}
			if u, ok := m.Installed(home); ok {
				t.Errorf("the refused install left %s", u.File)
			}
			f.fail = nil
			u, err := m.Install(t.Context(), spec(home))
			if err != nil {
				t.Fatal(err)
			}
			first, err := os.ReadFile(u.File)
			if err != nil {
				t.Fatal(err)
			}
			f.fail = map[string]bool{refused: true}
			other := spec(home)
			other.Exe = "/opt/other/jk"
			if _, err := m.Install(t.Context(), other); err == nil {
				t.Fatal("a refused reinstall succeeded")
			}
			if now, err := os.ReadFile(u.File); err != nil || !bytes.Equal(now, first) {
				t.Errorf("the refused reinstall left (%v)\n%s\nwant the first install's\n%s", err, now, first)
			}
		})
	}
}

func TestDryRunHook(t *testing.T) {
	dry := t.TempDir()
	env := map[string]string{EnvDryRun: dry, "HOME": "/nonexistent-real-home"}
	m, err := New(Systemd, "", nil, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	u, err := m.Install(context.Background(), spec(home))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(u.File) != dry {
		t.Fatalf("unit written to %s, not the dry-run directory", u.File)
	}
	if err := m.Stop(context.Background(), home); err != nil {
		t.Fatal(err)
	}
	if s := m.State(context.Background(), home); s != StateUnknown {
		t.Fatalf("dry-run state %s", s)
	}
	log, err := os.ReadFile(filepath.Join(dry, "commands.log"))
	if err != nil {
		t.Fatal(err)
	}
	want := "systemctl --user daemon-reload\nsystemctl --user enable --now " + u.Name + "\nsystemctl --user stop " + u.Name + "\nsystemctl --user is-active " + u.Name + "\n"
	if string(log) != want {
		t.Fatalf("log:\n%s\nwant:\n%s", log, want)
	}
}

func TestDefaultDir(t *testing.T) {
	abs := t.TempDir() // XDG_CONFIG_HOME counts only when absolute, and /x is not on Windows
	cases := []struct {
		manager string
		env     map[string]string
		want    string
	}{
		{Systemd, map[string]string{"HOME": "/u"}, "/u/.config/systemd/user"},
		{Systemd, map[string]string{"HOME": "/u", "XDG_CONFIG_HOME": abs}, filepath.ToSlash(abs) + "/systemd/user"},
		{Launchd, map[string]string{"HOME": "/u"}, "/u/Library/LaunchAgents"},
		{TaskScheduler, map[string]string{"LOCALAPPDATA": "/l"}, "/l/JumpKick/services"},
	}
	for _, c := range cases {
		got, err := defaultDir(c.manager, func(k string) string { return c.env[k] })
		if err != nil || filepath.ToSlash(got) != c.want {
			t.Errorf("%s %v: %s %v, want %s", c.manager, c.env, got, err, c.want)
		}
	}
	if _, err := defaultDir(Systemd, func(string) string { return "" }); err == nil {
		t.Error("no HOME gave a directory")
	}
}
