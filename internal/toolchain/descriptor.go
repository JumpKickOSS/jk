package toolchain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"jumpkick.build/jk/protocol"
)

// Descriptor is everything the service knows about one toolchain kind. It is the protocol's
// ToolchainKindDecl, the data a pack's pack/describe carries for the kind; nothing in this package
// names a kind. FromProtocol turns a declaration into a Descriptor (a type conversion) and
// validates it.
//
// Paths relative to a home use '/' and may contain "{exe}", replaced by ".exe" on Windows and
// nothing elsewhere. Directory patterns may start with "~" and contain $VAR / ${VAR}.
type Descriptor protocol.ToolchainKindDecl

// The descriptor's parts are the protocol's types.
type (
	// Vendors normalises and ranks vendor names.
	Vendors = protocol.ToolchainVendors
	// Discovery says where installs of a kind may already be on this machine; a pack's
	// toolchain/discover answer folds into it (FromProtocolDiscover).
	Discovery = protocol.ToolchainDiscovery
	// PathProbe is an executable on PATH and how far its home is above it.
	PathProbe = protocol.PathProbe
	// Inspection says how to tell that a directory is a home and what it holds.
	Inspection = protocol.ToolchainInspection
	// Extract is a version file: a file below the home whose text yields the version (and vendor)
	// by regular expression (first capture group, multi-line mode) or dotted JSON paths.
	Extract = protocol.ToolchainVersionFile
	// JSONPaths are dotted paths into a JSON document ("runtime.version").
	JSONPaths = protocol.JSONPaths
	// Probe is a command run to identify a home. Its first argument is a path below the home: the
	// probe never runs anything found elsewhere.
	Probe = protocol.ToolchainProbe
	// Feature is a pack-defined ability of an install, present when its marker exists.
	Feature = protocol.ToolchainFeature
	// Activation is what a toolchain contributes to an environment: PATH entries (relative to the
	// home) put in front, variables set ("{home}" is the home), variables removed.
	Activation = protocol.ToolchainActivation
	// CatalogRef says where builds of the kind can be downloaded: entries inline, an index URL in
	// the catalog format, or both (the inline entries first).
	CatalogRef = protocol.ToolchainCatalog
)

// FromProtocol is the descriptor a pack declared for one kind, validated.
func FromProtocol(d protocol.ToolchainKindDecl) (Descriptor, error) {
	desc := Descriptor(d)
	return desc, desc.Validate()
}

// Protocol is the descriptor as the pack contract's declaration.
func (d Descriptor) Protocol() protocol.ToolchainKindDecl { return protocol.ToolchainKindDecl(d) }

// ParseDescriptor reads a descriptor from JSON and validates it.
func ParseDescriptor(data []byte) (Descriptor, error) {
	var d Descriptor
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return d, fmt.Errorf("toolchain: descriptor: %w", err)
	}
	return d, d.Validate()
}

