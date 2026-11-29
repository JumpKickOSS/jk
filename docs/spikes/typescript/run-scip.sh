#!/bin/bash
. /var/tmp/q5/env.sh; B=/var/tmp/q5/bench; runs=${1:-3}
for r in ky nest; do for i in $(seq $runs); do cd /var/tmp/q5/repos/$r; l=$(cut -d' ' -f1 /proc/loadavg)
 MEAS_OUT=$B/t $B/proto/meas node /var/tmp/q5/tools/scip/node_modules/@sourcegraph/scip-typescript/dist/src/main.js index --cwd $PWD --no-progress-bar --output $B/$r.scip tsconfig.jkfacts.json >$B/scip.log 2>&1
 echo "$r scip run$i load=$l $(cat $B/t) size=$(du -k $B/$r.scip | cut -f1)KB $(tail -1 $B/scip.log)" | tee -a $B/facts.txt; done; done
