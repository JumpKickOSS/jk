package minenv

import (
	"slices"
	"testing"
)

func TestOf(t *testing.T) {
	in := []string{"PATH=/bin", "HOME=/h", "JK_HOME=/var/tmp/jk", "LC_ALL=C", "TMPDIR=/var/tmp",
		"GOFLAGS=-tags=integration", "JAVA_TOOL_OPTIONS=-Xmx1g", "AWS_SECRET_ACCESS_KEY=s", "CC=clang",
		"GOMEMLIMIT=1GiB", "JKD_PPROF=127.0.0.1:6060", "HTTPS_PROXY=http://proxy:3128", "no_proxy=localhost", "malformed", "=x"}
	got := Of(in)
	want := []string{"PATH=/bin", "HOME=/h", "JK_HOME=/var/tmp/jk", "LC_ALL=C", "TMPDIR=/var/tmp", "GOMEMLIMIT=1GiB", "JKD_PPROF=127.0.0.1:6060", "HTTPS_PROXY=http://proxy:3128", "no_proxy=localhost"}
	if !slices.Equal(got, want) {
		t.Fatalf("Of = %q, want %q", got, want)
	}
}

func TestKeepMinimalCase(t *testing.T) {
	cases := []struct {
		name string
		fold bool
		keep bool
	}{
		{"SystemRoot", true, true},
		{"SystemRoot", false, false}, // a Unix variable named so is not Windows'
		{"Path", true, true},
		{"path", false, false},
		{"jk_home", true, true},
		{"GOFLAGS", true, false},
		// The proxies, in both spellings: a spawned jkd fetches through the client's proxy.
		{"HTTPS_PROXY", false, true},
		{"https_proxy", false, true},
		{"no_proxy", false, true},
		{"Http_Proxy", false, false},
		{"Http_Proxy", true, true},
	}
	for _, c := range cases {
		if got := keepMinimal(c.name, c.fold); got != c.keep {
			t.Errorf("keepMinimal(%q, fold=%v) = %v, want %v", c.name, c.fold, got, c.keep)
		}
	}
}

// The signing passphrase reaches no process jkd starts outside a job, jkd included (SECURITY.md:
// it reached every pack host and worker); the remote cache's token stays with jkd alone.
func TestSecretsStayWhereTheyAreRead(t *testing.T) {
	in := []string{"JK_HOME=/var/tmp/jk", "JK_GPG_PASSPHRASE=p", "JK_CACHE_REMOTE_TOKEN=t"}
	if got, want := Of(in), []string{"JK_HOME=/var/tmp/jk", "JK_CACHE_REMOTE_TOKEN=t"}; !slices.Equal(got, want) {
		t.Errorf("a spawned daemon's environment %q, want %q", got, want)
	}
	if got, want := ForChildren(in), []string{"JK_HOME=/var/tmp/jk"}; !slices.Equal(got, want) {
		t.Errorf("a pack host's environment %q, want %q", got, want)
	}
}
