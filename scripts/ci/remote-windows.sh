#!/usr/bin/env bash
# The Windows lane: the packages with Windows code or path handling, and the end-to-end tests that
# need no Go on the far side, run on a Windows machine reached over ssh, before a merge rather than
# in CI's daily run a day later. Everything is cross-built here (that machine needs no Go and
# nothing is installed on it): one test binary per package, beside a copy of the working tree's
# tracked files (so testdata and the files a test reads by relative path are where it looks), and
# jk.exe and e2e.test.exe, which run with JK_E2E_BIN naming the
# binaries (the harness then builds nothing). It all goes in one directory under the remote user's
# temp directory, each lane runs in an ssh session of its own (see below), and the directory is
# removed at the end, also on
# failure or interrupt; what the run started and left is stopped by PID first (a process whose
# executable is inside that directory), never by name.
#
#   scripts/ci/remote-windows.sh [units] [e2e]          default: both
#
# The variables:
#   JK_REMOTE_WINDOWS          the ssh destination (user@host or a Host alias of the ssh config);
#                              unset, the script prints "remote-windows: not configured" and exits 0
#   JK_REMOTE_WINDOWS_SSH      more ssh options, one per word (e.g. -o HostName=<address>)
#   JK_REMOTE_WINDOWS_E2E_RUN  the end-to-end tests' -run pattern (default: every test)
#   JK_REMOTE_WINDOWS_E2E_PARALLEL  their JK_E2E_PARALLEL (default 3). An ssh session's processes
#                              share one small desktop heap (the non-interactive one, 768 KiB by
#                              default) and past it a process fails to start with 0xC0000142,
#                              STATUS_DLL_INIT_FAILED; measured on a 20-thread machine it holds about
#                              135 consoles, and the whole machine had at most 16 during the
#                              end-to-end set at 6 slots: the slot count is not near that bound
#   JK_REMOTE_WINDOWS_NODE_SEED  a Node seed (packs/node/test-seed.sh), JK_E2E_NODE_SEED there. One
#                              made on Windows (test-seed.sh in Git Bash there; bun/bin/bun.exe tells
#                              it) goes whole, as CI's Windows jobs restore theirs: pnpm, Yarn 1 and
#                              4 and Bun with it, so every Node test CI's Windows jobs run runs here.
#                              Of any other only the npm cache and fixtures go (its tools are its
#                              own machine's binaries), and the tests that need the tools skip. Its
#                              npm cache is the TypeScript 7 tests' compiler, which is per OS: a seed
#                              made elsewhere installs none for Windows. Unset, those tests skip
#   JK_REMOTE_WINDOWS_PRIORITY belownormal or idle: every process of the run is held at that
#                              priority class by a job object each lane's session joins before it
#                              starts anything, for a machine someone else is using. Unset, the
#                              machine's normal priority
#   JK_REMOTE_WINDOWS_LOGS     where the run's logs go (default ${TMPDIR:-/var/tmp}/jk-remote-windows)
#
# The remote shell is Windows PowerShell (OpenSSH's default on Windows). Every test process gets a
# JK_HOME, HOME, USERPROFILE, APPDATA, LOCALAPPDATA, TEMP and TMP inside the run's directory,
# JK_FORGE_CLI=0 and JK_SELF_UPDATE=never, and a PATH without any directory of an installed jk.
# TEMP and TMP are spelled by an 8.3 short name, as a hosted runner's are (C:\Users\RUNNER~1\...),
# so a test that holds a path jk prints (by its real path) against the one it was given fails here
# first. fsutil sets that name on the run's own directory alone (the elevated login may; it works
# with the volume's 8.3 names off and changes nothing else); the summary says which TEMP the lanes
# had.
# The script fails when a package or the end-to-end run failed, and prints which tests skipped.
set -uo pipefail
cd "$(dirname "$0")/../.." || exit 2

if [ -z "${JK_REMOTE_WINDOWS:-}" ]; then
  echo "remote-windows: not configured (JK_REMOTE_WINDOWS names no ssh destination)"
  exit 0
fi
dest=$JK_REMOTE_WINDOWS
# shellcheck disable=SC2206 # one option per word is wanted
sshopts=(-o BatchMode=yes -o ConnectTimeout=15 ${JK_REMOTE_WINDOWS_SSH:-})

lanes=("$@")
[ ${#lanes[@]} -gt 0 ] || lanes=(units e2e)
for l in "${lanes[@]}"; do
  case "$l" in
  units | e2e) ;;
  *) echo "remote-windows: unknown lane $l (lanes: units e2e)" >&2; exit 2 ;;
  esac
done
want() { case " ${lanes[*]} " in *" $1 "*) return 0 ;; esac; return 1; }

