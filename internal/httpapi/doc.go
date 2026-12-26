// Package httpapi is the daemon's HTTP surface: the REST routes, the job and dashboard event
// streams (Server-Sent Events), the web dashboard's files, and a mount point for handlers that
// share its gates (the MCP handler at /mcp).
//
// One model for the socket and HTTP: a route's JSON body is the client contract's params or
// result for the equivalent method (protocol/schema), passed through as raw JSON, so most routes
// are thin. The daemon supplies the behaviour through the narrow interfaces in backend.go and
// calls [Server.Publish] for every frame of the dashboard stream. ROUTES.md lists every route
// with its Java predecessor and the Java routes left out.
//
// Security, as the Java engine had it and in places stricter: loopback by default ([Listen]
// refuses anything else unless asked); a bearer token on every /api route but /api/identity and /api/signin and on
// every mounted handler, loopback included, compared in constant time and minted owner-only
// ([LoadOrMintToken]); a Host check against DNS rebinding; a same-origin rule on every request
// that carries an Origin or Sec-Fetch-Site (no CORS, ever); a body cap and body deadline; per-write
// deadlines so a client that stops reading cannot hold a goroutine; bounded admission for streams
// and calls; and a strict Content-Security-Policy, no framing and nosniff on everything served.
package httpapi
