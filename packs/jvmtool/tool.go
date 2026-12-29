// Package jvmtool is what the delegate packs for JVM build tools (packs/maven, packs/gradle)
// share: the tool a project builds with (its wrapper, else the install the person's shell would
// run), the JDK the project asks for in a version manager's file, where a test failure happened in
// the test's own source, and the digest of a settings file outside the tree. Each pack keeps what
// is its tool's own: reading its build files, its command line, its outputs.
// docs/design/native-builds.md is the design.
package jvmtool

import (
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/osfile"
	"jumpkick.build/jk/protocol"
)

// Spec says where one build tool is found and how its install is named.
type Spec struct {
	// Name is the tool's name in SDKMAN's, mise's and asdf's candidates and Homebrew's formula
	// ("maven", "gradle"), and in Tool.Identity.
	Name string
	// Exe is the launcher in an install's bin ("mvn", "gradle"), and Wrapper the project's own
	// launcher in its root ("mvnw", "gradlew"); on Windows each takes WinExt (".cmd", ".bat").
	Exe, Wrapper, WinExt string
	// HomeVars are the variables naming an install, in order ("MAVEN_HOME", "M2_HOME").
	HomeVars []string
	// VersionJar matches a jar of an install's lib whose first group is the install's version
	// (`^maven-core-(\d[^/]*)\.jar$`): read without starting a JVM.
	VersionJar *regexp.Regexp
	// Distro are the places a Linux distribution installs the tool.
	Distro []string
}

// Tool is the build tool a project builds with: its wrapper, else an installed tool.
type Tool struct {
	// Name is the Spec's.
	Name string
	// Exe is the absolute path run: <root>/<wrapper> (with WinExt on Windows) or <home>/bin/<exe>.
	Exe string
	// Wrapper: Exe is the project's wrapper, which fetches the tool its properties file pins (a
	// file of the tree, keyed as a source).
	Wrapper bool
	// Home and Version are the installed tool's (not set for a wrapper).
	Home, Version string
	// Shell, on Unix, runs a wrapper the checkout left without its executable bit: sh <wrapper>.
	Shell bool
}

// Identity is what the tool contributes to an action's key: the wrapper (its pin is a keyed
// file) or the installed tool's version.
func (t Tool) Identity() string {
	if t.Wrapper {
		return "wrapper"
	}
	return t.Name + "-" + t.Version
}

// Argv is the command's start.
func (t Tool) Argv() []string {
	if t.Shell {
		return []string{"sh", t.Exe}
	}
	return []string{t.Exe}
}

// Version is the version of the tool installed at home, read from its lib; "" when home is no
// install of it.
func (s Spec) Version(home string) string {
	ents, err := os.ReadDir(filepath.Join(home, "lib"))
	if err != nil {
		return ""
	}
	for _, e := range ents {
		if m := s.VersionJar.FindStringSubmatch(e.Name()); m != nil {
			return m[1]
		}
	}
	return ""
}

// Find is the tool for the project at root: its wrapper, else the launcher the person's shell runs
// (PATH), else the HomeVars, else the current or newest install of SDKMAN, mise, asdf or Homebrew,
// else the distributions' own places. env is the job's environment (the client's). ok is false
// when none is found.
func (s Spec) Find(root string, env map[string]string, plat protocol.Platform) (Tool, bool) {
	win := plat.OS == "windows"
	if win {
		if w := filepath.Join(root, s.Wrapper+s.WinExt); osfile.IsFile(w) {
			return Tool{Name: s.Name, Exe: w, Wrapper: true}, true
		}
	} else if w := filepath.Join(root, s.Wrapper); osfile.IsFile(w) {
		fi, _ := os.Stat(w)
		return Tool{Name: s.Name, Exe: w, Wrapper: true, Shell: fi.Mode()&0o111 == 0}, true
	}
	for _, home := range s.Homes(env, plat) {
		if v := s.Version(home); v != "" {
			exe := filepath.Join(home, "bin", s.Exe)
			if win {
				exe += s.WinExt
			}
			if osfile.IsFile(exe) {
				return Tool{Name: s.Name, Exe: exe, Home: home, Version: v}, true
			}
		}
	}
	return Tool{}, false
}

