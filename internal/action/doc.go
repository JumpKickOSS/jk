// Package action keys actions, writes and reads their records, and caches their outputs in a
// cas.Store: lookup by key, then record, then outputs restored from the CAS; store after a run;
// retention for the cache and for every other tier under a cache root.
//
// Nothing here knows a language. A pack supplies a step kind (java:compile, go:link), its
// producer version, its toolchains (toolchain:<kind>:<identity>), its inputs and, when its outputs
// depend on the platform, a target. KeyBuilder hashes them; Cache records them.
//
// # Keys
//
// A Key is the SHA-256 of canonical material built by KeyBuilder (its doc lists the lines). Sets
// (toolchains, inputs, values, environment) are sorted; lists and arguments keep their order.
// The target platform is a key dimension only when the action declares one, so an action whose
// outputs run anywhere has one key on every host. Environment variables enter as the digest of
// the value read (or "unset"), never the value.
//
// # Record format (FORMAT 3)
//
// One record per file, UTF-8, one line per fact, "\n" separated (a trailing "\r" is tolerated).
// A line is a tag, one space, and a body. In the order the writer emits them:
//
//	TASK <task>                       required; one word; names the task pointer
//	KEY <64 hex>                      required; must equal the key the record was looked up under
//	FORMAT 3                          required; any other value is refused
//	KIND <namespace>:<step>           the open step kind
//	WRITES <word>                     outputs | verdict | test-marker | ledger | alias | read-set
//	CREATED <RFC 3339, UTC>           when it was made
//	PRODUCER <word>                   the tool and rules version that made it
//	HOST <os>-<arch>                  where it was made (linux-x86_64, macos-aarch64)
//	TOOLCHAIN toolchain:<kind>:<id>   one line per toolchain, sorted
//	TARGET <platform>                 the platform the outputs are for; absent: they run anywhere
//	WALL <milliseconds>               how long the step worked
//	SCOPE host                        the key holds a value only this host keys alike: never shared
//	READS <64 hex>                    the stable key whose read set keyed this record (WithReads)
//	DERIVED <role> <token>            tokens consumers key on (interface, content, payload), sorted
//	INPUT <value> <name>              keyed tokens for explain, sorted by name
//	ENV <digest|unset|-> <name>       environment read, sorted by name; "-" in a shared record
//	OUTPUT <sha256>[/<bytes>] <path>  a blob output, sorted by path
//	OUTPUT <marker> <path>            a marker scalar (a count, a status) instead of a blob
//	EXEC <path>                       an output restored executable, sorted
//	SAID <text>                       what the step told the user, in order
//	END <number of OUTPUT lines>      required, last
//
// Values on INPUT and OUTPUT lines percent-encode "%", space, CR and LF (%25 %20 %0D %0A); a
// SAID line folds CR and LF to spaces. Paths are plain relative /-separated paths with no empty,
// "." or ".." segment, no backslash, no drive letter and no control character.
//
// A reader skips blank lines and lines whose tag it does not know, so a line added later leaves
// a reader reading the rest. A record without END, whose END count disagrees with its OUTPUT
// lines, or with anything after END, was cut short (ErrTorn): every prefix of a record is torn.
// A whole record that names another key, holds an unsafe path or an output value that is neither
// a digest nor a marker, repeats TASK, KEY or an OUTPUT path, or is in another format, is refused
// (ErrRefused). Every reader takes either as a miss; a local one is deleted, a remote one is left
// where it is. The writer is deterministic: MarshalText of a parsed record parses back to the same
// text (FuzzParse holds it to that).
//
// # Changes from the Java record format (ActionRecordText, FORMAT 2), and why
//
//   - FORMAT is 3 and must match exactly. Formats change freely before 1.0 and nothing reads an
//     old one; Java refused only newer formats.
//   - TOOLCHAIN repeats, one line per toolchain, and must parse as toolchain:<kind>:<identity>.
//     Java held one free-text toolchain and its lookup policy keyed on toolchain:jdk:; an action
//     may run several toolchains (a compiler and a runtime), and no kind is special here.
//   - TARGET is unchanged in the record, but a key built with Target carries the platform as a
//     dimension, and the cache writes the record's TARGET from that same Spec. Java recorded the
//     target and never keyed it.
//   - ENV lines are new. Java spelled environment reads as INPUT names in Java-specific families
//     (x:test-env:, x:env-read:, ...) and found them by pattern to withhold their values in the
//     shared form. Here the environment is its own line, valued by digest, withheld as "-".
//   - SCOPE host replaces Java's x:env-keyed input with value this-host, for the same meaning.
//   - WRITES ledger replaces class-ledger: the outcomes are per test container, which is not a
//     class in every language. The green rule (tests,failed,skipped,ranAt,millis, failed zero) and
//     tests.failed for a test marker are kept.
//   - Duplicate TASK, KEY or OUTPUT path is refused; Java let the last line win (an OUTPUT
//     duplicate showed up only as a torn END count).
//   - The writer refuses a record the reader would not read back as the same record (a task with a
//     space, a marker that looks like a digest). Java folded spaces in header words to "_".
//   - Kept as they were, being neutral already: TASK, KEY, KIND, WRITES and its words, CREATED,
//     PRODUCER, HOST, WALL, DERIVED and its roles, INPUT and OUTPUT with their encoding and the
//     /<bytes> size suffix, EXEC, SAID, END and the torn/refused rules.
//   - Not carried: Java's open namespace list (java, kotlin, ...). Which kinds may be shared is the
//     caller's Namespaces, supplied by packs.
//
// # Cache layout
//
//	<root>/keys/<aa>/<key>              the latest record of a key (aa: its first two hex digits)
//	<root>/keys/<aa>/<key>~<16 hex>     the record made by another toolchain set, kept when a
//	                                    later store under the key replaced it as latest
//	<root>/tasks/<escaped task id>      the key of the task's last record, one line
//
// Records and pointers are written 0600 through cas.WriteFileAtomic, key before pointer, so a
// reader in any process sees a whole file or none, and either half alone is a miss. Blobs live in
// the cas.Store the cache was opened with; further stores may serve restores (WithExtraStores).
//
// # Cache behaviour carried from Java
//
// A lookup reads without an existence check (a concurrent prune may unlink between the two), and a
// hit refreshes the record's mtime at most once per ReadRefresh, which is the last-use clock the
// prune ranks by. Restorable is the one question both forecast and step ask: a record whose blobs
// are gone is a miss. StoreTree refuses an empty tree (ErrNoOutputs); a passing check records a
// verdict. Outputs are hashed first and copied only when the CAS lacks them; a store fans out over
// up to 16 lanes for a wide tree and joins them all before the record is written. A tree restore
// prunes what the record does not own (sparing Keep and a fresh staging file), leaves a
// byte-identical output alone so its mtime does not move, lays every output down verified, and on
// any failure leaves only the kept files; a file restore removes its own outputs on failure. A
// corrupt blob is dropped. On Windows a record replace refused because a reader held the name is
// logged and the step still succeeds. A remote tier is asked after a local miss; its records are
// parsed as untrusted, a refused one is remembered as a miss for the cache's lifetime and never
// deleted from the store, a record for another TARGET is a miss, blobs are fetched through
// PutVerified, and a record whose blobs are all here is adopted at once. Upload sends the shared
// form only of a Shareable record. A stable key's read sets travel as slot records of their own
// (remotereads.go), and a variable's value enters a key that leaves the machine only under a key
// seed (seed.go).
//
// # Retention
//
// Cache.Prune is Java's ActionCachePrune: the sweep of unreferenced blobs, leaked temps and junk
// records first, then the action window, memo window and cap, the heavy pass and the action byte
// budget, least recently used first, with every record and blob re-read before it goes and
// nothing younger than the grace taken. Retention applies a Tiers table to a cache root, as Java's
// CacheTier and CacheRetention did: each top-level entry has a Bound (files, subtrees, nested
// subtrees, delegated, or unbounded with a reason) of a window and a cap (count, reset over
// bytes, reset always); an entry the table does not name is residue and is reclaimed. Go cannot
// make the table total at compile time as Java's switch did; reclaiming residue gives the same
// guarantee at run time: a tier cannot grow without a bound.
//
// Differences: no Zinc (incremental-compiler) tier inside the action prune, which was JVM
// specific (a pack's incremental state is a Subtrees tier in the table); no per-checkout
// generation lists for "Class-C" tasks (the heavy pass with a pack's IsHeavy covers their
// retention); no clamp of the heavy budget to a share of the volume; a record that no longer
// parses is deleted once past the grace (Java kept a record without a TASK line forever, rooting
// its blobs); and variants need no index file, since they sit in the key's shard.
//
// # Benchmarks
//
// AMD Ryzen 9 7900X, Linux 7.3, btrfs on NVMe, Go 1.27.3, go test -bench . -benchmem:
//
//	KeyBuild (100 inputs)            61 µs/op
//	Parse (100 outputs)              25 µs/op   385 MB/s
//	LookupHit (100 outputs)          40 µs/op   read + parse + mtime check
//	LookupMiss                      1.5 µs/op
//	RestorableHit (100 outputs)     237 µs/op   adds a stat per blob
//	StoreTreeWarm (500 files)       2.4 ms/op   every blob already stored: hash + stat
//	RestoreTree cold (500 files)     20 ms/op   empty directory: 500 verified copies
//	RestoreTree identical (500)     2.7 ms/op   every output hashed and left alone
package action
