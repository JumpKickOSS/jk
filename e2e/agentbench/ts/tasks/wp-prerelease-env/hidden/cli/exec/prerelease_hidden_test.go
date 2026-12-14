package exec

import (
	"slices"
	"testing"

	"github.com/urfave/cli/v3"
)

// woodpecker-cli exec takes the pre-release flag from the new variable and from the old one.
func TestHiddenPrereleaseEnvSources(t *testing.T) {
	var found *cli.BoolFlag
	for _, f := range flags {
		if b, ok := f.(*cli.BoolFlag); ok && slices.Contains(b.Sources.EnvKeys(), "CI_PIPELINE_RELEASE_PRE") {
			found = b
		}
	}
	if found == nil {
		t.Fatal("no exec flag reads CI_PIPELINE_RELEASE_PRE")
	}
	if !slices.Contains(found.Sources.EnvKeys(), "CI_COMMIT_PRERELEASE") {
		t.Fatalf("flag %s reads %v: the deprecated CI_COMMIT_PRERELEASE is not read any more", found.Name, found.Sources.EnvKeys())
	}
}
