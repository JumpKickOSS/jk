package sqlpack

import (
	"strings"

	"jumpkick.build/jk/packs/sql/catalog"
)

// builtin are PostgreSQL's pg_catalog types as SQL spells them, with their neutral kind.
var builtin = map[string][2]string{
	"int2": {"smallint", "int16"}, "int4": {"integer", "int32"}, "int8": {"bigint", "int64"},
	"float4": {"real", "float32"}, "float8": {"double precision", "float64"},
	"bool": {"boolean", "bool"}, "numeric": {"numeric", "decimal"},
	"varchar": {"character varying", "string"}, "bpchar": {"character", "string"},
	"timestamp": {"timestamp without time zone", "timestamp"}, "timestamptz": {"timestamp with time zone", "timestamptz"},
	"time": {"time without time zone", "time"}, "timetz": {"time with time zone", "time"},
	"interval": {"interval", "interval"}, "bit": {"bit", "other"}, "varbit": {"bit varying", "other"},
	"char": {`"char"`, "string"},
}

// plain are the other types whose neutral kind is known.
var plain = map[string]string{
	"text": "text", "citext": "text", "name": "string", "xml": "text",
	"bytea": "bytes", "uuid": "uuid", "json": "json", "jsonb": "json", "date": "date",
	"money": "decimal", "oid": "int32", "inet": "other", "cidr": "other", "macaddr": "other",
}

// serials are the pseudo-types that are an integer with a sequence default.
var serials = map[string]string{"serial": "int4", "serial4": "int4", "bigserial": "int8", "serial8": "int8",
	"smallserial": "int2", "serial2": "int2"}

// typeOf is a TypeName node's type; enum names an enum the catalog knows ("" when not).
func typeOf(tn node, enum func(schema, name string) string) catalog.Type {
	ns := names(list(tn, "names"))
	if len(ns) == 0 {
		return catalog.Type{Engine: "?", Neutral: "other"}
	}
	base := ns[len(ns)-1]
	var mods []int
	for _, m := range list(tn, "typmods") {
		if v, ok := constInt(m); ok {
			mods = append(mods, v)
		}
	}
	var t catalog.Type
	switch b, ok := builtin[base]; {
	case ok && (len(ns) == 1 || ns[0] == "pg_catalog"):
		t = catalog.Type{Engine: b[0], Neutral: b[1]}
		switch base {
		case "numeric":
			if len(mods) > 0 {
				t.Engine += "(" + joinInts(mods) + ")"
				t.Neutral = "decimal(" + joinInts(mods) + ")"
				if len(mods) == 1 {
					t.Neutral = "decimal(" + itoa(mods[0]) + ",0)"
				}
			}
		case "varchar", "bpchar", "bit", "varbit":
			if len(mods) > 0 {
				t.Engine += "(" + joinInts(mods) + ")"
			}
		case "timestamp", "timestamptz", "time", "timetz":
			if len(mods) > 0 {
				word := "time"
				if strings.HasPrefix(base, "timestamp") {
					word = "timestamp"
				}
				t.Engine = strings.Replace(b[0], word, word+"("+itoa(mods[0])+")", 1)
			}
		}
	default:
		qual := strings.Join(quoteAll(ns), ".")
		t = catalog.Type{Engine: qual, Neutral: "other"}
		if k, ok := plain[base]; ok && (len(ns) == 1 || ns[0] == "pg_catalog") {
			t.Neutral = k
		} else if enum != nil {
			schema := ""
			if len(ns) > 1 {
				schema = ns[len(ns)-2]
			}
			if e := enum(schema, base); e != "" {
				t.Neutral = "enum<" + e + ">"
			}
		}
		if len(mods) > 0 {
			t.Engine += "(" + joinInts(mods) + ")"
		}
	}
	if len(list(tn, "arrayBounds")) > 0 {
		t.Engine += "[]"
		t.Neutral = "array<" + t.Neutral + ">"
	}
	if boolean(tn, "setof") {
		t.Engine = "setof " + t.Engine
	}
	return t
}

func quoteAll(ns []string) []string {
	out := make([]string, len(ns))
	for i, n := range ns {
		out[i] = quoteIdent(n)
	}
	return out
}

func joinInts(v []int) string {
	s := make([]string, len(v))
	for i, n := range v {
		s[i] = itoa(n)
	}
	return strings.Join(s, ",")
}
