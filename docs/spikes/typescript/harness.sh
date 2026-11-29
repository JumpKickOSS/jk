#!/bin/bash
# Prototype harness for nest: what jk would drive and cache, against the tools run directly.
# Direct: npm ci, tsc -b packages, vitest run.  Harness: the same tools behind action keys
# (install keyed on the lock, build and tests keyed on their inputs), cached outputs kept in a
# CAS directory, test selection through `vitest related`.
. /var/tmp/q5/env.sh; B=/var/tmp/q5/bench; R=/var/tmp/q5/repos/nest; CAS=$B/hcas; cd $R
export PATH=$R/node_modules/.bin:$PATH
EDIT=packages/core/injector/injector.ts
m(){ n=$1; shift; l=$(cut -d' ' -f1 /proc/loadavg); MEAS_OUT=$B/t $B/proto/meas "$@" >$B/h.log 2>&1; rc=$?; echo "$n load=$l $(cat $B/t) $(grep -E 'Tests +[0-9]|Test Files' $B/h.log | tr -s ' ' | tr '\n' ' ')" | tee -a $B/harness.txt; return $rc; }
key_install(){ cat package-lock.json package.json packages/*/package.json | sha256sum | cut -c1-16; node -v; }
# build inputs: tracked sources and configs of the packages, plus the install key
key_build(){ { git ls-files -s packages | grep -E '\.(ts|json)$' | grep -v '\.spec\.ts$'; git diff --no-ext-diff -- packages; key_install; } | sha256sum | cut -c1-16; }
# outputs tsc -b writes next to the sources (outDir "."): untracked .js/.d.ts/.tsbuildinfo
outputs(){ git ls-files -o --exclude-standard -i --exclude='*.js' --exclude='*.d.ts' --exclude='*.tsbuildinfo' packages | grep -v node_modules; }
h_install(){ k=$(key_install | tr '\n' ' '); [ "$(cat node_modules/.jk-key 2>/dev/null)" = "$k" ] && return 0; npm ci --legacy-peer-deps --prefer-offline && echo "$k" > node_modules/.jk-key; }
h_build(){ k=$(key_build); [ -f $CAS/build-$k.tar ] && [ "$(cat .jk-build-key 2>/dev/null)" = "$k" ] && return 0
  if [ -f $CAS/build-$k.tar ]; then tar -xf $CAS/build-$k.tar; else tsc -b packages || return 1; mkdir -p $CAS; outputs | tar -cf $CAS/build-$k.tar -T -; fi; echo $k > .jk-build-key; }
h_test(){ # $1 = changed files (empty: all); results replayed when the suite's key is unchanged
  k=$( { key_build; git ls-files -s packages integration | grep '\.spec\.ts$'; git diff packages; } | sha256sum | cut -c1-16)
  [ -f $CAS/test-$k.ok ] && { echo "replayed: Tests (cached)"; return 0; }
  if [ -n "$1" ]; then vitest related $1 --run || return 1; else vitest run || return 1; fi
  [ -z "$1" ] && touch $CAS/test-$k.ok; return 0; }
body_edit(){ sed -i '0,/) {$/s//) {\n    void 0;/' $EDIT; }
revert(){ git checkout -q -- $EDIT; }

echo "== direct $(date -u +%FT%TZ)" | tee -a $B/harness.txt
tsc -b --clean packages >/dev/null 2>&1; rm -rf $CAS .jk-build-key
m direct-install-noop npm install --legacy-peer-deps --prefer-offline
m direct-build-cold tsc -b packages
m direct-build-noop tsc -b packages
body_edit; m direct-build-bodyedit tsc -b packages; revert; m direct-build-revert tsc -b packages
m direct-test-all vitest run
m direct-test-all-again vitest run
body_edit; m direct-test-all-after-edit vitest run; revert

echo "== harness" | tee -a $B/harness.txt
tsc -b --clean packages >/dev/null 2>&1; rm -rf $CAS .jk-build-key
m harness-install-hit bash -c "$(declare -f key_install h_install); h_install"
m harness-build-cold bash -c "$(declare -f key_install key_build outputs h_build); CAS=$CAS h_build"
m harness-build-noop bash -c "$(declare -f key_install key_build outputs h_build); CAS=$CAS h_build"
tsc -b --clean packages >/dev/null 2>&1; rm -f .jk-build-key
m harness-build-restore-fresh-tree bash -c "$(declare -f key_install key_build outputs h_build); CAS=$CAS h_build"
m check-tsc-after-restore tsc -b packages
body_edit; m harness-build-bodyedit bash -c "$(declare -f key_install key_build outputs h_build); CAS=$CAS h_build"; revert
m harness-build-revert-hit bash -c "$(declare -f key_install key_build outputs h_build); CAS=$CAS h_build"
m harness-test-all bash -c "$(declare -f key_install key_build h_test); CAS=$CAS h_test"
m harness-test-all-again bash -c "$(declare -f key_install key_build h_test); CAS=$CAS h_test"
body_edit; m harness-test-selected-after-edit bash -c "$(declare -f key_install key_build h_test); CAS=$CAS h_test $EDIT"; revert
echo "related-files: $(vitest related $EDIT --run 2>&1 | grep -E 'Test Files' | tr -s ' ')" | tee -a $B/harness.txt
rm -f .jk-build-key; git status --short | grep -v jkfacts | head
echo "== native compiler (TypeScript 7.0) on the same build" | tee -a $B/harness.txt
TSC7=/var/tmp/q5/tools/ts70/node_modules/typescript/bin/tsc
tsc -b --clean packages >/dev/null 2>&1
m tsc7-build-cold node $TSC7 -b packages; tail -3 $B/h.log
m tsc7-build-noop node $TSC7 -b packages
git status --short | grep -v jkfacts | head -3
tsc -b --clean packages >/dev/null 2>&1
