package front

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"jumpkick.build/jk/internal/daemon"
	"jumpkick.build/jk/internal/httpapi"
	"jumpkick.build/jk/protocol"
)

// pagedHistory serves runs newest first in pages of the asked limit, the cursor being the index
// of the next run, as the journal does.
type pagedHistory struct {
	daemon.HistoryReader
	runs  []protocol.RunSummary
	lists int
}

func (h *pagedHistory) HistoryList(_ context.Context, p protocol.HistoryListParams) (protocol.HistoryListResult, error) {
	h.lists++
	from := 0
	if p.Cursor != "" {
		from, _ = strconv.Atoi(p.Cursor)
	}
	to := len(h.runs)
	if p.Limit > 0 {
		to = min(to, from+p.Limit)
	}
	out := protocol.HistoryListResult{Runs: h.runs[from:to]}
	if to < len(h.runs) {
		out.Next = strconv.Itoa(to)
	}
	return out, nil
}

func (h *pagedHistory) HistoryGet(_ context.Context, p protocol.HistoryGetParams) (protocol.RunRecord, error) {
	for _, s := range h.runs {
		if s.Workspace == p.Dir && s.BuildNumber == p.Build {
			return protocol.RunRecord{Workspace: s.Workspace, BuildNumber: s.BuildNumber, State: s.State, FinishedAt: s.FinishedAt}, nil
		}
	}
	return protocol.RunRecord{}, context.Canceled
}

// TestListHistoryLimitsAfterFiltering: the limit counts the records that pass since, not the runs
// the journal's page held before the filter.
func TestListHistoryLimitsAfterFiltering(t *testing.T) {
	// Builds 10..1, newest first; the even ones finished at 2000, the odd ones at 1000.
	var runs []protocol.RunSummary
	for b := int64(10); b >= 1; b-- {
		fin := int64(1000)
		if b%2 == 0 {
			fin = 2000
		}
		runs = append(runs, protocol.RunSummary{Workspace: "/w", BuildNumber: b, State: protocol.RunFinished, FinishedAt: fin})
	}
	for _, tc := range []struct {
		name  string
		q     httpapi.HistoryQuery
		want  []int64
		pages int
	}{
		{"since, limit 3", httpapi.HistoryQuery{Since: 1500, Limit: 3}, []int64{10, 8, 6}, 0},
		{"since, limit past the matches", httpapi.HistoryQuery{Since: 1500, Limit: 8}, []int64{10, 8, 6, 4, 2}, 0},
		{"no filter", httpapi.HistoryQuery{Limit: 3}, []int64{10, 9, 8}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &pagedHistory{runs: runs}
			raw, err := listHistory(context.Background(), h, tc.q)
			if err != nil {
				t.Fatal(err)
			}
			var got []protocol.RunRecord
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			var builds []int64
			for _, r := range got {
				builds = append(builds, r.BuildNumber)
			}
			if !slices.Equal(builds, tc.want) {
				t.Errorf("builds %v, want %v", builds, tc.want)
			}
			if tc.pages > 0 && h.lists != tc.pages {
				t.Errorf("read %d pages, want %d", h.lists, tc.pages)
			}
		})
	}
}
