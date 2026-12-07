package graph

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Budgets. An answer's size is limited by a token budget, read as about
// CharsPerToken bytes per token (UTF-8 bytes; the Java implementation counted
// UTF-16 units, the same for ASCII). An answer cut to fit says so and says how
// much was left out, so a reader never takes a cut answer for a whole one.

// CharsPerToken is the bytes one budget token stands for.
const CharsPerToken = 3

// BudgetBytes is the byte size of a token budget.
func BudgetBytes(tokens int) int { return tokens * CharsPerToken }

// Page is the part of a list that fits a budget, and how many items it left
// out.
type Page[T any] struct {
	Items []T
	Total int
}

// More is how many items the page left out.
func (p Page[T]) More() int { return p.Total - len(p.Items) }

// Cut reports whether items were left out.
func (p Page[T]) Cut() bool { return p.More() > 0 }

// MoreLine is "... N more <noun>" for a cut page, "" otherwise.
func (p Page[T]) MoreLine(noun string) string {
	if !p.Cut() {
		return ""
	}
	return fmt.Sprintf("... %d more %s", p.More(), noun)
}

// Fit keeps items from the front while their sizes (plus one separator byte
// each after the first) fit maxBytes; the first keep items are always kept.
// maxBytes <= 0 keeps everything.
func Fit[T any](items []T, maxBytes, keep int, size func(T) int) Page[T] {
	if maxBytes <= 0 {
		return Page[T]{Items: items, Total: len(items)}
	}
	used := 0
	n := 0
	for i, it := range items {
		s := size(it)
		if i > 0 {
			s++
		}
		if i >= keep && used+s > maxBytes {
			break
		}
		used += s
		n++
	}
	return Page[T]{Items: items[:n], Total: len(items)}
}

// cutAt is where s is cut to fit limit bytes: at the last newline before it,
// else at limit moved back to a character boundary.
func cutAt(s string, limit int) int {
	if limit >= len(s) {
		return len(s)
	}
	at := strings.LastIndexByte(s[:limit], '\n')
	if at <= 0 {
		at = limit
		for at > 0 && !utf8.RuneStart(s[at]) {
			at--
		}
	}
	return at
}

// CutLines is lines under a budget of tokens, cut at a line boundary with a
// count of what was left out and hint (what to ask instead).
func CutLines(lines []string, tokens int, hint string) string {
	output := strings.Join(lines, "\n")
	limit := BudgetBytes(tokens)
	if len(output) <= limit {
		return output
	}
	kept := output[:cutAt(output, limit)]
	shown := countLines(kept)
	full := (len(output) + 2) / CharsPerToken
	return fmt.Sprintf("[!] TRUNCATED: showing %d of %d lines (~%d-token budget). Raise the token budget to %d to get all %d. %s\n\n%s\n... (truncated: %d more lines. %s)",
		shown, len(lines), tokens, full, len(lines), hint, kept, len(lines)-shown, hint)
}

// CutAnswer is a query's symbol lines then its edges connection lines (edge(i) is the i-th)
// under a budget of tokens; the first seeds symbol lines are never cut. When every symbol fits,
// the connections are cut instead, nearest the question first. The connection lines are built
// only when the cut can fall past the symbols: when their text is under the budget, every symbol
// is a seed, or there is one (a cut inside its line keeps it); otherwise only their count is said.
func CutAnswer(nodes []string, edges int, edge func(i int) string, seeds, tokens int) string {
	limit := BudgetBytes(tokens)
	output := strings.Join(nodes, "\n")
	switch {
	case edges == 0:
	case len(output) < limit || seeds >= len(nodes) || len(nodes) <= 1:
		all := make([]string, 0, len(nodes)+edges)
		all = append(all, nodes...)
		for i := range edges {
			all = append(all, edge(i))
		}
		output = strings.Join(all, "\n")
	default:
		// Past the budget at the symbols: what follows them is never read but for being there.
		output += "\n"
	}
	if len(output) <= limit {
		return output
	}
	at := cutAt(output, limit)
	if seeds > 0 {
		seedEnd := -1
		for _, l := range nodes[:min(seeds, len(nodes))] {
			seedEnd += len(l) + 1
		}
		at = max(at, min(seedEnd, len(output)))
	}
	kept := output[:at]
	keptLines := countLines(kept)
	shown := min(keptLines, len(nodes))
	cut := len(nodes) - shown
	if cut == 0 {
		shownEdges := keptLines - len(nodes)
		full := (len(output) + 2) / CharsPerToken
		return fmt.Sprintf("[i] All %d symbols; %d of %d connections shown (~%d tokens), those nearest the question first. Every connection takes ~%d: --budget %d (MCP token_budget), or ask about one symbol: jk code usages <Type.method> (MCP usages).\n\n%s\n... %d more connections cut",
			len(nodes), shownEdges, edges, tokens, full, full, kept, edges-shownEdges)
	}
	nodeBytes := 0
	for _, l := range nodes {
		nodeBytes += len(l) + 1
	}
	full := (min(nodeBytes, len(output)) + 2) / CharsPerToken
	return fmt.Sprintf("[!] TRUNCATED: showing %d of %d symbols (~%d tokens). All of them take ~%d: --budget %d (MCP token_budget), or ask a narrower question.\n\n%s\n... %d more symbols cut",
		shown, len(nodes), tokens, full, full, kept, cut)
}

// countLines counts lines as Java's String.lines does: a trailing newline
// ends the last line rather than starting an empty one.
func countLines(s string) int {
	if s == "" {
		return 0
	}
	n := strings.Count(s, "\n")
	if !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}
