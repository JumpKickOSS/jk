package toolchain

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"jumpkick.build/jk/protocol"
)

// Pin is one toolchain of a lock: the protocol's ToolchainPin, a generic `[[toolchain]]` entry
// keyed by kind. The identity is what builds; the per-platform digests (SHA256, keyed by
// PlatformKey) let another machine verify its own download of the same identity. Request and
// Exact record what was asked, so a later lock can tell whether the pin still answers it; an
// exact pin binds (the identity, and nothing else, builds), a soft pin is a preference.
type Pin protocol.ToolchainPin

// Protocol is the pin as the protocol's ToolchainPin.
func (p Pin) Protocol() protocol.ToolchainPin { return protocol.ToolchainPin(p) }

// Token is the pin's toolchain token.
func (p Pin) Token() string { return Token(p.Kind, p.Identity) }

// digestFor is the pin's digest for a build that runs on plat: the most specific key first
// (os-arch-variant-libc), then without libc, then os-arch alone.
func (p Pin) digestFor(plat Platform) string {
	for _, k := range []Platform{plat, {OS: plat.OS, Arch: plat.Arch, Variant: plat.Variant}, {OS: plat.OS, Arch: plat.Arch}} {
		if d := p.SHA256[PlatformKey(k)]; d != "" {
			return d
		}
	}
	return ""
}

func (p Pin) candidate() (Candidate, error) {
	v, err := ParseVersion(p.Version)
	return Candidate{Version: v, Vendor: p.Vendor}, err
}

// Request is what a caller needs of one kind.
type Request struct {
	Kind string
	// Requirement is the member's request as written (see Requirement).
	Requirement string
	// Exact opts into exact matching (native images, linked runtimes); otherwise the request is
	// soft and any install satisfying its level may serve.
	Exact bool
	// Features are the features the install, or the build downloaded, must have.
	Features []string
	// Pin is the lock's current pin for the kind, kept when it still satisfies the request.
	Pin *Pin
	// Offline forbids downloads (and catalog refreshes).
	Offline bool
	// AllowPrerelease lets pre-releases satisfy a request that does not name one.
	AllowPrerelease bool
	// NoDiscover considers only the store's own installs.
	NoDiscover bool
	// Hints are the asker's environment, which discovery also reads the kind's home variables
	// from (DiscoverFor). Nil: jkd's own environment alone.
	Hints Hints
	// Index serves the kind's catalog when its descriptor says fromPack (the pack's
	// toolchain/catalog). Nil: such a kind has only its inline and URL entries.
	Index PackIndex
	// Digests asks for the catalog's digests in the selection's pin, for a caller that writes it
	// down: an install that satisfies the request is otherwise chosen without the catalog.
	Digests bool
}

// PackIndex reaches the pack that serves a kind's catalog (toolchain/catalog), in two steps.
// The call readies what answers, outside every lock of the service: a pack host started, which
// may wait for a memory lease. ask sends the request to what was readied, under the kind's catalog
// lock, and never starts anything; done lets go of it. A host start waits for room that the
// lock's waiters may be keeping (each holds the host it plans on), so no lease is ever waited for
// under the lock (ticket JK-ZTP8N).
type PackIndex func(ctx context.Context) (ask func(context.Context) (protocol.CatalogResult, error), done func(), err error)

// Selection is the answer: an install to use, or an entry to download, and the pin either way.
type Selection struct {
	Installed *Installed
	Download  *Entry
	Pin       Pin
	// Reason says in a few words why this one ("pinned", "installed: satisfies 25", ...).
	Reason string
}

// Select chooses the toolchain for r without installing anything. Installed toolchains always
// win over a download: one that satisfies the request (its level, for a soft request) is used, the
// closest first: the pin, then vendor and line as asked, then the nearest level, then the newest.
// Only when none satisfies does Select pick a catalog entry. An exact request, or an exact pin,
// takes nothing but what it names. An error names the homes the kind's variables point at that are
// no install of it (RefusedHomes): the user who set one believes it is there.
func (s *Service) Select(ctx context.Context, r Request) (Selection, error) {
	sel, err := s.choose(ctx, r)
	if err != nil && !r.NoDiscover {
		for _, x := range s.RefusedHomes(ctx, r.Kind, r.Hints) {
			err = fmt.Errorf("%w; %s", err, x)
		}
	}
	return sel, err
}