# The packages with a _windows.go file, or whose tests are about paths, files and processes; and
# the packs' (each finds tools and joins paths for the job's platform, and their tests broke on
# Windows and macOS unseen when only Linux ran them), but packs/java's own, whose tests read the
# Java tree (not copied) or start JVMs. internal/graphsvc is here for its clock: a test that
# ordered two events by their times passed everywhere but on a Windows runner.
units=(cmd/jk cmd/jk/internal/nerdfont internal/action internal/cas internal/creds internal/daemon
  internal/devloop internal/front internal/fstamp internal/fswatch internal/gitsrc
  internal/gopack/testwatch internal/graph internal/graph/extract/syntactic internal/graphsvc
  internal/httpapi
  internal/journal internal/mcp internal/osfile internal/pack internal/proc internal/release
  internal/service internal/term internal/toolchain internal/transport internal/treekey
  internal/trust internal/workspace
  packs/gradle packs/java/javatest packs/jvmtool packs/maven packs/node packs/sql
  packs/sql/catalog packs/sql/pgwasm packsdk packsdk/junit)
# The end-to-end tests: every one, but the Java tests skip there (no assembled pack is copied) and
# a test that runs a Go build skips or fails without a Go on that machine's PATH. The ssh login is
# elevated, and so is the daemon jk starts from it (the daemon has its client's elevation):
# TestElevationsOwnDaemons and TestElevatedRepositoryRefusal (e2e), TestHomeSharedAcrossElevations
# (internal/osfile) and the TestElevated* of internal/transport start the unelevated side beside
# it with the unelevated token. None is left out.
e2erun=${JK_REMOTE_WINDOWS_E2E_RUN:-.}
e2epar=${JK_REMOTE_WINDOWS_E2E_PARALLEL:-3}

logs=${JK_REMOTE_WINDOWS_LOGS:-${TMPDIR:-/var/tmp}/jk-remote-windows}
mkdir -p "$logs" || exit 2
work=$(mktemp -d "${TMPDIR:-/var/tmp}/jk-remote-windows.XXXXXX") || exit 2
remote=""
# shellcheck disable=SC2029 # the command is built here for the remote shell
rsh() { ssh "${sshopts[@]}" "$dest" "$@"; }

