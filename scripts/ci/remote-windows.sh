#!/usr/bin/env bash
# The Windows lane: the unit tests of every package that has any for Windows (but those `left_out`
# names, each with its reason), and the end-to-end tests, run on a Windows machine reached over ssh,
# before a merge rather than in CI's daily run a day later. Everything is cross-built here (nothing
# is built or installed on that machine): one test binary per package, beside a copy of the working
# tree's tracked files (so testdata and the files a test reads by relative path are where it looks)
# and of the module cache go.mod needs (the tests that run the go command read it, offline), and
# jk.exe and e2e.test.exe, which run with JK_E2E_BIN naming the
# binaries (the harness then builds nothing). It all goes in one directory at the root of the system
# drive, which the remote user alone may read (never under their home: what a test starts looks for
# its project upwards, and a package.json in a home made the home that project, whose agent files a
# test then wrote); each lane runs in an ssh session of its own (see below), and the directory is
# removed at the end, also on
# failure or interrupt; what the run started and left is stopped by PID first (a process whose
# executable is inside that directory), never by name.
#
#   scripts/ci/remote-windows.sh [units] [e2e]          default: both
#   scripts/ci/remote-windows.sh list                   the units lane's packages, one per line
#
# The variables:
#   JK_REMOTE_WINDOWS          the ssh destination (user@host or a Host alias of the ssh config);
#                              unset, the script prints "remote-windows: not configured" and exits 0
#   JK_REMOTE_WINDOWS_SSH      more ssh options, one per word (e.g. -o HostName=<address>)
#   JK_REMOTE_WINDOWS_UNITS    the units lane's packages, as `list` prints them (default: all of them),
#                              to run a few again
#   JK_REMOTE_WINDOWS_UNITS_PARALLEL  how many test binaries the units lane runs at a time (default
#                              8)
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
#                              npm cache holds the TypeScript 7 tests' compiler, which is per OS: make
#                              the seed with --also win32-x64. Unset, those tests skip
#   JK_REMOTE_WINDOWS_PRIORITY belownormal or idle: every process of the run is held at that
#                              priority class by a job object each lane's session joins before it
#                              starts anything, for a machine someone else is using. Unset, the
#                              machine's normal priority
#   JK_REMOTE_WINDOWS_LOGS     where the run's logs go (default ${TMPDIR:-/var/tmp}/jk-remote-windows)
#
# The tests that run the go command or git use that machine's, when it has them, and skip or fail
# as they do anywhere without; the summary says which it had.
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

# The units lane's packages are every package with test files for Windows but these: only what
# cannot run there is here, with its reason, never a package whose tests fail there.
left_out=(
  e2e        # the end-to-end tests are the e2e lane
  packs/java # two of its tests read sources of the Java tree, which is not copied, and all but two
             # more start the pack's JVMs (skipped by -short, as here)
)
# The ones that take minutes there, started first: the lane then lasts about as long as the longest.
long=(internal/graphsvc internal/release internal/pack packs/node)
unit_packages() {
  local module all p
  module=$(go list -m) || return 1
  all=$(GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go list -f '{{if or .TestGoFiles .XTestGoFiles}}{{.ImportPath}}{{end}}' ./...) || return 1
  all=$(printf '%s\n' "$all" | sed "s|^$module/||")
  for p in "${left_out[@]}"; do
    if ! grep -qxF "$p" <<<"$all"; then # no pipe: grep ends at the match, and pipefail then takes printf's end for a miss
      echo "remote-windows: left_out names $p, which has no tests for Windows: take it out" >&2
      return 1
    fi
  done
  all=$(printf '%s\n' "$all" | grep -vxF "$(printf '%s\n' "${left_out[@]}")")
  for p in "${long[@]}"; do printf '%s\n' "$all" | grep -xF "$p"; done
  printf '%s\n' "$all" | grep -vxF "$(printf '%s\n' "${long[@]}")"
}
if [ "$*" = list ]; then
  unit_packages
  exit
fi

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

