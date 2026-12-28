package pipeline

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// A verb that exists for one thing (an image, an install, an archive of documentation) never
// answers green for having made none of it. A pack plans what leads up to it for any verb (a
// compile, a front end's build), so a plan with actions says nothing: what counts is an action
// the pack marks as the verb's own (protocol.Action.Delivers). Where no member asked for has one,
// the job is refused before anything runs. Where some have, the members that took no part are
// named: quietly where their own pack made the thing for others (it chose: a library beside a
// program), as a notice where their pack makes none at all.

// DeliverCode is the diagnostic code of a verb that makes nothing for a member.
const DeliverCode = "core:nothing-made"

// maxMembersSaid is how many members a message names before it counts the rest; the diagnostic's
// data names every one.
const maxMembersSaid = 5

// undelivered is why verb's job must not run ("" when it may), and, when it may, what says which of
// the asked members it makes nothing for.
func undelivered(plan *pack.Plan, verb string, asked []string) (why string, left []protocol.Diagnostic) {
	part := map[string]bool{}       // the members what is delivered is made for, or of
	delivering := map[string]bool{} // the packs that deliver
	seen := map[string]bool{}
	var walk func(id string)
	walk = func(id string) {
		pa := plan.Actions[id]
		if pa == nil || seen[id] {
			return
		}
		seen[id] = true
		part[pa.Member] = true
		for _, d := range pa.Deps {
			walk(d)
		}
		for _, in := range pa.Inputs {
			if in.Action != "" {
				walk(in.Action)
			}
		}
	}
	for id, pa := range plan.Actions {
		if pa.Delivers && slices.Contains(asked, pa.Member) {
			delivering[pa.Pack] = true
			walk(id)
		}
	}
	none := map[string][]string{} // by pack, the asked members with no part in it
	for _, id := range asked {
		if m, ok := plan.Members[id]; ok && !part[id] {
			none[m.Pack] = append(none[m.Pack], id)
		}
	}
	packs := slices.Sorted(maps.Keys(none))
	if len(delivering) == 0 {
		var said []string
		for _, pk := range packs {
			said = append(said, fmt.Sprintf("the %s pack plans none for %s", pk, someMembers(none[pk])))
		}
		return fmt.Sprintf("nothing to %s: %s; nothing was run (%s)",
			verbWords[verb], strings.Join(said, ", "), cmp.Or(verbRemedies[verb], "the build verb builds what they have")), nil
	}
	for _, pk := range packs {
		d := protocol.Diagnostic{Severity: protocol.SeverityNotice, Code: DeliverCode, Data: membersData(none[pk]),
			Message: fmt.Sprintf("nothing to %s for %s: the %s pack plans none", verbWords[verb], someMembers(none[pk]), pk)}
		if delivering[pk] {
			d.Severity = protocol.SeverityInfo
		}
		left = append(left, d)
	}
	return "", left
}

// buildFirst is why a release's install did not run yet: the packs of members install nothing, so
// they are to be built and tested by the build verb.
type buildFirst struct {
	members []string
	all     bool // no member installs: the build is the whole job
}

func (b *buildFirst) Error() string {
	return "nothing to install for " + someMembers(b.members) + ": built and tested instead"
}

// leftOut is the buildFirst of what undelivered answered for the asked members, nil where every
// member's pack installs.
func leftOut(why string, left []protocol.Diagnostic, asked []string) *buildFirst {
	if why != "" {
		return &buildFirst{members: asked, all: true}
	}
	var none []string
	for _, d := range left {
		if d.Severity == protocol.SeverityNotice {
			none = append(none, d.Members()...)
		}
	}
	if len(none) == 0 {
		return nil
	}
	return &buildFirst{members: none}
}

// verbWords are the delivering verbs as "nothing to ..." says them.
var verbWords = map[string]string{
	"install": "install", "publish": "publish", "native": "build as a native executable",
	"docs": "document", "assemble": "assemble", "image": "build as an image",
}

// verbRemedies are how a verb with nothing to make gets something, where a flag of its own does it.
var verbRemedies = map[string]string{
	"assemble": "--fat or --minified bundles them for this run, a manifest's own setting for every run",
}

// someMembers names ids, sorted, at most maxMembersSaid of them.
func someMembers(ids []string) string {
	ids = slices.Sorted(slices.Values(ids))
	if len(ids) > maxMembersSaid {
		return strings.Join(ids[:maxMembersSaid], ", ") + fmt.Sprintf(" and %d more", len(ids)-maxMembersSaid)
	}
	return strings.Join(ids, ", ")
}

// membersData is a diagnostic's data naming every member it is about (Diagnostic.Members).
func membersData(ids []string) json.RawMessage {
	b, _ := json.Marshal(map[string][]string{"members": slices.Sorted(slices.Values(ids))})
	return b
}
