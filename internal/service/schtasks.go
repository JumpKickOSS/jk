package service

import (
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// schtasks: a Task Scheduler task \JumpKick\jkd-<id> that runs the daemon at the user's logon, defined by
// the XML this package writes (jkd-<id>.xml under %LOCALAPPDATA%\JumpKick\services, also the mark
// that it is installed) and registered with schtasks /Create /XML.
//
// RestartOnFailure restarts only a task that fails to start, not a process that dies once
// running (a killed jkd stayed down, 158 s watched): the task runs Spec.Supervise (jk daemon
// supervise), which starts the daemon as its child and starts it again whenever it ends other than
// successfully (Supervise); a stop asked through the daemon ends it successfully and the task with
// it. jk is a console program, and a logon task runs on the user's desktop, where one has a window
// for as long as it runs: conhost --headless gives it a console without one. The supervisor ends
// with that conhost, and its child, in a job object, dies with it, so /End stops all three.
// RestartOnFailure stays for a failed start of conhost (every minute, the shortest the scheduler
// takes, up to 999 times). A jk that cannot start is not tried again by the scheduler: conhost
// itself starts, and ends with the reason (measured on build 26300: 0x80070002 for a jk that is
// gone, 0x80070020 for one held open), which is a task that ran. A repeating trigger would try
// again, and would also undo every jk daemon stop within its interval; the next jk command asks for
// the task's start in any case. conhost before Windows 10 2004 is said to rebuild its command line
// without the quotes (docs/user/install.md states the builds). ExecutionTimeLimit PT0S lifts the
// 72-hour limit; IgnoreNew keeps one instance. A task has no environment of its own: jkd gets the
// logon's, and its home from --home (Spec.Env is not written). Stop is schtasks /End, restart /End
// then /Run.
type schtasks struct{}

func (schtasks) manager() string       { return TaskScheduler }
func (schtasks) name(id string) string { return `\JumpKick\jkd-` + id }
func (schtasks) file(dir, name string) string {
	return filepath.Join(dir, filepath.Base(strings.ReplaceAll(name, `\`, "/"))+".xml")
}
func stask(args ...string) Command      { return Command{Args: append([]string{"schtasks"}, args...)} }
func (schtasks) state(u Unit) Command   { return stask("/Query", "/TN", u.Name, "/FO", "CSV", "/NH") }
func (schtasks) start(u Unit) []Command { return []Command{stask("/Run", "/TN", u.Name)} }
func (schtasks) stop(u Unit) []Command  { return []Command{mayFail(stask("/End", "/TN", u.Name))} }

func (schtasks) install(u Unit) []Command {
	// A task that runs keeps the definition it was started with, and IgnoreNew drops a second /Run.
	return []Command{stask("/Create", "/TN", u.Name, "/XML", u.File, "/F"), mayFail(stask("/End", "/TN", u.Name)), stask("/Run", "/TN", u.Name)}
}

// uninstall may find the task gone already (an install whose /Create failed left its file, the
// mark of an install, behind): as launchd's bootout, the delete may fail, so the file still goes.
func (schtasks) uninstall(u Unit) (before, after []Command) {
	return []Command{mayFail(stask("/End", "/TN", u.Name)), mayFail(stask("/Delete", "/TN", u.Name, "/F"))}, nil
}

func (schtasks) restart(u Unit) []Command {
	return []Command{mayFail(stask("/End", "/TN", u.Name)), stask("/Run", "/TN", u.Name)}
}

func (schtasks) parseState(out []byte, err error) string {
	if err != nil {
		return StateUnknown
	}
	rec, rerr := csv.NewReader(bytes.NewReader(bytes.TrimSpace(out))).Read()
	if rerr != nil || len(rec) == 0 {
		return StateUnknown
	}
	switch strings.TrimSpace(rec[len(rec)-1]) {
	case "Running":
		return StateActive
	case "Ready", "Disabled":
		return StateInactive
	case "Queued":
		return StateStarting
	}
	return StateUnknown
}

// encode is UTF-16LE with a byte-order mark, as schtasks /XML reads a task file.
func (schtasks) encode(text string) []byte {
	u := utf16.Encode([]rune(text))
	b := make([]byte, 2, 2+2*len(u))
	b[0], b[1] = 0xFF, 0xFE
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return b
}

func (schtasks) render(s Spec, name string) string {
	var b bytes.Buffer
	esc := func(v string) string {
		var e bytes.Buffer
		_ = xml.EscapeText(&e, []byte(v))
		return e.String()
	}
	line := func(indent int, s string) { b.WriteString(strings.Repeat("  ", indent) + s + "\n") }
	line(0, `<?xml version="1.0" encoding="UTF-16"?>`)
	line(0, `<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">`)
	line(1, "<RegistrationInfo>")
	line(2, "<Description>"+esc("JumpKick daemon (jkd) for "+s.Home)+"</Description>")
	line(2, "<URI>"+esc(name)+"</URI>")
	line(1, "</RegistrationInfo>")
	line(1, "<Triggers>")
	line(2, "<LogonTrigger>")
	line(3, "<Enabled>true</Enabled>")
	if s.User != "" {
		line(3, "<UserId>"+esc(s.User)+"</UserId>")
	}
	line(2, "</LogonTrigger>")
	line(1, "</Triggers>")
	line(1, "<Principals>")
	line(2, `<Principal id="Author">`)
	if s.User != "" {
		line(3, "<UserId>"+esc(s.User)+"</UserId>")
	}
	line(3, "<LogonType>InteractiveToken</LogonType>")
	line(3, "<RunLevel>LeastPrivilege</RunLevel>")
	line(2, "</Principal>")
	line(1, "</Principals>")
	line(1, "<Settings>")
	line(2, "<MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>")
	line(2, "<DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>")
	line(2, "<StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>")
	line(2, "<AllowHardTerminate>true</AllowHardTerminate>")
	line(2, "<StartWhenAvailable>true</StartWhenAvailable>")
	line(2, "<RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>")
	line(2, "<IdleSettings>")
	line(3, "<StopOnIdleEnd>false</StopOnIdleEnd>")
	line(3, "<RestartOnIdle>false</RestartOnIdle>")
	line(2, "</IdleSettings>")
	line(2, "<AllowStartOnDemand>true</AllowStartOnDemand>")
	line(2, "<Enabled>true</Enabled>")
	line(2, "<Hidden>false</Hidden>")
	line(2, "<RunOnlyIfIdle>false</RunOnlyIfIdle>")
	line(2, "<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>")
	line(2, "<Priority>7</Priority>")
	line(2, "<RestartOnFailure>")
	line(3, "<Interval>PT1M</Interval>")
	line(3, "<Count>999</Count>")
	line(2, "</RestartOnFailure>")
	line(1, "</Settings>")
	line(1, `<Actions Context="Author">`)
	line(2, "<Exec>")
	line(3, `<Command>%SystemRoot%\System32\conhost.exe</Command>`)
	args := []string{"--headless", winQuote(s.Exe)}
	for _, a := range s.Supervise {
		args = append(args, winQuote(a))
	}
	line(3, "<Arguments>"+esc(strings.Join(args, " "))+"</Arguments>")
	line(2, "</Exec>")
	line(1, "</Actions>")
	line(0, "</Task>")
	return b.String()
}

// winQuote is one argument as CommandLineToArgvW reads it back: quoted when it is empty or holds a
// space, tab or quote; a quote escaped, and the backslashes before a quote (or the closing one)
// doubled.
func winQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"") {
		return s
	}
	var b strings.Builder
	b.WriteByte('"')
	slashes := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\\':
			slashes++
		case '"':
			b.WriteString(strings.Repeat(`\`, 2*slashes+1))
			slashes = 0
		default:
			b.WriteString(strings.Repeat(`\`, slashes))
			slashes = 0
		}
		if c != '\\' {
			b.WriteByte(c)
		}
	}
	b.WriteString(strings.Repeat(`\`, 2*slashes))
	b.WriteByte('"')
	return b.String()
}
