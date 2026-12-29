package secrets

import (
	"os"
	"slices"
	"strings"
)

// ReadDotEnv reads a .env file in jk's dialect, the one place that does: jk dev, jk env, the masks and
// the code graph all take a value from here, and the Java pack reads the same (its DotEnv;
// dotenv_test.go has the shared cases). Missing or unreadable is empty.
//
// A line is KEY=value, with an optional "export " before it, and # starts a comment. A value may stand in
// '…', "…" or `…`, over several lines, as Node's --env-file and the dotenv package read it; only blanks
// and a comment may follow the closing quote. Escapes count inside double quotes alone, and nothing is
// expanded. A quote that is not closed is part of a value that ends with its line, as in both of
// those, so the lines after it are read.
func ReadDotEnv(path string) map[string]string {
	text, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return ParseDotEnv(string(text))
}

// ParseDotEnv is the values of a .env file's text (see ReadDotEnv); a later line for a name wins.
func ParseDotEnv(text string) map[string]string {
	out := map[string]string{}
	for _, v := range DotEnvVars(strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n")) {
		out[v.Name] = v.Value
	}
	return out
}

// DotEnvVar is a variable a .env file sets: the line its name stands on, from 0, and where in that line.
type DotEnvVar struct {
	Name, Value string
	Line, Col   int
}

// DotEnvVars is what the lines of a .env file set (see ReadDotEnv), in their order.
func DotEnvVars(lines []string) []DotEnvVar {
	var out []DotEnvVar
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		rest := line
		if i == 0 {
			rest = strings.TrimPrefix(rest, "\ufeff") // Windows' editors write one
		}
		if rest = strings.TrimLeft(rest, blanks); strings.HasPrefix(rest, "#") {
			continue
		}
		if after, ok := strings.CutPrefix(rest, "export"); ok && after != "" && strings.ContainsRune(blanks, rune(after[0])) {
			rest = strings.TrimLeft(after, blanks)
		}
		key, raw, ok := strings.Cut(rest, "=")
		if !ok {
			continue
		}
		v := DotEnvVar{Name: strings.TrimRight(key, blanks), Line: i, Col: len(line) - len(rest)}
		raw = strings.TrimLeft(raw, blanks)
		if s, closes, ok := severalLines(raw, lines[i+1:]); ok {
			v.Value, i = s, i+closes
		} else {
			v.Value = dotEnvValue(strings.TrimRight(raw, blanks))
		}
		if validEnvKey(v.Name) {
			out = append(out, v)
		}
	}
	return out
}

const blanks = " \t\r\v\f"

// dotEnvValue is the value a line alone holds.
func dotEnvValue(raw string) string {
	if quote := openingQuote(raw); quote != 0 {
		for i := 1; i < len(raw); i++ {
			switch {
			case raw[i] == '\\' && quote == '"':
				i++
			case raw[i] == quote && endsValue(raw[i+1:]):
				return unquoted(raw[1:i], quote)
			}
		}
	}
	if i := strings.Index(raw, " #"); i >= 0 {
		return strings.TrimSpace(raw[:i])
	}
	return raw
}

// severalLines is the value that a quote opens in raw, the end of a line, and closes in one of the
// lines below it: the closes-th. As for the dotenv package the next such quote is the one that closes,
// and where something else follows it none does.
func severalLines(raw string, below []string) (value string, closes int, ok bool) {
	quote := openingQuote(raw)
	if quote == 0 || closingQuote(raw[1:], quote) >= 0 {
		return "", 0, false
	}
	for n, line := range below {
		at := closingQuote(line, quote)
		if at < 0 {
			continue
		}
		if !endsValue(line[at+1:]) {
			break
		}
		all := slices.Concat([]string{raw[1:]}, below[:n], []string{line[:at]})
		return unquoted(strings.Join(all, "\n"), quote), n + 1, true
	}
	return "", 0, false
}

// openingQuote is the quote raw starts with, or 0.
func openingQuote(raw string) byte {
	if raw != "" && strings.IndexByte("'\"`", raw[0]) >= 0 {
		return raw[0]
	}
	return 0
}

// closingQuote is where the first quote in line is that may close a value, or -1.
func closingQuote(line string, quote byte) int {
	for i := 0; i < len(line); i++ {
		switch {
		case line[i] == '\\' && quote == '"':
			i++
		case line[i] == quote:
			return i
		}
	}
	return -1
}

// endsValue reports whether rest, what follows a quote on its line, lets the quote close a value.
func endsValue(rest string) bool {
	rest = strings.TrimLeft(rest, blanks)
	return rest == "" || rest[0] == '#'
}

// unquoted is what s, the text between two quotes, stands for.
func unquoted(s string, quote byte) string {
	if quote != '"' {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		case '"', '\\':
			b.WriteByte(s[i])
		default:
			b.WriteByte('\\')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func validEnvKey(k string) bool {
	for i, r := range k {
		letter := r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z'
		if !letter && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return k != ""
}
