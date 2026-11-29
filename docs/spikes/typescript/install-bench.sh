#!/bin/bash
# install timings: cold (empty cache), warm cache, no-op; and restoring node_modules as a cached tree
. /var/tmp/q5/env.sh; B=/var/tmp/q5/bench; cd /var/tmp/q5/repos/$1; shift; FLAGS="$*"
m(){ n=$1; shift; l=$(cut -d' ' -f1 /proc/loadavg); MEAS_OUT=$B/t $B/proto/meas "$@" >/dev/null 2>$B/err || { echo "$n FAILED"; tail -3 $B/err; }; echo "$(basename $PWD) $n load=$l $(cat $B/t)" | tee -a $B/install-remote.txt; }
INST="npm ci $FLAGS"; [ -f package-lock.json ] || INST="npm install $FLAGS"
for i in 1 2; do rm -rf node_modules $npm_config_cache; m cold$i $INST; done
for i in 1 2; do rm -rf node_modules; m warmcache$i $INST --prefer-offline; done
for i in 1 2; do m noop$i npm install $FLAGS --prefer-offline; done
echo "$(basename $PWD) files=$(find node_modules -type f | wc -l) size=$(du -sh node_modules | cut -f1)" | tee -a $B/install-remote.txt
rm -rf $B/cas; mkdir -p $B/cas; m ingest-copy cp -a node_modules $B/cas/nm
for i in 1 2; do rm -rf $B/r; m restore-hardlink$i cp -al $B/cas/nm $B/r; done
for i in 1 2; do rm -rf $B/r; m restore-copy$i cp -a $B/cas/nm $B/r; done
m stamp-lock sha256sum package-lock.json node_modules/.package-lock.json
rm -rf $B/r $B/cas
