package pack

import (
	"context"
	"maps"
	"slices"

	"jumpkick.build/jk/internal/netproxy"
	"jumpkick.build/jk/internal/secrets"
	"jumpkick.build/jk/protocol"
)

type packKey struct{}
type planKey struct{}
type jobEnvKey struct{}
type secretsKey struct{}
type notesKey struct{}

// WithNotes carries a job's notes on ctx: what jkd does on the job's behalf that the user should
// see while it waits (a pack fetched on first use, Config.PackDir).
func WithNotes(ctx context.Context, note func(string)) context.Context {
	return context.WithValue(ctx, notesKey{}, note)
}

type progressKey struct{}

// WithProgress carries a request's progress sink on ctx: what jkd fetches on behalf of a request
// that is not a job (a pack's files on first use, a runtime for a pack's host, a toolchain) is
// reported to it as it happens; a job reports the same through WithEvents and WithNotes.
func WithProgress(ctx context.Context, report func(protocol.ProgressParams)) context.Context {
	return context.WithValue(ctx, progressKey{}, report)
}

// ProgressOf is the sink WithProgress carried, or nil.
func ProgressOf(ctx context.Context) func(protocol.ProgressParams) {
	f, _ := ctx.Value(progressKey{}).(func(protocol.ProgressParams))
	return f
}

type eventsKey struct{}

// WithEvents carries a job's event stream on ctx: live progress of what jkd does on the job's
// behalf (a download's bytes, protocol.Downloads), which a note would only list at the end.
func WithEvents(ctx context.Context, emit func(protocol.JobEvent)) context.Context {
	return context.WithValue(ctx, eventsKey{}, emit)
}

// EventsOf is the stream WithEvents carried, or nil.
func EventsOf(ctx context.Context) func(protocol.JobEvent) {
	f, _ := ctx.Value(eventsKey{}).(func(protocol.JobEvent))
	return f
}

type offlineKey struct{}

// WithOffline marks ctx as a job that asked for no network.
func WithOffline(ctx context.Context) context.Context {
	return context.WithValue(ctx, offlineKey{}, true)
}

// OfflineOf says whether ctx is a job that asked for no network (WithOffline).
func OfflineOf(ctx context.Context) bool { b, _ := ctx.Value(offlineKey{}).(bool); return b }

// NotesOf is the notes WithNotes carried, or a function that drops them.
func NotesOf(ctx context.Context) func(string) {
	if f, ok := ctx.Value(notesKey{}).(func(string)); ok && f != nil {
		return f
	}
	return func(string) {}
}

// WithPack marks ctx as serving a request of the named pack (a fetch/get it sent, a package file
// of an action it planned), so the credential path can ask that pack (creds/lookup).
func WithPack(ctx context.Context, pack string) context.Context {
	return context.WithValue(ctx, packKey{}, pack)
}

// WithPlan names on ctx the plan a request to a registry is sent for (a package it names, an
// execution of an action of it), whose members may declare the login (LookupCreds). What a host
// asks for while it answers a request of jkd's names none: that request may be the one that tells
// it of the members, and would wait for itself.
func WithPlan(ctx context.Context, plan *Plan) context.Context {
	return context.WithValue(ctx, planKey{}, plan)
}

// PackOf is the pack WithPack named, or "".
func PackOf(ctx context.Context) string {
	s, _ := ctx.Value(packKey{}).(string)
	return s
}

// WithJobEnv carries the job's environment (the caller's shell) on ctx: the planning requests a
// plan sends remember it by their token, so a fetch/get one of them sends can be answered with
// the job's logins named by variables. It is the one way an environment reaches ctx, and so a pack
// host (creds/lookup), a job's or that of a request that is no job (deps/*, ide/model, project/*):
// the asker's proxies are its requests' too (netproxy). The secrets no host may hold stay out of it here, whoever sent them (secrets.DaemonOnly, and the
// signing passphrase, which its step is given by the executor alone). A nil env changes nothing.
func WithJobEnv(ctx context.Context, env map[string]string) context.Context {
	if env == nil {
		return ctx
	}
	withheld := func(k string) bool { return secrets.DaemonOnly(k) || secrets.PublishOnly(k) }
	for k := range env {
		if withheld(k) {
			env = maps.Clone(env) // the caller's own (a job's executor still reads the passphrase)
			maps.DeleteFunc(env, func(k, _ string) bool { return withheld(k) })
			break
		}
	}
	return context.WithValue(netproxy.With(ctx, env), jobEnvKey{}, env)
}

// WithSecrets carries what the job holds secret on ctx: a planning answer that holds a value of it
// is kept in memory only. A nil set changes nothing.
func WithSecrets(ctx context.Context, set *secrets.Set) context.Context {
	if set == nil {
		return ctx
	}
	return context.WithValue(ctx, secretsKey{}, set)
}

// SecretsOf is the set WithSecrets carried, or nil.
func SecretsOf(ctx context.Context) *secrets.Set {
	s, _ := ctx.Value(secretsKey{}).(*secrets.Set)
	return s
}

// JobEnvOf is the environment WithJobEnv carried, or nil.
func JobEnvOf(ctx context.Context) map[string]string {
	e, _ := ctx.Value(jobEnvKey{}).(map[string]string)
	return e
}

// LookupCreds asks pack's host for the login a request to p.URL under p.Realm needs
// (creds/lookup), when its descriptor lists the method; an empty Scheme is none. The host is
// started if it is not running, and is first told of the members of the plan the request is for
// (WithPlan) when that plan came from the cache: a member may declare the login with its
// repository. Another login for one a registry refused is asked for as it is: the pack knew enough
// to give the first.
func (m *Manager) LookupCreds(ctx context.Context, pack string, p protocol.CredsLookupParams) (protocol.CredsLookupResult, error) {
	h, err := m.Host(pack)
	if err != nil {
		return protocol.CredsLookupResult{}, err
	}
	known := h.known(ctx)
	var desc protocol.Descriptor
	if known != nil {
		desc = *known
	} else if desc, err = h.Describe(ctx); err != nil {
		return protocol.CredsLookupResult{}, err
	}
	if !slices.Contains(desc.Methods, "creds/lookup") {
		return protocol.CredsLookupResult{}, nil
	}
	if plan, _ := ctx.Value(planKey{}).(*Plan); plan != nil && !p.Refused {
		if err := m.tellMembers(ctx, plan, pack); err != nil {
			return protocol.CredsLookupResult{}, err
		}
	}
	var r protocol.CredsLookupResult
	err = h.watchedCall(ctx, "creds/lookup", p, &r, nil)
	return r, err
}
