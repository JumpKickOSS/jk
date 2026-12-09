package pipeline

import (
	"context"
	"fmt"
	"os"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/internal/toolchain"
	"jumpkick.build/jk/protocol"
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
	dir, err := release.InstallPackPayload(ctx, release.PackFetch{
		Home: p.cfg.Home, Stub: d.Dir, Payload: pl, Base: base, Offline: pack.OfflineOf(ctx), Note: note,
		Progress: payloadProgress(pack.EventsOf(ctx), note, pl.Archive),
	})
	if err != nil {
		p.log.Warn("pack payload", "pack", d.Pack, "err", err)
		return "", err
	}
	p.log.Info("pack payload installed", "pack", d.Pack, "version", pl.Version, "dir", dir)
	note(fmt.Sprintf("the %s pack %s is installed in %s", d.Pack, pl.Version, dir))
	return dir, nil
}

// payloadProgress is a payload download's progress: in a job, its live Downloads row (a person's
// terminal draws it as a bar); outside one (jk new's request, which has notes only), a note a
// quarter of the way.
func payloadProgress(emit func(protocol.JobEvent), note func(string), archive string) func(done, total int64) {
	if emit != nil {
		row := downloadProgress(emit, archive)
		return func(done, total int64) {
			row(toolchain.Progress{Phase: "download", Done: done, Total: total})
			if total > 0 && done >= total {
				row(toolchain.Progress{Phase: "done"})
			}
		}
	}
	step := int64(-1)
	return func(done, total int64) {
		if total <= 0 {
			return
		}
		if s := done * 4 / total; s != step {
			step = s
			note(fmt.Sprintf("%s: %d%% of %.0f MB", archive, done*100/total, float64(total)/1e6))
		}
	}
}
