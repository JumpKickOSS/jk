// Package minenv is the minimal environment of the processes jkd starts outside any one job.
package minenv

import (
	"runtime"
	"strings"

	"jumpkick.build/jk/internal/secrets"
)

// minimalNames are the variables a process jkd starts outside any one job's environment keeps
// (jkd itself when a client spawns it, pack hosts, shared workers): what finding programs, the
// user's directories, temporary space, the locale and the session take, and jk's own settings.
// Nothing that steers a tool's output (compiler flags, tool options) and no secret a shell
// exports is among them; a job's processes get the job's environment instead (the client's).
var minimalNames = map[string]bool{
	"PATH": true, "HOME": true, "USER": true, "LOGNAME": true, "SHELL": true,
	"TMPDIR": true, "TMP": true, "TEMP": true,
	"LANG": true, "LANGUAGE": true, "TZ": true,
	"XDG_RUNTIME_DIR": true, "XDG_CONFIG_HOME": true, "XDG_CACHE_HOME": true, "XDG_DATA_HOME": true, "XDG_STATE_HOME": true,
	// The network's proxies: jkd downloads packages and toolchains through them (net/http's
	// ProxyFromEnvironment), as a pack host resolving dependencies does.
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true, "ALL_PROXY": true,
	"http_proxy": true, "https_proxy": true, "no_proxy": true, "all_proxy": true,
	// The Go runtime's own knobs: jkd reads them for itself (its soft memory limit).
	"GOMEMLIMIT": true, "GOGC": true, "GOTRACEBACK": true,
	// Windows: the system, the user's profile and the program directories.
	"SYSTEMROOT": true, "SYSTEMDRIVE": true, "WINDIR": true, "COMSPEC": true, "PATHEXT": true,
	"USERPROFILE": true, "USERNAME": true, "USERDOMAIN": true, "COMPUTERNAME": true,
	"APPDATA": true, "LOCALAPPDATA": true, "PROGRAMDATA": true, "PROGRAMFILES": true,
	"PROGRAMFILES(X86)": true, "PROGRAMW6432": true, "COMMONPROGRAMFILES": true,
	"COMMONPROGRAMFILES(X86)": true, "PUBLIC": true, "ALLUSERSPROFILE": true,
	"NUMBER_OF_PROCESSORS": true, "PROCESSOR_ARCHITECTURE": true, "OS": true,
}

// proxyNames are the proxy settings, in both spellings tools read (curl and Go's net/http take
// the lower-case ones first): a jkd that a client spawns fetches packages, toolchains and registry
// documents through the client's proxy, and so does the Java engine before it (its
// ProxyEnvironment). A proxy URL may carry a login; it goes only to the processes jkd starts
// outside a job, as the client's own environment already holds it.
var proxyNames = map[string]bool{
	"HTTP_PROXY": true, "HTTPS_PROXY": true, "NO_PROXY": true, "ALL_PROXY": true,
	"http_proxy": true, "https_proxy": true, "no_proxy": true, "all_proxy": true,
}

// minimalPrefixes keep whole families: the locale categories, jk's own variables (JK_HOME above
// all: a host or worker without it would take the default home) and jkd's diagnostics (JKD_PPROF,
// JKD_HEAP_PEAKS), which a spawned daemon reads from its environment.
var minimalPrefixes = []string{"LC_", "JK_", "JKD_"}

// jk's own secrets are defined once, in internal/secrets (OwnPattern): a publishing step's
// (secrets.PublishOnly: the signing passphrase, which only a publish's action reads from the job's
// own environment, protocol's jobEnv) are kept by no process jkd starts outside a job, jkd itself
// included; jkd's own (secrets.DaemonOnly: the remote cache's bearer token) by none of its children.
// The others (a repository's login) stay in a pack host's environment, which reads them for jkd's
// fetches, and are taken out of every build and test process (internal/pack, secrets.WithoutOwn).

// Of keeps of environ only the variables any process may need to run at all (minimalNames,
// minimalPrefixes), less the job secrets. Names are matched case-insensitively on Windows,
// exactly elsewhere. It is the environment of a daemon a client spawns.
func Of(environ []string) []string { return keep(environ, false) }

// ForChildren is Of less the daemon's own secrets: the environment of the pack hosts and shared
// workers jkd starts outside any one job.
func ForChildren(environ []string) []string { return keep(environ, true) }

func keep(environ []string, children bool) []string {
	fold := runtime.GOOS == "windows"
	out := make([]string, 0, 24)
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		if secrets.PublishOnly(k) || (children && secrets.DaemonOnly(k)) {
			continue
		}
		if keepMinimal(k, fold) {
			out = append(out, kv)
		}
	}
	return out
}

func keepMinimal(name string, fold bool) bool {
	n := name
	if fold {
		n = strings.ToUpper(name)
	}
	if minimalNames[n] && (fold || n == strings.ToUpper(n) || strings.HasSuffix(n, "_proxy")) {
		return true
	}
	if proxyNames[name] || (fold && proxyNames[n]) {
		return true
	}
	for _, p := range minimalPrefixes {
		if strings.HasPrefix(n, p) {
			return true
		}
	}
	return false
}
