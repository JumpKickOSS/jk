package secrets

import (
	"io"
	"os"
	"strings"
)

// ReadDotEnv parses a .env file in jk's dialect: KEY=value lines, # comments, an optional leading
// "export ", quotes removed and a comment after them, escapes only inside double quotes, no
// expansion. The Java pack reads the same dialect (its DotEnv; dotenv_test.go has the shared cases). Missing or unreadable
// is empty.
func ReadDotEnv(path string) map[string]string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	return ParseDotEnv(f)
}

// ParseDotEnv parses .env text (see ReadDotEnv); a later line for a name wins.
func ParseDotEnv(r io.Reader) map[string]string {
	out := map[string]string{}
	text, _ := io.ReadAll(r)
	for line := range strings.Lines(string(text)) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(line[len("export "):])
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		if !validEnvKey(key) {
			continue
		}
		out[key] = dotEnvValue(strings.TrimSpace(line[eq+1:]))
	}
	return out
}

func dotEnvValue(raw string) string {
	if s, quote := quotedValue(raw); quote == '\'' {
		return s
	} else if quote == '"' {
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
	if i := strings.Index(raw, " #"); i >= 0 {
		return strings.TrimSpace(raw[:i])
	}
	return raw
}

// quotedValue is what stands between raw's leading quote and the one that closes it, which only
// blanks and a # comment may follow; quote is 0 when raw is no quoted value.
func quotedValue(raw string) (s string, quote byte) {
	if len(raw) < 2 || raw[0] != '\'' && raw[0] != '"' {
		return "", 0
	}
	quote = raw[0]
	for i := 1; i < len(raw); i++ {
		switch {
		case raw[i] == '\\' && quote == '"':
			i++
		case raw[i] == quote:
			if rest := strings.TrimSpace(raw[i+1:]); rest == "" || rest[0] == '#' {
				return raw[1:i], quote
			}
		}
	}
	return "", 0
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
