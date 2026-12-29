# The remote cache

A remote cache lets machines of one team take each other's step results: a CI run uploads, and a
developer's build or test replays what CI already did instead of doing it again. It is off until
you name a service. Nothing about it is read from a project's `jk.toml`: only your own settings
turn it on.

## Turning it on

| Setting | Meaning |
|---|---|
| `JK_CACHE_REMOTE`, else `[cache] remote` in `<home>/config.toml` | The service's URL (https, or http to this machine). `off` or empty: no remote cache |
| `JK_CACHE_REMOTE_WRITE`, else `[cache] remote-write` | Whether a build uploads. Default: only on a CI in the table below, and never for a pull or merge request |
| `jk repo login <host>`, else `JK_CACHE_REMOTE_TOKEN` | The credential sent to the service (to its own origin only) |
| `JK_CACHE_KEY_SEED`, else the file `[cache] key-seed-file` names | The team's key seed (below), at least 16 characters; `off` for none. Unset: the seed the service hands its signed-in clients, if it issues one |

All of it counts for each command as it runs, whichever command started the daemon: the variables
are those of the `jk` command's own environment, and `config.toml` is read again for each. Two
shells may name two services, `JK_CACHE_REMOTE=off jk build` asks none, and an edit of
`config.toml` needs no `jk daemon restart`. The service is reached through the command's own
`HTTPS_PROXY`, `HTTP_PROXY` and `NO_PROXY`.

## The service

