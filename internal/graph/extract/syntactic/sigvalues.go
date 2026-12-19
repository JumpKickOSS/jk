package syntactic

import (
	"regexp"
	"strings"
)

// What a refusal of a change of parameters offers to copy is a call that applies: a new
// parameter's declaration in the file's language, with a value every call can pass. These write
// them, per language.

// ParamOf is the declaration of a parameter named name of type typ in the language of the file p
// ("name: typ", "typ name", "name typ"); "" for a language that declares no types, or typ "".
func ParamOf(p, name, typ string) string {
	typ = strings.TrimSpace(typ)
	if typ == "" {
		return ""
	}
	switch sigLang(p) {
	case langGo:
		return name + " " + typ
	case langJava:
		return typ + " " + name
	case langTS, langTSX:
		return name + ": " + typ
	}
	return ""
}

var (
	numberLitRE = regexp.MustCompile(`^-?(?:0[xXbBoO][0-9a-fA-F_]+|[0-9][0-9_]*(?:\.[0-9_]*)?(?:[eE][-+]?[0-9]+)?)$`)
	intLitRE    = regexp.MustCompile(`^-?(?:0[xXbBoO][0-9a-fA-F_]+|[0-9][0-9_]*)$`)
)

// LiteralType is the type of expr in the language of the file p when it is a literal whose type
// reads off it alone: a string, a whole or a decimal number, true or false; "" for anything else.
func LiteralType(p, expr string) string {
	e := strings.TrimSpace(expr)
	l := sigLang(p)
	kind := ""
	switch {
	case len(e) >= 2 && e[0] == '"' && e[len(e)-1] == '"',
		l != langGo && l != langJava && len(e) >= 2 && (e[0] == '\'' || e[0] == '`') && e[len(e)-1] == e[0],
		l == langGo && len(e) >= 2 && e[0] == '`' && e[len(e)-1] == '`':
		kind = "string"
	case e == "true" || e == "false":
		kind = "bool"
	case intLitRE.MatchString(e):
		kind = "int"
	case numberLitRE.MatchString(e):
		kind = "float"
	default:
		return ""
	}
	types := map[language]map[string]string{
		langGo:   {"string": "string", "bool": "bool", "int": "int", "float": "float64"},
		langJava: {"string": "String", "bool": "boolean", "int": "int", "float": "double"},
		langTS:   {"string": "string", "bool": "boolean", "int": "number", "float": "number"},
		langTSX:  {"string": "string", "bool": "boolean", "int": "number", "float": "number"},
	}
	return types[l][kind]
}

// ZeroOf is a value of type typ, in the language of the file p, that every call can pass whatever
// it sees: the type's zero value or empty value ("" for a string, 0, false, nil or null for a
// reference, an empty list); "" when the type has none that reads off its text alone.
func ZeroOf(p, typ string) string {
	t := strings.Join(strings.Fields(typ), " ")
	if t == "" {
		return ""
	}
	switch sigLang(p) {
	case langGo:
		switch {
		case t == "string":
			return `""`
		case t == "bool":
			return "false"
		case t == "error" || t == "any" || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "[]") ||
			strings.HasPrefix(t, "map[") || strings.HasPrefix(t, "func(") || strings.HasPrefix(t, "chan ") ||
			strings.HasPrefix(t, "<-chan") || strings.HasPrefix(t, "interface{"):
			return "nil"
		case predeclared[langGo][t] && t != "any":
			return "0"
		}
	case langJava:
		switch t {
		case "String":
			return `""`
		case "boolean":
			return "false"
		case "char":
			return `'\0'`
		case "byte", "short", "int", "long", "float", "double":
			return "0"
		}
		if strings.HasSuffix(t, "...") {
			return ""
		}
		return "null"
	case langTS, langTSX:
		switch {
		case t == "string":
			return `""`
		case t == "number":
			return "0"
		case t == "boolean":
			return "false"
		case t == "bigint":
			return "0n"
		case t == "any" || t == "unknown":
			return "undefined"
		case strings.HasSuffix(t, "[]"):
			return "[]"
		}
		for _, part := range strings.Split(t, "|") {
			switch strings.TrimSpace(part) {
			case "undefined", "void":
				return "undefined"
			case "null":
				return "null"
			}
		}
	}
	return ""
}