// Validate checks the descriptor's names, templates and expressions.
func (d Descriptor) Validate() error {
	if !ValidKind(d.Kind) {
		return fmt.Errorf("toolchain: descriptor kind %q is not a kind name", d.Kind)
	}
	if c := d.Level.Compat; c != "" && c != CompatFloor && c != CompatSame {
		return fmt.Errorf("toolchain: %s: level compat %q is neither floor nor same", d.Kind, c)
	}
	exprs := []string{}
	if f := d.Inspect.VersionFile; f != nil {
		if f.Path == "" || !relInside(f.Path) {
			return fmt.Errorf("toolchain: %s: version file path %q is not below the home", d.Kind, f.Path)
		}
		exprs = append(exprs, f.Version, f.Vendor)
	}
	if p := d.Inspect.Probe; p != nil {
		if len(p.Argv) == 0 || !relInside(p.Argv[0]) {
			return fmt.Errorf("toolchain: %s: probe must run an executable below the home", d.Kind)
		}
		if p.Stream != "" && p.Stream != "stdout" && p.Stream != "stderr" && p.Stream != "combined" {
			return fmt.Errorf("toolchain: %s: probe stream %q", d.Kind, p.Stream)
		}
		exprs = append(exprs, p.Version, p.Vendor)
	}
	for _, e := range exprs {
		if e == "" {
			continue
		}
		if _, err := regexp.Compile(e); err != nil {
			return fmt.Errorf("toolchain: %s: %w", d.Kind, err)
		}
	}
	for _, m := range append(append([]string{}, d.Inspect.Markers...), d.Activate.Path...) {
		if !relInside(m) {
			return fmt.Errorf("toolchain: %s: %q is not below the home", d.Kind, m)
		}
	}
	for _, f := range d.Inspect.Features {
		if f.Name == "" || !relInside(f.Marker) || f.Table != "" && strings.ContainsAny(f.Table, "/ ") {
			return fmt.Errorf("toolchain: %s: feature %q marker %q", d.Kind, f.Name, f.Marker)
		}
		if f.Activate != nil {
			for _, m := range f.Activate.Path {
				if !relInside(m) {
					return fmt.Errorf("toolchain: %s: feature %q activation path %q is not below the home", d.Kind, f.Name, m)
				}
			}
		}
	}
	for _, s := range d.Discover.HomeSubdirs {
		if !relInside(s) {
			return fmt.Errorf("toolchain: %s: home subdir %q is not relative", d.Kind, s)
		}
	}
	for i, e := range d.Catalog.Entries {
		if err := Entry(e).validate(); err != nil {
			return fmt.Errorf("toolchain: %s: catalog entry %d: %w", d.Kind, i, err)
		}
	}
	return nil
}

// relInside reports whether p is a relative '/'-separated path that stays below its base.
func relInside(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || strings.Contains(p, ":") {
		return false
	}
	for seg := range strings.SplitSeq(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

// vendorID normalises a reported vendor through the aliases.
func (d Descriptor) vendorID(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	for k, v := range d.Vendors.Aliases {
		if strings.EqualFold(k, raw) {
			return strings.ToLower(v)
		}
	}
	return strings.ToLower(strings.ReplaceAll(raw, " ", "-"))
}

// vendorRank is the vendor's place in the preference list; unlisted vendors rank last.
func (d Descriptor) vendorRank(v string) int {
	for i, p := range d.Vendors.Preferred {
		if strings.EqualFold(p, v) {
			return i
		}
	}
	return len(d.Vendors.Preferred)
}

// IdentityOf renders the identity of an install of this kind.
func (d Descriptor) IdentityOf(vendor, version string, p Platform) string {
	tpl := d.Identity
	if tpl == "" {
		tpl = "{vendor}-{version}"
		if vendor == "" {
			tpl = "{version}"
		}
	}
	id := strings.NewReplacer("{vendor}", vendor, "{version}", version, "{os}", p.OS, "{arch}", p.Arch).Replace(tpl)
	return strings.Trim(id, "-")
}

// FromProtocolDiscover folds a pack's toolchain/discover answer into the descriptor's discovery.
func (d *Descriptor) FromProtocolDiscover(r protocol.DiscoverResult) {
	d.Discover.Dirs = appendNew(d.Discover.Dirs, r.Globs...)
	d.Discover.Env = appendNew(d.Discover.Env, r.EnvVars...)
	for _, n := range r.OnPath {
		found := false
		for _, p := range d.Discover.OnPath {
			found = found || p.Name == n
		}
		if !found {
			d.Discover.OnPath = append(d.Discover.OnPath, PathProbe{Name: n, Up: 1}) // <home>/bin/x
		}
	}
}

func appendNew(dst []string, src ...string) []string {
	for _, s := range src {
		dup := false
		for _, x := range dst {
			dup = dup || x == s
		}
		if !dup {
			dst = append(dst, s)
		}
	}
	return dst
}

// exeName expands "{exe}" for the platform.
func exeName(p string, goos string) string {
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	return strings.ReplaceAll(p, "{exe}", ext)
}
