package workspace

import (
	"errors"

	"github.com/pelletier/go-toml/v2/unstable"
)

// ManifestString is a string a manifest holds as a value.
type ManifestString struct {
	// Key is its key's path from the document's root; an array's elements have the array's.
	Key []string
	// Start and End are the bytes of the document between its quotes: the text as written, escapes and all.
	Start, End int
}

// ManifestStrings are the strings that the manifest data holds as values, in the order written.
func ManifestStrings(data []byte) ([]ManifestString, error) {
	var p unstable.Parser
	p.Reset(data)
	var out []ManifestString
	var table []string
	var value func(key []string, v *unstable.Node)
	pair := func(base []string, kv *unstable.Node) {
		parts, _ := keyParts(kv)
		value(append(append([]string(nil), base...), parts...), kv.Value())
	}
	value = func(key []string, v *unstable.Node) {
		switch v.Kind {
		case unstable.String:
			start, end := int(v.Raw.Offset), int(v.Raw.Offset+v.Raw.Length)
			quote := 1
			if raw := data[start:end]; len(raw) >= 6 && raw[0] == raw[1] && raw[1] == raw[2] {
				quote = 3
			}
			out = append(out, ManifestString{Key: key, Start: start + quote, End: end - quote})
		case unstable.InlineTable:
			for it := v.Children(); it.Next(); {
				if n := it.Node(); n.Kind == unstable.KeyValue {
					pair(key, n)
				}
			}
		case unstable.Array:
			for it := v.Children(); it.Next(); {
				value(key, it.Node())
			}
		}
	}
	for p.NextExpression() {
		switch x := p.Expression(); x.Kind {
		case unstable.Table, unstable.ArrayTable:
			table, _ = keyParts(x)
		case unstable.KeyValue:
			pair(table, x)
		}
	}
	if err := p.Error(); err != nil {
		var pe *unstable.ParserError
		if errors.As(err, &pe) {
			return nil, errors.New(pe.Message)
		}
		return nil, err
	}
	return out, nil
}
