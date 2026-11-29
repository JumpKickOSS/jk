#!/bin/bash
. /var/tmp/q5/env.sh; B=/var/tmp/q5/bench
run(){ r=$1 s=$2 n=$3 e=$4 tag=$5; cd /var/tmp/q5/repos/$r; l=$(cut -d' ' -f1 /proc/loadavg)
 o=$(MEAS_OUT=$B/t timeout 1500 $B/proto/meas node --max-old-space-size=4000 $B/proto/lsp-client.mjs $s . $( [ $r = express ] && echo $B/express.jkata.ts6.jsonl || echo $B/$r.ts6.jsonl ) $n $B/$r.$s.$tag.jsonl $e 2>&1 | tail -1)
 echo "$r $s $tag load=$l $(cat $B/t) $o cmp=$(node $B/proto/lspcmp.mjs $B/$r.$s.$tag.jsonl)" | tee -a $B/lsp2.txt; git status --short | grep -v jkfacts; }
for s in tsgo tsls; do run ky $s 100000 source/core/Ky.ts all; done
for s in tsgo tsls; do run nest $s 3000 packages/core/injector/injector.ts s3000; done
cd /var/tmp/q5/repos/express; for s in tsgo tsls; do cp jsconfig.jkata.json jsconfig.json; run express $s 100000 lib/response.js all; rm -f jsconfig.json; done
/var/tmp/q5/bench/proto/harness.sh > $B/harness.out 2>&1
echo ALLDONE >> $B/lsp2.txt
