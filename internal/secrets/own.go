package secrets

import (
	"regexp"
	"slices"
	"strings"
	"sync"
)

// jk's own secrets: the credentials jk reads for itself from the environment it is given, kept
// out of every process it starts unless that step is the one that needs one (SECURITY.md).
//
//   - JK_REPO_<ID>_TOKEN, _USERNAME, _USER, _PASSWORD, _PASSWD, _PASSPHRASE, _SECRET, _KEY,
//     _CREDENTIAL(S), each with its _FILE form: a package repository's or remote cache's login
//     (a pack host looks it up for jkd's fetches, which carry it; no build or test process needs it);
//   - JK_GITHUB_TOKEN, JK_GITLAB_TOKEN, JK_GITEA_TOKEN, JK_BITBUCKET_TOKEN: a forge's token jk uses;
//   - JK_GPG_PASSPHRASE: the signing key's passphrase, which only a publishing step reads;
//   - JK_CACHE_KEY_SEED: the team's remote cache key seed;
//   - JK_CACHE_REMOTE_TOKEN: the remote cache's bearer token, which jkd alone reads;
//   - JK_RELEASE_SIGNING_KEY: the release signing key the release tooling reads.
//
// The dashboard's HTTP token is a file (<home>/daemon/jkd.http-token), never a variable; jkd never
// puts it in an environment. A name other tools read too (GITHUB_TOKEN, the AWS chain) is the
// shell's, not jk's, and stays where the shell put it. Names match in any case (Windows').
//
// OwnPattern is the one definition: the Java pack's ChildEnv (packs/java/jvm/shared/host) carries
// the same expression, which a test in packs/java holds to it.
const OwnPattern = "JK_REPO_.+_(TOKEN|USERNAME|USER|PASSWORD|PASSWD|PASSPHRASE|SECRET|KEY|CREDENTIALS?)(_FILE)?" +
	"|JK_(GITHUB|GITLAB|GITEA|BITBUCKET)_TOKEN" +
	"|JK_GPG_PASSPHRASE" +
	"|JK_CACHE_KEY_SEED|JK_CACHE_REMOTE_TOKEN|JK_RELEASE_SIGNING_KEY"

var ownRE = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile("(?i)^(?:" + OwnPattern + ")$") })

// Own reports whether name is one of jk's own secrets (OwnPattern).
func Own(name string) bool { return ownRE().MatchString(name) }

// daemonOnly are the secrets no pack host, worker or job process ever needs: jkd (or jk's release
// tooling) reads them for itself. A manifest may not ask for them either.
var daemonOnly = []string{"JK_CACHE_REMOTE_TOKEN", "JK_RELEASE_SIGNING_KEY", "JK_CACHE_KEY_SEED"}

// OfCommand are the variables that say how one jk command answers its caller and which remote cache
// it uses. They are no secret, but no business of a project's tests and scripts either: those do not
// get their values, and no key holds them, so an agent's run and a person's, or the CI that uploads
// results and the machine that only reads them, share one.
var OfCommand = []string{"JK_AGENT", "JK_CACHE_REMOTE", "JK_CACHE_REMOTE_WRITE"}

// IsOfCommand reports whether name is one of OfCommand, in any case.
func IsOfCommand(name string) bool {
	return slices.ContainsFunc(OfCommand, func(c string) bool { return strings.EqualFold(c, name) })
}

// DaemonOnly reports whether name is a secret no process jkd starts may hold, in any case.
func DaemonOnly(name string) bool {
	return slices.ContainsFunc(daemonOnly, func(d string) bool { return strings.EqualFold(d, name) })
}

// PublishOnly reports whether name is a secret only a publishing job's steps may read (and of
// those, only the steps that declare it, protocol.Action.Secrets): the signing passphrase.
func PublishOnly(name string) bool { return strings.EqualFold(name, "JK_GPG_PASSPHRASE") }

// WithoutOwn is environ ("NAME=value") without jk's own secrets, but the names in keep.
func WithoutOwn(environ []string, keep []string) []string {
	out := make([]string, 0, len(environ))
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if Own(k) && !slices.ContainsFunc(keep, func(n string) bool { return strings.EqualFold(n, k) }) {
			continue
		}
		out = append(out, kv)
	}
	return out
}
