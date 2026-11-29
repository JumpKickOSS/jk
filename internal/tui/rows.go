package tui

import (
	"slices"
	"strings"

	"jumpkick.build/jk/protocol"
)

// detailLabelWidth is the dotted label column of a status block.
const detailLabelWidth = 12

// DetailRow is one row of a status block: " Label......: value", the label in the settled colour,
// the dots and colon dark gray, the value bright white unless it is already painted.
func DetailRow(t Theme, label, value string) string {
	dots := strings.Repeat(".", max(0, detailLabelWidth-len(label)-1))
	if value == "" {
		value = "—"
	}
	if !strings.Contains(value, "\x1b") {
		value = t.Paint(value, t.brightWhite())
	}
	return " " + t.Paint(label, t.settled()) + t.Paint(dots+":", t.darkGray()) + " " + value
}

// EnvAnswer answers a job's env/ask from this process's environment (as os.Environ lists it): the
// named variables that are set; every variable for what=all; the names alone for what=names.
// On Windows a name matches whatever its case, as the process environment reads it.
func EnvAnswer(p protocol.EnvAskParams, environ []string, windows bool) protocol.EnvAskResult {
	env := make(map[string]string, len(environ))
	var order []string
	for _, kv := range environ {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		if _, dup := env[k]; !dup {
			order = append(order, k)
		}
		env[k] = v
	}
	switch p.What {
	case "all":
		return protocol.EnvAskResult{Vars: env}
	case "names":
		slices.Sort(order)
		return protocol.EnvAskResult{Names: order}
	}
	vars := map[string]string{}
	for _, name := range p.Names {
		if v, ok := env[name]; ok {
			vars[name] = v
			continue
		}
		if windows {
			for _, k := range order {
				if strings.EqualFold(k, name) {
					vars[name] = env[k]
					break
				}
			}
		}
	}
	if len(vars) == 0 {
		return protocol.EnvAskResult{}
	}
	return protocol.EnvAskResult{Vars: vars}
}
