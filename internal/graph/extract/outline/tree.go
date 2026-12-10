package outline

import (
	"path"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph"
)

// The trees of YAML and JSON documents are read here: each document as the kind of file it is,
// by its path or its keys, else outlined by its top keys and theirs.

// treeKind is the file kind of a YAML or JSON file by its path.
func treeKind(p string) string {
	switch {
	case isGitHubWorkflow(p), isGitLabCI(p):
		return "workflow"
	case isCompose(p):
		return "compose"
	case path.Base(p) == "Chart.yaml" || isHelmValues(p):
		return "chart"
	case strings.HasPrefix(p, ".github/") || strings.HasPrefix(p, ".gitlab/"):
		return "forge"
	}
	return "config"
}

// isGitHubWorkflow reports whether p is a GitHub Actions workflow (.github/workflows/*.yml) or an
// action's metadata (action.yml).
func isGitHubWorkflow(p string) bool {
	return strings.HasPrefix(p, ".github/workflows/") && strings.Count(p, "/") == 2
}

// isGitLabCI reports whether p is a GitLab CI configuration: .gitlab-ci.yml, or a file under
// .gitlab/ci/ such files include.
func isGitLabCI(p string) bool {
	b := path.Base(p)
	return b == ".gitlab-ci.yml" || b == ".gitlab-ci.yaml" || strings.HasPrefix(p, ".gitlab/ci/")
}

// isCompose reports whether p is named as a compose file: compose.yaml, docker-compose.yml,
// docker-compose.prod.yml.
func isCompose(p string) bool {
	b := strings.ToLower(path.Base(p))
	return strings.HasPrefix(b, "compose.") || strings.HasPrefix(b, "docker-compose")
}

// isHelmValues reports whether p is a Helm chart's values file: values.yaml, values-prod.yaml.
func isHelmValues(p string) bool {
	b := path.Base(p)
	return b == "values.yaml" || b == "values.yml" || strings.HasPrefix(b, "values-") && (strings.HasSuffix(b, ".yaml") || strings.HasSuffix(b, ".yml"))
}

// readTree reads the documents of one file; yaml says they came from YAML (whose OpenAPI routes
// the envconfig extractor already reads).
func readTree(d *doc, roots []*node, yaml bool) {
	p := d.path
	switch {
	case isGitHubWorkflow(p):
		for _, r := range roots {
			githubWorkflow(d, r)
		}
	case isGitLabCI(p):
		for _, r := range roots {
			gitlabCI(d, r)
		}
	case path.Base(p) == "Chart.yaml":
		for _, r := range roots {
			helmChart(d, r)
		}
	default:
		for _, r := range roots {
			switch {
			case r.str("apiVersion") != "" && r.str("kind") != "":
				kube(d, r)
			case r.get("services") != nil && (isCompose(p) || composeServices(r)):
				compose(d, r)
			case (r.get("openapi") != nil || r.get("swagger") != nil) && r.get("paths") != nil:
				openAPI(d, r, !yaml)
			default:
				generic(d, "", r, 1)
			}
		}
	}
	if isHelmValues(p) {
		for _, r := range roots {
			helmValues(d, r, nil)
		}
	}
	if strings.Contains(p, "/templates/") || strings.HasPrefix(p, "templates/") {
		helmTemplate(d)
	}
}

// generic outlines n's keys, and list items named by a name, id or key, down depth more levels.
func generic(d *doc, parent string, n *node, depth int) {
	for _, c := range n.children() {
		name, sub := c.key, "key"
		if c.item {
			name, sub = itemName(c), "item"
		}
		if name == "" {
			continue
		}
		sig := name
		if c.val != "" {
			sig += ": " + c.val
		}
		sym := d.add(decl{parent: parent, name: name, kind: graph.KindProperty, sub: sub, line: c.line, col: nameCol(d, c, name), end: c.end, sig: sig})
		if depth > 0 {
			generic(d, sym, c, depth-1)
		}
	}
}

// itemName is what names a list item: its name, id or key, else its scalar value.
func itemName(it *node) string {
	for _, k := range []string{"name", "id", "key"} {
		if v := it.str(k); v != "" {
			return v
		}
	}
	return it.val
}

// nameCol is the column name starts at on n's line (0 when not there, or no node).
func nameCol(d *doc, n *node, name string) int {
	if n == nil {
		return 0
	}
	if n.key == name && n.col > 0 {
		return n.col
	}
	if n.val == name && n.vcol > 0 {
		return n.vcol
	}
	return d.col(n.line, name, 0)
}

// valCol is the column of n's value on its line.
func valCol(d *doc, n *node) int {
	if n == nil || n.val == "" {
		return 0
	}
	if n.vcol > 0 {
		return n.vcol
	}
	from := 0
	if n.col > 0 {
		from = n.col - 1 + len(n.key)
	}
	return d.col(n.line, n.val, from)
}

