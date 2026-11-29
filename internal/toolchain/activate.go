package toolchain

import (
	"path/filepath"
	"slices"
	"sort"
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
// value is the install's home).
func (s *Service) Activation(i Installed) Env {
	d, _ := s.Descriptor(i.Kind)
	return activationOf(d.Activate, i.Home)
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
