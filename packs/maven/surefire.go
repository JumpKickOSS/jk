package mavenpack

import (
	"cmp"
	"path"
	"path/filepath"
	"sort"

	"jumpkick.build/jk/packs/jvmtool"
	"jumpkick.build/jk/packsdk/junit"
	"jumpkick.build/jk/protocol"
)

// ReportSurefire is the report format of the pack's test runs: a module's
// target/surefire-reports directory of TEST-*.xml files, as Surefire writes them.
const ReportSurefire = "surefire"

// collectSurefire reads the reports of the modules whose report directories are dirs (each
// <reactor>/<module>/target/surefire-reports): one container per test class, below the module's
// artifactId; one case per testcase. A failure's location is the test class's own frame in the
// stack, as a file under the module's test sources when it is there.
func collectSurefire(r *Reactor, dirs []string) (protocol.CollectResult, error) {
	var out protocol.CollectResult
	for _, dir := range dirs {
		mod := moduleOf(r, dir)
		files, _ := filepath.Glob(filepath.Join(dir, "TEST-*.xml"))
		sort.Strings(files)
		for _, f := range files {
			suites, err := junit.ReadFile(f)
			if err != nil {
				return out, err
			}
			for _, s := range suites {
				junit.Add(&out, []string{mod.POM.ArtifactID}, s, junit.Options{Locate: func(c junit.Case, _ []string, stack string) *protocol.Location {
					return jvmtool.FrameLocation(r.Root, []string{path.Join(mod.Dir, "src/test/java")}, cmp.Or(c.Classname, s.Name), stack)
				}})
			}
		}
	}
	junit.Number(&out)
	return out, nil
}

// moduleOf is the module whose target/surefire-reports dir is.
func moduleOf(r *Reactor, dir string) Module {
	modDir := filepath.Dir(filepath.Dir(filepath.Clean(dir)))
	for _, m := range r.Modules {
		if filepath.Join(r.Root, filepath.FromSlash(m.Dir)) == modDir {
			return m
		}
	}
	return Module{Dir: ".", POM: &POM{ArtifactID: filepath.Base(modDir)}}
}
