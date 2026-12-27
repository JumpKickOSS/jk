package pipeline

import (
	"context"
	"fmt"

	"jumpkick.build/jk/internal/pack"
	"jumpkick.build/jk/internal/proc"
	"jumpkick.build/jk/internal/release"
	"jumpkick.build/jk/protocol"
)

// releasesURLEnv names a release site over the home's, for the command that has it set.
const releasesURLEnv = "JK_RELEASES_URL"

// packDir is the pack managers' Config.PackDir: a release's pack whose payload (its
// platform-independent files) is not in the platform archive runs from <home>/pack-payloads,
// fetched and verified against the digest its stub pins the first time its host starts
// (release.InstallPackPayload). A pack that is complete where it is (a checkout's, JK_PACKS) is
// left alone. The release site is the JK_RELEASES_URL of the job's or the asker's environment, else
// the home's ([release] site in its config.toml, else the default: release.HomeSite). jkd's own
// environment is never asked: it is that of whatever shell started it, another project's perhaps.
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
	offline, _ := p.offline(ctx)
	rep := newFetchReport(ctx, d.Pack+"-"+pl.Version, d.Pack+" pack "+pl.Version)
	dir, err := release.InstallPackPayload(ctx, release.PackFetch{
		Home: p.cfg.Home, Stub: d.Dir, Payload: pl, Base: pack.JobEnvOf(ctx)[releasesURLEnv], Offline: offline,
		Progress: func(st release.Step) {
			switch {
			case st.Phase == protocol.PhaseDownload && st.From != "":
				rep.start(st.From, st.Done, st.Total, payloadNote(d.Pack, pl, st))
			case st.Phase == protocol.PhaseDownload:
				rep.bytes(st.Done, st.Total)
			default:
				rep.phase(st.Phase)
			}
		},
	})
	if err != nil {
		rep.finish("", "", err)
		p.log.Warn("pack payload", "pack", d.Pack, "err", err)
		return "", err
	}
	p.log.Info("pack payload installed", "pack", d.Pack, "version", pl.Version, "dir", dir)
	rep.finish(dir, fmt.Sprintf("the %s pack %s is installed in %s", d.Pack, pl.Version, dir), nil)
	return dir, nil
}

// payloadNote is what a job's notes say when a pack's payload download starts (or resumes).
func payloadNote(pack string, pl *release.PackPayload, st release.Step) string {
	if st.Resumed {
		return fmt.Sprintf("resuming %s at %s of %s", pl.Archive, proc.FormatBytes(st.Done), proc.FormatBytes(pl.Size))
	}
	return fmt.Sprintf("first use of the %s pack %s: fetching %s (%s) from %s, once for this version", pack, pl.Version, pl.Archive, proc.FormatBytes(pl.Size), st.From)
}
