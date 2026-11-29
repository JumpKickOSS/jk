// Package daemon is jkd: it serves the client contract (protocol/README.md) over the transport's
// listener.
//
// # Sessions
//
// Every connection is a session over internal/rpc. hello comes first: a connect from a different
// version is answered version-skew with error.data.daemonVersion; a probe is always answered and
// may then call only ping, daemon/status and daemon/shutdown (enough to ask an old daemon to
// drain). Anything before hello is refused invalid-request.
//
// # Jobs
//
// job/submit registers a Job (daemon-wide ids from 1), writes its job-started event (seq 1, with
// the submit's origin) and runs it on a JobRunner: Config.Runner for every verb, except the hidden
// verb "selftest", served by the built-in SelftestRunner so the whole path can be exercised
// without a build pipeline. Each job keeps its whole event log while it is retained (the last
// Config.Retain settled jobs), which is the replay buffer: job/attach streams from fromSeq, then
// answers the outcome. Each watching connection has its own stream goroutine, so a slow client
// never holds the job back, and seq is consecutive per job on every stream. The submit itself is
// a stream: every event, job-finished last, precedes its response.
//
// Cancelling the submit request ($/cancel, or the client going away) cancels the job; the job's
// remaining events still precede the request-cancelled error, within a grace. job/cancel cancels by
// id or every live job under a dir and is idempotent. job/suspend and job/resume emit
// job-suspended / job-resumed and call the runner's control hook (Job.SetControl); the answer is
// written after this connection's streams have written the event, and an env/ask (Job.AskEnv) is
// sent after the events before it, so the transcripts' orders hold.
//
// # Lifecycle
//
// Serve accepts until a stop. Shutdown (daemon/shutdown, a signal, the idle timeout, or Serve's
// context) first closes the listener, which removes the endpoint and releases the election, so a
// successor can start at once; then it drains through a sched.Gate: new jobs are refused
// shutting-down, running ones finish. "now" (or a drain deadline) cancels them, and they get a
// bounded grace to settle. Then every session is shut down in order and Serve returns. The idle
// timeout counts from the moment no client is connected and no job runs.
//
// # In process
//
// The surfaces beside the socket (internal/front: HTTP, the dashboard, MCP) use the same daemon
// through its in-process face (local.go): Status, Submit (a detached job with no submitting
// connection), Job and its Events / WaitEvents, Cancel, Control, ProjectInfo, History, and Observe,
// which hears every event of every job as it is appended (the dashboard stream is fed from it).
// Options.Front starts them once the election is won; their endpoints reach daemon/status.
// SetGraph installs the graph family's reader (graph/*).
//
// Main is the process: log file (JSON lines, rolled at 8 MiB on start, teed to a terminal
// stderr), election, signals (first SIGINT/SIGTERM drains with a grace, second forces; SIGHUP is
// ignored), and panic logging. Runner panics fail their job; handler panics are answered
// internal-error by internal/rpc.
package daemon
