package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/protocol"
)

// The binder's memo (toolchains.go: a request bound once is not bound again) is kept across
// daemons in <home>/cache/plan/bindings, beside the plan cache whose answers name the toolchains
// it bound: without it a new daemon's first plan asked the pack's host to bind every member's
// toolchain, starting it for a no-op the plan cache answered.
//
// A binding is kept with the installs of its kind that discovery and the store gave under the
// job's hints when it was made (installsPrint), and a later daemon takes it only while they are
// the same and its home exists: an install added or removed while no daemon ran (or since, by
// another tool) binds the request again, which the daemon's own memo does only after an install
// through jk (forgetBindings). The same holds for a staged role nothing installed satisfied. The
// file is read at the first bind, written behind once the memo has stood still and at the
// pipeline's close, under the daemon's build (pack.DaemonBuild): any other file is ignored.

const bindKeepMagic = "jk bindings\n"

type bindKeep struct {
	once   sync.Once
	prints map[string]string // memo key -> its installs print, for the bindings and unbound requests made or taken
	dirty  bool
	armed  bool
	last   time.Time
	write  sync.Mutex
}

type keptBinding struct {
	Key     string
	Bound   protocol.BoundToolchain
	Unbound bool
	Print   string
}

func (p *Pipeline) bindKeepPath() string {
	return filepath.Join(p.cfg.Home, "cache", "plan", "bindings")
}

func (p *Pipeline) bindKeepHeader() string {
	b := pack.DaemonBuild()
	if b == "" || p.cfg.Home == "" {
		return ""
	}
	return b + "\x00" + p.cfg.Version
}

// memoHints are the hints a binder memo key was made under (binder.memoKey's last part, the
// kind's discovery variables as HintKey writes them).
func memoHints(key string) toolchain.Hints {
	parts := strings.SplitN(key, "\x00", 6)
	if len(parts) < 6 || parts[5] == "" {
		return nil
	}
	h := toolchain.Hints{}
	for _, kv := range strings.Split(parts[5], "\x00") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			h[k] = v
		}
	}
	return h
}

// installsPrint digests the installs of kind under hints (the store's and discovery's), "" when
// the toolchain service does not know the kind or cannot list them.
func (p *Pipeline) installsPrint(ctx context.Context, kind string, hints toolchain.Hints) string {
	if _, ok := p.tools.Descriptor(kind); !ok {
		return ""
	}
	xs, err := p.tools.AvailableFor(ctx, kind, true, hints)
	if err != nil {
		return ""
	}
	return installsDigest(xs)
}

func installsDigest(xs []toolchain.Installed) string {
	lines := make([]string, 0, len(xs))
	for _, x := range xs {
		lines = append(lines, fmt.Sprintf("%s\x00%s\x00%s\x00%s/%s", x.Identity, x.Home, x.Root, x.Platform.OS, x.Platform.Arch))
	}
	slices.Sort(lines)
	hs := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(hs[:])
}

// loadBindings takes the kept bindings whose installs are as they were into the memo, once per
// daemon; one the memo already holds is left as it is.
func (p *Pipeline) loadBindings(ctx context.Context) {
	p.bkeep.once.Do(func() {
		header := p.bindKeepHeader()
		if header == "" {
			return
		}
		var kept []keptBinding
		ok, present := pack.ReadKept(p.bindKeepPath(), bindKeepMagic, header, &kept)
		p.mu.Lock()
		p.bkeep.prints = map[string]string{}
		p.mu.Unlock()
		if !ok {
			if present {
				p.bindingsChanged()
			}
			return
		}
		prints := map[string]string{} // kind + hints -> print now
		for _, kb := range kept {
			kind, hints := memoKind(kb.Key), memoHints(kb.Key)
			pk := kind + "\x00" + p.tools.HintKey(kind, hints)
			now, seen := prints[pk]
			if !seen {
				now = p.installsPrint(ctx, kind, hints)
				prints[pk] = now
			}
			if now == "" || now != kb.Print || (!kb.Unbound && !dirExists(kb.Bound.Home)) {
				continue
			}
			p.mu.Lock()
			switch {
			case kb.Unbound:
				if _, have := p.unbound[kb.Key]; !have {
					p.unbound[kb.Key] = p.installs
					p.bkeep.prints[kb.Key] = now
				}
			default:
				if _, have := p.bindings[kb.Key]; !have {
					p.bindings[kb.Key] = kb.Bound
					p.homes[kb.Bound.Toolchain] = kb.Bound.Home // held when handed out (handOut)
					p.bkeep.prints[kb.Key] = now
				}
			}
			p.mu.Unlock()
		}
	})
}

// keepBinding notes the binding or unbound request under key, made under hints, for the file.
func (p *Pipeline) keepBinding(ctx context.Context, key string, hints toolchain.Hints) {
	if p.bindKeepHeader() == "" {
		return
	}
	fp := p.installsPrint(ctx, memoKind(key), hints)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.bkeep.prints == nil {
		p.bkeep.prints = map[string]string{}
	}
	if fp == "" {
		delete(p.bkeep.prints, key)
	} else {
		p.bkeep.prints[key] = fp
	}
	p.bindingsChangedLocked()
}

func (p *Pipeline) bindingsChanged() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.bindingsChangedLocked()
}

// bindingsChangedLocked arms the write behind; the caller holds p.mu.
func (p *Pipeline) bindingsChangedLocked() {
	p.bkeep.dirty = true
	p.bkeep.last = time.Now()
	if p.bkeep.armed || p.bindKeepHeader() == "" {
		return
	}
	p.bkeep.armed = true
	time.AfterFunc(bindKeepDelay, p.flushBindingsQuiet)
}

const bindKeepDelay = 2 * time.Second

func (p *Pipeline) flushBindingsQuiet() {
	p.mu.Lock()
	if wait := bindKeepDelay - time.Since(p.bkeep.last); wait > 0 {
		time.AfterFunc(wait, p.flushBindingsQuiet)
		p.mu.Unlock()
		return
	}
	p.mu.Unlock()
	_ = p.flushBindings()
}

// flushBindings writes the memo's bindings and unbound requests that have an installs print.
func (p *Pipeline) flushBindings() error {
	header := p.bindKeepHeader()
	if header == "" {
		return nil
	}
	p.bkeep.write.Lock()
	defer p.bkeep.write.Unlock()
	p.mu.Lock()
	p.bkeep.armed = false
	if !p.bkeep.dirty {
		p.mu.Unlock()
		return nil
	}
	p.bkeep.dirty = false
	var kept []keptBinding
	for _, k := range slices.Sorted(maps.Keys(p.bkeep.prints)) {
		fp := p.bkeep.prints[k]
		if bt, ok := p.bindings[k]; ok {
			kept = append(kept, keptBinding{Key: k, Bound: bt, Print: fp})
		} else if _, ok := p.unbound[k]; ok {
			kept = append(kept, keptBinding{Key: k, Unbound: true, Print: fp})
		}
	}
	p.mu.Unlock()
	if err := pack.WriteKept(p.bindKeepPath(), bindKeepMagic, header, kept); err != nil {
		p.bindingsChanged()
		return err
	}
	return nil
}
