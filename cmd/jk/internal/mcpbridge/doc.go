// Package mcpbridge relays MCP from a stdio client to the daemon's Streamable HTTP endpoint for
// one project. It is what `jk mcp` runs: an MCP client starts it in a project, writes
// newline-delimited JSON-RPC on stdin and reads replies on stdout, and the bridge POSTs each
// message to the daemon's /mcp with the Jk-Project header, so the tools need no directory argument
// and no token lands in the client's configuration.
//
// # Requests
//
// Every POST carries Authorization: Bearer <token>, Content-Type: application/json, Accept:
// application/json, text/event-stream, the project header when there is a project, the client's
// environment as Jk-Env (base64 of a JSON object; the jobs a call starts run in it, as jk's own
// submits do; none past 48 KiB, said once on Err), the
// Mcp-Session-Id the daemon handed out at initialize, and the MCP-Protocol-Version initialize
// negotiated. A 202 answers a notification or a client response and writes nothing. A reply
// served as text/event-stream is read event by event: each request or notification on it (progress,
// an elicitation) is written to stdout as it arrives, and the stream's response is the call's
// reply. A stream that ends without one, a non-2xx status, and a daemon that cannot be reached all
// answer the request's id with a JSON-RPC error (code -32603), so the client never waits forever;
// a notification that fails is dropped, since it has no id to answer.
//
// # Concurrency
//
// Requests run concurrently (at most 32 in flight): a parked tools/call does not hold up a ping.
// initialize, notifications and the client's responses to daemon requests are sent in order on
// the reading goroutine, so every later request carries the session initialize opened. Each
// stdout write is one whole line under one lock.
//
// # Progress and cancellation
//
// Every outstanding tools/call carries params._meta.progressToken: the client's own, or one the
// bridge splices in (every other byte of the line is sent as the client wrote it). A
// notifications/cancelled naming an outstanding call is forwarded with that call's token, so the
// daemon cancels the job the call started; progress for a token the bridge added is dropped.
//
// # Sessions and restarts
//
// The daemon endpoint comes from Config.Discover, asked once at the first request and again after a
// request failed to connect at all (the daemon may have restarted on a new port); such a request is
// sent once more. A request that reached the daemon is never sent twice. A 404 for the session
// means the daemon no longer knows it: the bridge repeats the client's initialize without a
// session, sends notifications/initialized on the new one, and retries the request there. When the
// renewed session reports a different serverInfo.version the client is sent
// notifications/tools/list_changed.
//
// # The bridge contract
//
// A bridge outlives the daemon it started on (jk updates itself while an agent session runs), so
// it reads only what it must: the client's initialize and its reply's protocolVersion and
// serverInfo.version; id and method; a tools/call's progress token; a notifications/cancelled's
// requestId; a progress notification's token; and the transport headers. Everything else passes
// through unchanged apart from line breaks between JSON tokens.
package mcpbridge
