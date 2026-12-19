package mcp

import (
	"bytes"
	"encoding/json"
)

// Marshal is JSON without HTML escaping and without a trailing newline: the
// bytes every message, card and answer goes out as. Tool cards are paid for by
// the byte on every agent turn, so '<' stays '<', never "<".
func Marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'}), nil
}

// MustMarshal is [Marshal] for values that always encode.
func MustMarshal(v any) []byte {
	b, err := Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// Object is a JSON object whose members keep the order they were set in, so a
// card or an envelope is the same bytes on every call.
type Object []Member

// Member is one member of an [Object].
type Member struct {
	Key   string
	Value any
}

// Obj builds an Object from alternating keys and values.
func Obj(kv ...any) Object {
	o := make(Object, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		o = o.With(kv[i].(string), kv[i+1])
	}
	return o
}

// With is o with key set to v: replaced in place when present, appended
// otherwise.
func (o Object) With(key string, v any) Object {
	for i := range o {
		if o[i].Key == key {
			o[i].Value = v
			return o
		}
	}
	return append(o, Member{key, v})
}

// Get is the value of key.
func (o Object) Get(key string) (any, bool) {
	for _, m := range o {
		if m.Key == key {
			return m.Value, true
		}
	}
	return nil, false
}

// MarshalJSON writes the members in order.
func (o Object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, err := Marshal(m.Key)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		v, err := Marshal(m.Value)
		if err != nil {
			return nil, err
		}
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// Schema is the JSON Schema of a tool's arguments, or of one argument. It
// says as little as a card can: a type, an enum, a description only where the
// name does not say it all.
type Schema struct {
	Type string
	// Or is a second type a value may have ("integer" beside "boolean"): the schema's type is
	// the pair, and a value of neither, a string among them, is refused.
	Or          string
	Description string
	Enum        []string
	Items       *Schema
	Properties  []Prop
	Required    []string
	// Soft are the required names a call is not refused without: the card asks for them so an
	// agent passes them (goal). Not on the card.
	Soft []string
}

// Prop is one named property of an object [Schema].
type Prop struct {
	Name   string
	Schema Schema
}

// MarshalJSON writes type, description, enum, items, properties, required, in
// that order. An object from [ObjectOf] always has properties, even none; one
// from [AnyObject] has none.
func (s Schema) MarshalJSON() ([]byte, error) {
	o := Obj("type", s.Type)
	if s.Or != "" {
		o = Obj("type", []string{s.Type, s.Or})
	}
	if s.Description != "" {
		o = o.With("description", s.Description)
	}
	if len(s.Enum) > 0 {
		o = o.With("enum", s.Enum)
	}
	if s.Items != nil {
		o = o.With("items", s.Items)
	}
	if s.Properties != nil {
		props := make(Object, 0, len(s.Properties))
		for _, p := range s.Properties {
			props = append(props, Member{p.Name, p.Schema})
		}
		o = o.With("properties", props)
	}
	if len(s.Required) > 0 {
		o = o.With("required", s.Required)
	}
	return o.MarshalJSON()
}

// Prop is the property named name, if s has it.
func (s Schema) Prop(name string) (Schema, bool) {
	for _, p := range s.Properties {
		if p.Name == name {
			return p.Schema, true
		}
	}
	return Schema{}, false
}

// Without is s with the property name gone from its properties and from
// required.
func (s Schema) Without(name string) Schema {
	out := s
	out.Properties = []Prop{}
	for _, p := range s.Properties {
		if p.Name != name {
			out.Properties = append(out.Properties, p)
		}
	}
	out.Required = nil
	for _, r := range s.Required {
		if r != name {
			out.Required = append(out.Required, r)
		}
	}
	return out
}

// String is a string argument.
func String(description ...string) Schema {
	return Schema{Type: "string", Description: first(description)}
}

// Integer is an integer argument.
func Integer(description ...string) Schema {
	return Schema{Type: "integer", Description: first(description)}
}

// Boolean is a boolean argument.
func Boolean(description ...string) Schema {
	return Schema{Type: "boolean", Description: first(description)}
}

// BooleanOrInteger is an argument either true or false or a whole number: a switch that also
// takes a count.
func BooleanOrInteger(description ...string) Schema {
	return Schema{Type: "boolean", Or: "integer", Description: first(description)}
}

// Strings is a string-array argument.
func Strings(description ...string) Schema {
	return Schema{Type: "array", Items: &Schema{Type: "string"}, Description: first(description)}
}

// OneOf is a string drawn from a closed set: an enum says more per byte than
// prose.
func OneOf(values ...string) Schema { return Schema{Type: "string", Enum: values} }

// ObjectOf is an object schema with props, in order, and the names required.
func ObjectOf(props []Prop, required ...string) Schema {
	if props == nil {
		props = []Prop{}
	}
	return Schema{Type: "object", Properties: props, Required: required}
}

// AnyObject is an object argument whose keys the schema does not name.
func AnyObject(description ...string) Schema {
	return Schema{Type: "object", Description: first(description)}
}

// P is a [Prop].
func P(name string, s Schema) Prop { return Prop{name, s} }

func first(s []string) string {
	if len(s) == 0 {
		return ""
	}
	return s[0]
}
