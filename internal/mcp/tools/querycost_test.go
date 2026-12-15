package tools

import (
	"jumpkick.build/jk/internal/callform"
	"os"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graph"
	"jumpkick.build/jk/internal/graph/query"
)

// TestQueryCost times a question's answer over a real snapshot: JK_QUERY_SNAPSHOT=<file>.
func TestQueryCost(t *testing.T) {
	p := os.Getenv("JK_QUERY_SNAPSHOT")
	if p == "" {
		t.Skip("JK_QUERY_SNAPSHOT not set")
	}
	g, err := graph.MapSnapshotFile(p)
	if err != nil {
		t.Fatal(err)
	}
	qs := []string{"how does the scheduler give slots to jobs", "where is the action cache key computed", "what writes the journal results file",
		"how does the daemon drain jobs", "which code renders the agent report"}
	start := time.Now()
	queryText(g, query.SearchOf(g), qs[0], nil, 2000, callform.MCP)
	t.Logf("first (index built) %v", time.Since(start))
	for range 3 {
		for _, q := range qs {
			start := time.Now()
			text, _ := queryText(g, query.SearchOf(g), q, nil, 2000, callform.MCP)
			t.Logf("%v %d bytes  %s", time.Since(start).Round(time.Millisecond), len(text), q)
		}
	}
}
