package front

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jumpkick.build/jk/internal/graphsvc"
	"jumpkick.build/jk/protocol"
)

// daemon/status carries the graphs' memory (budget, held, each loaded graph's tally), so jk daemon
// status, -O jsonl and the MCP status tool have it.
func TestGraphsMemoryInDaemonStatus(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{"go.mod": "module m\n", "a.go": "package m\n\nfunc Hello() {}\n"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	svc := graphsvc.New(graphsvc.Config{StateDir: t.TempDir(), MemoryBudget: 256 << 20, IdleUnload: time.Hour}, &countingSource{root: root})
	t.Cleanup(func() { svc.Close() })
	g := &graphs{svc: svc}
	if _, err := g.reader().GraphUsages(context.Background(), protocol.GraphUsagesParams{Dir: root, Query: "Hello"}); err != nil {
		t.Fatal(err)
	}
	f := &Front{graphs: g}
	var r protocol.StatusResult
	f.Status(&r)
	gm := r.Graphs
	if gm == nil || gm.BudgetBytes != 256<<20 || gm.TTLMs != time.Hour.Milliseconds() || len(gm.Loaded) != 1 {
		t.Fatalf("graphs: %+v", gm)
	}
	if l := gm.Loaded[0]; l.HeapBytes <= 0 || gm.HeldBytes != l.HeapBytes+l.MappedBytes || l.UsedAt == 0 {
		t.Errorf("loaded graph: %+v, held %d", l, gm.HeldBytes)
	}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"graphs":{"budgetBytes":268435456`) || !strings.Contains(string(b), `"heapBytes":`) {
		t.Errorf("daemon/status JSON lacks the graphs' figures: %s", b)
	}
}

// A question that waited for graph memory says so: memoryWaitMs in the answer's tier (jk code's
// -O jsonl), and a note line for MCP, whose note is the agent's only channel.
func TestMemoryWaitIsSaid(t *testing.T) {
	v := graphsvc.View{Tier: "exact", MemoryWait: 1500 * time.Millisecond}
	if got := answerTier(v).MemoryWaitMs; got != 1500 {
		t.Errorf("memoryWaitMs %d, want 1500", got)
	}
	if line := memoryWaitLine(v.MemoryWait); !strings.Contains(line, "waited 1.5s for graph memory") {
		t.Errorf("note line %q", line)
	}
	if line := memoryWaitLine(50 * time.Millisecond); line != "" {
		t.Errorf("a short wait said %q", line)
	}
}
