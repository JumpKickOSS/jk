package sqlpack

import (
	"strings"
)

// A Stmt is one statement of a SQL file as the splitter cut it.
type Stmt struct {
	// Text is the statement without its terminating ';', from its first token.
	Text string
	// Offset is Text's byte offset in the file; Line its 1-based line.
	Offset, Line int
	// Kind is "" for SQL, StmtPsql for a psql meta-command line (\connect, \restrict) and
	// StmtCopyData for the rows of a COPY … FROM stdin: neither is SQL a parser reads.
	Kind string
}

// Statement kinds that are not SQL.
const (
	StmtPsql     = "psql"
	StmtCopyData = "copy-data"
)

// Split cuts a PostgreSQL script into statements at the semicolons outside quotes, comments,
// dollar-quoted bodies and BEGIN ATOMIC … END blocks, the way psql sends them. It never fails:
// an unterminated quote or comment runs to the end of the input. Statements holding only
// comments are dropped. A psql meta-command (a line starting with '\' between statements) is
// a statement of its own, and so are the rows after a COPY … FROM stdin, up to the line "\.".
func Split(src string) []Stmt {
	var out []Stmt
	s := splitter{src: src}
	for {
		st, ok := s.next()
		if !ok {
			return out
		}
		out = append(out, st)
		if st.Kind == "" && copyFromStdin(st.Text) {
			if data, ok := s.copyData(); ok {
				out = append(out, data)
			}
		}
	}
}

type splitter struct {
	src  string
	pos  int
	line int // lines before pos, counted lazily by lineAt
	lpos int
}

// lineAt is the 1-based line of offset off (off never moves backwards between calls).
func (s *splitter) lineAt(off int) int {
	s.line += strings.Count(s.src[s.lpos:off], "\n")
	s.lpos = off
	return s.line + 1
}

// next is the next statement, or false at the end of the input.
func (s *splitter) next() (Stmt, bool) {
	src := s.src
	for {
		// Skip blanks and comments between statements.
		s.pos = skipSpaceAndComments(src, s.pos)
		if s.pos >= len(src) {
			return Stmt{}, false
		}
		if src[s.pos] == ';' {
			s.pos++
			continue
		}
		break
	}
	start := s.pos
	if src[start] == '\\' {
		end := strings.IndexByte(src[start:], '\n')
		if end < 0 {
			end = len(src) - start
		}
		s.pos = start + end
		return Stmt{Text: strings.TrimRight(src[start:s.pos], " \t\r"), Offset: start, Line: s.lineAt(start), Kind: StmtPsql}, true
	}
	var atomic, cases int // BEGIN ATOMIC depth, CASE depth inside it
	var prev string       // the previous word, upper-cased
	i := start
	for i < len(src) {
		c := src[i]
		switch {
		case c == ';' && atomic == 0:
			s.pos = i + 1
			return s.stmt(start, i), true
		case c == '\'':
			i = skipQuoted(src, i, '\'', escapeString(src, i))
			continue
		case c == '"':
			i = skipQuoted(src, i, '"', false)
			continue
		case c == '-' && i+1 < len(src) && src[i+1] == '-':
			i = skipLine(src, i)
			continue
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i = skipBlock(src, i)
			continue
		case c == '$':
			if end, ok := dollarQuote(src, i); ok {
				i = end
				continue
			}
		case isIdentStart(c):
			j := i + 1
			for j < len(src) && isIdentPart(src[j]) {
				j++
			}
			w := strings.ToUpper(src[i:j])
			switch {
			case w == "ATOMIC" && prev == "BEGIN":
				atomic++
			case atomic > 0 && w == "CASE":
				cases++
			case atomic > 0 && w == "END":
				if cases > 0 {
					cases--
				} else {
					atomic--
				}
			}
			prev = w
			i = j
			continue
		}
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			prev = ""
		}
		i++
	}
	s.pos = len(src)
	return s.stmt(start, len(src)), true
}

func (s *splitter) stmt(start, end int) Stmt {
	text := strings.TrimRight(s.src[start:end], " \t\r\n")
	return Stmt{Text: text, Offset: start, Line: s.lineAt(start)}
}

