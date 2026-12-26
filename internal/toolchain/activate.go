package toolchain

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Env is what one or more toolchains contribute to a process environment: directories put in
// front of PATH, variables set, variables removed. It feeds `jk shell` / `activate` and worker
// launch alike.
type Env struct {
	PathPrepend []string          // absolute directories, first wins
	Set         map[string]string // NAME → value
	Unset       []string
}

// Activation is the environment install i contributes under its kind's descriptor ("{home}" in a
// value is the install's home), merged with the activation of every feature present on i.
func (s *Service) Activation(i Installed) Env {
	d, _ := s.Descriptor(i.Kind)
	envs := []Env{activationOf(d.Activate, i.Home)}
	for _, f := range d.Inspect.Features {
		if f.Activate != nil && slices.Contains(i.Features, f.Name) {
			envs = append(envs, activationOf(*f.Activate, i.Home))
		}
	}
	return MergeEnv(envs...)
}

// SupplementActivation returns the extra environment (and the homes that supplied it) from any
// descriptor feature marked Supplement whose feature is absent on sel, satisfied offline by the
// best installed toolchain of sel.Kind that carries that feature (preferring one matching
// requirement, then newest). asks are the project's own requests by feature (the descriptor's
// feature table, TableRequest): one replaces requirement for its feature, also on an install that
// has it, and an exact one takes nothing else. Returns empty when no installed toolchain serves.
func (s *Service) SupplementActivation(ctx context.Context, sel Installed, requirement string, asks map[string]string, hints Hints) (Env, []string) {
	d, ok := s.Descriptor(sel.Kind)
	if !ok {
		return Env{}, nil
	}
	var need []int
	for idx, f := range d.Inspect.Features {
		if f.Activate == nil || !f.Supplement {
			continue
		}
		served := slices.Contains(sel.Features, f.Name)
		if ask, err := ParseRequirement(asks[f.Name], d.Channels); served && err == nil && ask.Exact {
			served = ask.Satisfied(sel.candidate(), true, d.Level, true)
		}
		if !served {
			need = append(need, idx)
		}
	}
	if len(need) == 0 {
		return Env{}, nil
	}
	avail, err := s.AvailableFor(ctx, sel.Kind, true, hints)
	if err != nil || len(avail) == 0 {
		return Env{}, nil
	}
	var envs []Env
	var homes []string
	for _, idx := range need {
		f := d.Inspect.Features[idx]
		asked := requirement
		if a := asks[f.Name]; a != "" {
			asked = a
		}
		req, reqErr := ParseRequirement(asked, d.Channels)
		only := reqErr == nil && asks[f.Name] != "" && req.Exact
		var cands []Installed
		for _, inst := range avail {
			if slices.Contains(inst.Features, f.Name) && (!only || req.Satisfied(inst.candidate(), true, d.Level, true)) {
				cands = append(cands, inst)
			}
		}
		if len(cands) == 0 {
			continue
		}
		slices.SortStableFunc(cands, func(a, b Installed) int {
			va, vb := a.Version, b.Version
			if reqErr == nil {
				sa := req.Satisfied(Candidate{Version: va, Vendor: a.Vendor}, false, d.Level, true)
				sb := req.Satisfied(Candidate{Version: vb, Vendor: b.Vendor}, false, d.Level, true)
				if sa != sb {
					if sa {
						return -1
					}
					return 1
				}
				if sa {
					if line := req.Line(); !line.IsZero() {
						if c := va.Level(levelComponents(d.Level)).CompareNums(vb.Level(levelComponents(d.Level))); c != 0 {
							return c
						}
					}
				}
			}
			if c := vb.Compare(va); c != 0 {
				return c
			}
			if a.Managed != b.Managed {
				if a.Managed {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Home, b.Home)
		})
		envs = append(envs, activationOf(*f.Activate, cands[0].Home))
		if !slices.Contains(homes, cands[0].Home) {
			homes = append(homes, cands[0].Home)
		}
	}
	return MergeEnv(envs...), homes
}

// TableRequest is the request a feature's table (ToolchainFeature.Table) makes: vendor and version as
// written, exact when required. "" for a table that names neither.
func (d Descriptor) TableRequest(vendor, version string, required bool) string {
	version = strings.ReplaceAll(version, " ", "")
	if vendor != "" {
		vendor = d.vendorID(vendor)
	}
	req := vendor
	switch floor, isFloor := strings.CutPrefix(version, ">="); {
	case version == "":
	case isFloor:
		major, _, _ := strings.Cut(floor, ".")
		n, _ := strconv.Atoi(major)
		req = strings.TrimSpace(fmt.Sprintf("%s >=%s <%d", vendor, floor, n+1))
	case vendor == "":
		req = version
	default:
		req = vendor + "-" + version
	}
	if req != "" && required {
		req = "=" + req
	}
	return req
}

func activationOf(a Activation, home string) Env {
	var e Env
	for _, p := range a.Path {
		e.PathPrepend = append(e.PathPrepend, filepath.Join(home, filepath.FromSlash(p)))
	}
	if len(a.Env) > 0 {
		e.Set = map[string]string{}
		for k, v := range a.Env {
			e.Set[k] = strings.ReplaceAll(v, "{home}", home)
		}
	}
	e.Unset = slices.Clone(a.Unset)
	return e
}

// MergeEnv combines activations; earlier ones win a conflict and come first on PATH.
func MergeEnv(envs ...Env) Env {
	var out Env
	for _, e := range envs {
		for _, p := range e.PathPrepend {
			if !slices.Contains(out.PathPrepend, p) {
				out.PathPrepend = append(out.PathPrepend, p)
			}
		}
		for k, v := range e.Set {
			if out.Set == nil {
				out.Set = map[string]string{}
			}
			if _, ok := out.Set[k]; !ok {
				out.Set[k] = v
			}
		}
		for _, u := range e.Unset {
			if _, set := out.Set[u]; !set && !slices.Contains(out.Unset, u) {
				out.Unset = append(out.Unset, u)
			}
		}
	}
	return out
}

// Apply returns environ ("NAME=value" entries) with e applied, for goos ("windows" compares names
// without case and uses ';' between PATH entries). PATH entries already present move to the
// front rather than appear twice.
func (e Env) Apply(environ []string, goos string) []string {
	fold := func(s string) string {
		if goos == "windows" {
			return strings.ToUpper(s)
		}
		return s
	}
	sep := ":"
	if goos == "windows" {
		sep = ";"
	}
	drop := map[string]bool{}
	for _, u := range e.Unset {
		drop[fold(u)] = true
	}
	for k := range e.Set {
		drop[fold(k)] = true
	}
	pathName, pathVal := "PATH", ""
	var out []string
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		if fold(k) == "PATH" {
			pathName, pathVal = k, v
			continue
		}
		if drop[fold(k)] {
			continue
		}
		out = append(out, kv)
	}
	keys := make([]string, 0, len(e.Set))
	for k := range e.Set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if fold(k) != "PATH" {
			out = append(out, k+"="+e.Set[k])
		}
	}
	if len(e.PathPrepend) > 0 || pathVal != "" {
		parts := slices.Clone(e.PathPrepend)
		for _, p := range strings.Split(pathVal, sep) {
			if p == "" {
				continue
			}
			dup := false
			for _, q := range e.PathPrepend {
				dup = dup || fold(q) == fold(p)
			}
			if !dup {
				parts = append(parts, p)
			}
		}
		out = append(out, pathName+"="+strings.Join(parts, sep))
	}
	return out
}
