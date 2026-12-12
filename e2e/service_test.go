package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/service"
	"jumpkick.build/jk/internal/transport"
)

// TestDaemonService drives jk daemon install-service, status, a first command, stop and
// uninstall-service under the test hook JK_SERVICE_DRY_RUN: units are written into a temp
// directory and the service manager's commands are logged there, never run, so nothing reaches
// the user's session. The unit must run this jk's daemon (jk daemon run) for the test's private
// home. The unit runs unelevated, so on Windows the verbs run as a plain terminal does, and an
// elevated jk, whose daemon is its own, neither names the unit nor starts it.
func TestDaemonService(t *testing.T) {
	admin := newEnv(t)
	e, elevated := plain(t, admin)
	dry := filepath.Join(shortTempDir(t), "units")
	hook := []string{service.EnvDryRun + "=" + dry}
	jk := filepath.Join(bin, exe("jk"))
	// The unit runs the executable with its links resolved (a temporary directory is under one
	// on macOS: /var is /private/var).
	daemonExe, err := filepath.EvalSymlinks(jk)
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	logOf := func() string {
		b, _ := os.ReadFile(filepath.Join(dry, "commands.log"))
		return string(b)
	}

	r := e.run(work, hook, jk, "daemon", "install-service", "-O", "jsonl")
	if r.code != 0 {
		t.Fatalf("install-service: %s", r)
	}
	var installed struct {
		Installed           bool
		Manager, Name, File string
		Exe, Home           string
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(r.stdout)), &installed); err != nil {
		t.Fatalf("install-service output %q: %v", r.stdout, err)
	}
	// The home by its real path, as the daemon and every client name it (macOS's /var is a link).
	home := transport.Paths(e.home).Home
	if !installed.Installed || filepath.Dir(installed.File) != dry || installed.Home != home || installed.Exe != daemonExe ||
		!strings.Contains(installed.Name, service.ID(home)) {
		t.Fatalf("installed %+v (home %s, jk %s)", installed, home, daemonExe)
	}
	raw, err := os.ReadFile(installed.File)
	if err != nil {
		t.Fatal(err)
	}
	unit := string(raw)
	if runtime.GOOS == "windows" {
		unit = decodeUTF16(raw)
	}
	role := "run"
	if runtime.GOOS == "windows" {
		role = "supervise" // Task Scheduler restarts nothing that dies once started
	}
	for _, want := range []string{daemonExe, home, "daemon", role, "--idle-timeout"} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}
	if runtime.GOOS == "linux" {
		for _, want := range []string{
			`ExecStart="` + daemonExe + `" "daemon" "run" "--home" "` + home + `" "--idle-timeout" "0"`,
			`Environment="JK_HOME=` + home + `"`,
			"Restart=on-failure",
		} {
			if !strings.Contains(unit, want) {
				t.Errorf("unit lacks %q:\n%s", want, unit)
			}
		}
		if log := logOf(); log != "systemctl --user daemon-reload\nsystemctl --user enable --now "+installed.Name+"\n" {
			t.Errorf("install ran:\n%s", log)
		}
	}
	if strings.Contains(unit, service.EnvDryRun) {
		t.Errorf("the test hook reached the unit:\n%s", unit)
	}

	// Status names the unit while no daemon runs.
	r = e.run(work, hook, jk, "daemon", "status", "-O", "jsonl")
	if r.code != 1 || !strings.Contains(r.stdout, `"service":{"manager":"`+installed.Manager+`","name":`) {
		t.Fatalf("status: %s", r)
	}

	if elevated {
		before := len(logOf())
		r = admin.run(work, hook, jk, "daemon", "status", "-O", "jsonl")
		if r.code != 1 || strings.Contains(r.stdout, `"service"`) || !strings.Contains(r.stdout, `"elevated":true`) {
			t.Fatalf("an elevated status names the plain terminal's unit: %s", r)
		}
		if r = admin.run(work, hook, jk, "ping"); r.code != 0 {
			t.Fatalf("elevated ping: %s", r)
		}
		if started := logOf()[before:]; started != "" {
			t.Errorf("an elevated client started the unit: %q", started)
		}
		if r = admin.run(work, hook, jk, "daemon", "stop", "-n"); r.code != 0 {
			t.Fatalf("elevated stop: %s", r)
		}
		if stopped := logOf()[before:]; stopped != "" {
			t.Errorf("an elevated stop reached the manager: %q", stopped)
		}
	}

	// The first command asks the manager to start the unit (logged only under the hook, so the
	// client then spawns jkd itself).
	before := len(logOf())
	if r = e.run(work, hook, jk, "ping"); r.code != 0 {
		t.Fatalf("ping: %s", r)
	}
	if started := logOf()[before:]; !strings.Contains(started, installed.Name) || started == "" {
		t.Errorf("the client did not start the unit: %q", started)
	}
	r = e.run(work, hook, jk, "daemon", "status")
	if r.code != 0 || !strings.Contains(r.stdout, installed.Name) {
		t.Fatalf("status while running: %s", r)
	}

	// Stop stops the daemon, then the unit, so no restart is pending.
	before = len(logOf())
	if r = e.run(work, hook, jk, "daemon", "stop", "-n"); r.code != 0 {
		t.Fatalf("stop: %s", r)
	}
	stopped := logOf()[before:]
	if !strings.Contains(stopped, installed.Name) {
		t.Errorf("stop did not reach the manager: %q", stopped)
	}
	if runtime.GOOS == "linux" && stopped != "systemctl --user stop "+installed.Name+"\n" {
		t.Errorf("stop ran %q", stopped)
	}

	if r = e.run(work, hook, jk, "daemon", "uninstall-service"); r.code != 0 || !strings.Contains(r.stdout, "Removed") {
		t.Fatalf("uninstall-service: %s", r)
	}
	if _, err := os.Stat(installed.File); !os.IsNotExist(err) {
		t.Errorf("unit file left: %v", err)
	}
	r = e.run(work, hook, jk, "daemon", "status", "-O", "jsonl")
	if strings.Contains(r.stdout, `"service"`) {
		t.Errorf("status after uninstall: %s", r)
	}
}

func decodeUTF16(b []byte) string {
	if len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE {
		b = b[2:]
	}
	var s strings.Builder
	for i := 0; i+1 < len(b); i += 2 {
		s.WriteRune(rune(uint16(b[i]) | uint16(b[i+1])<<8))
	}
	return s.String()
}
