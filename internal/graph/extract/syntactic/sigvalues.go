package syntactic

import (
	"math"
	"regexp"
	"strconv"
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
	// javaNumRE is a Java number literal with its type's suffix: L a long, F a float, D a double.
	javaNumRE = regexp.MustCompile(`^-?(?:0[xXbB][0-9a-fA-F_]+|[0-9][0-9_]*(?:\.[0-9_]*)?(?:[eE][-+]?[0-9]+)?)([lLfFdD]?)$`)
	// charLitRE is a one-character literal in single quotes, an escape included.
	charLitRE = regexp.MustCompile(`^'(?:[^'\\]|\\.[0-9a-fA-F]*)'$`)
)

// LiteralType is the type of expr in the language of the file p when it is a literal whose type
// reads off it alone: a string, a character, a whole or a decimal number (Java's by its suffix,
// TypeScript's bigint by its n), true or false; "" for anything else, and for a Java whole number
// that no int holds and no L marks (it does not compile).
func LiteralType(p, expr string) string {
	e := strings.TrimSpace(expr)
	l := sigLang(p)
	switch {
	case len(e) >= 2 && e[0] == '"' && e[len(e)-1] == '"',
		l != langGo && l != langJava && len(e) >= 2 && (e[0] == '\'' || e[0] == '`') && e[len(e)-1] == e[0],
		l == langGo && len(e) >= 2 && e[0] == '`' && e[len(e)-1] == '`':
		return map[language]string{langGo: "string", langJava: "String", langTS: "string", langTSX: "string"}[l]
	case e == "true" || e == "false":
		return map[language]string{langGo: "bool", langJava: "boolean", langTS: "boolean", langTSX: "boolean"}[l]
	}
	switch l {
	case langGo:
		switch {
		case charLitRE.MatchString(e):
			return "rune"
		case intLitRE.MatchString(e):
			return "int"
		case numberLitRE.MatchString(e):
			return "float64"
		}
	case langJava:
		if charLitRE.MatchString(e) {
			return "char"
		}
		m := javaNumRE.FindStringSubmatch(e)
		if m == nil {
			return ""
		}
		switch strings.ToLower(m[1]) {
		case "l":
			return "long"
		case "f":
			return "float"
		case "d":
			return "double"
		}
		if !intLitRE.MatchString(e) {
			return "double"
		}
		if n, err := strconv.ParseInt(strings.ReplaceAll(e, "_", ""), 0, 64); err != nil || n > math.MaxInt32 || n < math.MinInt32 {
			return "" // past an int without an L: not Java
		}
		return "int"
	case langTS, langTSX:
		switch {
		case strings.HasSuffix(e, "n") && intLitRE.MatchString(strings.TrimSuffix(e, "n")):
			return "bigint"
		case numberLitRE.MatchString(e):
			return "number"
		}
	}
	return ""
}

// ZeroOf is a value of the parameter d, in the language of the file p, that every call can pass
// whatever it sees and that means nothing yet: the type's zero or empty value ("" for a string, 0,
// false, nil for Go's references, an empty list, Optional.empty(), undefined or null where the
// type admits it). It is "" where no such value is honest, so that the caller asks for one instead
// of inventing it: a parameter taking the rest of the arguments (a value would be one of them), a
// function type, a type variable or a named type, a union without undefined or null, and Java's
// boxed numbers and references other than String, Optional and arrays (null there is a crash
// waiting for its first use).
func ZeroOf(p string, d ParamDecl) string {
	if d.Variadic {
		return ""
	}
	t := strings.Join(strings.Fields(d.Type), " ")
	if t == "" {
		return ""
	}
	switch sigLang(p) {
	case langGo:
		switch {
		case strings.HasPrefix(t, "..."):
			return ""
		case t == "string":
			return `""`
		case t == "bool":
			return "false"
		case t == "error" || t == "any" || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "[]") ||
			strings.HasPrefix(t, "map[") || strings.HasPrefix(t, "func(") || t == "func()" || strings.HasPrefix(t, "chan") ||
			strings.HasPrefix(t, "<-chan") || strings.HasPrefix(t, "interface{") || strings.HasPrefix(t, "interface {"):
			return "nil"
		case strings.HasPrefix(t, "[") && arrayLenRE.MatchString(t):
			return t + "{}"
		case predeclared[langGo][t] && t != "any" && t != "comparable":
			return "0"
		}
	case langJava:
		t = javaModsRE.ReplaceAllString(t, "")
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
		switch {
		case strings.HasSuffix(t, "..."):
			return ""
		case t == "Optional" || strings.HasPrefix(t, "Optional<"):
			return "Optional.empty()"
		case strings.HasSuffix(t, "[]") && !strings.ContainsAny(t, "<"):
			// An empty array of its element type, the dimensions after it kept.
			return "new " + strings.Replace(t, "[]", "[0]", 1)
		}
	case langTS, langTSX:
		if strings.Contains(t, "=>") {
			return "" // a function type: no function is a zero
		}
		if parts := topSplit(t, '|'); len(parts) > 1 {
			for _, part := range parts {
				switch strings.TrimSpace(part) {
				case "undefined", "void":
					return "undefined"
				}
			}
			for _, part := range parts {
				if strings.TrimSpace(part) == "null" {
					return "null"
				}
			}
			return ""
		}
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
		case strings.HasSuffix(t, "[]") || strings.HasPrefix(t, "Array<") || strings.HasPrefix(t, "ReadonlyArray<"):
			return "[]"
		}
	}
	return ""
}

var (
	arrayLenRE = regexp.MustCompile(`^\[[0-9]+\]`)
	// javaModsRE is a parameter's modifiers and annotations before its type.
	javaModsRE = regexp.MustCompile(`^(?:(?:final|@[\p{L}_][\p{L}\p{Nd}_.]*(?:\([^)]*\))?)\s+)+`)
)

// topSplit is s split at sep outside brackets, parentheses and angle brackets.
func topSplit(s string, sep byte) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '(' || c == '[' || c == '{' || c == '<':
			depth++
		case c == ')' || c == ']' || c == '}' || c == '>':
			depth--
		case c == sep && depth == 0:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}
