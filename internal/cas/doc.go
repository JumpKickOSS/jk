// Package cas is a SHA-256 content-addressed blob store on local disk.
//
// # Layout
//
//	<root>/                     0700
//	<root>/sha256/              0700
//	<root>/sha256/<aa>/<bb>/    0700, the first four hex digits of the digest
//	<root>/sha256/<aa>/<bb>/<remaining 60 hex digits>   one blob, 0400 (0600 on Windows)
//	.put-<tag>-<pid>-<nonce>-<seq>.tmp                  a writer's staging file
//
// Every write is staged under a name no other writer uses (pid, a per-process random nonce for
// writers in different pid namespaces sharing a volume, and a sequence) and renamed into place.
// A blob, once there, is never rewritten, so writers in any number of processes need no lock: the
// second writer of a blob finds it and drops its staging file. A put that finds its blob refreshes
// the blob's mtime at most once per ReuseRefresh, which is what keeps a reused blob out of a
// concurrent sweep. Sweeps never take a blob younger than MinAgeForSweep, and re-stat a victim
// just before deleting it.
//
// Reads verify: ReadAll, Verify and OpenVerified re-hash, and Materialize hashes while it copies
// (or re-reads a clone or link when asked). A blob whose bytes no longer match its name is
// reported with ErrCorrupt, and Materialize deletes it so the next put stores it again.
//
// # Materialize
//
// CloneOrCopy (the default) clones where the filesystem can (FICLONE on Linux btrfs, XFS and
// others; clonefile on macOS APFS) and copies otherwise. Blobs under CloneMinBytes are always
// copied, hashing in the same pass. CloneLinkOrCopy may also hard-link, which is only for
// consumers that never write the file: blobs are read-only on Unix so an in-place write fails,
// but a link shares the blob's inode, mode and mtime. Windows never links (blobs there carry no
// read-only guard) and has no clone path yet (ReFS block cloning is not implemented), so it
// copies.
//
// # Differences from the Java Cas
//
//   - Blobs are written 0400 (owner read-only) inside 0700 directories. Java wrote them with the
//     process umask. Read-only is what makes the optional hard-link restore safe.
//   - PutFile hashes the copy while writing it (one pass) for small files, and re-reads only a
//     clone. Java always copied and then re-read the staged file. The guarantee is the same: the
//     blob's name is the hash of the bytes stored, whatever the source does meanwhile.
//   - Staging names carry a random per-process nonce beside the pid.
//   - Materialize is new here (Java's restore copy lived in the engine's CachedBlob) and stages
//     beside the destination then renames over it, so a reader of the destination never sees a
//     partial file. Java deleted the target and copied in place.
//   - The access ledger of Java's tracked store CAS is not carried: retention here ranks by
//     record mtimes, as Java's action-cache prune did.
//   - Owner-only on Windows is not an ACL here (Java's OwnerOnlyAcl): directories are created with
//     the default ACL. Unverified on Windows hardware; vetted only.
//
// # Benchmarks
//
// AMD Ryzen 9 7900X, Linux 7.3, btrfs on NVMe, Go 1.27.3, go test -bench . -benchmem:
//
//	PutNew 4KiB                    63 µs/op     65 MB/s   (stream, stage, rename)
//	PutNew 1MiB                   582 µs/op   1800 MB/s
//	PutNew 16MiB                  8.7 ms/op   1926 MB/s
//	PutExisting 4KiB              3.4 µs/op             (hash + one stat; warm rebuild)
//	PutExisting 16MiB             6.9 ms/op   2442 MB/s  (the hash)
//	PutFile 4KiB                   74 µs/op
//	PutFile 1MiB                  831 µs/op   1262 MB/s  (clone, then hash the clone)
//	PutFile 16MiB                 9.3 ms/op   1810 MB/s
//	GetVerified 1MiB              490 µs/op   2140 MB/s
//	Has                           1.6 µs/op
//	Materialize 4KiB copy          70 µs/op
//	Materialize 4KiB link          28 µs/op
//	Materialize 1MiB clone         87 µs/op             (unverified clone; 917 µs verified)
//	Materialize 16MiB clone       625 µs/op             (9.6 ms verified)
//	Materialize 16MiB link         27 µs/op
//
// Most of the small-blob cost is filesystem metadata (create, rename, chmod); on tmpfs the same
// operations are several times faster.
package cas
