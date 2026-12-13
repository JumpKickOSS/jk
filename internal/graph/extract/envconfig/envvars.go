// Package envconfig holds the anchor extractors for environment variables
// and configuration files: where files set a variable or a key and where they
// read it. They are regex scanners of files that are no code, so of the outline
// tier (beside the file formats' outline extractors, which read the same files
// for their structure), ported from the Java implementation (EnvVars,
// ConfigExtractors) with their test cases.
//
// Only names enter a fragment: no value of a variable or key is ever kept.
//
// Not ported (each needs an anchor kind's extractor of its own): ports
// (EXPOSE, compose ports:, server.port), HTTP requests in URLs and command
// lines, Liquibase change logs, and qualified type names in config values.
package envconfig

import (
	"bytes"
	"path"
	"regexp"
	"strings"
	"sync"

	"jumpkick.build/jk/internal/graph"
)

// Version is the version of every extractor in this package.
const Version = "2"

var (
	envNameRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Z_][A-Z0-9_]*$`) })
	dotEnvRE  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_]*)\s*=`) })
	exportRE  = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`(?:^\s*(?:-\s+)?(?:run:\s*)?|[;&|]\s*)export\s+([A-Za-z_][A-Za-z0-9_]*)`)
	})
	githubEnvRE = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`\b([A-Z_][A-Z0-9_]*)=[^>]*>>\s*["']?\$\{?GITHUB_ENV\b`)
	})
	referenceRE = sync.OnceValue(func() *regexp.Regexp {
		return regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?:[:?+-][^}]*)?\}|\$([A-Za-z_][A-Za-z0-9_]*)`)
	})
	workflowRE  = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`\$\{\{\s*env\.([A-Za-z_][A-Za-z0-9_]*)\s*\}\}`) })
	instrRE     = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`(?i)^\s*(ENV|ARG)\s+(.*)$`) })
	envPairRE   = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)=(?:"[^"]*"|'[^']*'|\S*)`) })
	identRE     = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`) })
	listEntryRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^\s*-\s+([A-Z_][A-Z0-9_]*)\s*(?:=|$)`) })
)

// ambient are variables every shell and image has: a read of one says nothing
// about this project.
var ambient = map[string]bool{
	"HOME": true, "PATH": true, "PWD": true, "OLDPWD": true, "USER": true, "SHELL": true, "TERM": true,
	"LANG": true, "TMPDIR": true, "HOSTNAME": true, "IFS": true, "UID": true, "RANDOM": true,
	"SECONDS": true, "LINENO": true, "BASH_SOURCE": true, "OSTYPE": true, "CI": true,
	"GITHUB_WORKSPACE": true, "GITHUB_ENV": true, "GITHUB_OUTPUT": true, "GITHUB_PATH": true,
	"GITHUB_SHA": true, "GITHUB_REF": true, "RUNNER_TEMP": true, "RUNNER_OS": true,
}

