package tools

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/graph/query"
	"jumpkick.build/jk/internal/mcp"
)

// Safe-edit tokens. read ends with each file's sha (`sha path@1a2b3c4d5e6f`); jk's own edit tools
// (rename, delete, move, pull_up, extract_interface) take base_sha, the shas the agent's view
// rests on, and refuse to edit when a file changed since; and end with new_sha, the edited files'
// shas, so a chain of edits needs no re-read. In an agent's session new_sha names only the files
// whose sha the session was given (by read or an earlier new_sha, mcp.Session.Mark), the only ones
// it can pass back; a call that cannot be remembered (jk's command line) gets every edited file's: no agent on the agent bench passed base_sha or re-read a file after a wide change,
// whose new_sha line was 1 to 2 KB (tk-measure, 2026-12-19). A sha is the first 12 hex digits of
// SHA-256 over the file's bytes. The engine still checks every edit's old text at its span, so a
// file that changes between this check and the write is refused there.

const (
	shaLen = 12
	// newSHAMax is how many files a new_sha line names; past it, read gives the rest.
	newSHAMax = 24
)

const baseSHADescription = "path@sha list from read (a bare sha: the address's file); refuses if one changed since"

// fileSHA is the sha of root/rel, or "" when it cannot be read.
func fileSHA(root, rel string) string {
	clean := filepath.Clean(filepath.FromSlash(rel))
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "" // outside the workspace: not read
	}
	b, err := os.ReadFile(filepath.Join(root, clean))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:shaLen]
}

// shaMark is the key a session marks a file's sha by (mcp.Session.Mark).
func shaMark(root, rel string) string { return "sha " + filepath.Join(root, filepath.FromSlash(rel)) }

// heldSHAs is the files whose sha the call's session was given: files whole for a call whose
// session cannot remember (an anonymous call; jk's command line, which opens a session per call).
func heldSHAs(c *mcp.Call, root string, files []string) []string {
	sess := c.Session()
	if sess == nil || c.CLI() {
		return files
	}
	var out []string
	for _, f := range files {
		if sess.Marked(shaMark(root, f)) {
			out = append(out, f)
		}
	}
	return out
}

// gaveSHAs marks files' shas as given to the call's session.
func gaveSHAs(c *mcp.Call, root string, files []string) {
	if sess := c.Session(); sess != nil {
		for _, f := range files {
			sess.Mark(shaMark(root, f))
		}
	}
}

// shaLine is "<word> path@sha path@sha …" for files under root, at most newSHAMax of them, and
// the files it gives a sha of ("" and none when no file can be read). Only the files it names are
// read: a wide refactoring edits thousands.
func shaLine(word, root string, files []string) (string, []string) {
	var parts, given []string
	more := ""
	for i, f := range files {
		if len(parts) == newSHAMax {
			more = fmt.Sprintf(" +%d more (read gives their sha)", len(files)-i)
			break
		}
		if sha := fileSHA(root, f); sha != "" {
			parts = append(parts, f+"@"+sha)
			given = append(given, f)
		}
	}
	if len(parts) == 0 {
		return "", nil
	}
	return word + " " + strings.Join(parts, " ") + more, given
}

// baseSHA is one base_sha entry: a root-relative path (empty: the address's file) and its sha.
type baseSHA struct{ path, sha string }

func parseBaseSHA(arg string) ([]baseSHA, error) {
	var out []baseSHA
	for _, f := range strings.FieldsFunc(arg, func(r rune) bool { return r == ',' || r == ' ' }) {
		path, sha := "", f
		if at := strings.LastIndex(f, "@"); at >= 0 {
			path, sha = filepath.ToSlash(f[:at]), f[at+1:]
		}
		sha = strings.ToLower(sha)
		if len(sha) < 7 || strings.Trim(sha, "0123456789abcdef") != "" {
			return nil, mcp.InvalidParams("base_sha %q: each is path@sha as read gives it (sha: hex digits)", f)
		}
		out = append(out, baseSHA{path, sha})
	}
	return out, nil
}

// checkBaseSHA refuses an edit whose base_sha no longer matches the file on disk: the answer
// names each file that changed and its sha now, and nothing is edited. "" when every one matches
// (or none was given).
func (s *Set) checkBaseSHA(c *mcp.Call, v GraphView, address string) (string, error) {
	base, err := parseBaseSHA(c.Str("base_sha"))
	if err != nil || len(base) == 0 {
		return "", err
	}
	var changed []string
	for _, b := range base {
		path := b.path
		if path == "" {
			nodes, _ := query.Resolve(v.Graph, address)
			var files []string
			for _, n := range nodes {
				if n.File != "" && !slices.Contains(files, n.File) {
					files = append(files, n.File)
				}
			}
			if len(files) != 1 {
				return "", mcp.InvalidParams("base_sha: %s is declared in %d files; give path@sha", address, len(files))
			}
			path = files[0]
		}
		now := fileSHA(v.Root, path)
		switch {
		case now == "":
			changed = append(changed, path+" is gone")
		case !strings.HasPrefix(now, b.sha) && !strings.HasPrefix(b.sha, now):
			changed = append(changed, path+" is now @"+now)
		}
	}
	if len(changed) == 0 {
		return "", nil
	}
	return "base_sha mismatch: " + strings.Join(changed, ", ") + ". Nothing was edited: read it again and resubmit.\n", nil
}
