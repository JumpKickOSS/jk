#!/bin/bash
# run-facts.sh <tool ts6|ts71> <runs>: whole-project facts and edits, ky then nest
. /var/tmp/q5/env.sh; B=/var/tmp/q5/bench; tool=$1; runs=${2:-3}
for spec in "ky source/core/Ky.ts" "nest packages/core/injector/injector.ts"; do set -- $spec
 for i in $(seq $runs); do cd /var/tmp/q5/repos/$1; l=$(cut -d' ' -f1 /proc/loadavg)
  r=$(MEAS_OUT=$B/t $B/proto/meas node $B/proto/facts-$tool.mjs /var/tmp/q5/tools/$tool tsconfig.jkfacts.json $B/$1.$tool.jsonl $2 2>&1 | tail -3)
  echo "$1 $tool run$i load=$l $(cat $B/t) $r" | tee -a $B/facts.txt; git status --short | grep -v jkfacts; done; done
