#!/usr/bin/env bash
# The Unix side of scripts/remote-check.sh: run.sh <scratch> <stages> <go-archive|""> <run-regex|"">
# Everything it writes is under <scratch>.
set -uo pipefail
S=$1 stages=$2 goarc=$3 run=${4:-}
cd "$S" || exit 1
# run.rc: the exit code, which remote-check.sh polls for (it runs this detached).
trap 'echo $? >"$S/run.rc"' EXIT
mkdir -p logs src home tmp gopath gocache jk/home
tar -C src -xf src.tar
tar -xf seed.tar
if [ -n "$goarc" ]; then
	tar -C "$S" -xzf "$goarc" && export GOROOT="$S/go" PATH="$S/go/bin:$PATH"
fi
# The JDK the Java stage gives the tests (they pass JAVA_HOME on to the pack host).
if [ -z "${JAVA_HOME:-}" ] && [ -x /usr/libexec/java_home ]; then
	JAVA_HOME=$(/usr/libexec/java_home -v 25+ 2>/dev/null || true)
fi
export JAVA_HOME=${JAVA_HOME:-}
export HOME="$S/home" TMPDIR="$S/tmp" GOPATH="$S/gopath" GOMODCACHE="$S/gopath/pkg/mod" \
	GOCACHE="$S/gocache" GOFLAGS=-modcacherw GOTOOLCHAIN=local GOTELEMETRY=off \
	JK_HOME="$S/seed/home" JK_STORE_DIR="$S/seed/home/store" JK_M2_LOCAL="$S/seed/m2" \
	XDG_CONFIG_HOME="$S/home/.config" XDG_CACHE_HOME="$S/home/.cache" JK_FORGE_CLI=0
# For a rerun by hand: ssh <host> 'source <scratch>/env.sh && cd <scratch>/src && go test ...'
export -p | grep -E ' (HOME|TMPDIR|GO[A-Z]*|JK_[A-Z_]*|JAVA_HOME|XDG_[A-Z_]*|PATH)=' >"$S/env.sh"
cd src || exit 1
summary="$S/logs/summary.txt"
{
	echo "host: $(uname -srm); $(go version)"
	echo "cpu: $(sysctl -n machdep.cpu.brand_string 2>/dev/null || grep -m1 'model name' /proc/cpuinfo | cut -d: -f2)"
	echo "load: $(uptime | sed 's/.*load average[s]*: //')"
	echo "java: ${JAVA_HOME:-none}"
} >"$summary"
rc=0
step() { # step <name> <cmd...>
	local name=$1 t0=$SECONDS r; shift
	"$@" >"$S/logs/$name.log" 2>&1; r=$?
	printf '%-6s %-4s %4ss  load %s\n' "$name" "$([ $r = 0 ] && echo ok || echo FAIL)" \
		$((SECONDS - t0)) "$(uptime | sed 's/.*load average[s]*: //')" >>"$summary"
	grep -E '^(--- FAIL|FAIL|panic:|ok  )' "$S/logs/$name.log" | grep -v '^ok' | head -40 | sed 's/^/    /' >>"$summary"
	[ $r = 0 ] || rc=1
}
# Every module's dependencies, nested ones too (the spikes): the e2e children run with
# GOPROXY=off and read this module cache.
find . -name go.mod -not -path '*/testdata/*' | while read -r m; do (cd "$(dirname "$m")" && go mod download) >>"$S/logs/download.log" 2>&1; done
# pack: the Java pack in the tree, as the host assembled it (stage assemble) or as it was sent.
pack() {
	[ -f packs/java/lib/jk-pack-host.jar ] && [ -x packs/java/bin/jk-manifest-rewrite ] && return 0
	tar -C "$S/src" -xf "$S/javapack.tar" 2>/dev/null || return 1
	go build -o packs/java/bin/jk-manifest-rewrite ./packs/java/cmd/jk-manifest-rewrite
}
filter=()
[ -n "$run" ] && filter=(-run "$run")
for s in ${stages//,/ }; do
	case $s in
	build) step build go build ./... ;;
	vet) step vet go vet ./... ;;
	short) step short go test -short -count=1 ./... ;;
	e2e) step e2e go test -count=1 -timeout 40m "${filter[@]}" ./e2e ;;
	checks) step checks bash scripts/ci/checks.sh ;;
	assemble)
		# The pack built here from packs/java/jvm by the pinned Java jk, in a private build home.
		rm -rf packs/java/lib packs/java/bin packs/java/plugins packs/java/describe.json
		JK_PACK_BUILD_HOME="$S/buildhome" JK_PACK_SEED_M2="$S/seed/m2" step assemble sh packs/java/assemble.sh
		;;
	java)
		pack || { echo "java: no pack sent or assembled" >>"$summary"; continue; }
		step java go test -count=1 -timeout 40m ./packs/java/...
		# Online into the private stores: the language tests' compilers need packages the
		# fixture seed does not carry.
		JK_E2E_NETWORK=1 step javae2e go test -count=1 -timeout 40m -run "${run:-Java}" ./e2e
		;;
	selfhost)
		pack || { echo "selfhost: no pack sent or assembled" >>"$summary"; continue; }
		JK_E2E_SELFHOST=1 JK_E2E_NETWORK=1 step selfhost go test -count=1 -timeout 40m -run 'TestSelfHostJavaTree$' -v ./e2e
		grep -E 'selfhost_test.go:[0-9]+: ' "$S/logs/selfhost.log" | sed 's/^ */    /' | cut -c1-220 >>"$summary"
		;;
	bench)
		pack
		JK_E2E_PORTSBENCH=1 step bench go test -count=1 -timeout 30m -run TestPortsBench -v ./e2e
		;;
	*) echo "unknown stage $s" >>"$summary" ;;
	esac
done
exit $rc
