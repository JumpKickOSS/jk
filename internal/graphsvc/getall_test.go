package graphsvc

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"jumpkick.build/jk/internal/graph"
)

// getAll gets every fragment not skipped, each into its own index, and reports the lowest
// index's error, however the goroutines met them.
func TestGetAll(t *testing.T) {
	for _, tc := range []struct {
		name    string
		n       int
		skip    []int
		fail    []int
		wantErr string
	}{
		{name: "none", n: 0},
		{name: "one", n: 1},
		{name: "many", n: 1000},
		{name: "some skipped", n: 50, skip: []int{0, 7, 49}},
		{name: "all skipped", n: 5, skip: []int{0, 1, 2, 3, 4}},
		{name: "the lowest error", n: 400, fail: []int{399, 3, 250}, wantErr: "fragment 3: bad 3"},
		{name: "a skipped one is not got", n: 10, skip: []int{4}, fail: []int{4, 8}, wantErr: "fragment 8: bad 8"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			skip := make([]bool, tc.n)
			for _, i := range tc.skip {
				skip[i] = true
			}
			fail := map[int]bool{}
			for _, i := range tc.fail {
				fail[i] = true
			}
			got, err := getAll(tc.n, skip, func(i int) (*graph.Fragment, error) {
				if fail[i] {
					return nil, errors.New("bad " + fmt.Sprint(i))
				}
				return &graph.Fragment{Unit: fmt.Sprint(i)}, nil
			})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || len(got) != tc.n {
				t.Fatalf("%d fragments, err %v", len(got), err)
			}
			for i, f := range got {
				if skip[i] != (f == nil) || f != nil && f.Unit != fmt.Sprint(i) {
					t.Errorf("index %d: %+v (skipped %v)", i, f, skip[i])
				}
			}
		})
	}
}
