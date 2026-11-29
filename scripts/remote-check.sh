#!/usr/bin/env bash
# remote-check.sh: build, vet and test this tree on another machine (macOS, Windows or Linux)
# over ssh, before a release or after platform work.
#
#   scripts/remote-check.sh [options] <ssh-host>
#
#   -J <jump>        reach the host through a jump host (ssh -J)
#   --stages <list>  comma list, in order, from: build, vet, checks, short, e2e, assemble, java,
#                    selfhost, bench (default build,vet,short,e2e,java)
#   --run <regex>    -run filter for the e2e stage (default: all)
#   --keep           leave the remote scratch directory in place
#   --out <dir>      where the logs come back (default /var/tmp/jkd-remote-check/<host>)
#   --name <name>    the remote scratch directory's name (default jkd-ports-scratch); two checks
#                    on one host at once need two names
#
# What it does on the remote host, and nothing else:
#   * one scratch directory, jkd-ports-scratch (--name), under a temp location that is not RAM-backed
#     (/var/tmp on Unix, %LOCALAPPDATA%\Temp on Windows), removed at the end unless --keep;
#   * the tree as it is on disk here (tracked and untracked files, no .git) goes there, with the
#     Java pack's lib/, plugins/ and describe.json when they are assembled (its bin/ is built
#     there);
#   * a Go toolchain is downloaded here (checksum checked) and copied there when the host has
#     none as new as go.mod asks for; nothing is installed system-wide;
#   * every process runs with HOME/USERPROFILE/APPDATA/LOCALAPPDATA, TMP, GOPATH, GOCACHE,
#     JK_HOME and JK_M2_LOCAL inside the scratch, and JK_FORGE_CLI=0: the owner's ~/.jk, ~/.m2 and Go caches are
#     never read or written. The Java tests seed from a copy of the fixture packages sent from
#     here (packs/java/javatest.FixturePackages).
#   * only processes it started are stopped (the go test binaries reap their daemons).
#
# Stages: build = go build ./... ; vet = go vet ./... ; checks = scripts/ci/checks.sh (Git for
# Windows' bash there) ; short = go test -short ./... ; e2e = go test ./e2e without the Java pack ;
# assemble = the Java pack built on the host from packs/java/jvm (assemble.sh, the pinned Java jk in
# a build home inside the scratch; it replaces the pack sent) ; java = go test ./packs/java/... and
# the Java e2e tests with the pack and the host's JDK 25+ ; selfhost = TestSelfHostJavaTree, online
# into the private stores ; bench = the platform bench (e2e TestPortsBench).
set -euo pipefail

jump="" stages="build,vet,short,e2e,java" run="" keep=0 out="" name=jkd-ports-scratch
while [ $# -gt 0 ]; do
	case "$1" in
	-J) jump="$2"; shift 2 ;;
	--stages) stages="$2"; shift 2 ;;
	--run) run="$2"; shift 2 ;;
	--keep) keep=1; shift ;;
	--out) out="$2"; shift 2 ;;
	--name) name="$2"; shift 2 ;;
	-h|--help) sed -n '2,38p' "$0"; exit 0 ;;
	-*) echo "unknown option $1" >&2; exit 2 ;;
	*) host="$1"; shift ;;
	esac
done
[ -n "${host:-}" ] || { echo "usage: $0 [-J jump] [--stages list] [--keep] <ssh-host>" >&2; exit 2; }

root=$(cd "$(dirname "$0")/.." && pwd)
here=$(cd "$(dirname "$0")" && pwd)
work=/var/tmp/jkd-remote-check
out=${out:-$work/${host//[^A-Za-z0-9._-]/_}}
mkdir -p "$work/cache" "$out"
sshopts=(-o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=30 -o ServerAliveCountMax=10)
[ -n "$jump" ] && sshopts+=(-J "$jump")
rsh() { ssh "${sshopts[@]}" "$host" "$@"; }
rcp() { scp -q "${sshopts[@]}" "$@"; }

# Which OS: PowerShell expands $env:OS, a Unix shell prints it literally.
probe=$(rsh 'echo $env:OS' | tr -d '\r')
if [ "$probe" = "Windows_NT" ]; then
	os=windows
	arch=$(rsh 'echo $env:PROCESSOR_ARCHITECTURE' | tr -d '\r')
	case "$arch" in AMD64) arch=amd64 ;; ARM64) arch=arm64 ;; esac
	rtemp=$(rsh 'echo $env:LOCALAPPDATA' | tr -d '\r')'\Temp'
	scratch="$rtemp\\$name"
	scratch_scp="/${scratch//\\//}"
else
	os=$(rsh 'uname -s' | tr 'A-Z' 'a-z')
	arch=$(rsh 'uname -m')
	case "$arch" in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; esac
	scratch=/var/tmp/$name
	scratch_scp=$scratch
fi
echo "host $host: $os/$arch, scratch $scratch"

# The Go toolchain go.mod asks for, unless the host's is at least that new.
want=$(awk '/^go /{print $2; exit}' "$root/go.mod")
if [ "$os" = windows ]; then
	have=$(rsh 'try { (go version) -replace ".*go([0-9.]+).*","$1" } catch { "" }' 2>/dev/null | tr -d '\r' || true)
else
	have=$(rsh 'bash -lc "go version 2>/dev/null"' | sed -n 's/.*go\([0-9.]*\) .*/\1/p' || true)
