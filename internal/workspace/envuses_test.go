package workspace

import (
	"slices"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/secrets"
)

// What a manifest takes from the environment is found by its shape in any table, a harness's own
// included, each reference under the key it is set by.
func TestEnvUses(t *testing.T) {
	m, err := ParseManifest("jk.toml", []byte(`name = "app"
[test]
env = ["CI_HOME", { API_TOKEN = "${CI_VALUE}", MODE = "fast" }]
[test.suites.it]
env = [{ URL = "https://${env:HOST}/" }]
tags = ["slow", "${TAG}"]
[java.sample]
password = "env:DB_PW"
note = "an env:NAME inside text"
`), testClaims(t))
	if err != nil {
		t.Fatal(err)
	}
	refs, forwarded := m.EnvUses()
	slices.SortFunc(refs, func(a, b secrets.Setting) int { return strings.Compare(a.Name, b.Name) })
	want := []secrets.Setting{{Name: "API_TOKEN", Value: "${CI_VALUE}"}, {Name: "URL", Value: "https://${env:HOST}/"}, {Name: "password", Value: "${DB_PW}"}, {Name: "tags", Value: "${TAG}"}}
	if !slices.Equal(refs, want) {
		t.Errorf("refs = %v, want %v", refs, want)
	}
	if !slices.Equal(forwarded, []string{"CI_HOME"}) {
		t.Errorf("forwarded = %v, want [CI_HOME]", forwarded)
	}
	if refs, forwarded := (*Manifest)(nil).EnvUses(); refs != nil || forwarded != nil {
		t.Errorf("no manifest: %v %v", refs, forwarded)
	}
}