# The end-to-end tests: every one, but the Java tests skip there (no assembled pack is copied) and
# a test that runs a Go build skips or fails without a Go on that machine's PATH. The ssh login is
# elevated, and so is the daemon jk starts from it (the daemon has its client's elevation):
# TestElevationsOwnDaemons and TestElevatedRepositoryRefusal (e2e), TestHomeSharedAcrossElevations
# (internal/osfile) and the TestElevated* of internal/transport start the unelevated side beside
# it with the unelevated token. None is left out.
e2erun=${JK_REMOTE_WINDOWS_E2E_RUN:-.}
e2epar=${JK_REMOTE_WINDOWS_E2E_PARALLEL:-3}
unitpar=${JK_REMOTE_WINDOWS_UNITS_PARALLEL:-8}
units=()
if want units; then
  list=${JK_REMOTE_WINDOWS_UNITS:-$(unit_packages)}
  # shellcheck disable=SC2206 # one package per word
  units=($list)
  [ ${#units[@]} -gt 0 ] || { echo "remote-windows: no unit packages to run" >&2; exit 1; }
fi

logs=${JK_REMOTE_WINDOWS_LOGS:-${TMPDIR:-/var/tmp}/jk-remote-windows}
mkdir -p "$logs" || exit 2
work=$(mktemp -d "${TMPDIR:-/var/tmp}/jk-remote-windows.XXXXXX") || exit 2
remote=""
# shellcheck disable=SC2029 # the command is built here for the remote shell
rsh() { ssh "${sshopts[@]}" "$dest" "$@"; }

# What the run started and left, stopped by PID, then the directory removed (retried: Windows
# keeps a file open a moment after its process ends; by rd and a \\?\ path, since a Node test's
# files lie deeper than the 260 characters Remove-Item takes).
# shellcheck disable=SC2329 # the EXIT trap's
cleanup() {
  rm -rf "$work" # first: the far side may not answer
  if [ -n "$remote" ]; then
    rsh "\$d='$remote'
      Get-CimInstance Win32_Process | Where-Object { \$_.ExecutablePath -and \$_.ExecutablePath.StartsWith(\$d + '\\') } |
        ForEach-Object { Write-Output \"remote-windows: stopping \$(\$_.Name) pid \$(\$_.ProcessId)\"; Stop-Process -Id \$_.ProcessId -Force -ErrorAction SilentlyContinue }
      for (\$i = 0; \$i -lt 10 -and (Test-Path \$d); \$i++) { cmd.exe /c \"rd /s /q \\\\?\\\$d\" 2>&1 | Out-Null; if (Test-Path \$d) { Start-Sleep -Milliseconds 500 } }
      if (Test-Path \$d) { Write-Output \"remote-windows: could not remove \$d\"; exit 1 }" ||
      echo "remote-windows: cleanup of $remote on $dest failed" >&2
  fi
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
  # The pointer checks of a race build, which need no C compiler: the hosted runner's race tests
  # are otherwise the first to see a pointer the runtime refuses.
  # go test -c names a binary by its package's last element, so packages sharing one are built in
  # separate rounds, and each binary goes to its own package's directory.
  left=("${units[@]}")
  while [ ${#left[@]} -gt 0 ] && [ "$built" = 1 ]; do
    round=() again=() names=" "
    for p in "${left[@]}"; do
      n=${p##*/}
      case "$names" in
      *" $n "*) again+=("$p") ;;
      *) names="$names$n " round+=("$p") ;;
      esac
    done
    go test -c -gcflags=all=-d=checkptr -ldflags='-s -w' -o "$work/unit-bin/" "${round[@]/#/./}" || built=0
    for p in "${round[@]}"; do
      mv "$work/unit-bin/${p##*/}.test.exe" "$stage/tree/$p/" || built=0
    done
    left=(${again[@]+"${again[@]}"})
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
if want units; then
  # The modules go.mod names, from this machine's module cache where it holds them, without their zips
  # (the go command reads the unpacked directories); writable, so the far side can remove them.
  # go list -m all adds the go.mod files of the whole module graph, which a test lists.
  # By the Go go.mod names itself: one that switches to it would download it into the new cache, read-only.
  (
    PATH="$(go env GOROOT)/bin:$PATH"
    GOPROXY="file://$(go env GOMODCACHE)/cache/download,$(go env GOPROXY)"
    export PATH GOPROXY GOFLAGS=-modcacherw GOMODCACHE="$stage/gomod"
    go mod download && go list -m all >/dev/null
  ) || {
    echo "remote-windows: copying the module cache failed" >&2
    exit 1
  }
  find "$stage/gomod/cache/download" -name '*.zip' -delete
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
# The test binaries hold much of the same code, which zstd's long window sees and gzip's does not
# (330 MB of them by gzip, 197 by zstd): zstd where both sides have it. 27 is the widest window the
# far side's tar.exe unpacks.
if command -v zstd >/dev/null 2>&1 && rsh 'tar.exe --version' 2>/dev/null | grep -q libzstd; then
  pack=(zstd -q -T0 --long=27)
else
  pack=(gzip)
fi
tar -cf - -C "$stage" . | "${pack[@]}" >"$work/payload" || {
  echo "remote-windows: packing failed" >&2
  exit 1
}
echo "remote-windows: built and packed in $(($(date +%s) - start)) s ($(du -m "$work/payload" | cut -f1) MiB)"

# A directory of the run's own at the system drive's root, short (Windows' path limit), and with a
# home's access list: the remote user, the system and the administrators.
# shellcheck disable=SC2016 # PowerShell's own $variables
remote=$(rsh '$d = Join-Path "$env:SystemDrive\" ("jkrw-" + [guid]::NewGuid().ToString("N").Substring(0, 5)); New-Item -ItemType Directory $d -ErrorAction Stop | Out-Null; $me = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value; icacls.exe $d /inheritance:r /grant:r "*${me}:(OI)(CI)F" "*S-1-5-18:(OI)(CI)F" "*S-1-5-32-544:(OI)(CI)F" | Out-Null; if ($LASTEXITCODE -ne 0) { Remove-Item $d; exit 1 }; Write-Output $d' | tr -d '\r')
case "$remote" in
[A-Za-z]:\\*) ;;
*) echo "remote-windows: could not make a directory on $dest (got '$remote')" >&2; remote=""; exit 1 ;;
esac
send=$(date +%s)
scp -q "${sshopts[@]}" "$work/payload" "$dest:/${remote//\\//}/payload" || {
  echo "remote-windows: copying to $dest failed" >&2
  exit 1
}
echo "remote-windows: copied in $(($(date +%s) - send)) s to $dest"

log="$logs/remote-windows.log"
rs=$(date +%s)
rsh "tar.exe -xf '$remote\\payload' -C '$remote'; if (\$LASTEXITCODE -ne 0) { Write-Output 'unpacking failed'; exit 1 }; Remove-Item '$remote\\payload'" >"$log" 2>&1
rrc=$?
# A lane per ssh session. The processes of one session share its desktop heap, and the units lane
# (when it ran two dozen test binaries at once, each starting processes of its own) left the end-to-end lane
# after it, in the same session, failing to start a process now and then with 0xC0000142
# (STATUS_DLL_INIT_FAILED: jk.exe, asm.exe, vet.exe, a different test each time) in three runs of
# three; the end-to-end lane alone (three runs, one at twice the slots) and the lanes in sessions
# of their own (two runs) never did.
unpacked=$rrc
# Only when it is set: powershell -File drops an empty argument and then misses the parameter's value.
prio=""
[ -z "${JK_REMOTE_WINDOWS_PRIORITY:-}" ] || prio=" -Priority '$JK_REMOTE_WINDOWS_PRIORITY'"
for l in "${lanes[@]}"; do
  [ "$unpacked" = 0 ] || break # each lane then reports that it did not finish
  rsh "powershell -NoLogo -NoProfile -NonInteractive -ExecutionPolicy Bypass -File '$remote\\run.ps1' -Dir '$remote' -Lanes '$l' -E2ERun '$e2erun' -E2EParallel '$e2epar' -UnitsParallel '$unitpar'$prio" >>"$log" 2>&1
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
    function flush() { if (lane == want) printf "remote-windows: %-6s %-34s %s %s pass %d fail %d skip %d\n", lane, pkg, rc, wall, pass, fail, skip }
  ' "$log"
}
for l in units e2e; do
  want "$l" || continue
  summary "$l"
  grep -q "^=== DONE $l" "$log" || { echo "remote-windows: the $l lane did not finish (ssh rc=$rrc)"; rc=1; }
done
temps=$(sed -n 's/^=== TEMP //p' "$log" | sort -u)
[ -z "$temps" ] || echo "remote-windows: TEMP was $temps"
sed -n 's/^=== TOOLS /remote-windows: tools there: /p' "$log" | sort -u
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
