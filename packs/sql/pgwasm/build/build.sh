#!/usr/bin/env bash
# Builds PostgreSQL's parser (libpg_query) as the WebAssembly module jk's SQL harness runs on
# wazero, and commits it in the directory above xz-compressed with its SHA-256; or, with --check,
# builds it again and compares it byte for byte with the committed one (what a release runs).
#
#   packs/sql/pgwasm/build/build.sh            # build, write pg_query.wasm.xz and pg_query.wasm.sha256
#   packs/sql/pgwasm/build/build.sh --check    # build, fail unless the module equals the committed one
#
# Inputs, each pinned by SHA-256 and downloaded unless JK_PGWASM_DL holds them already:
#   libpg_query 18.1.0 (PostgreSQL 18 grammar, 18.6 sources)  BSD-3-Clause and PostgreSQL licences
#   wasi-sdk 34.0 (clang, wasi-libc)                           Apache-2.0 WITH LLVM-exception
#   binaryen version_125 (wasm-opt)                            Apache-2.0
# Host: Linux x86_64 (the toolchains' pinned archives are that platform's). Also needs curl,
# sha256sum, tar, git (git apply, outside any repository) and xz.
# Scratch: JK_PGWASM_WORK, else a new directory under /var/tmp, removed at the end.
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
OUT="$(dirname "${HERE}")"
MODE="${1:-build}"
case "${MODE}" in build|--check) ;; *) echo "usage: build.sh [--check]" >&2; exit 2 ;; esac
[[ "$(uname -s)/$(uname -m)" == Linux/x86_64 ]] || { echo "build.sh: the pinned toolchains are for Linux x86_64" >&2; exit 1; }

PG_VERSION=18.1.0
PG_URL="https://github.com/pganalyze/libpg_query/archive/refs/tags/${PG_VERSION}.tar.gz"
PG_SHA=2d3486cf6a9d3955b53e66235db39d62b54216c820cd392ab66dc842c5b1316d
SDK_VERSION=34
SDK_URL="https://github.com/WebAssembly/wasi-sdk/releases/download/wasi-sdk-${SDK_VERSION}/wasi-sdk-${SDK_VERSION}.0-x86_64-linux.tar.gz"
SDK_SHA=b761e3a0721dbae9c09a0059e5fdb2bf917d1b4a8a7b430fb3b5aafb0984b2c4
BINARYEN_VERSION=version_125
BINARYEN_URL="https://github.com/WebAssembly/binaryen/releases/download/${BINARYEN_VERSION}/binaryen-${BINARYEN_VERSION}-x86_64-linux.tar.gz"
BINARYEN_SHA=7c3bc16599c8274a04d34a504fe4be2047884f900e0e2da2f6fb9cd667183be4

OWN_WORK=0
if [[ -z "${JK_PGWASM_WORK:-}" ]]; then
  JK_PGWASM_WORK="$(mktemp -d /var/tmp/jk-pgwasm.XXXXXX)"
  OWN_WORK=1
fi
WORK="${JK_PGWASM_WORK}"
cleanup() { if [[ "${OWN_WORK}" == 1 ]]; then rm -rf "${WORK}"; fi; }
trap cleanup EXIT
DL="${JK_PGWASM_DL:-${WORK}/dl}"
mkdir -p "${DL}"

# fetch URL SHA NAME: the archive at DL/NAME, downloaded if absent, verified either way.
fetch() {
  local url="$1" sha="$2" out="${DL}/$3"
  if [[ ! -f "${out}" ]]; then
    curl -fsSL --retry 3 -o "${out}.part" "${url}"
    mv -f "${out}.part" "${out}"
  fi
  echo "${sha}  ${out}" | sha256sum -c --quiet - || { echo "build.sh: ${out} is not the pinned archive" >&2; exit 1; }
}
fetch "${PG_URL}" "${PG_SHA}" "libpg_query-${PG_VERSION}.tar.gz"
fetch "${SDK_URL}" "${SDK_SHA}" "wasi-sdk-${SDK_VERSION}.tar.gz"
fetch "${BINARYEN_URL}" "${BINARYEN_SHA}" "binaryen-${BINARYEN_VERSION}.tar.gz"

rm -rf "${WORK}/tc" "${WORK}/src" "${WORK}/obj"
mkdir -p "${WORK}/tc" "${WORK}/obj"
tar -xzf "${DL}/wasi-sdk-${SDK_VERSION}.tar.gz" -C "${WORK}/tc"
tar -xzf "${DL}/binaryen-${BINARYEN_VERSION}.tar.gz" -C "${WORK}/tc"
tar -xzf "${DL}/libpg_query-${PG_VERSION}.tar.gz" -C "${WORK}"
mv "${WORK}/libpg_query-${PG_VERSION}" "${WORK}/src"
SDK="${WORK}/tc/wasi-sdk-${SDK_VERSION}.0-x86_64-linux"
WASM_OPT="${WORK}/tc/binaryen-${BINARYEN_VERSION}/bin/wasm-opt"
CC="${SDK}/bin/clang"

