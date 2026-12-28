// Package protocol holds jk's three wire contracts as data: the JSON Schemas under schema/ (the
// definition), Go types for every message (checked against the schemas by test), the method
// registry Methods, and the conformance transcripts under conformance/.
//
// The contracts, all newline-delimited JSON-RPC 2.0 (see internal/rpc):
//
//   - client: jk, editors and the web UI ↔ jkd, over a local socket (and the same messages over
//     HTTP + SSE);
//   - pack: jkd ↔ a language's pack host, over a channel of its own (ChannelInEnv);
//   - worker: jkd ↔ a worker process, over a channel of its own.
//
// Conventions every message follows:
//
//   - Field names are lowerCamel; durations are integer milliseconds named …Ms; sizes are integer
//     bytes named …Bytes; instants are Unix milliseconds.
//   - Optional fields are omitted, never null.
//   - Language-specific settings live in a per-pack section keyed by pack name ("packs":
//     {"java": {…}}), never at top level. A toolchain is "toolchain:<kind>:<identity>"; a step
//     kind is an open namespaced string ("java:compile"); a test is a container path and a case.
//   - Schemas are closed (additionalProperties false) so a writer cannot drift from them;
//     readers ignore fields they do not know, so additions do not break an older reader.
//
// See README.md for the method tables and the design notes.
package protocol
