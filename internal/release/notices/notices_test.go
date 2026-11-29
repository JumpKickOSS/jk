package notices

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// ReadTexts names each file once, by the directory it is listed in: on a case-insensitive file
// system a licenses/ directory must not be read a second time as LICENSES/.
func TestReadTexts(t *testing.T) {
	cases := []struct {
		name  string
		files []string
		want  []string
	}{
		{"top level only", []string{"LICENSE", "NOTICE.txt", "main.go"}, []string{"LICENSE", "NOTICE.txt"}},
		{"lower-case licenses", []string{"LICENSE", "licenses/grammars.json"}, []string{"LICENSE", "licenses/grammars.json"}},
		{"upper-case LICENSES", []string{"COPYING", "LICENSES/MIT.txt"}, []string{"COPYING", "LICENSES/MIT.txt"}},
		{"another directory", []string{"LICENSE", "docs/LICENSE"}, []string{"LICENSE"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range c.files {
				p := filepath.Join(dir, filepath.FromSlash(f))
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("text of "+f), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			ts, err := ReadTexts(dir)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, x := range ts {
				got = append(got, x.Name)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("names %v, want %v", got, c.want)
			}
		})
	}
}
