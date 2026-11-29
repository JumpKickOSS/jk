#!/bin/bash
. /var/tmp/q5/env.sh; B=/var/tmp/q5/bench; cd /var/tmp/q5/repos/express
for cfg in jsconfig.jkfacts.json jsconfig.jkata.json; do tag=${cfg#jsconfig.}; tag=${tag%.json}
 for tool in ts71 ts6; do for i in 1 2; do l=$(cut -d' ' -f1 /proc/loadavg)
  r=$(MEAS_OUT=$B/t $B/proto/meas node $B/proto/facts-$tool.mjs /var/tmp/q5/tools/$tool $cfg $B/express.$tag.$tool.jsonl lib/response.js 2>&1 | tail -1 | cut -c1-420)
  echo "express $tag $tool run$i load=$l $(cat $B/t) $r" | tee -a $B/js.txt; done
  echo "express $tag $tool stats $(node $B/proto/jsstats.mjs $B/express.$tag.$tool.jsonl)" | tee -a $B/js.txt; done
 node $B/proto/compare.mjs ts6=$B/express.$tag.ts6.jsonl ts71=$B/express.$tag.ts71.jsonl | jq -c '.ts71.vsRef | del(.samples)' | sed "s/^/express $tag ts6-vs-ts71 /" | tee -a $B/js.txt
done
l=$(cut -d' ' -f1 /proc/loadavg); MEAS_OUT=$B/t $B/proto/meas node /var/tmp/q5/tools/scip/node_modules/@sourcegraph/scip-typescript/dist/src/main.js index --cwd $PWD --no-progress-bar --output $B/express.scip jsconfig.jkata.json > $B/scip.log 2>&1
echo "express scip load=$l $(cat $B/t) $(tail -1 $B/scip.log)" | tee -a $B/js.txt
git status --short