// IsEnvName reports whether name is written as an environment variable: upper
// case, digits and underscores, with at least one letter.
func IsEnvName(name string) bool {
	return envNameRE().MatchString(name) && strings.ContainsAny(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
}

// MayHoldEnvWord is a cheap test before EnvWords: text holds an underscore.
func MayHoldEnvWord(text []byte) bool { return bytes.IndexByte(text, '_') >= 0 }

// EnvWords calls f with each word of text written as an environment variable with an underscore
// (SHOP_API_URL, not USD or GET: a bare upper-case word is too often something else) and its byte
// offset. A word is bounded by what cannot be in a name: ${SHOP_X} and `SHOP_X` hold one,
// %sSHOP_X and shop_X do not.
func EnvWords(text []byte, f func(name string, start int)) {
	ident := func(c byte) bool {
		return c == '_' || c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
	}
	for i := 0; i < len(text); {
		if !ident(text[i]) {
			i++
			continue
		}
		j := i
		for j < len(text) && ident(text[j]) {
			j++
		}
		w := text[i:j]
		if w[0] >= 'A' && w[0] <= 'Z' && w[len(w)-1] != '_' && bytes.IndexByte(w, '_') > 0 && upperWord(w) {
			f(string(w), i)
		}
		i = j
	}
}

// upperWord reports whether w holds no lower-case letter.
func upperWord(w []byte) bool {
	for _, c := range w {
		if c >= 'a' && c <= 'z' {
			return false
		}
	}
	return true
}

// IsDotEnv reports whether a base name is a .env file: .env, .env.local, prod.env.
func IsDotEnv(name string) bool {
	return name == ".env" || strings.HasPrefix(name, ".env.") || strings.HasSuffix(name, ".env")
}

// IsDockerfile reports whether a base name is a container build file:
// Dockerfile, Dockerfile.native, app.Dockerfile, Containerfile.
func IsDockerfile(name string) bool {
	n := strings.ToLower(name)
	return n == "dockerfile" || strings.HasPrefix(n, "dockerfile.") || strings.HasSuffix(n, ".dockerfile") || n == "containerfile"
}

// extractor is one of this package's extractors.
type extractor struct {
	name string
	kind string
	run  func(b *graph.Builder, lines []string)
}

func (x extractor) Name() string     { return x.name }
func (x extractor) Version() string  { return Version }
func (x extractor) Tier() graph.Tier { return graph.Outline }
func (x extractor) Extract(p string, src []byte) (*graph.Fragment, error) {
	b := graph.NewBuilder(x, p, src, x.kind)
	x.run(b, splitLines(string(src)))
	return b.Build(), nil
}

var (
	// DotEnv reads a .env file: each key it sets, never its value.
	DotEnv graph.Extractor = extractor{"dotenv", "env", dotEnv}
	// Dockerfile reads ENV and ARG (set, declared) and ${VAR} and $VAR
	// (read, declared).
	Dockerfile graph.Extractor = extractor{"dockerfile", "dockerfile", dockerfile}
	// Shell reads a script's export VAR (set) and $VAR (read, inferred).
	Shell graph.Extractor = extractor{"shell-env", "shell", shell}
	// YAML reads a YAML file (see yaml).
	YAML graph.Extractor = extractor{"yaml-config", "config", yaml}
	// Properties reads a properties file (see properties).
	Properties graph.Extractor = extractor{"properties-config", "config", properties}
)

// Register adds every extractor of this package to r.
func Register(r *graph.Registry) error {
	base := func(f func(string) bool) func(string) bool {
		return func(p string) bool { return f(path.Base(p)) }
	}
	for _, e := range []struct {
		x     graph.Extractor
		rules []graph.Rule
	}{
		{DotEnv, []graph.Rule{{Match: base(IsDotEnv)}}},
		{Dockerfile, []graph.Rule{{Match: base(IsDockerfile)}}},
		{Shell, []graph.Rule{{Glob: "*.sh", Fold: true}, {Glob: "*.bash", Fold: true}}},
		{YAML, []graph.Rule{{Glob: "*.yml", Fold: true}, {Glob: "*.yaml", Fold: true}}},
		{Properties, []graph.Rule{{Glob: "*.properties", Fold: true}}},
	} {
		if err := r.Register(e.x, e.rules...); err != nil {
			return err
		}
	}
	return nil
}

// splitLines splits text into lines without terminators ("\n", "\r\n" or a
// lone "\r"), as the Java scanners did.
func splitLines(text string) []string {
	var out []string
	for len(text) > 0 {
		i := strings.IndexAny(text, "\r\n")
		if i < 0 {
			out = append(out, text)
			break
		}
		out = append(out, text[:i])
		if text[i] == '\r' && i+1 < len(text) && text[i+1] == '\n' {
			i++
		}
		text = text[i+1:]
	}
	return out
}

// span is the span of byte offsets [start, end) of line n (1-based).
func span(n, start, end int) graph.Span { return graph.SpanOn(n, start+1, end+1) }

// define records that the file sets variable name at sp.
func define(b *graph.Builder, name string, sp graph.Span) {
	b.Anchor("", graph.AnchorEnv, name, graph.RelDefines, graph.Declared, sp)
}

func dotEnv(b *graph.Builder, lines []string) {
	for i, line := range lines {
		if m := dotEnvRE().FindStringSubmatchIndex(line); m != nil {
			define(b, line[m[2]:m[3]], span(i+1, m[2], m[3]))
		}
	}
}

func dockerfile(b *graph.Builder, lines []string) {
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") {
			continue
		}
		n := i + 1
		if ins := instrRE().FindStringSubmatchIndex(line); ins != nil {
			restStart := ins[4]
			rest := line[restStart:ins[5]]
			pairs := envPairRE().FindAllStringSubmatchIndex(rest, -1)
			for _, p := range pairs {
				define(b, rest[p[2]:p[3]], span(n, restStart+p[2], restStart+p[3]))
			}
			if len(pairs) == 0 {
				trimmed := strings.TrimLeft(rest, " \t")
				off := restStart + len(rest) - len(trimmed)
				name, _, _ := strings.Cut(strings.TrimSpace(trimmed), " ")
				name, _, _ = strings.Cut(name, "\t")
				if identRE().MatchString(name) {
					define(b, name, span(n, off, off+len(name)))
				}
			}
			continue
		}
		for _, r := range referenceRE().FindAllStringSubmatchIndex(line, -1) {
			s, e := r[2], r[3]
			if s < 0 {
				s, e = r[4], r[5]
			}
			if name := line[s:e]; !ambient[name] {
				b.Anchor("", graph.AnchorEnv, name, graph.RelUses, graph.Declared, span(n, s, e))
			}
		}
	}
}

