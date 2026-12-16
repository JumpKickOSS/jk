package agents

import (
	"path"
	"strings"
)

// The hook reads an agent's shell command as a shell would split it, far enough to tell what
// each program in it is given: words with their quotes taken off, pipelines, the files a
// redirection writes and the bodies of here-documents (data, not commands). It runs nothing and
// expands nothing; what it does not know (arithmetic, functions, loops' structure) it reads as
// words.

// stage is one program of a pipeline.
type stage struct {
	words  []string
	writes []string // the targets of its output redirections
	bodies []string // its here-documents
}

// pipeline is stages joined by |, read left to right.
type pipeline []*stage

// heredoc is a here-document whose body is still to be read.
type heredoc struct {
	delim string
	tabs  bool // <<-: leading tabs are stripped from its lines
	st    *stage
}

// parseShell splits a command into pipelines: a pipeline ends at ;, &, &&, ||, a newline, a
// parenthesis or a backquote, so a command substitution's content is a pipeline of its own.
func parseShell(s string) []pipeline {
	var (
		out     []pipeline
		cur     pipeline
		st      = &stage{}
		word    strings.Builder
		have    bool // a word is open (it may be an empty quoted one)
		target  int  // what the next word is: 0 a word, 1 a written file, 2 skipped, 3 a delimiter
		tabs    bool
		pending []heredoc
	)
	endWord := func() {
		if !have {
			return
		}
		w := word.String()
		word.Reset()
		have = false
		switch target {
		case 1:
			st.writes = append(st.writes, w)
		case 3:
			pending = append(pending, heredoc{w, tabs, st})
		case 2:
		default:
			st.words = append(st.words, w)
		}
		target = 0
	}
	endStage := func() {
		endWord()
		if len(st.words) > 0 || len(st.writes) > 0 || len(st.bodies) > 0 {
			cur = append(cur, st)
		}
		st = &stage{}
	}
	endPipeline := func() {
		endStage()
		if len(cur) > 0 {
			out = append(out, cur)
		}
		cur = nil
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\n':
			endWord()
			for _, h := range pending {
				var body string
				body, i = readHeredoc(s, i+1, h)
				h.st.bodies = append(h.st.bodies, body)
				i-- // at the newline that ends the delimiter's line
			}
			pending = nil
			endPipeline()
		case ' ', '\t', '\r':
			endWord()
		case '\'':
			have = true
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				word.WriteString(s[i+1:])
				i = len(s)
				break
			}
			word.WriteString(s[i+1 : i+1+j])
			i += j + 1
		case '"':
			have = true
			for i++; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("$`\"\\\n", s[i+1]) >= 0 {
					i++
				}
				word.WriteByte(s[i])
			}
		case '\\':
			// An escape, except before a letter or digit: a Windows path's separator (C:\tools\mk).
			have = true
			switch {
			case i+1 >= len(s):
				word.WriteByte(c)
			case isAlnum(s[i+1]):
				word.WriteByte(c)
			default:
				i++
				if s[i] == '\n' {
					have = word.Len() > 0
				} else {
					word.WriteByte(s[i])
				}
			}
		case '#':
			if have {
				word.WriteByte(c)
				break
			}
			for i+1 < len(s) && s[i+1] != '\n' {
				i++
			}
		case '|':
			if i+1 < len(s) && s[i+1] == '|' {
				i++
				endPipeline()
				break
			}
			if i+1 < len(s) && s[i+1] == '&' {
				i++
			}
			endStage()
		case '&':
			switch {
			case i+1 < len(s) && s[i+1] == '&':
				i++
				endPipeline()
			case i+1 < len(s) && s[i+1] == '>':
				endWord()
				i++
				if i+1 < len(s) && s[i+1] == '>' {
					i++
				}
				target = 1
			default:
				endPipeline()
			}
		case ';', '(', ')', '`':
			if c == '(' && have && strings.HasSuffix(word.String(), "$") {
				w := word.String()
				word.Reset()
				word.WriteString(w[:len(w)-1])
				have = word.Len() > 0
			}
			endPipeline()
		case '>':
			if have && isDigits(word.String()) {
				word.Reset()
				have = false
			}
			endWord()
			if i+1 < len(s) && (s[i+1] == '>' || s[i+1] == '|') {
				i++
			}
			if i+1 < len(s) && s[i+1] == '&' {
				i++ // a duplication (2>&1): its word names a descriptor
				target = 2
				break
			}
			target = 1
		case '<':
			if have && isDigits(word.String()) {
				word.Reset()
				have = false
			}
			endWord()
			switch {
			case strings.HasPrefix(s[i:], "<<<"):
				i += 2
				target = 2
			case strings.HasPrefix(s[i:], "<<"):
				i++
				tabs = i+1 < len(s) && s[i+1] == '-'
				if tabs {
					i++
				}
				target = 3
			case strings.HasPrefix(s[i:], "<("):
				endPipeline()
				i++
			default:
				target = 2
			}
		default:
			have = true
			word.WriteByte(c)
		}
	}
	endPipeline()
	return out
}

// readHeredoc reads h's body from s at i up to its delimiter's line: the body and the index just
// past that line.
func readHeredoc(s string, i int, h heredoc) (string, int) {
	var body strings.Builder
	for i < len(s) {
		j := strings.IndexByte(s[i:], '\n')
		line, next := s[i:], len(s)
		if j >= 0 {
			line, next = s[i:i+j], i+j+1
		}
		if h.tabs {
			line = strings.TrimLeft(line, "\t")
		}
		if line == h.delim {
			return body.String(), next
		}
		body.WriteString(line)
		body.WriteByte('\n')
		i = next
	}
	return body.String(), i
}

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// prefixes are the words a shell runs another program after: keywords and launchers.
var prefixes = map[string]bool{"if": true, "then": true, "else": true, "elif": true, "do": true, "while": true, "until": true,
	"!": true, "{": true, "}": true, "time": true, "command": true, "exec": true, "builtin": true, "nohup": true, "sudo": true, "env": true}

// program is the stage's program (its base name, without a Windows .exe) and its arguments,
// after the assignments and the keywords and launchers before it (xargs with its flags).
func (st *stage) program() (string, []string) {
	w := st.words
	for len(w) > 0 {
		switch first := w[0]; {
		case assignment().MatchString(first) || prefixes[first]:
			w = w[1:]
		case first == "xargs":
			w = w[1:]
			for len(w) > 0 && strings.HasPrefix(w[0], "-") {
				if len(w[0]) == 2 && strings.ContainsRune("nIPLdsaE", rune(w[0][1])) && len(w) > 1 {
					w = w[1:]
				}
				w = w[1:]
			}
		default:
			prog := path.Base(strings.ReplaceAll(first, `\`, "/"))
			if len(prog) > 4 && strings.EqualFold(prog[len(prog)-4:], ".exe") {
				prog = prog[:len(prog)-4]
			}
			return prog, w[1:]
		}
	}
	return "", nil
}