// Homes are the installs looked at, in order.
func (s Spec) Homes(env map[string]string, plat protocol.Platform) []string {
	var out []string
	add := func(h string) {
		if h != "" {
			out = append(out, filepath.Clean(h))
		}
	}
	exe := s.Exe
	if plat.OS == "windows" {
		exe += s.WinExt
	}
	for _, d := range filepath.SplitList(env["PATH"]) {
		p := filepath.Join(d, exe)
		if !osfile.IsFile(p) {
			continue
		}
		if r, err := osfile.EvalLinks(p); err == nil {
			p = r
		}
		add(filepath.Dir(filepath.Dir(p)))
		break
	}
	for _, v := range s.HomeVars {
		add(env[v])
	}
	home := UserHome(env, plat)
	sdkman := env["SDKMAN_DIR"]
	if sdkman == "" && home != "" {
		sdkman = filepath.Join(home, ".sdkman")
	}
	if sdkman != "" {
		add(filepath.Join(sdkman, "candidates", s.Name, "current"))
		out = append(out, newest(filepath.Join(sdkman, "candidates", s.Name, "*"))...)
	}
	if home != "" {
		out = append(out, newest(filepath.Join(home, ".local", "share", "mise", "installs", s.Name, "*"))...)
		out = append(out, newest(filepath.Join(home, ".asdf", "installs", s.Name, "*"))...)
	}
	switch plat.OS {
	case "darwin":
		add("/opt/homebrew/opt/" + s.Name + "/libexec")
		add("/usr/local/opt/" + s.Name + "/libexec")
	case "linux":
		for _, d := range s.Distro {
			add(d)
		}
	}
	return out
}

// UserHome is the person's home in the job's environment: USERPROFILE on Windows when set, else
// HOME.
func UserHome(env map[string]string, plat protocol.Platform) string {
	if plat.OS == "windows" && env["USERPROFILE"] != "" {
		return env["USERPROFILE"]
	}
	return env["HOME"]
}

// UTF8Output has a JVM write its standard streams in UTF-8, as jk reads them: left alone, one whose
// output is redirected writes the system's encoding (a Windows code page), where a letter outside
// ASCII is read as another, and a secret that holds one is not found. The names are the ones every
// JDK from 8 on takes.
const UTF8Output = "-Dsun.stdout.encoding=UTF-8 -Dsun.stderr.encoding=UTF-8"

// WithCallers is the value of the variable name with which a tool starts its JVM: jk's options, then
// the caller's own where env has some, so that an option both give is the caller's. The value refers
// to theirs (protocol.Exec) and does not hold it: it may be a secret, and is keyed as the step's input.
func WithCallers(ours, name string, env map[string]string) string {
	if strings.TrimSpace(env[name]) == "" {
		return ours
	}
	return ours + " ${env:" + name + "}"
}

// MovedHome is UserHome when it is not the account's home, and "" when it is: a JVM takes user.home
// from the account (the password database, the account's profile on Windows) and never from HOME,
// so a tool under a private HOME would read and write the account's ~/.m2 unless it is told.
// An account that cannot be looked up counts as another home: telling the JVM is harmless.
func MovedHome(env map[string]string, plat protocol.Platform) string {
	return movedHome(UserHome(env, plat), accountHome())
}

func movedHome(home, account string) string {
	if !filepath.IsAbs(home) || account != "" && osfile.RealPath(home) == osfile.RealPath(account) {
		return ""
	}
	return home
}

var accountHome = sync.OnceValue(func() string {
	var u *user.User
	var err error
	if runtime.GOOS == "windows" {
		u, err = user.Current()
	} else {
		// Not Current: without the account's record it answers with HOME.
		u, err = user.LookupId(strconv.Itoa(os.Getuid()))
	}
	if err != nil {
		return ""
	}
	return u.HomeDir
})

// newest is the directories matching pattern, the highest version first.
func newest(pattern string) []string {
	ms, _ := filepath.Glob(pattern)
	sort.Slice(ms, func(i, j int) bool { return versionLess(filepath.Base(ms[j]), filepath.Base(ms[i])) })
	return ms
}

// versionLess compares dotted versions numerically, field by field.
func versionLess(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, y := leadingInt(as[i]), leadingInt(bs[i])
		if x != y {
			return x < y
		}
		if as[i] != bs[i] {
			return as[i] < bs[i]
		}
	}
	return len(as) < len(bs)
}

func leadingInt(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}
