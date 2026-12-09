# Spike: the JSON-RPC envelope on the hot event stream (plan D7)

2026-11-26. Question from `docs/plan.md` section 5: does wrapping every build event in a JSON-RPC
2.0 notification envelope cost too much against a bare `{"type":…}` line? If it measures badly,
events keep a bare envelope and only requests use JSON-RPC.

**Answer: use the JSON-RPC envelope for events too.** It costs a fixed 48 bytes and about 1.7 µs of
CPU per event end to end. A 50,000-event build pays about 85 ms of CPU and 2.4 MB of local socket
traffic for it. Even with the envelope, the new events are smaller than the Java wire's events are
today.

## What was measured

`protocol/envelope_bench_test.go` (deleted once the decision was made), five hot events in the new shape (`protocol/events.go`):
`step-progress`, `step-started`, `step-finished`, `output` (an 80-character test line) and the
job-level `progress`. Each is measured two ways:

- **bare**: the event object alone on its line, `{"job":7,"seq":1234,"type":"step-progress",…}`.
- **jsonrpc**: `{"jsonrpc":"2.0","method":"job/event","params":{…the same object…}}`.

Encode is `json.Marshal` of the struct (or of the wrapper holding it). Decode is how a reader
really consumes it: bare reads the type, then decodes into the typed struct (`DecodeJobEvent`);
jsonrpc first decodes the envelope with `params` as raw bytes, then does the same. Stream is one
`step-progress` event end to end over an in-memory pipe: encode, frame, write, read, unframe,
decode, dispatch. For bare that is `rpc.LineWriter` → `rpc.LineReader` → `DecodeJobEvent`. For
jsonrpc it is `rpc.Conn.Notify` → `rpc.Conn` read loop → a `rpc.Mux` notification handler →
`DecodeJobEvent`.

Machine: AMD Ryzen 9 7900X (12 cores / 24 threads), Linux, Go 1.27.3. Medians of 5 runs
(`go test -run '^$' -bench Envelope -benchmem -count 5 ./protocol/`). Spread was within ±5%,
except two outliers (`progress/bare` decode up to 1,709 ns, `Stream/bare` up to 3,270 ns).

### Per event

| Event | Wire bytes bare | Wire bytes jsonrpc | Java today | Encode bare | Encode jsonrpc | Decode bare | Decode jsonrpc |
|---|---:|---:|---:|---:|---:|---:|---:|
| step-progress | 105 | 153 | 200 | 285 ns | 558 ns | 1,012 ns | 1,568 ns |
| step-started | 111 | 159 | 110 | 310 ns | 568 ns | 1,055 ns | 1,609 ns |
| step-finished | 168 | 216 | 171 | 403 ns | 687 ns | 1,389 ns | 2,028 ns |
| output | 181 | 229 | 168 | 359 ns | 645 ns | 1,079 ns | 1,684 ns |
| progress | 134 | 182 | 202 | 389 ns | 674 ns | 1,421 ns | 1,973 ns |

Wire bytes include the newline. "Java today" is the Java engine's frozen line for the same event
(`ProgressFields`, `TaskStartEvent`, `TaskFinishEvent`, `OutputEvent`, `WorkspaceProgressEvent`),
with a realistic absolute `dir`, for comparison only.

Allocations: encode goes from 1 to 5 allocs per event (the wrapper boxes the params). Decode goes
from 2–3 to 4–5 allocs (the raw `params` copy and the envelope struct).

### End to end, one step-progress event over a pipe

| | ns/event | B/event | allocs/event |
|---|---:|---:|---:|
| bare (LineWriter → LineReader → decode) | 2,766 | 251 | 5 |
| jsonrpc (rpc.Conn → rpc.Conn → handler → decode) | 4,426 | 672 | 12 |

The difference of 1.66 µs is the whole cost: the envelope's bytes, the extra decode pass, and the
`Conn` machinery that classifies each message and builds a `Request` for the handler.

## Reading it

- **Bytes.** The envelope adds a constant 48 bytes, `{"jsonrpc":"2.0","method":"job/event","params":}`.
  The new event shape saves more than that against Java's lines on the hottest event: a member is
  workspace-relative rather than an absolute `dir`, and `step-progress` drops Java's derived
  `progress` percent, `delta`, task counts and `cancelled`. So `step-progress` with the envelope
  (153 B) is smaller than Java's `progress` line (200 B). The other events end up 30 to 60 bytes
  larger than Java's.
- **CPU.** About +0.3 µs to encode and +0.6 µs to decode per event; about +1.7 µs end to end
  through the real `rpc.Conn`.
- **At build scale.** A large build streams on the order of 10⁴–10⁵ events, most of them progress
  ticks (an estimate: this spike did not count the events of a real self-host build). At 50,000
  events the envelope costs about 85 ms of CPU, spread across the build and off the critical path
  (the daemon's writer and the client's reader). It also adds about 2.4 MB on a local socket. Against
  a 70 s build that is about 0.1% of one core. The client renders at most a few dozen frames a
  second, so it is never bound by event decode.
- **What the envelope buys.** One framing and one parser for every line on every connection, with
  no second dispatch path. Requests and events interleave on one multiplexed connection without
  ambiguity. Requests are told from events by the envelope itself, not by a reserved `type`. The
  same `params` object is the SSE `data`.

## Decision

Events use the JSON-RPC envelope (`job/event`, `worker/event`, `pack/event` notifications). The
measured cost is far below anything a user or the scheduler could notice, and the bare-envelope
fallback the plan allowed is not needed.

If a future profile shows the event path hot, these are cheaper to fix than the envelope:

- `DecodeJobEvent` parses the event twice (once for the type, once typed); one pass with a
  type-peeking decoder would save roughly a third of the decode cost.
- `rpc.Conn` allocates a `Request` and copies the raw `params` per notification.
- Progress ticks can be coalesced at the source (the Java engine samples them already).

## Reproduce

```
go test -run '^$' -bench Envelope -benchmem -count 5 ./protocol/
```
