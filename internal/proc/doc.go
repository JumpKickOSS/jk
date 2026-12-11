// Package proc launches and governs the daemon's child processes. A worker is any argv with a
// byte memory budget; nothing here knows what language or runtime it runs.
//
// The pieces:
//
//   - Start and Run launch a Spec: argv, environment, directory, line-oriented stdout and stderr
//     capture, a memory budget and a label. The child gets its own process group (Unix) or job
//     object (Windows), so the whole tree can be stopped; a stop is a soft signal, a grace, then a
//     kill. Its stdin is closed unless the spec supplies one. Exit reports the status, wall and CPU
//     time, and peak resident memory where the OS says.
//   - On Windows a batch file (.bat, .cmd) runs as the command interpreter with a command line
//     built by cmd.exe's own rules, so every argument arrives whole and none can run a second
//     command; one it cannot carry (a line break) fails to start (batch.go). Command and
//     CommandContext give the same to a child started outside Start.
//   - Leases is the in-process memory ledger: byte leases granted first come, first served, with
//     run slots, a ceiling on what held leases may grow to, resident helpers that are asked to let
//     go, resident-set charging, and a reason for every wait (slot or memory).
//   - HostLeases is the file several daemons of one host share so their leases come out of one
//     budget; it reclaims the line of a holder that crashed and stops the workers it left.
//   - Admission decides whether a new job may start in the daemon's own memory.
//   - Containment places workers in cgroup v2 groups and raises their OOM score on Linux; it does
//     nothing elsewhere.
//   - Pool keeps idle workers warm, keyed by an opaque identity string.
//
// Time-dependent behaviour reads a Clock so tests drive it with a FakeClock.
package proc
