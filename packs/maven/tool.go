package mavenpack

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"jumpkick.build/jk/protocol"
)

// Tool is the Maven a reactor builds with: the project's wrapper, else an installed Maven.
type Tool struct {
	// Exe is the absolute path run: <root>/mvnw (mvnw.cmd on Windows) or <home>/bin/mvn(.cmd).
	Exe string
	// Wrapper: Exe is the project's wrapper, which fetches the Maven its
	// .mvn/wrapper/maven-wrapper.properties pins (keyed as a source file).
	Wrapper bool
	// Home and Version are the installed Maven's (not set for a wrapper).
	Home, Version string
	// Shell, on Unix, runs a wrapper the checkout left without its executable bit: sh mvnw.
	Shell bool
}

// Identity is what the tool contributes to the key: the wrapper (its pin is a keyed file) or the
// installed Maven's version.
func (t Tool) Identity() string {
	if t.Wrapper {
		return "wrapper"
	}
	return "maven-" + t.Version
}

// Argv is the command's start.
func (t Tool) Argv() []string {
	if t.Shell {
		return []string{"sh", t.Exe}
	}
	return []string{t.Exe}
}

var coreJar = regexp.MustCompile(`^maven-core-(\d[^/]*)\.jar$`)

// mavenVersion is the version of the Maven installed at home, read from its lib/maven-core-*.jar
// (running mvn --version needs a JDK and takes a second); "" when home is no Maven.
func mavenVersion(home string) string {
	ents, err := os.ReadDir(filepath.Join(home, "lib"))
	if err != nil {
		return ""
	}
	for _, e := range ents {
		if m := coreJar.FindStringSubmatch(e.Name()); m != nil {
			return m[1]
		}
	}
	return ""
}

// findTool is the Maven for the reactor at root: its wrapper, else the mvn the person's shell
// runs (PATH), else MAVEN_HOME or M2_HOME, else the current or newest install of SDKMAN, mise,
// asdf or Homebrew, else the distributions' own places. env is the job's environment (the
// client's). ok is false when none is found.
func findTool(root string, env map[string]string, plat protocol.Platform) (Tool, bool) {
	win := plat.OS == "windows"
	if win {
		if w := filepath.Join(root, "mvnw.cmd"); isFile(w) {
			return Tool{Exe: w, Wrapper: true}, true
		}
	} else if w := filepath.Join(root, "mvnw"); isFile(w) {
		fi, _ := os.Stat(w)
		return Tool{Exe: w, Wrapper: true, Shell: fi.Mode()&0o111 == 0}, true
	}
	for _, home := range candidateHomes(env, plat) {
		if v := mavenVersion(home); v != "" {
			exe := filepath.Join(home, "bin", "mvn")
			if win {
				exe += ".cmd"
			}
			if isFile(exe) {
				return Tool{Exe: exe, Home: home, Version: v}, true
			}
		}
	}
	return Tool{}, false
}

// candidateHomes are the Maven homes looked at, in order.
func candidateHomes(env map[string]string, plat protocol.Platform) []string {
	var out []string
	add := func(h string) {
		if h != "" {
			out = append(out, filepath.Clean(h))
		}
	}
	exe := "mvn"
	if plat.OS == "windows" {
		exe = "mvn.cmd"
	}
	for _, d := range filepath.SplitList(env["PATH"]) {
		p := filepath.Join(d, exe)
		if !isFile(p) {
			continue
		}
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		add(filepath.Dir(filepath.Dir(p)))
		break
	}
	add(env["MAVEN_HOME"])
	add(env["M2_HOME"])
	home := env["HOME"]
	if plat.OS == "windows" && env["USERPROFILE"] != "" {
		home = env["USERPROFILE"]
	}
	sdkman := env["SDKMAN_DIR"]
	if sdkman == "" && home != "" {
		sdkman = filepath.Join(home, ".sdkman")
	}
	if sdkman != "" {
		add(filepath.Join(sdkman, "candidates", "maven", "current"))
		out = append(out, newest(filepath.Join(sdkman, "candidates", "maven", "*"))...)
	}
	if home != "" {
		out = append(out, newest(filepath.Join(home, ".local", "share", "mise", "installs", "maven", "*"))...)
		out = append(out, newest(filepath.Join(home, ".asdf", "installs", "maven", "*"))...)
	}
	switch plat.OS {
	case "darwin":
		add("/opt/homebrew/opt/maven/libexec")
		add("/usr/local/opt/maven/libexec")
	case "linux":
		add("/usr/share/maven")
		add("/opt/maven")
	}
	return out
}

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

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}
