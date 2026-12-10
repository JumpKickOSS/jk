// Package transport connects jk clients to the one jkd daemon of a jk home: where its files live,
// how it is found, started, authenticated and replaced.
//
// # Files
//
// Paths(home) names everything under <home>/daemon (owner-only, 0700): the Unix socket, the
// election lock, the pid file, the log, and on the TCP transport the endpoint file (the bound
// loopback address) and the token. The home is $JK_HOME, else ~/.jk. When the socket's path would
// exceed the OS limit on sun_path (107 bytes on Linux, 103 on macOS), it moves to
// <base>/jk-<uid>/<hash>.sock, where hash names the daemon directory and base is the first of
// $XDG_RUNTIME_DIR, the system temp directory and /tmp under which that path fits. The choice reads
// only the environment, so both sides compute the same path; the parent is made (by the daemon) or
// checked (by the client) to be this user's 0700 directory, and refused when another user owns it
// or can open it. When no base fits, Listen and Dial fail naming the path, the limit and the
// remedy.
//
// # Transports
//
// Linux and macOS use a Unix domain socket in the owner-only directory; nothing else can open it.
// Windows uses loopback TCP, and so does any platform when JK_DAEMON_TRANSPORT=tcp (the spawned
// daemon inherits the variable, so both sides agree). On TCP both sides prove they hold the
// daemon's token before any JSON-RPC: the client sends {"type":"auth","nonce":n_c}; the daemon
// answers {"type":"auth-ack","nonce":n_e,"proof":HMAC-SHA256(token,"jk-daemon\n"+n_c+"\n"+n_e)};
// the client checks it and sends {"type":"auth-proof","proof":HMAC-SHA256(token,"jk-client\n"+
// n_c+"\n"+n_e)}. The token never crosses the wire, and a process that took the port after the
// daemon died learns nothing (it is treated as a stale endpoint). A refusal is
// {"type":"auth-error","message":…}. These lines sit below JSON-RPC; after the proof the
// connection carries the client contract.
//
// # Election and stale files
//
// Listen takes an exclusive, non-blocking lock on the lock file; holding it is being the daemon of
// the home. Under the lock it removes a stale socket left by a crashed daemon, binds, writes the
// pid file (and the token and endpoint on TCP). A second Listen fails with ErrAlreadyRunning.
// Listener.Close removes those files and only then releases the lock, so a successor never sees a
// predecessor's files.
//
// # Windows elevation
//
// UAC gives one user two tokens, and the daemon runs everything a client asks for, so jkd keeps the
// boundary between them. A client that runs elevated (an elevated terminal, an administrator's
// OpenSSH session, a CI runner) spawns jkd with the token the user's unelevated processes get: no
// Administrators group, Medium integrity, the user as default owner and a default DACL granting the
// user (osfile.DeElevatedToken). When that token cannot be made the spawn fails with the reason;
// SYSTEM, which has no unelevated self, spawns jkd as itself. What an elevated process writes in
// the daemon directory, and the directories a spawn makes on its way there, the home included,
// the user owns, not BUILTIN\Administrators. A jkd that runs elevated anyway (started so by hand)
// labels its token and HTTP token High integrity with no read-up, mints a new HTTP token for its
// own life, and does not serve the unix transport: the user's unelevated processes cannot drive
// it. An unelevated client that may not read the token connects to nothing: when something
// listens at the endpoint it is refused with the elevated jkd's pid, and when nothing does the
// token is a dead elevated jkd's, and it spawns its own, which removes it under the election.
//
// # Dial, spawn and takeover
//
// Dial connects, authenticates and says hello. When no daemon answers (no socket, a refused
// connection, a stale TCP endpoint) and Spawn is set, it starts `jk daemon run --home <home>`
// detached (in its own session on Unix; a detached process group on Windows) with stdio on the
// log file, and polls until the socket accepts, failing early with the log's tail if the child
// exits non-zero. A child that exits 0 lost the election to a concurrent spawn, and the poll
// connects to the winner. A child of this Dial that is not the daemon that answered its hello (it
// lost, or was still starting when the winner answered) is killed and reaped before Dial returns,
// so no spawned process outlives a Dial that did not need it; one that ever answered a hello is a
// daemon and is left alone. The executable is DialOptions.Exe, else the running one: jk is one
// executable, and the daemon is its `daemon run` role (DaemonExe).
//
// DialOptions.Start, when set, comes before the spawn: it starts the daemon some other way (the
// service manager of a unit `jk daemon install-service` wrote, internal/service) and says how long
// to wait for the endpoint; declined, failed or still silent after that, Dial spawns as above. A
// spawn that races a manager's start is safe: one wins the election, the other exits 0, and no
// manager restarts a clean exit. DaemonArgs and DaemonEnv are the arguments and environment of a
// spawn, which a unit repeats.
//
// When the daemon answers a connect hello with version-skew and Spawn is set, Dial says hello again
// on the same connection as a probe (always answered), asks the old daemon to drain
// (daemon/shutdown mode drain), and starts a successor. A daemon that begins to drain closes its
// listener and releases the election at once, before it answers, so the successor can bind while
// the predecessor finishes its running jobs on the connections it already has. The same applies
// to a hello result that says the daemon is draining.
package transport
