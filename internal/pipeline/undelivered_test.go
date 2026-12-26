package pipeline

import (
	"slices"
	"testing"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// A verb that exists for one thing is refused where no member asked for makes it, whatever leads
// up to it is planned, and the refusal names the members and their packs; where one makes it, the
// members with no part in it are named, a notice only where their pack makes none at all.
func TestUndelivered(t *testing.T) {
	type act struct {
		id, member, pack string
		delivers         bool
		reads            []string
	}
	members := map[string]string{"app": "one", "lib": "one", "tool": "one", "web": "two", "svc": "two"}
	type left struct {
		sev     protocol.Severity
		message string
		members []string
	}
	for _, verb := range plannables {
		if !verb.delivers {
			if verbWords[verb.name] != "" {
				t.Errorf("%s delivers nothing and has words for it", verb.name)
			}
			continue
		}
		if verbWords[verb.name] == "" {
			t.Errorf("%s has no words", verb.name)
		}
		words := verbWords[verb.name]
		for _, c := range []struct {
			name  string
			acts  []act
			asked []string
			why   string
			left  []left
		}{
			{"only what leads up to it", []act{{id: "web:build", member: "web", pack: "two"}}, []string{"web"},
				"nothing to " + words + ": the two pack plans none for web; nothing was run (the build verb builds what they have)", nil},
			{"nothing planned, two packs", nil, []string{"web", "svc", "lib"},
				"nothing to " + words + ": the one pack plans none for lib, the two pack plans none for svc, web; nothing was run (the build verb builds what they have)", nil},
			{"made, but by a member nobody asked for", []act{{id: "app:x", member: "app", pack: "one", delivers: true}}, []string{"web"},
				"nothing to " + words + ": the two pack plans none for web; nothing was run (the build verb builds what they have)", nil},
			{"made of every member", []act{{id: "app:x", member: "app", pack: "one", delivers: true, reads: []string{"web:build"}},
				{id: "web:build", member: "web", pack: "two"}}, []string{"app", "web"}, "", nil},
			{"some left out", []act{{id: "app:x", member: "app", pack: "one", delivers: true}, {id: "web:build", member: "web", pack: "two"}},
				[]string{"app", "lib", "web", "svc"}, "", []left{
					{protocol.SeverityInfo, "nothing to " + words + " for lib: the one pack plans none", []string{"lib"}},
					{protocol.SeverityNotice, "nothing to " + words + " for svc, web: the two pack plans none", []string{"svc", "web"}},
				}},
		} {
			t.Run(verb.name+"/"+c.name, func(t *testing.T) {
				plan := &pack.Plan{Actions: map[string]*pack.PlannedAction{}, Members: map[string]pack.PlannedMember{}}
				for id, pk := range members {
					plan.Members[id] = pack.PlannedMember{Member: pack.Member{ID: id, Pack: pk}}
				}
				for _, a := range c.acts {
					pa := &pack.PlannedAction{Action: protocol.Action{ID: a.id, Member: a.member, Delivers: a.delivers}, Pack: a.pack}
					for _, in := range a.reads {
						pa.Inputs = append(pa.Inputs, protocol.Input{Action: in})
					}
					plan.Actions[a.id] = pa
				}
				why, got := undelivered(plan, verb.name, c.asked)
				if why != c.why {
					t.Errorf("why  %q\nwant %q", why, c.why)
				}
				if len(got) != len(c.left) {
					t.Fatalf("left out %+v, want %+v", got, c.left)
				}
				for i, w := range c.left {
					if d := got[i]; d.Severity != w.sev || d.Message != w.message || d.Code != DeliverCode || !slices.Equal(d.Members(), w.members) {
						t.Errorf("%+v (members %v), want %+v", d, d.Members(), w)
					}
				}
			})
		}
	}
	if delivers("build") || !delivers("image") {
		t.Error("delivers: build must not, image must")
	}
}
