package pipeline

import (
	"context"
	"sync"

	"jumpkick.build/jk/internal/cas"
	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/protocol"
)

// prefetchSlots is how many package files a background prefetch downloads at once.
const prefetchSlots = 4

// prefetchPackages downloads, in the background, the files of the packages the plan's resolution
// names that are not in the store: what a later job needs and this one may not (the test
// dependencies of a build that skips the tests), as the Java-only jk's sync fetched every scope
// before a build. The job does not wait; an action that needs a file meanwhile waits for the
// same download (the fetcher's lock per digest). Offline, nothing is fetched. Each file is
// tried once per pipeline.
func (p *Pipeline) prefetchPackages(ctx context.Context, plan *pack.Plan, f *packageFetcher) {
	if f.offline || plan == nil {
		return
	}
	type job struct {
		pack string
		pkg  protocol.ResolvedPackage
		file protocol.PackageFile
	}
	var jobs []job
	p.mu.Lock()
	for _, pk := range sortedPacks(plan.Packages) {
		for _, pkg := range plan.Packages[pk] {
			for _, file := range pkg.Files {
				if p.prefetchedFiles[file.Digest] || f.inStore(file) {
					continue
				}
				p.prefetchedFiles[file.Digest] = true
				jobs = append(jobs, job{pk, pkg, file})
			}
		}
	}
	p.mu.Unlock()
	if len(jobs) == 0 {
		return
	}
	bg := &packageFetcher{p: p, logins: f.logins}
	c, cancel := context.WithCancel(pack.WithPlan(context.WithoutCancel(ctx), plan)) // keeps the job's environment, for its logins
	stop := context.AfterFunc(p.bg, cancel)
	if !p.goBackground(func() {
		defer cancel()
		defer stop()
		var wg sync.WaitGroup
		slots := make(chan struct{}, prefetchSlots)
		failed := 0
		var mu sync.Mutex
		for _, j := range jobs {
			slots <- struct{}{}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { <-slots }()
				if _, err := bg.Fetch(pack.WithPack(c, j.pack), j.pkg, j.file); err != nil {
					mu.Lock()
					failed++
					mu.Unlock()
					// Tried again by the action that needs it, if one does.
					p.mu.Lock()
					delete(p.prefetchedFiles, j.file.Digest)
					p.mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if c.Err() == nil {
			p.log.Info("packages fetched in the background", "files", len(jobs), "failed", failed)
		}
	}) {
		stop()
		cancel()
	}
}

// inStore reports whether file's content is in jkd's store (laid down or not).
func (f *packageFetcher) inStore(file protocol.PackageFile) bool {
	want, err := cas.ParseFileDigest(file.Digest)
	if err != nil {
		return true // not ours to fetch: the action that needs it says why
	}
	d, known := want.SHA256, want.Alg == "sha256"
	if !known {
		d, known = f.indexed(want)
	}
	return known && f.p.store.Has(d)
}
