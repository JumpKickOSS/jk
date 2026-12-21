# The remote cache

A remote cache lets machines of one team take each other's step results: a CI run uploads, and a
developer's build or test replays what CI already did instead of doing it again. It is off until
you name a service. Nothing about it is read from a project's `jk.toml`: only your own settings
turn it on.

## Turning it on

| Setting | Meaning |
|---|---|
| `JK_CACHE_REMOTE`, else `[cache] remote` in `<home>/config.toml` | The service's URL (https, or http to this machine). `off` or empty: no remote cache |
| `JK_CACHE_REMOTE_WRITE`, else `[cache] remote-write` | Whether a build uploads. Default: only on a real CI, and never for a pull or merge request (below) |
| `jk repo login <host>`, else `JK_CACHE_REMOTE_TOKEN` | The credential sent to the service (to its own origin only) |
| `JK_CACHE_KEY_SEED`, else the file `[cache] key-seed-file` names | The team's key seed (below), at least 16 characters; `off` for none. Unset: the seed the service hands its signed-in clients, if it issues one |

Whether a build uploads is its own: jk reads `JK_CACHE_REMOTE_WRITE`, the CI variables and the
pull-request variables from the environment of the `jk` command that started it (else from
jkd's), so a jkd already running takes each command as it comes. Unset, a build uploads only where
a CI's runner set one of its own variables: `GITHUB_ACTIONS`, `GITLAB_CI`, `BUILDKITE`,
`CIRCLECI`, `TRAVIS`, `BITBUCKET_BUILD_NUMBER`, `DRONE`, `APPVEYOR`, `TF_BUILD`,
`TEAMCITY_VERSION` or `CODEBUILD_BUILD_ID`. `CI` or `CONTINUOUS_INTEGRATION` alone is not enough:
a coding agent sets `CI=true` for its verification build on a laptop, which must not fill the
team's cache from a working tree. Such a build says so to agents (`-O jsonl`, the details
transcript, MCP), as an info fact a person sees only under `-v`: `remote cache: this machine does
not upload: CI=true alone is no evidence of a CI's runner; JK_CACHE_REMOTE_WRITE=1 or [cache]
remote-write = true turns uploads on`. Nor is `JENKINS_URL`, which a developer exports for the
Jenkins CLI: a Jenkins job, or a CI jk does not know, that should upload sets
`JK_CACHE_REMOTE_WRITE=1`. A pull or merge request (`GITHUB_EVENT_NAME=pull_request…`,
`CI_PIPELINE_SOURCE=merge_request_event`, `CI_MERGE_REQUEST_SOURCE_BRANCH_NAME`,
`CIRCLE_PULL_REQUEST`, `BUILDKITE_PULL_REQUEST`) never uploads, whatever the settings say.

Set the seed the same way on every machine of the team (a CI secret, a file on each developer
machine). A seed that is too short, or a seed file that cannot be read, is not used, and jk says
so.

## What is shared

- Step results jk would replay on the machine that made them: compiled classes, packaged
  archives, a passing check, a test result whose tests all passed. A failed test result is never
  uploaded.
- With each result its record: the step's kind, the toolchain, the content digests of its inputs
  and outputs, and the blobs it names. Absolute paths of your machine, and anything naming your
  home directory, are left out of the record.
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

- The value of any environment variable. A record says which variables a step read and holds no
  value or digest of one.
- A key over a variable's value is shared only under a key seed. The value enters such a key as
  an HMAC under the seed, which the team holds and a reader of the service without it does not, so
  nobody can recover a short value from the key by trying candidates. With no seed, a result keyed
  on a variable that was set stays on the machine (a variable that was unset holds no value, and
  shares).
- Results keyed on a variable whose name reads as a credential (it contains `TOKEN`, `SECRET`,
  `KEY`, `PASSWORD`, `PASSWD`, `PASSPHRASE` or `CREDENTIAL`) or that the workspace's `.env`
  declares, seed or not.
- Results keyed on a file outside the workspace (it names your machine, and keys alike nowhere
  else).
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
