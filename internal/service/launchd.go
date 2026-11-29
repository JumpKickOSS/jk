package service

import (
	"bytes"
	"encoding/xml"
	"path/filepath"
	"strconv"
	"strings"
)

// launchd: a LaunchAgent, build.jumpkick.jkd.<id>.plist in ~/Library/LaunchAgents, bootstrapped
// into the gui/<uid> domain.
//
// RunAtLoad starts it at login; KeepAlive {SuccessfulExit: false} starts it again when it exits
// non-zero or by a signal, never after a clean exit. Stop is a bootout (the job is unloaded, so
// nothing restarts it until the next start or login); start bootstraps it when it is not loaded
// and kickstarts it; restart is kickstart -k.
type launchd struct{ uid int }

func (launchd) manager() string              { return Launchd }
func (launchd) name(id string) string        { return "build.jumpkick.jkd." + id }
func (launchd) file(dir, name string) string { return filepath.Join(dir, name+".plist") }
func (launchd) encode(text string) []byte    { return []byte(text) }

func (l launchd) domain() string        { return "gui/" + strconv.Itoa(l.uid) }
func (l launchd) target(u Unit) string  { return l.domain() + "/" + u.Name }
func lctl(args ...string) Command       { return Command{Args: append([]string{"launchctl"}, args...)} }
func mayFail(c Command) Command         { c.MayFail = true; return c }
func (l launchd) state(u Unit) Command  { return lctl("print", l.target(u)) }
func (l launchd) stop(u Unit) []Command { return []Command{mayFail(lctl("bootout", l.target(u)))} }

func (l launchd) install(u Unit) []Command {
	// A bootout first: a reinstall replaces what an earlier install loaded.
	return []Command{mayFail(lctl("bootout", l.target(u))), lctl("bootstrap", l.domain(), u.File)}
}

func (l launchd) uninstall(u Unit) (before, after []Command) {
	return []Command{mayFail(lctl("bootout", l.target(u)))}, nil
}

func (l launchd) start(u Unit) []Command {
	return []Command{mayFail(lctl("bootstrap", l.domain(), u.File)), lctl("kickstart", l.target(u))}
}

func (l launchd) restart(u Unit) []Command {
	return []Command{mayFail(lctl("bootstrap", l.domain(), u.File)), lctl("kickstart", "-k", l.target(u))}
}

func (launchd) parseState(out []byte, err error) string {
	if err != nil {
		return StateInactive // not loaded
	}
	for _, line := range strings.Split(string(out), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), " = ")
		if !ok || k != "state" {
			continue
		}
		switch v {
		case "running":
			return StateActive
		case "spawn scheduled", "spawning", "xpcproxy":
			return StateStarting
		}
		return StateInactive
	}
	return StateUnknown
}

func (launchd) render(s Spec, name string) string {
	var b bytes.Buffer
	str := func(v string) {
		b.WriteString("<string>")
		_ = xml.EscapeText(&b, []byte(v))
		b.WriteString("</string>")
	}
	key := func(k string) { b.WriteString("\t<key>" + k + "</key>\n\t") }
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	b.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	b.WriteString(`<plist version="1.0">` + "\n<dict>\n")
	key("Label")
	str(name)
	b.WriteString("\n")
	key("ProgramArguments")
	b.WriteString("<array>\n")
	for _, a := range append([]string{s.Exe}, s.Args...) {
		b.WriteString("\t\t")
		str(a)
		b.WriteString("\n")
	}
	b.WriteString("\t</array>\n")
	if len(s.Env) > 0 {
		key("EnvironmentVariables")
		b.WriteString("<dict>\n")
		for _, kv := range s.Env {
			k, v, _ := strings.Cut(kv, "=")
			b.WriteString("\t\t<key>")
			_ = xml.EscapeText(&b, []byte(k))
			b.WriteString("</key>")
			str(v)
			b.WriteString("\n")
		}
		b.WriteString("\t</dict>\n")
	}
	key("RunAtLoad")
	b.WriteString("<true/>\n")
	key("KeepAlive")
	b.WriteString("<dict>\n\t\t<key>SuccessfulExit</key><false/>\n\t</dict>\n")
	key("ThrottleInterval")
	b.WriteString("<integer>5</integer>\n")
	key("ExitTimeOut")
	b.WriteString("<integer>30</integer>\n")
	if s.Log != "" {
		key("StandardOutPath")
		str(s.Log)
		b.WriteString("\n")
		key("StandardErrorPath")
		str(s.Log)
		b.WriteString("\n")
	}
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}
