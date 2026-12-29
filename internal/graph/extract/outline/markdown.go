package outline

import (
	"regexp"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/extract/envconfig"
)

// markdownFormat reads Markdown (*.md, *.markdown; forge templates among them: a pull request or
// issue template): its headings as nested sections with their extents (fenced code is not read
// for headings), the files its links name by a relative path, and each word written as an
// environment variable with an underscore (envconfig.EnvWords: prose, code spans and fenced code
// alike) as a mention that links only to a variable some file sets or reads.
var markdownFormat = format{
	name: "markdown",
	kind: func(p string) string {
		if strings.HasPrefix(p, ".github/") || strings.HasPrefix(p, ".gitlab/") || strings.Contains(strings.ToUpper(p), "_TEMPLATE") {
			return "forge"
		}
		return "document"
	},
	rules: []graph.Rule{{Glob: "*.md", Fold: true}, {Glob: "*.markdown", Fold: true}},
	read:  markdown,
}

// Markdown is the name of the extractor of Markdown documents.
const Markdown = "outline-markdown"

var (
	atxHeading = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$`)
	})
	mdLink = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`\]\(\s*<?([^)\s>]+)>?(?:\s+"[^"]*")?\s*\)|^\s*\[[^\]]+\]:\s+<?(\S+?)>?(?:\s|$)`)
	})
)

type heading struct {
	level, line, col int
	text             string
}

func markdown(d *doc) {
	var hs []heading
	fence := ""
	for i, l := range d.lines {
		t := strings.TrimSpace(l)
		envWords(d, l, i+1)
		d.routeWords("", l, i+1)
		if fence != "" {
			if strings.HasPrefix(t, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			fence = t[:3]
			continue
		}
		if strings.HasPrefix(t, "#") {
			if m := atxHeading().FindStringSubmatchIndex(l); m != nil && m[4] >= 0 {
				hs = append(hs, heading{level: m[3] - m[2], line: i + 1, col: m[4] + 1, text: l[m[4]:m[5]]})
				continue
			}
		}
		// Setext: a text line underlined by === (level 1) or --- (level 2).
		if i+1 < len(d.lines) && t != "" && indentOf(l) < 4 && !strings.HasPrefix(t, "-") && !strings.HasPrefix(t, "|") {
			u := strings.TrimSpace(d.lines[i+1])
			if len(u) >= 2 && (strings.Trim(u, "=") == "" || strings.Trim(u, "-") == "") && (i == 0 || strings.TrimSpace(d.lines[i-1]) == "") {
				level := 1
				if u[0] == '-' {
					level = 2
				}
				hs = append(hs, heading{level: level, line: i + 1, col: indentOf(l) + 1, text: t})
			}
		}
		if !strings.Contains(l, "](") && !(strings.HasPrefix(t, "[") && strings.Contains(t, "]:")) {
			continue
		}
		for _, m := range mdLink().FindAllStringSubmatch(l, -1) {
			target := m[1]
			if target == "" {
				target = m[2]
			}
			if target == "" || strings.HasPrefix(target, "#") || strings.HasPrefix(target, "mailto:") || strings.Contains(target, "://") {
				continue
			}
			target, _, _ = strings.Cut(target, "#")
			target, _, _ = strings.Cut(target, "?")
			d.file("", target, i+1, d.col(i+1, target, 0))
		}
	}
	type open struct {
		level int
		sym   string
	}
	var stack []open
	for i, h := range hs {
		end := len(d.lines)
		for _, n := range hs[i+1:] {
			if n.level <= h.level {
				end = n.line - 1
				break
			}
		}
		for len(stack) > 0 && stack[len(stack)-1].level >= h.level {
			stack = stack[:len(stack)-1]
		}
		parent := ""
		if len(stack) > 0 {
			parent = stack[len(stack)-1].sym
		}
		sym := d.add(decl{parent: parent, name: h.text, kind: graph.KindModule, sub: "section", line: h.line, col: h.col, end: end,
			sig: strings.Repeat("#", h.level) + " " + h.text})
		stack = append(stack, open{h.level, sym})
	}
}

// envWords records the words of line n written as environment variables as mentions.
func envWords(d *doc, line string, n int) {
	if !envconfig.MayHoldEnvWord([]byte(line)) {
		return
	}
	envconfig.EnvWords([]byte(line), func(name string, start int) { d.envMention("", name, n, start+1) })
}