// span covers the lines of every node.
func spanOf(ns []*node) (first, last int) {
	for _, n := range ns {
		if n.line > 0 && (first == 0 || n.line < first) {
			first = n.line
		}
		last = max(last, n.end)
	}
	return first, last
}

// imageRef reports whether s names an image an anchor can key: no template or variable in it.
func imageRef(s string) bool {
	return s != "" && !strings.ContainsAny(s, "{}$ ")
}

// image records an image a declaration uses, with its declaration under parent.
func (d *doc) image(parent string, n *node) {
	if n == nil || n.val == "" {
		return
	}
	sym := d.add(decl{parent: parent, name: n.val, kind: graph.KindProperty, sub: "image", line: n.line, col: valCol(d, n), sig: "image " + n.val})
	if imageRef(n.val) {
		d.anchor(sym, graph.AnchorImage, n.val, graph.RelUses, n.line, valCol(d, n))
	}
}

// commands records each line of a script (a step's run, a job's script) as a command under
// parent, and the files it runs by path.
func (d *doc) commands(parent string, n *node) {
	if n == nil {
		return
	}
	lines := n.block
	if len(lines) == 0 {
		for _, s := range n.scalars() {
			if len(s.block) > 0 {
				lines = append(lines, s.block...)
				continue
			}
			lines = append(lines, blockLine{n: s.line, col: valCol(d, s), text: s.val})
		}
	}
	for i, l := range lines {
		if i == 50 {
			break
		}
		t := strings.TrimSpace(l.text)
		if t == "" || t[0] == '#' {
			continue
		}
		sym := d.add(decl{parent: parent, name: t, kind: graph.KindFunction, sub: "command", line: l.n, col: d.col(l.n, t, 0), sig: "run " + t})
		d.scriptFiles(sym, t, l.n)
	}
}

// scriptExts are the extensions a path a command names may end in.
var scriptExts = []string{".sh", ".bash", ".py", ".rb", ".pl", ".js", ".mjs", ".ts", ".ps1", ".mk", ".sql", ".yml", ".yaml", ".json", ".toml"}

// pathAt is a path a command names and the byte it starts at.
type pathAt struct {
	p  string
	at int
}

// scriptPaths are the paths command line s names (at most max): a word that starts ./ (./x,
// ./bin/serve), or that is a path ending in an extension a script has (scripts/x.sh,
// ../conf/a.yaml). A word starts the line or follows a space, ;, &, | or (.
func scriptPaths(s string, max int) []pathAt {
	var out []pathAt
	for i := 0; i < len(s) && len(out) < max; {
		if i > 0 && !strings.ContainsRune(" \t;&|(", rune(s[i-1])) || !pathByte(s[i]) {
			i++
			continue
		}
		j := i
		for j < len(s) && pathByte(s[j]) {
			j++
		}
		w := s[i:j]
		i = j
		if j < len(s) && !strings.ContainsRune(" \t;&|)\"'`:,", rune(s[j])) {
			continue // part of a longer word: a URL, $(…), a=b
		}
		switch {
		case strings.HasPrefix(w, "./") && len(w) > 2:
		case hasScriptExt(w) && !strings.HasPrefix(w, "/"):
		default:
			continue
		}
		out = append(out, pathAt{w, i - len(w)})
	}
	return out
}

func pathByte(c byte) bool {
	return c == '.' || c == '/' || c == '-' || c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func hasScriptExt(w string) bool {
	dot := strings.LastIndexByte(w, '.')
	if dot <= 0 || w[dot-1] == '/' || w[dot-1] == '.' {
		return false
	}
	return slices.Contains(scriptExts, w[dot:])
}

// scriptFiles records the workspace files a command line names by path (relative to the root:
// commands of workflows and scripts run there).
func (d *doc) scriptFiles(from, cmd string, n int) {
	for _, m := range scriptPaths(cmd, 8) {
		rel := strings.TrimPrefix(m.p, "./")
		if strings.HasPrefix(rel, "../") || strings.Trim(rel, "./") == "" {
			continue
		}
		d.file(from, "/"+rel, n, d.col(n, m.p, 0))
	}
}

// ports records the ports of a list (a container's, a service's, a compose service's), each as a
// declaration under parent and a port anchor it defines.
func (d *doc) port(parent, name, sig string, n *node, col int) {
	sym := d.add(decl{parent: parent, name: name, kind: graph.KindProperty, sub: "port", line: n.line, col: col, end: n.end, sig: sig})
	d.anchor(sym, graph.AnchorPort, name, graph.RelDefines, n.line, col)
}

// composeServices reports whether every service of r reads like a compose service (an image or
// a build).
func composeServices(r *node) bool {
	svcs := r.get("services")
	if svcs == nil || len(svcs.kids) == 0 {
		return false
	}
	for _, s := range svcs.kids {
		if s.get("image") == nil && s.get("build") == nil {
			return false
		}
	}
	return true
}
