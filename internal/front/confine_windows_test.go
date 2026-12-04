package front

import (
	"strings"
	"testing"
	"time"
)

// The HTTP routes' check (confineHTTP) refuses a share, a device or a \\?\ path before opening it,
// saying why; confinement off allows it (a root on the share: TestConfineRemoteVolumes in mcp). 192.0.2.1 routes nowhere: opening
// a path there would wait for SMB's timeout.
func TestConfineHTTPRemoteVolumes(t *testing.T) {
	f := &Front{}
	for _, p := range []string{`\\192.0.2.1\share\ws`, `\\?\UNC\192.0.2.1\share\ws`, `\\.\pipe\jk-confine-test`, `\\?\C:\Windows`} {
		start := time.Now()
		err := f.confineHTTP(p)
		d := time.Since(start)
		t.Logf("%s: refused in %s", p, d)
		if err == nil || !strings.Contains(err.Error(), "network share or a device") {
			t.Errorf("%s: %v", p, err)
		}
		if d > 2*time.Second {
			t.Errorf("%s took %s: it tried to open it", p, d)
		}
	}
	f.cfg.Settings.Agent.Unconfined = true
	if err := f.confineHTTP(`\\192.0.2.1\share\ws`); err != nil {
		t.Errorf("confinement off: %v", err)
	}
}