# PG's sigsetjmp as setjmp, no syslog, no EHOSTDOWN, the stack bound for its depth check.
(cd "${WORK}/src" && git apply -p1 --whitespace=nowarn "${HERE}/wasi.patch")
cp "${HERE}/jkpg.c" "${WORK}/src/jkpg.c"

# Target wasm32-wasip1 without threads: one instance owns one linear memory. setjmp/longjmp
# through WebAssembly exception handling (exnref), which wazero runs.
CFLAGS=(--target=wasm32-wasip1 "--sysroot=${SDK}/share/wasi-sysroot"
  -mllvm -wasm-enable-sjlj -mllvm -wasm-use-legacy-eh=false
  -O3 -std=gnu99 -fno-strict-aliasing -fwrapv
  -D_WASI_EMULATED_PROCESS_CLOCKS -D_WASI_EMULATED_MMAN -D_WASI_EMULATED_SIGNAL -D_WASI_EMULATED_GETPID
  "-ffile-prefix-map=${WORK}/src=libpg_query"
  -I"${HERE}/compat" -I. -I./vendor -I./vendor/upb -I./vendor/upb/third_party/utf8_range
  -I./src/include -I./src/postgres/include
  -Wno-unused-function -Wno-unused-value -Wno-unused-variable -Wno-unknown-warning-option
  -Wno-deprecated-non-prototype -Wno-macro-redefined -w)
cd "${WORK}/src"
SOURCES=(jkpg.c src/*.c src/postgres/*.c vendor/xxhash/xxhash.c vendor/upb/upb.c
  vendor/upb/third_party/utf8_range/utf8_range.c protobuf/pg_query.upb_minitable.c)
mapfile -t SOURCES < <(printf '%s\n' "${SOURCES[@]}" | LC_ALL=C sort)
# shellcheck disable=SC2016 # the inner shell's own $variables
printf '%s\n' "${SOURCES[@]}" | xargs -P "$(getconf _NPROCESSORS_ONLN)" -I{} \
  sh -c 'o="$1/$(echo "$2" | tr / _).o"; shift 2; exec "$@" -c "$0" -o "$o"' {} "${WORK}/obj" {} "${CC}" "${CFLAGS[@]}"
OBJECTS=()
for s in "${SOURCES[@]}"; do OBJECTS+=("${WORK}/obj/$(echo "${s}" | tr / _).o"); done

# A reactor (no main; _initialize runs the constructors), 4 MiB of shadow stack so PG's depth
# check allows its 2 MB as natively, memory bounded at 1 GiB, only the shim's functions exported.
"${CC}" --target=wasm32-wasip1 "--sysroot=${SDK}/share/wasi-sysroot" -mexec-model=reactor -O3 \
  -o "${WORK}/pg_query-noopt.wasm" "${OBJECTS[@]}" \
  -lsetjmp -lwasi-emulated-process-clocks -lwasi-emulated-mman -lwasi-emulated-signal -lwasi-emulated-getpid \
  -Wl,-z,stack-size=4194304 -Wl,--max-memory=1073741824 -Wl,--strip-all -Wl,--gc-sections
"${WASM_OPT}" --enable-exception-handling --enable-bulk-memory --enable-nontrapping-float-to-int \
  --enable-sign-ext --enable-mutable-globals --enable-reference-types --enable-multivalue \
  --translate-to-exnref -O3 --strip-debug --strip-producers \
  -o "${WORK}/pg_query.wasm" "${WORK}/pg_query-noopt.wasm"

SUM="$(sha256sum "${WORK}/pg_query.wasm" | cut -d' ' -f1)"
SIZE="$(stat -c %s "${WORK}/pg_query.wasm")"
if [[ "${MODE}" == --check ]]; then
  WANT="$(cut -d' ' -f1 "${OUT}/pg_query.wasm.sha256")"
  GOT_XZ="$(xz -dc "${OUT}/pg_query.wasm.xz" | sha256sum | cut -d' ' -f1)"
  if [[ "${SUM}" != "${WANT}" || "${GOT_XZ}" != "${WANT}" ]]; then
    echo "build.sh: rebuilt module ${SUM} (${SIZE} bytes); committed ${WANT}, its xz holds ${GOT_XZ}" >&2
    exit 1
  fi
  echo "pg_query.wasm ${SUM} (${SIZE} bytes): equal to the committed module"
  exit 0
fi
xz -9e -T1 --check=crc64 -c "${WORK}/pg_query.wasm" > "${OUT}/pg_query.wasm.xz.tmp"
mv -f "${OUT}/pg_query.wasm.xz.tmp" "${OUT}/pg_query.wasm.xz"
echo "${SUM}  pg_query.wasm" > "${OUT}/pg_query.wasm.sha256"
echo "pg_query.wasm ${SUM} (${SIZE} bytes; $(stat -c %s "${OUT}/pg_query.wasm.xz") xz)"