func (s *Service) choose(ctx context.Context, r Request) (Selection, error) {
	d, err := s.descriptor(r.Kind)
	if err != nil {
		return Selection{}, err
	}
	req, err := ParseRequirement(r.Requirement, d.Channels)
	if err != nil {
		return Selection{}, err
	}
	exact := r.Exact || req.Exact
	// The catalog may be a request to the network: read only when the answer needs it, which an
	// install that satisfies a plain request does not.
	var cat Catalog
	var catErr error
	read := false
	catalog := func() {
		if read {
			return
		}
		read = true
		cat, catErr = s.loadCatalog(ctx, d, r.Offline)
		if d.Catalog.FromPack && r.Index != nil {
			more, err := s.loadPackCatalog(ctx, d, r.Offline, r.Index)
			cat.Entries = append(cat.Entries, more...)
			if catErr == nil {
				catErr = err
			}
		}
	}
	if r.Digests {
		catalog()
	}
	if req.Channel != "" && len(req.Any) == 0 {
		catalog()
		if line, ok := cat.ResolveChannel(req.Channel, s.platform, d.Level); catErr == nil && ok {
			req = req.withLine(line)
		}
	}

	var pin *Pin
	reason := ""
	if r.Pin != nil && r.Pin.Kind == r.Kind && ValidIdentity(r.Pin.Identity) == nil {
		if c, err := r.Pin.candidate(); err == nil && req.Satisfied(c, exact, d.Level, true) {
			pin = r.Pin
		} else {
			reason = "pin " + r.Pin.Identity + " no longer satisfies " + r.display() + "; "
		}
	}

	installs, err := s.AvailableFor(ctx, r.Kind, !r.NoDiscover, r.Hints)
	if err != nil {
		return Selection{}, err
	}

	// An exact pin, or an exact request with a pin, binds the identity.
	if pin != nil && (pin.Exact || exact) {
		for i := range installs {
			if installs[i].Identity == pin.Identity && PlatformMatches(s.platform, installs[i].Platform) {
				inst := installs[i]
				return Selection{Installed: &inst, Pin: s.makePin(d, r, exact, inst.Vendor, inst.Version.String(), inst.Identity, &inst, cat, pin), Reason: reason + "pinned"}, nil
			}
		}
		catalog()
		e, ok := findEntry(cat, d, pin.Identity, s.platform)
		if !ok {
			return Selection{}, fmt.Errorf("toolchain: %s is pinned and neither installed nor in the catalog: %w", pin.Token(), ErrNotFound)
		}
		if want := pin.digestFor(s.platform); want != "" {
			if e.SHA256 != "" && e.SHA256 != want {
				return Selection{}, fmt.Errorf("toolchain: %s: catalog sha256 %s, lock %s: %w", pin.Token(), e.SHA256, want, ErrDigestMismatch)
			}
			e.SHA256 = want
		}
		if r.Offline {
			return Selection{}, offlineLacks(pin.Token() + ", the one pinned,")
		}
		return Selection{Download: &e, Pin: s.makePin(d, r, exact, e.Vendor, e.Version, pin.Identity, nil, cat, pin), Reason: reason + "pinned, not installed"}, nil
	}

	var ok []Installed
	for _, in := range installs {
		if PlatformMatches(s.platform, in.Platform) && hasAll(in.Features, r.Features) && req.Satisfied(in.candidate(), exact, d.Level, r.AllowPrerelease) {
			ok = append(ok, in)
		}
	}
	if len(ok) > 0 {
		s.rankInstalls(ok, req, d, pin)
		inst := ok[0]
		why := "installed"
		if pin != nil && inst.Identity == pin.Identity {
			why = "pinned"
		} else if !req.IsZero() {
			why = "installed: satisfies " + r.display()
		}
		return Selection{Installed: &inst, Pin: s.makePin(d, r, exact, inst.Vendor, inst.Version.String(), inst.Identity, &inst, cat, pin), Reason: reason + why}, nil
	}

	catalog()
	if catErr != nil && len(cat.Entries) == 0 {
		return Selection{}, fmt.Errorf("toolchain: no installed %s satisfies %s, and the catalog is unavailable: %w", r.Kind, r.display(), catErr)
	}
	e, found := s.pickEntry(cat, d, req, exact, r, pin)
	if !found {
		if catErr != nil {
			// Part of the catalog answered (inline entries) and none satisfies: the part that did
			// not answer may well have.
			return Selection{}, fmt.Errorf("toolchain: no %s satisfies %s on %s, and part of the catalog is unavailable (%v): %w", r.Kind, r.display(), PlatformKey(s.platform), catErr, ErrNotFound)
		}
		return Selection{}, fmt.Errorf("toolchain: no %s satisfies %s on %s: %w", r.Kind, r.display(), PlatformKey(s.platform), ErrNotFound)
	}
	if r.Offline {
		return Selection{}, offlineLacks(fmt.Sprintf("a %s that satisfies %s (%s would be downloaded)", r.Kind, r.display(), e.identity(d)))
	}
	return Selection{Download: &e, Pin: s.makePin(d, r, exact, e.Vendor, e.Version, e.identity(d), nil, cat, pin), Reason: reason + "download"}, nil
}