// copyData is the rows after a COPY … FROM stdin: everything up to and including the line "\.".
func (s *splitter) copyData() (Stmt, bool) {
	src := s.src
	i := s.pos
	if nl := strings.IndexByte(src[i:], '\n'); nl >= 0 {
		i += nl + 1 // the rest of the COPY's own line
	} else {
		return Stmt{}, false
	}
	start := i
	for i < len(src) {
		nl := strings.IndexByte(src[i:], '\n')
		end := len(src)
		if nl >= 0 {
			end = i + nl
		}
		if strings.TrimRight(src[i:end], "\r") == `\.` {
			s.pos = end
			return Stmt{Text: src[start:end], Offset: start, Line: s.lineAt(start), Kind: StmtCopyData}, true
		}
		i = end + 1
	}
	s.pos = len(src)
	return Stmt{Text: src[start:], Offset: start, Line: s.lineAt(start), Kind: StmtCopyData}, start < len(src)
}

// copyFromStdin reports whether a statement is COPY … FROM STDIN (rows follow it inline).
func copyFromStdin(text string) bool {
	if len(text) < 4 || !strings.EqualFold(text[:4], "copy") {
		return false
	}
	words := strings.Fields(strings.ToLower(text))
	for i := 1; i+1 < len(words); i++ {
		if words[i] == "from" && strings.HasPrefix(words[i+1], "stdin") {
			return true
		}
	}
	return false
}

func skipSpaceAndComments(src string, i int) int {
	for i < len(src) {
		switch c := src[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
			i++
		case c == '-' && i+1 < len(src) && src[i+1] == '-':
			i = skipLine(src, i)
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			i = skipBlock(src, i)
		default:
			return i
		}
	}
	return i
}

func skipLine(src string, i int) int {
	if nl := strings.IndexByte(src[i:], '\n'); nl >= 0 {
		return i + nl + 1
	}
	return len(src)
}

// skipBlock skips a /* … */ comment, nested as PostgreSQL nests them.
func skipBlock(src string, i int) int {
	depth := 0
	for i < len(src) {
		switch {
		case strings.HasPrefix(src[i:], "/*"):
			depth++
			i += 2
		case strings.HasPrefix(src[i:], "*/"):
			depth--
			i += 2
			if depth == 0 {
				return i
			}
		default:
			i++
		}
	}
	return len(src)
}

// escapeString reports whether the quote at i opens an E'…' string (backslash escapes).
func escapeString(src string, i int) bool {
	return i > 0 && (src[i-1] == 'E' || src[i-1] == 'e') && (i < 2 || !isIdentPart(src[i-2]))
}

// skipQuoted skips a string or quoted identifier opened at i: a doubled quote is one quote,
// and in an escape string a backslash escapes the next byte.
func skipQuoted(src string, i int, q byte, backslash bool) int {
	i++
	for i < len(src) {
		switch src[i] {
		case '\\':
			if backslash {
				i += 2
				continue
			}
		case q:
			if i+1 < len(src) && src[i+1] == q {
				i += 2
				continue
			}
			return i + 1
		}
		i++
	}
	return len(src)
}

// dollarQuote is the end of the $tag$ … $tag$ string opened at i, if one opens there (a '$'
// that follows a word or starts $1 is not a dollar quote).
func dollarQuote(src string, i int) (int, bool) {
	if i > 0 && isIdentPart(src[i-1]) {
		return 0, false
	}
	j := i + 1
	if j < len(src) && src[j] >= '0' && src[j] <= '9' {
		return 0, false
	}
	for j < len(src) && src[j] != '$' {
		if !isIdentPart(src[j]) || src[j] == '$' {
			return 0, false
		}
		j++
	}
	if j >= len(src) {
		return 0, false
	}
	tag := src[i : j+1]
	if end := strings.Index(src[j+1:], tag); end >= 0 {
		return j + 1 + end + len(tag), true
	}
	return len(src), true
}

func isIdentStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

func isIdentPart(c byte) bool { return isIdentStart(c) || c >= '0' && c <= '9' || c == '$' }
