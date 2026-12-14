// Package mcp is jkd's Model Context Protocol server: the product's surface
// for coding agents. One server, one tool list with language-neutral names;
// language packs supply capabilities behind the tools, never tools of their
// own (plan decision D8). The tools themselves are in [jumpkick.build/jk/internal/mcp/tools];
// this package is the protocol, the sessions and the two transports.
//
// # Protocol
//
// JSON-RPC 2.0, implemented here on the standard library. Revisions
// 2024-11-05, 2025-03-26, 2025-06-18 and 2025-11-25 ([Revisions]); initialize
// answers the one the client asked for when spoken, else [Latest]. JSON-RPC
// batches are accepted before 2025-06-18 only. Methods: initialize,
// notifications/initialized, ping, tools/list (the catalog's default list, or
// every tool with params {"extended": true} or [Options.AllTools]),
// tools/call, resources/list, resources/read, prompts/list, prompts/get,
// logging/setLevel (a no-op), notifications/cancelled. A notification-shaped
// method sent with an id is answered {}.
//
// A tool's refused argument ([InvalidParams]) is a result flagged isError
// that the model reads and corrects; an unknown tool is a protocol error.
// Before a tool runs, its call's arguments are held to its schema: one it does
// not take (neither on its card nor among its [Spec.Quiet]), a required one
// missing, or one of a form its decoder cannot read is refused that way in one
// line naming the argument, the declared one it was likely meant as, and every
// one the tool takes. Nothing is ever taken in place of what was sent.
//
// # Sessions
//
// initialize mints a [Session]: a 128-bit id (Mcp-Session-Id over HTTP), a
// tag of its first hex digits, the client's name, the negotiated revision,
// the elicitation modes declared, and a bind. The first call that carries dir
// binds an unbound session; bind switches. A session opened with a project
// (the Jk-Project header, or ServeStdio's project) is pinned: its cards and
// instructions carry no dir. The table holds [Options.MaxSessions]; with a
// [SessionStore] idle sessions are unloaded and come back on their next
// request, without one a full table answers initialize 503 with Retry-After.
// A session idle past [Options.SessionExpiry] ends.
//
// # Progress, cancellation, elicitation
//
// A call that carries _meta.progressToken may send notifications/progress
// ([Call.Progress]); values rise on every note. notifications/cancelled finds
// the call by requestId, or by the progress token in its own params._meta,
// only within the session the call went out on; a call that started a job
// cancels the job and still answers with its verdict ([Call.OnCancel]),
// any other call has its context cancelled. [Call.Elicit] sends
// elicitation/create (form mode from 2025-06-18, URL mode from 2025-11-25,
// only when declared) and waits for the client's response, withdrawing the
// question with notifications/cancelled when it times out.
//
// # Transports
//
// [Server.ServeHTTP] is Streamable HTTP for the daemon to mount at /mcp
// behind its token gate: POST bodies, a response that turns into an event
// stream when the call sends the client anything, GET event streams, DELETE,
// 404 for an unknown session (the client re-initialises), 400 for an unknown
// MCP-Protocol-Version or a pinned client without a session. The body cap is
// 64 KiB. [Server.ServeStdio] is newline-delimited JSON-RPC on a reader and a
// writer, requests served concurrently, for `jk mcp` serving directly.
//
// # Budgets
//
// Every card is paid for on every agent turn, so cards are bytes-lean and
// written with [Marshal] (no HTML escaping). Tools cut their answers to
// their own token budgets with an honest count of what was left out and how
// to page; [Options.MaxTextBytes] is the backstop for any text answer.
package mcp
