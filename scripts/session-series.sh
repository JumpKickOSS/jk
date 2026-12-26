#!/usr/bin/env bash
# session-series.sh: run the scoreboard's session series (e2e TestSessionSeries, docs/scoreboard.md
# "Session series") for this tree on a quiet Linux box over ssh, detached, and bring the results
# back. One command per tip:
#
#   scripts/session-series.sh start <ssh-host> [--run <regex>] [--arms jk|ref] [--name <dir>]
#   scripts/session-series.sh status <ssh-host> [--name <dir>]
#   scripts/session-series.sh fetch <ssh-host> [--name <dir>] [--out <dir>]
#   scripts/session-series.sh clean <ssh-host> [--name <dir>]
#
#   --run   the subtests (default: every project): -run 'TestSessionSeries/<regex>$'
#   --arms  one arm only (JK_E2E_SESSION_ARMS)
#   --redo  run again arms already recorded for this tip (JK_E2E_SESSION_REDO=1)
#   --name  the scratch directory on the box, /var/tmp/<name> (default session-series)
#   --out   where fetch puts the results (default /var/tmp/series-results/<tip>)
#   --work  the work directory's name under the scratch (default work-<tip>): give an earlier run's
#           (work-<its tip>) with --run <project> to re-run one project on a new tip beside the
#           others' results (each arm records the tip it ran on; the tables name it)
#
# start: the tree as it is on disk here (tracked and untracked files, no .git) goes to
# /var/tmp/<name>/tree on the box; Maven 3.9.11 (from Google's mirror of Maven Central, its
# SHA-512 checked) and a Temurin 21 (Adoptium, its SHA-256 checked) are downloaded into the
# scratch once; the box's ~/.jdks are linked (read only) beside it; the Java pack is assembled
# there from the tree (packs/java/assemble.sh in a build home inside the scratch); then the series
# starts detached (setsid nohup) under the box's /var/tmp/jkd-heavy.lock per arm, its log in
# /var/tmp/<name>/run-<tip>.log. The work directory is /var/tmp/<name>/work-<tip>: a second start
# on the same tip resumes (arms already recorded are not run again), a new tip starts afresh.
# Every process gets HOME-free private directories from the harness (TestSessionSeries); the go
# command's caches live in the scratch; ~/.jk/bin is taken out of PATH; nothing is written under
# the box owner's ~/.jk, ~/.m2 or ~/.gradle. clean stops what the series started (by its pid
# file) and removes the scratch.
set -euo pipefail
# shellcheck source=scripts/remote-check/name.sh
. "$(dirname "$0")/remote-check/name.sh"

cmd=${1:-}; shift || true
host="" run="" arms="" name=session-series out="" workname="" redo=""
while [ $# -gt 0 ]; do
	case "$1" in
	--run) run="$2"; shift 2 ;;
	--arms) arms="$2"; shift 2 ;;
	--name) name="$2"; shift 2 ;;
	--out) out="$2"; shift 2 ;;
	--work) workname="$2"; shift 2 ;;
	--redo) redo=1; shift ;;
	-h|--help) sed -n '2,35p' "$0"; exit 0 ;;
	-*) echo "unknown option $1" >&2; exit 2 ;;
	*) host="$1"; shift ;;
	esac
done
case "$cmd" in start|status|fetch|clean) ;; *) sed -n '2,35p' "$0"; exit 2 ;; esac
[ -n "$host" ] || { echo "usage: $0 $cmd <ssh-host>" >&2; exit 2; }
plain_name --name "$name"
[ -z "$workname" ] || plain_name --work "$workname"

root=$(cd "$(dirname "$0")/.." && pwd)
tip=$(git -C "$root" rev-parse HEAD)
if [ -n "$(git -C "$root" status --porcelain --untracked-files=no)" ]; then
	tip="$tip-dirty"
fi
scratch=/var/tmp/$name
workname=${workname:-work-$tip}
sshopts=(-o BatchMode=yes -o ConnectTimeout=15 -o ServerAliveInterval=30 -o ServerAliveCountMax=10)
# shellcheck disable=SC2029 # the command is built here for the remote shell
rsh() { ssh "${sshopts[@]}" "$host" "$@"; }

case "$cmd" in
status)
	rsh "set -u; ls -t $scratch/run-*.log 2>/dev/null | head -1 | xargs -r tail -n 25; cat /proc/loadavg"
	exit 0 ;;
clean)
	rsh "set -u; if [ -f $scratch/run.pid ]; then pid=\$(cat $scratch/run.pid); kill -TERM -- -\$pid 2>/dev/null || kill \$pid 2>/dev/null || true; sleep 5; fi; chmod -R u+w $scratch 2>/dev/null; rm -rf $scratch; echo removed $scratch"
	exit 0 ;;
