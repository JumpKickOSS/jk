package gopack

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"jumpkick.build/jk/protocol"
)

// coverage is what the go test cover profile data, read from path, says as jk reports any
// language's: the member's statements the tests ran and those they did not. A block several test
// binaries report (-coverpkg) is one, covered when any ran it.
func coverage(data []byte, path string) (protocol.Diagnostic, error) {
	type block struct {
		statements int64
		ran        bool
	}
	blocks := map[string]block{}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "mode: ") {
			continue
		}
		// name.go:line.column,line.column statements count; a name may hold spaces.
		f := strings.Fields(line)
		if len(f) < 3 {
			return protocol.Diagnostic{}, fmt.Errorf("line %d is no block of a cover profile: %q", i+1, line)
		}
		n, err := strconv.ParseInt(f[len(f)-2], 10, 64)
		if err != nil {
			return protocol.Diagnostic{}, fmt.Errorf("line %d: %w", i+1, err)
		}
		at := strings.Join(f[:len(f)-2], " ")
		blocks[at] = block{n, blocks[at].ran || f[len(f)-1] != "0"}
	}
	c := protocol.Finding{Kind: "coverage", Report: path}
	for _, b := range blocks {
		if b.ran {
			c.Covered += b.statements
		} else {
			c.Missed += b.statements
		}
	}
	percent := 100.0
	if all := c.Covered + c.Missed; all > 0 {
		percent = 100 * float64(c.Covered) / float64(all)
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return protocol.Diagnostic{}, err
	}
	return protocol.Diagnostic{Severity: protocol.SeverityNotice, Code: "coverage", Data: raw,
		Message: fmt.Sprintf("coverage: go test \u00b7 statements %.1f%% \u00b7 %s", percent, path)}, nil
}
