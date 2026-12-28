package pipeline

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// program is the command a succeeded run job hands its client (protocol.RunCommand): the one
// program among the plan's actions marked as programs (pack contract Action.program) that the
// request selects. want are the directories `-m <dir>` named inside members ("./cmd/tool/..."
// selectors); with none, a lone program, else the one named "." (the member's own main), else an
// error naming the choices. outputs reads a finished action's outputs; home a toolchain token's
// install directory; hint what a pack says makes a program (pack.Descriptor.NoProgram).
func program(plan *pack.Plan, want []string, outputs func(id string) map[string]pack.OutputInfo, home func(token string) string, hint func(pack string) string) (*protocol.RunCommand, error) {
	var cands []*pack.PlannedAction
	for _, pa := range plan.Actions {
		if pa.Program != nil {
			cands = append(cands, pa)
		}
	}
	slices.SortFunc(cands, func(a, b *pack.PlannedAction) int {
		return strings.Compare(a.Member+"\x00"+a.Program.Name, b.Member+"\x00"+b.Program.Name)
	})
	names := make([]string, 0, len(want))
	for _, w := range want {
		names = append(names, strings.TrimSuffix(strings.TrimSuffix(strings.TrimPrefix(w, "./"), "/..."), "/"))
	}
	if len(names) > 0 {
		cands = slices.DeleteFunc(cands, func(pa *pack.PlannedAction) bool { return !slices.Contains(names, pa.Program.Name) })
	}
	label := func(pa *pack.PlannedAction) string {
		if pa.Member == "." {
			return pa.Program.Name
		}
		return pa.Member + "/" + pa.Program.Name
	}
	var pick *pack.PlannedAction
	switch {
	case len(cands) == 1:
		pick = cands[0]
	case len(cands) == 0:
		packs := map[string]bool{}
		for _, m := range plan.Members {
			packs[m.Pack] = true
		}
		var ps []string
		for p := range packs {
			ps = append(ps, p)
		}
		slices.Sort(ps)
		if len(names) > 0 {
			return nil, fmt.Errorf("no program in %s", strings.Join(names, ", "))
		}
		msg := "nothing to run: the selected members build no program"
		for _, p := range ps {
			if h := hint(p); h != "" {
				msg += "; " + h
			}
		}
		return nil, errors.New(msg)
	default:
		for _, pa := range cands {
			if pa.Program.Name == "." {
				if pick != nil {
					pick = nil
					break
				}
				pick = pa
			}
		}
		if pick == nil {
			var ls []string
			for _, pa := range cands {
				ls = append(ls, label(pa))
			}
			return nil, fmt.Errorf("%d programs could run: %s; pick one with -m <dir>", len(cands), strings.Join(ls, ", "))
		}
	}
	outs := outputs(pick.ID)
	out, ok := outs[pick.Program.Output]
	if !ok || out.Path == "" || out.Content == "absent" {
		return nil, fmt.Errorf("%s built no output %q to run", pick.ID, pick.Program.Output)
	}
	argv := pick.Program.Argv
	if len(argv) == 0 {
		argv = []string{"${output:" + pick.Program.Output + "}"}
	}
	expanded := make([]string, len(argv))
	for i, a := range argv {
		for name, o := range outs {
			a = strings.ReplaceAll(a, "${output:"+name+"}", o.Path)
		}
		if strings.Contains(a, "${toolchain}") {
			h := home(pick.Toolchain)
			if h == "" {
				return nil, fmt.Errorf("%s: toolchain %s is not installed", pick.ID, pick.Toolchain)
			}
			a = strings.ReplaceAll(a, "${toolchain}", h)
		}
		expanded[i] = a
	}
	return &protocol.RunCommand{Member: pick.Member, Program: pick.Program.Name, Argv: expanded,
		Hint: pick.Program.Hint, CapturedArgs: pick.Program.CapturedArgs}, nil
}

// noProgram is what pack says makes a program (pack.Descriptor.NoProgram), or "".
func (p *Pipeline) noProgram(pack string) string {
	for _, d := range p.disk {
		if d.Pack == pack {
			return d.NoProgram
		}
	}
	return ""
}
