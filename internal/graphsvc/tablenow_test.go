package graphsvc

import (
	"encoding/json"
	"testing"
)

// The table is written off the workspace's lock: what a pass records on a member meanwhile is not in it.
func TestTableIsItsOwn(t *testing.T) {
	m := &memberRec{Dir: "a", Env: map[string]string{"p": "1"}, By: map[string]string{"p": "1"}, Beside: map[string][]besideFile{"p": {{Path: "x"}}}}
	st := &wsState{members: map[string]*memberRec{"a": m}, running: map[string]bool{}}
	table := st.tableNow(1)
	before, err := json.Marshal(table)
	if err != nil {
		t.Fatal(err)
	}
	m.Env["q"], m.By["q"], m.Beside["q"] = "2", "2", []besideFile{{Path: "y"}}
	if after, _ := json.Marshal(table); string(after) != string(before) {
		t.Errorf("the table changed with the member:\n%s\nwas\n%s", after, before)
	}
}
