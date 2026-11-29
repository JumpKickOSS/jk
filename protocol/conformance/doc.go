// Package conformance holds recorded wire transcripts that every implementation of jk's
// contracts replays: jk and jkd in Go, the Java pack host, any third-party pack or worker.
//
// # Format
//
// Each scenario is one .jsonl file. Every line is a JSON object.
//
// The first line is the header:
//
//	{"contract":"client"|"pack"|"worker","scenario":"<name>","note":"<what it shows>"}
//
// Every other line is one message as it crossed the wire, with who sent it:
//
//	{"from":"jkd","msg":{"jsonrpc":"2.0","id":2,"result":{}},"vary":["/result"],"note":"…"}
//
// The members of a message line:
//
//   - from is the sending party (client, jkd, pack or worker); the other party of the contract
//     received it.
//   - msg is the message exactly as framed on its line (a JSON-RPC 2.0 request, notification or
//     response).
//   - vary (optional) lists JSON Pointers (RFC 6901) into msg whose values an implementation need
//     not reproduce exactly (a pid, a timestamp, a duration). A replaying implementation compares
//     every other value. The pointer must exist in msg.
//   - note (optional) is for readers.
//
// Ids are per sending party: a request's id is answered by a response with that id from the
// other party.
//
// # What a replay checks
//
// The Go test in this directory checks every line against the schemas (the envelope, then the
// method's params, result or error), that each method is sent only by a party allowed to send it
// on that contract, that every request is answered once, that $/cancel names an outstanding
// request of its sender, that job events of one job have consecutive seq numbers, that a job's
// first event carries the origin of the submit it belongs to, that no event of a job follows the
// response to its submit or attach, and that worker events name an execution in flight.
//
// An implementation replays a transcript by playing one party: it feeds the other party's lines
// to its code and compares what it writes with the lines of its own party, ignoring vary.
package conformance
