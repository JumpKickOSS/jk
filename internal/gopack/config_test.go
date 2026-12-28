package gopack

import (
	"encoding/json"
	"testing"

	"jumpkick.build/jk/protocol"
)

// What is wrong with a [go] table is a diagnostic at its key, with the nearest key the table has.
func TestReadConfigSaysWhatIsWrong(t *testing.T) {
	for _, c := range []struct{ tables, key, want string }{
		{`{"go":{"target":["linux/amd64"]}}`, "go.target", "[go] unknown key `target`; did you mean `targets`?"},
		{`{"go":{"zzzzzz":1}}`, "go.zzzzzz", "[go] unknown key `zzzzzz` — expected one of: version, targets, cgo, tags, vet, trimpath, image"},
		{`{"go":{"image":{"program":{}}}}`, "go.image.program", "[go.image] unknown key `program`; did you mean `programs`?"},
		{`{"go":{"targets":"linux/amd64"}}`, "go.targets", "[go] targets: want a list of strings, not string"},
		{`{"go":{"cgo":"on"}}`, "go.cgo", "[go] cgo: want true or false, not string"},
		{`{"go":{"targets":["linux/amd64"],"trimpath":true}}`, "", ""},
	} {
		for _, root := range []bool{true, false} {
			own, up := json.RawMessage(c.tables), json.RawMessage(nil)
			if root {
				own, up = up, own
			}
			_, bad, err := readConfig(up, own)
			if err != nil {
				t.Fatal(err)
			}
			if bad == nil {
				bad = &protocol.Diagnostic{}
			} else if bad.Code != codeConfig || bad.Severity != protocol.SeverityError {
				t.Errorf("%s: %+v", c.tables, bad)
			}
			if bad.Message != c.want || bad.ManifestKey != c.key {
				t.Errorf("%s: %q at %q, want %q at %q", c.tables, bad.Message, bad.ManifestKey, c.want, c.key)
			}
		}
	}
}
