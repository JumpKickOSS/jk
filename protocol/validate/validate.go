// Package validate checks JSON against the protocol's schemas. It is separate from package protocol
// so a binary that only speaks the protocol does not link (or initialise) the JSON Schema library.
package validate

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"jumpkick.build/jk/protocol/schema"
)

// Validator validates JSON against the contract schemas. It is safe for concurrent use.
type Validator struct {
	compiler *jsonschema.Compiler
	mu       sync.Mutex
	compiled map[string]*jsonschema.Schema
}

// New loads every schema.
func New() (*Validator, error) {
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseLoader(noLoader{})
	for _, name := range schema.Files() {
		b, err := fs.ReadFile(schema.FS(), name)
		if err != nil {
			return nil, err
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if err := c.AddResource(schema.Base+name, doc); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
	}
	return &Validator{compiler: c, compiled: map[string]*jsonschema.Schema{}}, nil
}

// noLoader refuses every URL that is not one of the embedded schemas: validation never reaches
// the network or the filesystem.
type noLoader struct{}

func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("schema %s is not one of the protocol schemas", url)
}

// Schema compiles a schema reference ("file.schema.json#/$defs/Name"), caching it.
func (v *Validator) Schema(ref string) (*jsonschema.Schema, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if s, ok := v.compiled[ref]; ok {
		return s, nil
	}
	s, err := v.compiler.Compile(schema.Base + ref)
	if err != nil {
		return nil, err
	}
	v.compiled[ref] = s
	return s, nil
}

// ValidateJSON validates raw JSON against a schema reference.
func (v *Validator) ValidateJSON(ref string, raw []byte) error {
	s, err := v.Schema(ref)
	if err != nil {
		return err
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return err
	}
	return s.Validate(inst)
}

// Validate marshals a Go value and validates it against a schema reference.
func (v *Validator) Validate(ref string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return v.ValidateJSON(ref, raw)
}
