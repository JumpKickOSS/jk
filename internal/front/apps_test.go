package front

import (
	"strings"
	"testing"
)

func TestWSLNames(t *testing.T) {
	// "Ubuntu\r\nFedora\r\n" in UTF-16LE with a byte-order mark, as wsl.exe -l -q writes it.
	in := []byte{0xff, 0xfe}
	for _, r := range "Ubuntu\r\nFedora\r\n" {
		in = append(in, byte(r), 0)
	}
	got := wslNames(in)
	if len(got) != 2 || got[0] != "Ubuntu" || got[1] != "Fedora" {
		t.Fatalf("%q", got)
	}
}

// An app run start begins gets the daemon's minimal environment less its secrets: an agent can
// start one, and a service-installed daemon holds a whole shell's environment.
func TestAppEnvKeepsTheDaemonsSecrets(t *testing.T) {
	t.Setenv("JK_CACHE_REMOTE_TOKEN", "canary-remote")
	t.Setenv("SOME_CLOUD_SECRET", "canary-cloud")
	for _, kv := range appEnv() {
		if strings.HasPrefix(kv, "JK_CACHE_REMOTE_TOKEN=") || strings.HasPrefix(kv, "SOME_CLOUD_SECRET=") {
			t.Errorf("an app's environment holds %s", kv)
		}
	}
}
