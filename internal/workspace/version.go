package workspace

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// rootVersion is a version literal at a manifest's root: `version = "…"`, before any table.
var rootVersion = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile(`^(\s*version\s*=\s*)"([^"\\]*)"`) })

// DeclaredVersion is the version literal a manifest declares at its root (before its first
// table); ok is false when it inherits one (`version = { workspace = true }`) or has none.
func DeclaredVersion(content string) (version string, ok bool) {
	for _, l := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(codeOf(l)), "[") {
			return "", false
		}
		if m := rootVersion().FindStringSubmatch(l); m != nil {
			return m[2], true
		}
	}
	return "", false
}

// SetVersion is content with its root version literal replaced by version: comments, spacing,
// key order and line endings survive. A manifest that declares no literal is an error.
func SetVersion(content, version string) (string, error) {
	if _, ok := DeclaredVersion(content); !ok {
		return "", fmt.Errorf("the manifest declares no `version = \"...\"` literal to rewrite")
	}
	lines := strings.SplitAfter(content, "\n")
	for i, l := range lines {
		if m := rootVersion().FindStringSubmatchIndex(l); m != nil {
			lines[i] = l[:m[3]] + strconv.Quote(version) + l[m[1]:]
			break
		}
	}
	out := strings.Join(lines, "")
	if got, _ := DeclaredVersion(out); got != version {
		return "", fmt.Errorf("set version: the edit reads back as %q", got)
	}
	return out, nil
}

// ReplaceGroup is content with the first capture group of every match of pattern replaced by
// value; a pattern that matches nothing is an error (a file that no longer carries the version
// would otherwise be skipped in silence).
func ReplaceGroup(content, pattern, value string) (string, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return "", fmt.Errorf("pattern `%s`: %v", pattern, err)
	}
	if re.NumSubexp() < 1 {
		return "", fmt.Errorf("pattern `%s` has no group to replace", pattern)
	}
	var b strings.Builder
	from, found := 0, false
	for _, m := range re.FindAllStringSubmatchIndex(content, -1) {
		if m[2] < 0 {
			continue
		}
		found = true
		b.WriteString(content[from:m[2]])
		b.WriteString(value)
		from = m[3]
	}
	if !found {
		return "", fmt.Errorf("pattern `%s` matches nothing", pattern)
	}
	b.WriteString(content[from:])
	return b.String(), nil
}

// MemberPatterns are the paths and globs a root manifest's [workspace] members lists, as written.
func MemberPatterns(content string) ([]string, error) { return listedMembers(content) }
