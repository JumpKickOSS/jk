#!/bin/bash
# plain JS: one test file against the whole suite (mocha, express)
. /var/tmp/q5/env.sh; B=/var/tmp/q5/bench; cd /var/tmp/q5/repos/express; export PATH=$PWD/node_modules/.bin:$PATH
m(){ n=$1; shift; l=$(cut -d' ' -f1 /proc/loadavg); MEAS_OUT=$B/t $B/proto/meas "$@" >$B/j.log 2>&1; echo "express $n load=$l $(cat $B/t) $(grep -E '[0-9]+ (passing|failing|pending)' $B/j.log | tr -s ' ' | tr '\n' ' ')" | tee -a $B/js.txt; }
for i in 1 2; do m test-all$i mocha --require test/support/env --reporter dot --check-leaks test/ test/acceptance/; done
for i in 1 2; do m test-one-file$i mocha --require test/support/env --reporter dot --check-leaks test/res.send.js; done
