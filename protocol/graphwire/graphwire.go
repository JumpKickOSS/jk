// Package graphwire is the typed side of graph/extract: it decodes the raw fragments of a
// protocol.ExtractResult into internal/graph's model (validating each) and encodes them back. It
// keeps package protocol free of the graph model, so a change there never reaches every importer of
// the protocol.
package graphwire

import (
	"encoding/json"
	"fmt"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/protocol"
)

// Decode reads one fragment; graph.Fragment's decoder validates it against the model.
func Decode(raw json.RawMessage) (*graph.Fragment, error) {
	var f graph.Fragment
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("graph fragment: %w", err)
	}
	return &f, nil
}

// Encode writes one fragment in its wire form.
func Encode(f *graph.Fragment) (json.RawMessage, error) {
	b, err := json.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("graph fragment %s: %w", f.Unit, err)
	}
	return b, nil
}

// Fragments decodes every fragment of a result, stopping at the first that does not decode.
func Fragments(r protocol.ExtractResult) ([]*graph.Fragment, error) {
	out := make([]*graph.Fragment, 0, len(r.Fragments))
	for i, raw := range r.Fragments {
		f, err := Decode(raw)
		if err != nil {
			return nil, fmt.Errorf("fragment %d: %w", i, err)
		}
		out = append(out, f)
	}
	return out, nil
}

// Result builds an ExtractResult from typed fragments.
func Result(fs []*graph.Fragment, diags []protocol.Diagnostic) (protocol.ExtractResult, error) {
	r := protocol.ExtractResult{Diagnostics: diags}
	for _, f := range fs {
		b, err := Encode(f)
		if err != nil {
			return r, err
		}
		r.Fragments = append(r.Fragments, b)
	}
	return r, nil
}
