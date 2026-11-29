// Package schema embeds the protocol's JSON Schema files (the definition of every message). It is a
// leaf with no dependencies, so both package protocol and the validator in protocol/validate can
// read the schemas without importing each other.
package schema

import (
	"embed"
	"io/fs"
	"path"
	"sort"
)

//go:embed *.json
var files embed.FS

// Base is the base URL of every schema's $id; a schema reference such as
// "client-job.schema.json#/$defs/SubmitParams" is relative to it.
const Base = "https://jumpkick.build/protocol/"

// FS returns the schema files.
func FS() fs.FS { return files }

// Files returns the schema file names, sorted.
func Files() []string {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		panic(err)
	}
	var out []string
	for _, e := range entries {
		if path.Ext(e.Name()) == ".json" {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}
