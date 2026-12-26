// Package transport connects jk clients to the jkd daemon of a jk home: where its files live,
// how it is found, started, authenticated and replaced. A home has one daemon, on Windows one per
// elevation (see Windows elevation), and on Linux one per environment (see Containers).
//
// # Files
//
// Paths(home) names everything under <home>/daemon (owner-only, 0700): the Unix socket, the
// election lock, the pid file, the log, the HTTP token and port, the child registry, and on the
// TCP transport the endpoint file (the bound loopback address) and the token: jkd.* (and
// children), and on Windows for an elevated process jkd-elevated.* (and children-elevated). The
// home is $JK_HOME, else ~/.jk. When the socket's path would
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
// UAC gives one user two tokens, and the daemon runs everything a client asks for with its own.
// The daemon has the rights of the jk that starts it: a client that runs elevated (an elevated
// terminal, an administrator's OpenSSH login, a CI runner) starts and uses an elevated jkd, and an
// unelevated client an unelevated one, so a person's build, test and tool have everything their
// terminal has. The two never serve across the line: each elevation has its own daemon files
// (Paths picks this process's; OtherPaths names the other's), its own election, endpoint, token,
// log, HTTP token and port, so one user may run two daemons on one home. An elevated client never
// uses the unelevated daemon (its work would run unelevated), and an unelevated client cannot use
// the elevated one: an elevated jkd labels its token and HTTP token High integrity with no
// read-up (the user's unelevated processes may not read them, so they cannot drive a daemon that
// runs as Administrator), mints a new HTTP token for its own life, and does not serve the unix
// transport. Its client in turn reads a token only with that label (checkSecret): the user's
// unelevated processes may write in the daemon directory, and one that wrote the elevated
// daemon's endpoint and token would otherwise be handed the elevated client's requests.
// OtherDaemons tells a client of the other elevation's daemon when it runs (jk daemon status,
// start and stop say so), by a connect to its endpoint that reads no token.
//
// What else the two daemons of one home share (the store, the action cache, the journal,
// toolchains, the worker-lease ledger, every workspace's output tree) is protected across
// processes where they write it: content addressing and atomic renames, the journal's and the
// toolchain store's lock files, the lease ledger's, and a lock file per workspace that serialises
// the jobs of both daemons on it (internal/pipeline). Each keeps its own graph state per workspace.
// What an elevated daemon writes is owned as its token says (BUILTIN\Administrators under UAC, the
// user on a hosted runner); every file of the home inherits an entry granting the user full
// control, which both tokens hold, so either daemon reads, replaces and deletes what the other
// wrote. The daemon directory, and the directories a spawn makes on its way there (the home
// included), the user owns: transport refuses daemon files it does not.
//
// Unix has no such split: root is another user with another home.
//
// # Containers
//
// A container that mounts its host's home directory reaches the host's socket. A daemon runs what
// it is asked with its own programs, files and limits, so each environment that shares a home has a
// daemon of its own: the host's files are those directly in <home>/daemon, a container's the same
// names in <home>/daemon/container-<id>. Paths picks this process's, and neither side ever uses,
// stops or judges the other's daemon.
//
// An environment is its root file system: the device and path mounted at "/", in one boot. It is
// the same for every process of the host or of one container, whatever mount namespace a service
// manager or a sandboxed editor put it in, and another in every container, also one that shares the
// host's process IDs (Toolbox, Distrobox). A process is the host's when that is also the root of
// the first process it can see among the host's, or, where its PID namespace hides them (a
// sandbox), the one the host's daemon recorded. A home that lies on the environment's own root
// file system is shared with nobody, and its daemon uses the plain files: WSL, a virtual machine,
// a system container, a CI job in a container.
//
// A pid says nothing across that line. proc.Owner names the space its pid counts in, a daemon
// holds a lock in <home>/daemon/alive for as long as it runs (proc.HoldLife), and whoever finds an
// owner from elsewhere (in the journal, a child registry, a lease ledger, an in-use mark) asks for
// that lock; it signals nothing. jkd.environment, beside the pid file, says who serves there, so
// OtherDaemons can name the home's others.
//
// The environments share what the two elevations share, below the same locks; a workspace is
// serialised when both see it at one path. Each has its own worker-lease ledger and graph state:
// the limits a container runs under are its own, and memory pressure is what they feel of each
// other. SweepGone removes the files of a container whose daemon has not run for a week and whose
// election nobody holds.
//
// All of it stands on file locks both sides see, which containers of one kernel have. A home that
// crosses a virtual machine (Docker Desktop's file sharing) may not have them; nothing here has
// been tried there, and a JK_HOME of the container's own is the remedy.
//
// # Dial, spawn and takeover
//
// Dial connects, authenticates and says hello. When no daemon answers (no socket, a refused
// connection, a stale TCP endpoint) and Spawn is set, it starts `jk daemon run --home <home>`
// detached (in its own session on Unix; a console of its own without a window on Windows) with stdio on the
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
