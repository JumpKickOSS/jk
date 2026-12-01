#!/bin/sh
# corpus.sh rebuilds the spike's input corpus under $TS_SPIKE_CORPUS
# (default /var/tmp/jkd-ts-spike/corpus) from files on this machine. Paths
# outside GOROOT and the module cache are the ones used on 2026-11-26; replace
# them with any large files of the same language if they are absent.
set -eu
C=${TS_SPIKE_CORPUS:-/var/tmp/jkd-ts-spike/corpus}
mkdir -p "$C/java" "$C/go" "$C/ts" "$C/cs"
J=$HOME/src/oss/jk-java # the frozen Java-only jk (~/src/oss/jk when these were taken)
cp "$J/server/guard/src/guard/java/cc/jumpkick/guard/house/ParityRules.java" \
   "$J/bench/eta/Replay.java" \
   "$J/server/engine/src/main/java/cc/jumpkick/task/ActionCache.java" \
   "$J/server/io/src/main/java/cc/jumpkick/repo/MavenRepo.java" \
   "$J/server/resolver/src/main/java/cc/jumpkick/resolver/MavenPackageSource.java" "$C/java/"
G=$(go env GOROOT)/src
cp "$G/runtime/proc.go" "$G/net/http/server.go" "$G/net/http/transport.go" \
   "$G/go/types/expr.go" "$G/go/types/decl.go" "$C/go/"
N=${TS_SPIKE_NODE_MODULES:-$HOME/src/web/node_modules} # any node_modules with maplibre-gl, yaml-ast-parser and zod
cp "$N/maplibre-gl/src/ui/map.ts" "$N/maplibre-gl/src/style/style.ts" \
   "$N/maplibre-gl/src/symbol/placement.ts" "$N/yaml-ast-parser/src/loader.ts" \
   "$N/zod/src/v3/types.ts" "$C/ts/"
F=$(go env GOMODCACHE)/github.com/google/flatbuffers@v25.12.19+incompatible
cp "$F/net/FlatBuffers/FlatBufferBuilder.cs" "$F/net/FlatBuffers/ByteBuffer.cs" \
   "$F/net/FlatBuffers/FlatBufferVerify.cs" "$F/tests/FlatBuffers.Test/FlatBuffersExampleTests.cs" \
   "$F/tests/MyGame/Example/Monster.cs" "$C/cs/"
chmod -R u+w "$C"
