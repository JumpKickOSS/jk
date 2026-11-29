package service

import (
	"path/filepath"
	"strings"
)

// systemd: a --user unit, jkd-<id>.service in ~/.config/systemd/user.
//
// Restart=on-failure restarts a jkd that crashed or was killed, never one that exited 0 (stopped,
// idle, or found another daemon serving the home). KillMode=mixed sends the stop's SIGTERM to jkd
// alone, which drains and stops its own children, and SIGKILLs what is left once it exits;
// TimeoutStopSec covers jkd's 10 s signal grace. Output goes to the journal (jkd keeps its own log
// under the home).
type systemd struct{}

func (systemd) manager() string              { return Systemd }
func (systemd) name(id string) string        { return "jkd-" + id + ".service" }
func (systemd) file(dir, name string) string { return filepath.Join(dir, name) }
func (systemd) encode(text string) []byte    { return []byte(text) }
func (systemd) state(u Unit) Command         { return sysctl("is-active", u.Name) }
func (systemd) start(u Unit) []Command       { return []Command{sysctl("start", u.Name)} }
func (systemd) restart(u Unit) []Command     { return []Command{sysctl("restart", u.Name)} }
func sysctl(args ...string) Command {
	return Command{Args: append([]string{"systemctl", "--user"}, args...)}
}
func (systemd) stop(u Unit) []Command { return []Command{sysctl("stop", u.Name)} }
func (systemd) install(u Unit) []Command {
	return []Command{sysctl("daemon-reload"), sysctl("enable", "--now", u.Name)}
}

func (systemd) uninstall(u Unit) (before, after []Command) {
	c := sysctl("disable", "--now", u.Name)
	c.MayFail = true
	return []Command{c}, []Command{sysctl("daemon-reload")}
}

func (systemd) parseState(out []byte, _ error) string {
	// is-active exits non-zero for every state but active; the word on stdout is the answer.
	switch strings.TrimSpace(string(out)) {
	case "active", "reloading":
		return StateActive
	case "inactive", "deactivating":
		return StateInactive
	case "failed":
		return StateFailed
	case "activating":
		return StateStarting
	}
	return StateUnknown
}

func (systemd) render(s Spec, _ string) string {
	var b strings.Builder
	b.WriteString("[Unit]\n")
	b.WriteString("Description=JumpKick daemon (jkd) for " + systemdSpecifiers(s.Home) + "\n")
	b.WriteString("\n[Service]\n")
	b.WriteString("Type=simple\n")
	exec := []string{systemdQuote(s.Exe, true)}
	for _, a := range s.Args {
		exec = append(exec, systemdQuote(a, true))
	}
	b.WriteString("ExecStart=" + strings.Join(exec, " ") + "\n")
	for _, kv := range s.Env {
		if strings.ContainsAny(kv, "\n\r") {
			continue // a unit line cannot hold it
		}
		b.WriteString("Environment=" + systemdQuote(kv, false) + "\n")
	}
	b.WriteString("Restart=on-failure\n")
	b.WriteString("RestartSec=2\n")
	b.WriteString("KillMode=mixed\n")
	b.WriteString("TimeoutStopSec=30\n")
	b.WriteString("\n[Install]\n")
	b.WriteString("WantedBy=default.target\n")
	return b.String()
}

// systemdQuote is a double-quoted unit word: backslash and quote escaped, % doubled (a specifier
// otherwise), and in a command line $ doubled (a variable otherwise).
func systemdQuote(s string, command bool) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%")
	s = r.Replace(s)
	if command {
		s = strings.ReplaceAll(s, "$", "$$")
	}
	return `"` + s + `"`
}

func systemdSpecifiers(s string) string { return strings.ReplaceAll(s, "%", "%%") }