# What the run started and left, stopped by PID, then the directory removed (retried: Windows
# keeps a file open a moment after its process ends).
# shellcheck disable=SC2329 # the EXIT trap's
cleanup() {
  if [ -n "$remote" ]; then
    rsh "\$d='$remote'
      Get-CimInstance Win32_Process | Where-Object { \$_.ExecutablePath -and \$_.ExecutablePath.StartsWith(\$d + '\\') } |
        ForEach-Object { Write-Output \"remote-windows: stopping \$(\$_.Name) pid \$(\$_.ProcessId)\"; Stop-Process -Id \$_.ProcessId -Force -ErrorAction SilentlyContinue }
      for (\$i = 0; \$i -lt 10 -and (Test-Path \$d); \$i++) { Remove-Item -Recurse -Force \$d -ErrorAction SilentlyContinue; if (Test-Path \$d) { Start-Sleep -Milliseconds 500 } }
      if (Test-Path \$d) { Write-Output \"remote-windows: could not remove \$d\"; exit 1 }" ||
      echo "remote-windows: cleanup of $remote on $dest failed" >&2
  fi
  rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

start=$(date +%s)
stage="$work/s"
mkdir -p "$stage/tree" "$stage/bin"
# The working tree's tracked files, but the Java tree (nothing there builds it) other than its
# templates (the template tests compare their list with the tree's).
{ git ls-files -z -- . ':!packs/java/jvm'; git ls-files -z -- packs/java/jvm/server/engine/templates; } | tar --null --ignore-failed-read -T - -cf - 2>/dev/null | tar -xf - -C "$stage/tree" || {
  echo "remote-windows: copying the tree failed" >&2
  exit 1
}

export GOOS=windows GOARCH=amd64 CGO_ENABLED=0
built=1
if want units; then
  pkgs=()
  for p in "${units[@]}"; do pkgs+=("./$p"); done
  # The pointer checks of a race build, which need no C compiler: the hosted runner's race tests
  # are otherwise the first to see a pointer the runtime refuses.
  go test -c -gcflags=all=-d=checkptr -ldflags='-s -w' -o "$work/unit-bin/" "${pkgs[@]}" || built=0
  for p in "${units[@]}"; do
    exe="$work/unit-bin/$(basename "$p").test.exe"
    [ -f "$exe" ] && mv "$exe" "$stage/tree/$p/"
  done
fi
if want e2e; then
  go build -ldflags='-s -w' -o "$stage/bin/" ./cmd/jk || built=0
  go test -c -ldflags='-s -w' -o "$stage/tree/e2e/e2e.test.exe" ./e2e || built=0
fi
unset GOOS GOARCH CGO_ENABLED
if [ "$built" != 1 ]; then
  echo "remote-windows: cross-building for windows/amd64 failed" >&2
  exit 1
fi
if [ -n "${JK_REMOTE_WINDOWS_NODE_SEED:-}" ]; then
  nseed=$JK_REMOTE_WINDOWS_NODE_SEED
  parts=("$nseed/npm-cache" "$nseed/fixtures")
  if [ -f "$nseed/bun/bin/bun.exe" ]; then
    parts=("$nseed"/*) # made on Windows: its tools run there
  else
    echo "remote-windows: the Node seed was not made on Windows (no bun/bin/bun.exe): its npm cache and fixtures alone go"
  fi
  mkdir -p "$stage/node-seed"
  cp -R "${parts[@]}" "$stage/node-seed/" || {
    echo "remote-windows: copying the Node seed failed" >&2
    exit 1
  }
fi
printf '%s\n' "${units[@]}" >"$stage/units.txt"
cp scripts/ci/remote-windows.ps1 "$stage/run.ps1"
tar -czf "$work/payload.tgz" -C "$stage" .
echo "remote-windows: built and packed in $(($(date +%s) - start)) s ($(du -m "$work/payload.tgz" | cut -f1) MiB)"

# A directory of the run's own under the remote user's temp directory, short (Windows' path limit).
# shellcheck disable=SC2016 # PowerShell's own $variables
remote=$(rsh '$d = Join-Path $env:TEMP ("jkrw-" + [guid]::NewGuid().ToString("N").Substring(0, 5)); New-Item -ItemType Directory $d | Out-Null; Write-Output $d' | tr -d '\r')
case "$remote" in
[A-Za-z]:\\*) ;;
*) echo "remote-windows: could not make a directory on $dest (got '$remote')" >&2; remote=""; exit 1 ;;
esac
send=$(date +%s)
scp -q "${sshopts[@]}" "$work/payload.tgz" "$dest:/${remote//\\//}/payload.tgz" || {
  echo "remote-windows: copying to $dest failed" >&2
  exit 1
}
echo "remote-windows: copied in $(($(date +%s) - send)) s to $dest"

log="$logs/remote-windows.log"
rs=$(date +%s)
rsh "tar.exe -xzf '$remote\\payload.tgz' -C '$remote'; if (\$LASTEXITCODE -ne 0) { Write-Output 'unpacking failed'; exit 1 }; Remove-Item '$remote\\payload.tgz'" >"$log" 2>&1
rrc=$?
# A lane per ssh session. The processes of one session share its desktop heap, and the units lane
# (two dozen test binaries at once, each starting processes of its own) left the end-to-end lane
# after it, in the same session, failing to start a process now and then with 0xC0000142
# (STATUS_DLL_INIT_FAILED: jk.exe, asm.exe, vet.exe, a different test each time) in three runs of
# three; the end-to-end lane alone (three runs, one at twice the slots) and the lanes in sessions
# of their own (two runs) never did.
unpacked=$rrc
for l in "${lanes[@]}"; do
  [ "$unpacked" = 0 ] || break # each lane then reports that it did not finish
  rsh "powershell -NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -File '$remote\\run.ps1' -Dir '$remote' -Lanes '$l' -E2ERun '$e2erun' -E2EParallel '$e2epar' -Priority '${JK_REMOTE_WINDOWS_PRIORITY:-}'" >>"$log" 2>&1
  rrc=$?
done
tr -d '\r' <"$log" >"$log.tmp" && mv "$log.tmp" "$log"
echo "remote-windows: ran in $(($(date +%s) - rs)) s (log $log)"

# The run's verdict, from its log: a line per package and the end-to-end run, the failing tests,
# the skipped end-to-end tests.
rc=0
summary() {
  awk -v want="$1" '
    /^=== LANE / { lane = $3 }
    /^=== PKG / { if (pkg != "") flush(); pkg = $3; rc = $4; wall = $5; pass = fail = skip = 0; next }
    /^=== END$/ { if (pkg != "") flush(); pkg = "" }
    pkg != "" && /^[[:space:]]*--- PASS/ { pass++ }
    pkg != "" && /^[[:space:]]*--- FAIL/ { fail++ }
    pkg != "" && /^[[:space:]]*--- SKIP/ { skip++ }
    function flush() { if (lane == want) printf "remote-windows: %-6s %-28s %s %s pass %d fail %d skip %d\n", lane, pkg, rc, wall, pass, fail, skip }
  ' "$log"
}
for l in units e2e; do
  want "$l" || continue
  summary "$l"
  grep -q "^=== DONE $l" "$log" || { echo "remote-windows: the $l lane did not finish (ssh rc=$rrc)"; rc=1; }
done
temps=$(sed -n 's/^=== TEMP //p' "$log" | sort -u)
[ -z "$temps" ] || echo "remote-windows: TEMP was $temps"
if grep -qE '^=== PKG .* rc=[^0]' "$log"; then rc=1; fi
fails=$(grep -E '^[[:space:]]*--- FAIL: ' "$log" | sed 's/^[[:space:]]*//' | awk '!seen[$0]++')
if [ -n "$fails" ]; then
  echo "remote-windows: failing tests:"
  printf '%s\n' "$fails" | sed 's/^/  /'
fi
if want e2e; then
  skips=$(awk '/^=== PKG e2e /{on=1; next} /^=== END$/{on=0} on && /^--- SKIP: /{print $3}' "$log" | sort -u)
  echo "remote-windows: e2e skipped $(printf '%s' "$skips" | grep -c .) tests: $(printf '%s' "$skips" | tr '\n' ' ')"
fi
echo "remote-windows: rc=$rc, $(($(date +%s) - start)) s wall"
exit "$rc"