// HomeSatisfies is the install of kind at home when there is one and it satisfies requirement on
// this machine; false otherwise.
func (s *Service) HomeSatisfies(ctx context.Context, kind, requirement, home string) (Installed, bool) {
	d, err := s.descriptor(kind)
	if err != nil {
		return Installed{}, false
	}
	req, err := ParseRequirement(requirement, d.Channels)
	if err != nil {
		return Installed{}, false
	}
	in, err := s.Inspect(ctx, kind, home)
	return in, err == nil && PlatformMatches(s.platform, in.Platform) && req.Satisfied(in.candidate(), req.Exact, d.Level, false)
}

// display is what r asks for, as a message names it.
func (r Request) display() string {
	s := r.Requirement
	if s == "" {
		s = "the default"
	}
	if len(r.Features) > 0 {
		s += " with " + strings.Join(r.Features, " and ")
	}
	return s
}

func hasAll(have, want []string) bool {
	return !slices.ContainsFunc(want, func(f string) bool { return !slices.Contains(have, f) })
}

// rankInstalls sorts installs that satisfy req, best first.
func (s *Service) rankInstalls(xs []Installed, req Requirement, d Descriptor, pin *Pin) {
	line := req.Line()
	n := levelComponents(d.Level)
	slices.SortStableFunc(xs, func(a, b Installed) int {
		if pin != nil {
			pa, pb := a.Identity == pin.Identity, b.Identity == pin.Identity
			if pa != pb {
				if pa {
					return -1
				}
				return 1
			}
		}
		if c := req.prefers(b.candidate()) - req.prefers(a.candidate()); c != 0 {
			return c
		}
		if !line.IsZero() {
			// The nearest level to the one asked for: a soft "25" takes 25 before 26.
			la, lb := a.Version.Level(n), b.Version.Level(n)
			if c := la.CompareNums(lb); c != 0 {
				return c
			}
		}
		if c := b.Version.Compare(a.Version); c != 0 {
			return c
		}
		if c := d.vendorRank(a.Vendor) - d.vendorRank(b.Vendor); c != 0 {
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
}

// pickEntry chooses what to download: the request taken literally first (a named vendor and line
// bind the download even when they only rank installs), then, for a soft request, its level.
func (s *Service) pickEntry(cat Catalog, d Descriptor, req Requirement, exact bool, r Request, pin *Pin) (Entry, bool) {
	entries := cat.For(s.platform)
	for _, literal := range []bool{true, false} {
		if !literal && exact {
			break
		}
		var ok []Entry
		for _, e := range entries {
			if !hasAll(e.Features, r.Features) || e.Named && !strings.EqualFold(d.vendorID(req.Vendor), d.vendorID(e.Vendor)) {
				continue
			}
			c := Candidate{Version: e.version(), Vendor: e.Vendor, Channels: e.Channels}
			if req.Satisfied(c, literal || exact, d.Level, r.AllowPrerelease) {
				ok = append(ok, e)
			}
		}
		if len(ok) == 0 {
			continue
		}
		slices.SortStableFunc(ok, func(a, b Entry) int {
			if pin != nil {
				pa, pb := a.identity(d) == pin.Identity, b.identity(d) == pin.Identity
				if pa != pb {
					if pa {
						return -1
					}
					return 1
				}
			}
			ca := Candidate{Version: a.version(), Vendor: a.Vendor}
			cb := Candidate{Version: b.version(), Vendor: b.Vendor}
			if c := req.prefers(cb) - req.prefers(ca); c != 0 {
				return c
			}
			if line := req.Line(); !line.IsZero() {
				if c := a.version().Level(levelComponents(d.Level)).CompareNums(b.version().Level(levelComponents(d.Level))); c != 0 {
					return c
				}
			}
			if req.Vendor == "" {
				if c := d.vendorRank(a.Vendor) - d.vendorRank(b.Vendor); c != 0 {
					return c
				}
			}
			return b.version().Compare(a.version())
		})
		return ok[0], true
	}
	return Entry{}, false
}

func findEntry(cat Catalog, d Descriptor, identity string, p Platform) (Entry, bool) {
	for _, e := range cat.For(p) {
		if e.identity(d) == identity {
			return e, true
		}
	}
	return Entry{}, false
}

// makePin writes the pin for the chosen toolchain: the digests of every platform the catalog has
// for the identity, the store's digest for this platform, and any the old pin of the same
// identity recorded (the lock is law: an old digest is never overwritten).
func (s *Service) makePin(d Descriptor, r Request, exact bool, vendor, version, identity string, inst *Installed, cat Catalog, old *Pin) Pin {
	p := Pin{Kind: d.Kind, Identity: identity, Vendor: vendor, Version: version, Request: r.Requirement, Exact: exact}
	sums := map[string]string{}
	for _, e := range cat.Entries {
		if e.SHA256 != "" && e.identity(d) == identity {
			if _, dup := sums[PlatformKey(e.Platform)]; !dup {
				sums[PlatformKey(e.Platform)] = e.SHA256
			}
		}
	}
	if inst != nil && inst.Managed && inst.SHA256 != "" {
		sums[PlatformKey(inst.Platform)] = inst.SHA256
	}
	if old != nil && old.Identity == identity {
		maps.Copy(sums, old.SHA256)
	}
	if len(sums) > 0 {
		p.SHA256 = sums
	}
	return p
}

// Ensure selects and, when nothing installed will do, installs. The returned install has been
// recorded as used.
func (s *Service) Ensure(ctx context.Context, r Request, opts InstallOptions) (Installed, Pin, error) {
	sel, err := s.Select(ctx, r)
	if err != nil {
		return Installed{}, Pin{}, err
	}
	if sel.Installed != nil {
		s.Touch(*sel.Installed)
		return *sel.Installed, sel.Pin, nil
	}
	inst, err := s.Install(ctx, r.Kind, *sel.Download, opts)
	if err != nil {
		return Installed{}, Pin{}, err
	}
	if want := sel.Pin.digestFor(s.platform); want != "" && inst.SHA256 != "" && want != inst.SHA256 {
		return Installed{}, Pin{}, fmt.Errorf("toolchain: %s: installed sha256 %s, pin %s: %w", inst.Token(), inst.SHA256, want, ErrDigestMismatch)
	}
	if sel.Pin.SHA256 == nil && inst.SHA256 != "" {
		sel.Pin.SHA256 = map[string]string{PlatformKey(inst.Platform): inst.SHA256}
	}
	return inst, sel.Pin, nil
}

// VerifyPin finds the install a pin names and checks it: the identity, and for a store install
// the archive digest recorded at install time against the pin's digest for this platform. An
// install discovery found carries no digest; it verifies by identity alone.
func (s *Service) VerifyPin(ctx context.Context, p Pin) (Installed, error) {
	if _, err := s.descriptor(p.Kind); err != nil {
		if _, ok := s.Lookup(p.Kind, p.Identity); !ok {
			return Installed{}, err
		}
	}
	if err := ValidIdentity(p.Identity); err != nil {
		return Installed{}, err
	}
	want := p.digestFor(s.platform)
	if inst, ok := s.Lookup(p.Kind, p.Identity); ok {
		if want != "" && inst.SHA256 != want {
			return inst, fmt.Errorf("toolchain: %s: installed from sha256 %s, the pin says %s: %w", p.Token(), inst.SHA256, want, ErrDigestMismatch)
		}
		return inst, nil
	}
	if _, ok := s.Descriptor(p.Kind); ok {
		found, err := s.Discover(ctx, p.Kind)
		if err != nil {
			return Installed{}, err
		}
		for _, in := range found {
			if in.Identity == p.Identity {
				return in, nil
			}
		}
	}
	return Installed{}, fmt.Errorf("toolchain: %s is not installed: %w", p.Token(), ErrNotFound)
}

// offlineLacks is the ErrOffline of a toolchain an offline run needs and this machine lacks.
func offlineLacks(what string) error { return offlineError(protocol.NotHere(what)) }

type offlineError string

func (e offlineError) Error() string { return string(e) }
func (offlineError) Unwrap() error   { return ErrOffline }