You run the service: JumpKick hosts none, and jk speaks to no other kind of cache (not Bazel's or
Gradle's protocol, nor a bare bucket). [`remote-cache-server.py`](remote-cache-server.py) is a small
one to start with: one file, Python 3.9 or later and nothing else, the cache on its machine's disk.

```
export CACHE_WRITE_TOKEN=<a long random secret>   # for CI
export CACHE_READ_TOKEN=<another>                 # for developers and pull requests
python3 remote-cache-server.py --dir /srv/jk-cache --url https://cache.example.com
```

It listens on `127.0.0.1:8795`. jk speaks plain http to its own machine alone, so put a web server with a
certificate in front, with Caddy for one:

```
cache.example.com {
    reverse_proxy 127.0.0.1:8795
}
```

Then, on each machine:

```
export JK_CACHE_REMOTE=https://cache.example.com
export JK_CACHE_REMOTE_TOKEN=<its token>          # or once: jk repo login cache.example.com
```

To try it on one machine, leave `--url` out and set `JK_CACHE_REMOTE=http://127.0.0.1:8795`. It deletes
nothing: remove files not read for a while yourself (`find /srv/jk-cache -type f -atime +30 -delete`). A
result whose files are gone is built again and stored again.

### The protocol

To write a service of your own: protocol 0, JSON over HTTP under `<the service's URL>/v0/`. Each request
has `JK-Protocol: 0` and the credential in `Authorization`; a refusal is problem JSON (RFC 9457) with a
`code`. Hashes are SHA-256 in hex, `data` is base64.

| Request | Body | Answer |
|---|---|---|
| `GET capabilities` | | `protocol_versions` (`[0]`), `scope.write`, `status`, and `limits`: `batch_entries` (1000), `batch_bytes` (4 MiB), `direct_transfer_min_bytes` (1 MiB) |
| `GET key-seed` | | `version` (1), `seed_id`, `seed`; 404 when it issues none |
| `POST records/lookup` | `keys` | `found`: `key` and `record` (a text) of each it has |
| `PUT records/<key>` | `record` | 2xx; 409 `conflict` when it has one, which stays; `blobs_missing` with `missing` |
| `POST blobs/missing` | `digests`: `hash`, `size` | `missing`: `hash` of each it lacks |
| `POST blobs/batch-read` | `digests` | `blobs`: `hash`, `data` |
| `POST blobs/batch-upload` | `blobs`: `hash`, `size`, `data` | 2xx |
| `POST blobs/download-urls`, `blobs/upload-urls` | `blobs`: `hash`, `size` | `requests`: `hash`, `url`, `method`, `headers`: for a blob of `direct_transfer_min_bytes` or more, an https address that needs no other credential |
| `POST blobs/commit` | `blobs` | `absent`: `hash` of each upload it did not find |

The code `read_only`, `forbidden` or `unauthenticated` for a write ends a machine's uploads until its daemon
restarts. The service must check an upload against its hash. This is version 0: it changes with jk until
1.0, and the script beside this page with it.

## Which builds upload

Whether a build uploads is its own. jk reads `JK_CACHE_REMOTE_WRITE`, the CI variables and the
pull-request variables from the environment of the `jk` command that asked for the build, and
from that alone: what jkd was started with never outlives the command that started it (a build
that carries no environment of its own takes jkd's). A build jkd starts by itself (to compile
what a code-graph question needs) never uploads.

In order:

1. A pull or merge request's run never uploads, whatever the settings say.
2. `JK_CACHE_REMOTE_WRITE` (`1`, `true`, `yes`, `on`, or anything else for no), else
   `[cache] remote-write`, decides.
3. Unset, a build uploads only on a CI jk knows both by the variable its runner sets and by its
   pull-request signal:

| CI | Its own variable | A pull or merge request's run |
|---|---|---|
| GitHub Actions | `GITHUB_ACTIONS` | `GITHUB_EVENT_NAME` starting `pull_request` (`pull_request`, `pull_request_target`, `pull_request_review`, `pull_request_review_comment`) |
| GitLab CI | `GITLAB_CI` | `CI_PIPELINE_SOURCE` `merge_request_event` or `external_pull_request_event`; `CI_MERGE_REQUEST_IID`, `CI_MERGE_REQUEST_SOURCE_BRANCH_NAME` or `CI_EXTERNAL_PULL_REQUEST_IID` set |
| Buildkite | `BUILDKITE` | `BUILDKITE_PULL_REQUEST` set and not `false` |
| Travis CI | `TRAVIS` | `TRAVIS_PULL_REQUEST` set and not `false`; `TRAVIS_EVENT_TYPE=pull_request` |
| Bitbucket Pipelines | `BITBUCKET_BUILD_NUMBER` | `BITBUCKET_PR_ID` set |
| Drone | `DRONE` | `DRONE_PULL_REQUEST` set; `DRONE_BUILD_EVENT=pull_request` |
| AppVeyor | `APPVEYOR` | `APPVEYOR_PULL_REQUEST_NUMBER` set |
| Azure Pipelines | `TF_BUILD` | `BUILD_REASON=PullRequest`; `SYSTEM_PULLREQUEST_PULLREQUESTID` or `SYSTEM_PULLREQUEST_PULLREQUESTNUMBER` set; `SYSTEM_PULLREQUEST_ISFORK=True` |
| AWS CodeBuild | `CODEBUILD_BUILD_ID` | `CODEBUILD_WEBHOOK_EVENT` starting `PULL_REQUEST`; `CODEBUILD_SOURCE_VERSION` or `CODEBUILD_WEBHOOK_TRIGGER` starting `pr/` |

Each row follows the CI's own reference page for its predefined variables. A pull-request signal
from any row counts, whichever CI's variable is set, and so does CircleCI's
(`CIRCLE_PULL_REQUEST`, `CIRCLE_PULL_REQUESTS` or `CIRCLE_PR_NUMBER` set), even under
`JK_CACHE_REMOTE_WRITE=1`.

`CI` or `CONTINUOUS_INTEGRATION` alone does not turn uploads on: a coding agent sets `CI=true` for
its verification build on a laptop, which must not fill the team's cache from a working tree.
Jenkins (`JENKINS_URL`, which a developer also exports for the Jenkins CLI; `CHANGE_ID` is a
multibranch pipeline's alone), TeamCity (its pull-request number is a parameter of a build feature
a project adds, not an environment variable) and CircleCI (a pull request of its GitHub App or
GitLab integration sets no variable) are not in the table: a Jenkins, TeamCity or CircleCI job
that should upload, or one on a CI jk does not know, sets `JK_CACHE_REMOTE_WRITE=1` (and leaves it out
of its pull-request jobs). A build that a CI variable outside the table leaves without uploads
says so to agents (`-O jsonl`, the details transcript, MCP), as an info fact a person sees only
under `-v`: `remote cache: this build does not upload: CI alone does not turn uploads on;
JK_CACHE_REMOTE_WRITE=1 or [cache] remote-write = true does`.

On GitHub Actions a `merge_group` run uploads (it builds what the merge queue will merge), and so
does a `workflow_run`, `issue_comment` or other job that checks out a pull request's head: jk cannot
tell what such a job checked out, so set `JK_CACHE_REMOTE_WRITE=0` there. A local runner of CI
workflows that sets a CI's own variable (`act` sets `GITHUB_ACTIONS`) uploads from your working
tree unless you set `JK_CACHE_REMOTE_WRITE=0`.

**Limits.** The pull-request rule guards against accidents, not malice: a pull request's own
script can unset the variables, or reach jkd's socket on the runner. The boundary is that
untrusted jobs never hold the write credential: give the service's write access only to trusted
jobs (a branch's or the default branch's), and a read-only credential, or none, to pull requests.
Do not share a jk home between pull-request jobs and trusted ones: a pull request's result in a
shared local cache would be uploaded by the next trusted job that reuses it.

Set the seed the same way on every machine of the team (a CI secret, a file on each developer
machine that only you can read: `chmod 600`). A seed that is too short, or a seed file that cannot be
read, is not used; one that other users can read is used. jkd's log warns of each. When the service
refuses your credential, the seed it issued before is no longer used; while it is out of reach, it is.

## What is shared

- Step results jk would replay on the machine that made them: compiled classes, packaged
  archives, a passing check, a test result whose tests all passed. A failed test result is never
  uploaded. A Go program is shared where its sources and
  Go lie in the same places, or with `[go] trimpath = true`, which keeps those paths out of it
  ([Paths in a program](workbench.md#go-which-go-builds-a-module)).
- With each result its record: the step's kind, the toolchain, the content digests of its inputs
  and outputs, and the blobs it names. A setting that names an absolute path, in your home
  directory or anywhere else, is left out of the record, and a record that would still name one is
  not uploaded. Files are named relative to the workspace.
- For a test result kept under what its suite read beyond the planned key (a variable of your
  environment, a data file, a directory's listing), the **read set**: the names the suite read,
  never their values. File and directory names are relative to the workspace. Up to eight read
  sets are kept per planned key, as records of the service like any other, and expire with them.
  A second machine with the same tree fetches the read sets, values each name on its own machine
  (its own variables, its own files), and replays the result only when every value matches.
- A test result answers from the service only on a machine with no last run of its own for those
  inputs (one there, red or green, decides). A red run seen only on another machine, or one this
  machine forgot when its cache aged it out, is not known here.

## What never leaves the machine

- The value of any environment variable, in a record or a key. A record says which variables a step
  read and holds no value or digest of one, nor of a setting made of one (`[test] env = [{ URL =
  "db://${CI_X}" }]`). What a step itself writes is its output, and is shared as it is: an archive a build puts a
  variable's value into holds it, and so does the report of a passing test that prints one, unless the
  value is a secret of the project: those are masked in reports ([Secrets](workbench.md#secrets)).
- A key over a variable's value is shared only under a key seed. The value enters such a key as
  an HMAC under the seed, which the team holds and a reader of the service without it does not, so
  nobody can recover a short value from the key by trying candidates. With no seed, a result keyed
  on a variable that was set stays on the machine, and the service is not asked for it (a variable
  that was unset holds no value, and shares). Without a seed these stay home, and other steps share:
  - every Go test result (a Go test's key holds every variable of the shell), and a Go step's when a
    variable that go reads is set (`GOFLAGS`, `CGO_ENABLED`, `CPATH`);
  - every result of a Node build, type-check or test script (its key holds every variable of the shell but
    [those of the session](workbench.md)): two machines share one only when their variables
    are alike, `HOME`, `PATH` and a CI run's number among them;
  - a Java test result when `JAVA_TOOL_OPTIONS`, `_JAVA_OPTIONS` or `JDK_JAVA_OPTIONS` is set, when
    the module's `[test] env` takes a variable (one harmless `${CI_BUILD}` is enough), or when the
    suite read a variable that is set (`HOME`, say); and a guard's when `CI` is set;
  - any other step whose settings take a variable (a plugin's, a package's), and an npm, Maven or
    Gradle step when a variable it reads is set (`NODE_ENV`, `MAVEN_OPTS`, `GRADLE_OPTS`) or you have
    a settings file it reads that may hold a login (`~/.npmrc`, `~/.m2/settings.xml`,
    `~/.gradle/gradle.properties`).

  With a seed all of these are shared, but those of the next point.
- Results keyed on a variable that is a credential, seed or not and however short its value. It is one
  when its name reads so: it contains `TOKEN`, `SECRET`, `KEY`, `PASSWORD`, `PASSWD`, `PASSPHRASE` or
  `CREDENTIAL`, or has `AUTH`, `OAUTH`, `PWD`, `PASS`, `SSHPASS`, `PAT` or `DSN` as a word of its own (a final `KEY` after `CACHE`,
  `FOREIGN`, `INDEX`, `PARTITION`, `PUBLIC`, `SHARD` or `SORT` does not count, but `REMOTE_CACHE_KEY`
  does); when a `.env` of the workspace declares it; or when a setting with such a name takes it, in
  any module (`API_TOKEN = "${CI_VALUE}"` makes `CI_VALUE` one everywhere). The jk.toml and `.env` files of a project
  built from source beside the workspace count too. So no Go test result, and none of a Node script, is
  shared from a shell that has such a variable set, a `GITHUB_TOKEN` for one: run the tests that should
  be shared without it.
- Results keyed on a file outside the workspace (it names your machine, and keys alike nowhere
  else).
- The login a proxy's URL holds (`HTTPS_PROXY=http://user:password@proxy:3128`), and a result keyed
  on a value that holds it.
- The credential and the key seed: jkd reads them and no pack host, worker, test or app gets them.
- Tool messages (a compiler warning names files by absolute path).

## What jk checks

Every key is computed on the machine that looks it up: a result's key from the read set and that
machine's own values, so a service cannot make a machine trust a result its own inputs do not key.
Every record from the service is parsed as untrusted, and every blob is checked against its digest
before it is kept. A read set naming a path outside the workspace, or a credential's variable, is
refused, as is a read set filed under another key. What a service holds under a key is its word:
whoever can write to it can make every machine that reads it restore their outputs, so give write
access to CI alone.

## What it costs

With no remote cache configured, nothing. With one, a step that misses on this machine asks the
service once for its result and its read sets together, and a test whose read sets match asks once
more for the candidate results, at most eight, in one request. The service's issued seed is asked
for once an hour. `e2e/BENCH.md` has the numbers.

A result the service lacked is asked for again after five minutes: another machine may have stored it.
A lookup with no answer in five seconds is a miss, and a transfer ends only when nothing of it has
moved for ten. After a failure, or five lookups in a row that took more than five seconds together, the service is
left alone for a minute.

Uploads run behind the builds. After three have failed in a row jk uploads nothing for a minute, then
tries again. What was built meanwhile is not uploaded later. The next command that would upload says
so, once until uploads work again.
