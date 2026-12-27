package pipeline

import (
	"context"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// jkd runs with the environment of the client that started it, or its service's: no variable of
// that one decides for a client that sent its own, which lacks it.
func TestJkdsEnvironmentDoesNotDecideForAClient(t *testing.T) {
	t.Parallel()
	jkd := map[string]string{"JK_OFFLINE": "1", "JK_TOOLCHAIN_DOWNLOAD": "0", "JK_TOOLCHAIN_DOWNLOAD_FROM": "/first/jk.toml",
		"JK_AUTO_UPDATE": "0", "CI": "true", "JK_TEST_ACME_MIRROR": "http://mirror.invalid/"}
	p := &Pipeline{cfg: Config{Home: t.TempDir(), LookupEnv: func(k string) (string, bool) { v, ok := jkd[k]; return v, ok }},
		hostBoot: map[string]*pack.Descriptor{"acmert": {HostDownloads: &pack.HostDownloads{BaseURL: "https://acme.invalid/dl/",
			BaseURLEnv: "JK_TEST_ACME_MIRROR", Entries: []protocol.ToolchainCatalogEntry{{URL: "a.zip"}}}}}}
	const listed = "https://acme.invalid/dl/a.zip"
	for _, tt := range []struct {
		name             string
		env              map[string]string
		off, refused, ci bool
		frozen           bool
		url              string
	}{
		{"a client with none of them", map[string]string{"PATH": "/bin"}, false, false, false, false, listed},
		{"a client offline", map[string]string{"JK_OFFLINE": "1"}, true, true, false, false, listed},
		{"a client without downloads", map[string]string{"JK_TOOLCHAIN_DOWNLOAD": "0"}, false, true, false, false, listed},
		{"a client's mirror", map[string]string{"JK_TEST_ACME_MIRROR": "http://own.invalid"}, false, false, false, false, "http://own.invalid/a.zip"},
		{"a client in a CI", map[string]string{"CI": "true"}, false, false, true, true, listed},
		{"one that sent no environment", nil, true, true, true, true, "http://mirror.invalid/a.zip"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := pack.WithJobEnv(context.Background(), tt.env)
			if got, why := p.offline(ctx); got != tt.off {
				t.Errorf("offline %v (%s), want %v", got, why, tt.off)
			}
			if got, why := p.downloadsOff(ctx); got != tt.refused {
				t.Errorf("downloads off %v (%s), want %v", got, why, tt.refused)
			}
			if got := p.ciName(tt.env); (got != "") != tt.ci {
				t.Errorf("CI variable %q, want one: %v", got, tt.ci)
			}
			if got := p.FormFrozen(tt.env); (got != "") != tt.frozen {
				t.Errorf("frozen %q, want %v", got, tt.frozen)
			}
			if got := p.mirror(ctx, "acmert")(listed); got != tt.url {
				t.Errorf("downloads from %s, want %s", got, tt.url)
			}
		})
	}
}