func shell(b *graph.Builder, lines []string) {
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") {
			continue
		}
		shellLine(b, line, onLine(i+1, 0))
	}
}

// at maps byte offsets [s, e) of the text being read to a span.
type at func(s, e int) graph.Span

// onLine is the at of text starting at byte col0 of line n.
func onLine(n, col0 int) at {
	return func(s, e int) graph.Span { return span(n, col0+s, col0+e) }
}

// shellLine reads one script line, or a value read as one: export VAR and a
// workflow step's "VAR=… >> $GITHUB_ENV" set VAR; $VAR reads it, inferred.
func shellLine(b *graph.Builder, text string, where at) {
	if strings.Contains(text, "export") {
		for _, m := range exportRE().FindAllStringSubmatchIndex(text, -1) {
			define(b, text[m[2]:m[3]], where(m[2], m[3]))
		}
	}
	if strings.Contains(text, "GITHUB_ENV") {
		for _, m := range githubEnvRE().FindAllStringSubmatchIndex(text, -1) {
			define(b, text[m[2]:m[3]], where(m[2], m[3]))
		}
	}
	references(b, text, where)
}

// references records ${VAR}, $VAR and a workflow's ${{ env.VAR }} as inferred
// mentions: they link only to a variable something sets or reads.
func references(b *graph.Builder, text string, where at) {
	if !strings.Contains(text, "$") {
		return
	}
	for _, r := range referenceRE().FindAllStringSubmatchIndex(text, -1) {
		s, e := r[2], r[3]
		if s < 0 {
			s, e = r[4], r[5]
		}
		if name := text[s:e]; IsEnvName(name) && !ambient[name] {
			envMention(b, name, where(s, e))
		}
	}
	for _, w := range workflowRE().FindAllStringSubmatchIndex(text, -1) {
		envMention(b, text[w[2]:w[3]], where(w[2], w[3]))
	}
}

func envMention(b *graph.Builder, name string, sp graph.Span) {
	b.Mention(graph.Mention{Kind: graph.MentionAnchor, AnchorKind: graph.AnchorEnv, Text: name, Span: sp})
}

// yamlKey records a YAML key by its path: a key under env: or environment:
// (compose, a workflow), or the name: of a Kubernetes env: entry, sets that
// variable. keySpan and valueSpan locate the key and its value.
func yamlKey(b *graph.Builder, path []string, value string, keySpan, valueSpan graph.Span) {
	last := len(path) - 1
	if last < 1 {
		return
	}
	parent, key := path[last-1], path[last]
	if (parent == "env" || parent == "environment") && IsEnvName(key) {
		define(b, key, keySpan)
	} else if key == "name" && parent == "env" && IsEnvName(unquote(strings.TrimSpace(value))) {
		define(b, unquote(strings.TrimSpace(value)), valueSpan)
	}
}

// yamlListEntry records a compose environment: list entry, "- VAR=value",
// under path: it sets VAR.
func yamlListEntry(b *graph.Builder, path []string, line string, n int) {
	if len(path) == 0 {
		return
	}
	if parent := path[len(path)-1]; parent != "environment" && parent != "env" {
		return
	}
	if m := listEntryRE().FindStringSubmatchIndex(line); m != nil {
		define(b, line[m[2]:m[3]], span(n, m[2], m[3]))
	}
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}
