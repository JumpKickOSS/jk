package protocol

import (
	"encoding/json"
	"io/fs"

	"jumpkick.build/jk/protocol/schema"
)

// SchemaBase is the base URL of every schema's $id; a schema reference such as
// "client-job.schema.json#/$defs/SubmitParams" is relative to it.
const SchemaBase = schema.Base

// SchemaFS returns the schema files (schema/*.json).
func SchemaFS() fs.FS { return schema.FS() }

// SchemaFiles returns the schema file names, sorted.
func SchemaFiles() []string { return schema.Files() }

func jsonMarshal(v any) ([]byte, error) { return json.Marshal(v) }

// FragmentSchemaFile is the protocol's copy of the graph fragment schema; its source is
// internal/graph/fragment.schema.json. Package protocol/graphwire decodes fragments into
// internal/graph's types and holds the copy to its source.
const FragmentSchemaFile = "graph-fragment.schema.json"