fetch)
	out=${out:-/var/tmp/series-results/$tip}
	mkdir -p "$out"
	work=$(rsh "ls -td $scratch/${workname:-work-}* 2>/dev/null | head -1")
	[ -n "$work" ] || { echo "no work directory on $host" >&2; exit 1; }
	rsync -a -e "ssh ${sshopts[*]}" --exclude '*.events.jsonl' "$host:$work/session/" "$out/session/"
	rsync -a -e "ssh ${sshopts[*]}" "$host:$scratch/run-*.log" "$out/" || true
	echo "results in $out"
	(cd "$root" && JK_E2E_SESSION="$out" go test -tags bench ./e2e -count=1 -run 'TestSessionSeriesTable$' >/dev/null) || true
	echo "tables in $out/session/tables.md"
	exit 0 ;;
esac

# ---- start ----
echo "== sending the tree ($tip) to $host:$scratch/tree"
rsh "set -u; mkdir -p $scratch; rm -rf $scratch/tree; mkdir -p $scratch/tree"
(cd "$root" && git ls-files -z --cached --others --exclude-standard | tar --null -T - -cf - 2>/dev/null) | rsh "tar -xf - -C $scratch/tree"

echo "== tools and the Java pack on $host"
rsh "bash -s" <<EOF
set -euo pipefail
cd $scratch
export PATH=\$(echo "\$PATH" | tr ':' '\n' | grep -v '\.jk/bin' | paste -sd:)
mvnv=3.9.11
if [ ! -x apache-maven-\$mvnv/bin/mvn ]; then
	u=https://maven-central.storage-download.googleapis.com/maven2/org/apache/maven/apache-maven/\$mvnv/apache-maven-\$mvnv-bin.tar.gz
	curl -fsSLo maven.tgz "\$u"
	echo "\$(curl -fsSL "\$u.sha512" | cut -c1-128)  maven.tgz" | sha512sum -c -
	tar -xzf maven.tgz && rm maven.tgz
fi
mkdir -p jdks
if ! ls -d jdks/temurin-21* >/dev/null 2>&1; then
	meta=\$(curl -fsSL 'https://api.adoptium.net/v3/assets/latest/21/hotspot?os=linux&architecture=x64&image_type=jdk&vendor=eclipse')
	link=\$(echo "\$meta" | jq -r '.[0].binary.package.link')
	sum=\$(echo "\$meta" | jq -r '.[0].binary.package.checksum')
	rel=\$(echo "\$meta" | jq -r '.[0].release_name')
	curl -fsSLo jdk21.tgz "\$link"
	echo "\$sum  jdk21.tgz" | sha256sum -c -
	mkdir -p jdks/x && tar -xzf jdk21.tgz -C jdks/x && rm jdk21.tgz
	mv jdks/x/* "jdks/temurin-\${rel#jdk-}" && rmdir jdks/x
fi
for j in \$HOME/.jdks/temurin-*; do
	[ -f "\$j/release" ] && [ ! -L "\$j" ] && ln -sfn "\$j" "jdks/\$(basename "\$j")"
done
ls jdks
export JAVA_HOME=\$(ls -d \$HOME/.jdks/temurin-25* | grep -v -- '-25\$' | head -1)
export GOCACHE=$scratch/gocache GOPATH=$scratch/gopath GOMODCACHE=$scratch/gomod GOTOOLCHAIN=local JK_FORGE_CLI=0
mkdir -p buildhome
echo "assembling the Java pack (waiting for the heavy lock)"
flock /var/tmp/jkd-heavy.lock env JK_PACK_BUILD_HOME=$scratch/buildhome tree/packs/java/assemble.sh > assemble.log 2>&1 || { tail -30 assemble.log; exit 1; }
tail -3 assemble.log
EOF

echo "== starting the series on $host"
rsh "bash -s" <<EOF
set -euo pipefail
cd $scratch
cat > runner.sh <<'RUN'
#!/usr/bin/env bash
set -u
cd $scratch/tree/e2e
export PATH=\$(echo "\$PATH" | tr ':' '\n' | grep -v '\.jk/bin' | paste -sd:)
export JAVA_HOME=\$(ls -d \$HOME/.jdks/temurin-25* | grep -v -- '-25\$' | head -1)
export GOCACHE=$scratch/gocache GOPATH=$scratch/gopath GOMODCACHE=$scratch/gomod GOTOOLCHAIN=local JK_FORGE_CLI=0
export JK_E2E_SESSION=$scratch/$workname JK_E2E_NETWORK=1 JK_E2E_SESSION_TIP=$tip
export JK_E2E_MAVEN=$scratch/apache-maven-3.9.11 JK_E2E_JDKS=$scratch/jdks
export JK_E2E_SESSION_LOCK=/var/tmp/jkd-heavy.lock
${arms:+export JK_E2E_SESSION_ARMS=$arms}
${redo:+export JK_E2E_SESSION_REDO=1}
unset JK_HOME JK_STORE_DIR
export TMPDIR=$scratch/tmp
mkdir -p \$TMPDIR
mkdir -p \$JK_E2E_SESSION
go test -tags bench . -count=1 -timeout 0 -v -run 'TestSessionSeries/${run:-.*}\$'
echo "SESSION SERIES DONE exit \$?"
RUN
chmod +x runner.sh
setsid nohup ./runner.sh > run-$tip.log 2>&1 < /dev/null &
echo \$! > run.pid
echo "started: pid \$(cat run.pid), log $scratch/run-$tip.log"
EOF
echo "wait: $0 status $host ; results: $0 fetch $host"