fi
newer() { [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | tail -1)" = "$1" ]; }
gozip=""
if [ -z "$have" ] || ! newer "$have" "$want"; then
	ext=tar.gz; [ "$os" = windows ] && ext=zip
	gozip="go$want.$os-$arch.$ext"
	if [ ! -f "$work/cache/$gozip" ]; then
		sum=$(curl -sfL 'https://go.dev/dl/?mode=json&include=all' | python3 -I -c "
import json,sys
for r in json.load(sys.stdin):
  for f in r['files']:
    if f['filename']=='$gozip': print(f['sha256'])")
		[ -n "$sum" ] || { echo "no checksum for $gozip" >&2; exit 1; }
		curl -sfL "https://dl.google.com/go/$gozip" -o "$work/cache/$gozip.part"
		echo "$sum  $work/cache/$gozip.part" | sha256sum -c --quiet
		mv "$work/cache/$gozip.part" "$work/cache/$gozip"
	fi
	echo "go: host has '${have:-none}', sending $gozip"
else
	echo "go: host has $have (go.mod asks $want)"
fi

# The payload: the tree on disk, the Java pack's ignored files, the fixture packages' seed.
pay=$(mktemp -d "$work/pay.XXXXXX")
trap 'rm -rf "$pay"' EXIT
(cd "$root" && git ls-files -co --exclude-standard -z | grep -zv '^packs/java/lib/' |
	tar --null -T - -cf "$pay/src.tar")
if [ -f "$root/packs/java/lib/jk-pack-host.jar" ] && [ -f "$root/packs/java/describe.json" ]; then
	# lib/, plugins/ and describe.json are jars and JSON, the same on every OS; bin/ is native
	# and is built on the host.
	(cd "$root" && tar -cf "$pay/javapack.tar" packs/java/lib packs/java/describe.json \
		$( [ -d packs/java/plugins ] && echo packs/java/plugins))
fi
mkdir -p "$pay/seed/m2" "$pay/seed/home/store"
realm2=${JK_SEED_M2:-$HOME/.m2/repository}
realstore=${JK_SEED_STORE:-$HOME/.jk/store}
sed -n '/^var FixturePackages/,/^}/p' "$root/packs/java/javatest/javatest.go" | tr -d '\t",' |
	grep / | while read -r p; do
	if [ -d "$realm2/$p" ]; then
		mkdir -p "$pay/seed/m2/$p"
		find "$realm2/$p" -maxdepth 1 -type f ! -name '*.lock' ! -name _remote.repositories \
			-exec cp {} "$pay/seed/m2/$p/" \;
	fi
	if [ -d "$realstore/repos/central/$p" ]; then
		mkdir -p "$pay/seed/home/store/repos/central/$p"
		cp -r "$realstore/repos/central/$p/." "$pay/seed/home/store/repos/central/$p/"
	fi
done
[ -f "$realstore/libs.global.toml" ] && cp "$realstore/libs.global.toml" "$pay/seed/home/store/"
tar -C "$pay" -cf "$pay/seed.tar" seed
rm -rf "$pay/seed"
[ -n "$gozip" ] && cp "$work/cache/$gozip" "$pay/"

# Send, run, fetch logs, clean up.
status=0
if [ "$os" = windows ]; then
	rsh "if (Test-Path '$scratch') { Remove-Item -Recurse -Force '$scratch' }; New-Item -ItemType Directory -Force '$scratch' | Out-Null"
	rcp "$pay"/*.tar "$here/remote-check/run.ps1" ${gozip:+"$pay/$gozip"} "$host:$scratch_scp/"
	rsh "powershell -NoProfile -ExecutionPolicy Bypass -File '$scratch\\run.ps1' -Scratch '$scratch' -Stages '$stages'${gozip:+ -GoArchive '$gozip'}${run:+ -Run '$run'}" || status=$?
	rcp -r "$host:$scratch_scp/logs" "$out/" || true
	[ $keep = 1 ] || rsh "Get-Process | Where-Object { \$_.Path -like '$scratch\\*' } | Stop-Process -Force -ErrorAction SilentlyContinue; Start-Sleep 2; Remove-Item -Recurse -Force '$scratch'" || true
else
	rsh "rm -rf $scratch && mkdir -p $scratch"
	for f in "$pay"/*.tar ${gozip:+"$pay/$gozip"} "$here/remote-check/run.sh"; do
		rsh "cat > $scratch/$(basename "$f")" < "$f"
	done
	# Detached, so a dropped connection (a jump host that times out) does not end the run; polled
	# over fresh connections until run.sh leaves its exit code in run.rc.
	rsh "cd $scratch && nohup bash -l $scratch/run.sh '$scratch' '$stages' '$gozip' '$run' >$scratch/run.out 2>&1 </dev/null & echo started"
	deadline=$((SECONDS + 4 * 3600)) misses=0
	while :; do
		sleep 30
		if r=$(rsh "cat $scratch/run.rc 2>/dev/null || echo running"); then
			misses=0
			[ "$r" = running ] || { status=$r; break; }
		elif [ $((misses += 1)) -ge 20 ]; then
			echo "host $host unreachable for 10 minutes; the run there is left as it is" >&2; status=1; keep=1; break
		fi
		[ $SECONDS -lt $deadline ] || { echo "no result after 4 hours" >&2; status=1; break; }
	done
	rsh "cd $scratch && COPYFILE_DISABLE=1 tar --no-xattrs -cf - logs" | tar -C "$out" -xf - || true
	[ $keep = 1 ] || rsh "chmod -R u+w $scratch 2>/dev/null; rm -rf $scratch" || true
fi
echo "logs in $out/logs"
[ -f "$out/logs/summary.txt" ] && cat "$out/logs/summary.txt"
exit $status
