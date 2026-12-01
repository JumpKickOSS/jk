package pipeline

import (
	"context"
	"fmt"
	"os"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/release"
)

// packDir is the pack managers' Config.PackDir: a release's pack whose payload (its
// platform-independent files) is not in the platform archive runs from <home>/pack-payloads,
// fetched and verified against the digest its stub pins the first time its host starts
// (release.InstallPackPayload). A pack that is complete where it is (a checkout's, JK_PACKS) is
// left alone. The release site is the job's JK_RELEASES_URL, else jkd's, else the default.
func (p *Pipeline) packDir(ctx context.Context, d *pack.Descriptor, fetch bool) (string, error) {
	pl, err := release.ReadPackPayload(d.Dir)
	if err != nil || pl == nil {
		return "", err
	}
	if dir, ok := release.PackPayloadInstalled(p.cfg.Home, pl); ok {
		return dir, nil
	}
	if !fetch {
		return "", nil
	}
	base := pack.JobEnvOf(ctx)["JK_RELEASES_URL"]
	if base == "" {
		base = os.Getenv("JK_RELEASES_URL")
	}
	note := pack.NotesOf(ctx)
	step := int64(-1)
	dir, err := release.InstallPackPayload(ctx, release.PackFetch{
		Home: p.cfg.Home, Stub: d.Dir, Payload: pl, Base: base, Offline: pack.OfflineOf(ctx), Note: note,
		Progress: func(done, total int64) {
			// A note a quarter of the way: a job's notes are kept, not a progress bar.
			if s := done * 4 / total; s != step {
				step = s
				note(fmt.Sprintf("%s: %d%% of %.0f MB", pl.Archive, done*100/total, float64(total)/1e6))
			}
		},
	})
	if err != nil {
		p.log.Warn("pack payload", "pack", d.Pack, "err", err)
		return "", err
	}
	p.log.Info("pack payload installed", "pack", d.Pack, "version", pl.Version, "dir", dir)
	note(fmt.Sprintf("the %s pack %s is installed in %s", d.Pack, pl.Version, dir))
	return dir, nil
}
