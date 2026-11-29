// Package rpc is newline-delimited JSON-RPC 2.0: one JSON object per line, as MCP's stdio
// transport frames it. It is the runtime under all three jk contracts (client, pack, worker; see
// protocol/README.md) and knows nothing of their messages.
//
// # Framing
//
// Every message is one JSON object followed by '\n'. The writer never emits a raw newline inside
// a message (encoding/json escapes control characters and compacts embedded raw JSON). The reader
// accepts "\r\n", skips blank lines, and refuses a line longer than its bound (DefaultMaxLine,
// 64 MiB, the previous implementation's bound). A line over the bound is fatal for the connection: the peer is
// runaway, and a skipped line could have been the response a call waits for. A line that is not
// JSON, or not a JSON-RPC message, is answered with a ParseError / InvalidRequest response with a
// null id, and the connection carries on. Batches (JSON arrays) are not supported, as in MCP since
// 2025-06; an array is answered with InvalidRequest.
//
// # Conn
//
// A Conn is symmetric: either side may call, notify and serve. The daemon calls the client (to
// ask for an environment variable) exactly as the client calls the daemon.
//
//   - Outbound calls get int64 ids from a per-Conn counter, any number may be in flight at once,
//     and each waits for its own response.
//   - Inbound requests each run in their own goroutine. A handler's error becomes the response's
//     error object (an *Error as is; context.Canceled as RequestCancelled; anything else as
//     InternalError). A handler panic is recovered and answered InternalError.
//   - Inbound notifications run on the read goroutine, one at a time, in arrival order. This is
//     what keeps an event stream ordered. A notification handler must therefore not block on a
//     Call over the same Conn (the response could never be read); hand such work to a goroutine.
//   - Cancellation: when a Call's context ends first, the Conn sends the notification
//     "$/cancel" with params {"id": <the call's id>} and returns ctx.Err() at once. The peer
//     cancels that handler's context; the handler's late response, if any, is dropped by the
//     caller as a response to an unknown id. This is LSP's protocol, and $/ is reserved for the
//     runtime.
//   - Close is immediate: pending calls fail with an error wrapping ErrClosed, handler contexts are
//     cancelled. Shutdown is orderly: new inbound requests are refused with CodeShuttingDown,
//     in-flight handlers are given until the context ends to answer, then the Conn closes.
//   - When the peer closes (EOF) or the stream fails, every pending call fails with an error
//     wrapping ErrClosed and the cause.
//
// # Streams
//
// A request may produce many events before its final response: a build streams its plan, step
// starts and finishes, progress, diagnostics and output, then the submit call returns the
// outcome. The runtime needs no special message for this; two ordering guarantees are enough:
//
//  1. Writes are FIFO: a handler's notifications, sent before it returns, reach the wire before
//     its response.
//  2. Reads are FIFO: notifications and responses are taken in arrival order on one goroutine,
//     and a response completes its Call only after every notification read before it has been
//     handled.
//
// So a caller sees every event of a request before Call returns. Events name what they belong to
// in their own params, not in the envelope, so the same event object travels unchanged over a
// socket, over HTTP + SSE (where there is no JSON-RPC id) and into a journal:
//
//   - client contract: "job/submit" carries a caller-chosen "origin"; every "job/event" carries
//     the daemon's "job" id and a per-job "seq"; the job's first event (job-queued or job-started)
//     also carries the origin, which is how a caller with several submits in flight learns which
//     job is its own. Job ids are daemon-wide because other clients (web UI, editors) attach to
//     the same job.
//   - worker contract: "worker/execute" carries a jkd-chosen "exec" token; every "worker/event"
//     carries it. Executions are private to one pipe, so no global id is needed.
//   - pack contract: a request that may stream takes an optional "token"; "pack/event" carries it.
//
// Cancelling the request (its context, hence "$/cancel") cancels the work it started.
//
// # Errors
//
// Error codes are the JSON-RPC 2.0 standard codes, LSP's RequestCancelled (-32800), and a jk
// range inside the implementation-defined server-error band, -32000 to -32099 (see the Code
// constants). An Error's Data is an optional JSON object with details (e.g. the daemon's version
// on CodeVersionSkew).
package rpc
