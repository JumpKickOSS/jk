package nodepack

import (
	"slices"
	"testing"
)

// The notes TypeScript keeps of what it wrote are outputs of the build that writes them, wherever
// the configuration puts them outside the output directory.
func TestBuildInfos(t *testing.T) {
	const plain = `"outDir": "dist"`
	for name, c := range map[string]struct {
		script string
		files  map[string]string
		want   []string
	}{
		"composite with a root directory": {"tsc -b", map[string]string{"tsconfig.json": `{"compilerOptions": {"composite": true, "rootDir": "src", "outDir": "dist"}}`}, []string{"tsconfig.tsbuildinfo"}},
		"in the output directory":         {"tsc -b", map[string]string{"tsconfig.json": `{"compilerOptions": {"composite": true, ` + plain + `}}`}, nil},
		"not incremental":                 {"tsc", map[string]string{"tsconfig.json": `{"compilerOptions": {"rootDir": "src", ` + plain + `}}`}, nil},
		"tsc -b without composite":        {"tsc -b", map[string]string{"tsconfig.json": `{"compilerOptions": {"rootDir": "src", ` + plain + `}}`}, []string{"tsconfig.tsbuildinfo"}},
		"named":                           {"tsc", map[string]string{"tsconfig.json": `{"compilerOptions": {"incremental": true, "tsBuildInfoFile": "./.cache/info", ` + plain + `}}`}, []string{".cache/info"}},
		"named in node_modules":           {"tsc", map[string]string{"tsconfig.json": `{"compilerOptions": {"incremental": true, "tsBuildInfoFile": "node_modules/.cache/info"}}`}, nil},
		"no output directory":             {"tsc", map[string]string{"tsconfig.build.json": `{"compilerOptions": {"incremental": true}}`}, []string{"tsconfig.build.tsbuildinfo"}},
		"a check only":                    {"tsc -b", map[string]string{"tsconfig.json": `{"compilerOptions": {"composite": true, "noEmit": true}}`}, nil},
		"extended, and turned off": {"tsc", map[string]string{"base.json": `{"compilerOptions": {"incremental": true, "rootDir": "src", ` + plain + `}}`,
			"tsconfig.json": `{"extends": "./base.json"}`, "tsconfig.off.json": `{"extends": "./base.json", "compilerOptions": {"incremental": false}}`}, []string{"tsconfig.tsbuildinfo", "base.tsbuildinfo"}},
		"composite over incremental": {"tsc", map[string]string{"tsconfig.json": `{"compilerOptions": {"incremental": false, "composite": true, "rootDir": "src", ` + plain + `}}`}, []string{"tsconfig.tsbuildinfo"}},
		"a nested member's":          {"tsc -b", map[string]string{"tsconfig.json": `{"files": [], "references": [{"path": "inner"}]}`, "inner/tsconfig.json": `{"compilerOptions": {"composite": true}}`}, []string{"tsconfig.tsbuildinfo"}},
	} {
		dir := t.TempDir()
		write(t, dir, c.files)
		m := &member{dir: dir, pj: &PackageJSON{Scripts: map[string]string{"build": c.script}}, out: Output{Dir: "dist"}, nested: []string{"inner"}}
		if got := buildInfos(m); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
