package toolchain

import (
	"context"
	"errors"
	"fmt"
)

// Tool is a step tool: a distribution a build step runs, pinned by sha256 per platform (a code
// generator, a linker, a package manager). It shares the store and installer with toolchains and
// is stored as kind/identity like any other; it needs no descriptor and no discovery.
type Tool struct {
	Kind    string
	Version string
	// Builds are the distribution for each platform it is published for.
	Builds []Entry
}

// EnsureTool installs the tool's build for the service's platform, unless installed, and returns
// it with the pin (every platform's digest). A build without a sha256 or checksum file is refused
// unless opts.AcceptUnverified, which records the digest it had so later downloads verify.
func (s *Service) EnsureTool(ctx context.Context, t Tool, opts InstallOptions) (Installed, Pin, error) {
	if !ValidKind(t.Kind) {
		return Installed{}, Pin{}, fmt.Errorf("toolchain: tool kind %q: %w", t.Kind, ErrUnknownKind)
	}
	if t.Version == "" {
		return Installed{}, Pin{}, errors.New("toolchain: tool has no version")
	}
	if err := ValidIdentity(t.Version); err != nil {
		return Installed{}, Pin{}, err
	}
	pin := Pin{Kind: t.Kind, Identity: t.Version, Version: t.Version, Exact: true}
	var mine *Entry
	for i := range t.Builds {
		b := t.Builds[i]
		b.Identity, b.Version = t.Version, t.Version
		t.Builds[i] = b
		if b.SHA256 != "" {
			if pin.SHA256 == nil {
				pin.SHA256 = map[string]string{}
			}
			pin.SHA256[PlatformKey(b.Platform)] = b.SHA256
		}
		if mine == nil && PlatformMatches(b.Platform, s.platform) {
			mine = &t.Builds[i]
		}
	}
	if mine == nil {
		return Installed{}, Pin{}, fmt.Errorf("toolchain: %s has no build for %s: %w", pin.Token(), PlatformKey(s.platform), ErrNotFound)
	}
	inst, err := s.Install(ctx, t.Kind, *mine, opts)
	if err != nil {
		return Installed{}, Pin{}, err
	}
	if mine.SHA256 != "" && inst.SHA256 != mine.SHA256 {
		return inst, pin, fmt.Errorf("toolchain: %s: installed sha256 %s, pinned %s: %w", pin.Token(), inst.SHA256, mine.SHA256, ErrDigestMismatch)
	}
	if mine.SHA256 == "" && inst.SHA256 != "" {
		if pin.SHA256 == nil {
			pin.SHA256 = map[string]string{}
		}
		pin.SHA256[PlatformKey(mine.Platform)] = inst.SHA256
	}
	return inst, pin, nil
}
