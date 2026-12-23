// SPDX-License-Identifier: Apache-2.0
package cc.jumpkick.wire.protocol;

import cc.jumpkick.jsonl.Jsonl;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * Engine wire vocabulary: JSONL {@code "type"} discriminators. Codecs live in typed records and
 * the focused {@link ProtoLifecycle}, {@link ProtoReads}, {@link ProtoEvents}, and {@link
 * ProtoSession} helpers. Pre-1.0 the codec matches domain events; leftover tokens are deleted, not
 * aliased.
 */
public final class EngineProtocol {

    private EngineProtocol() {}

    public static final String TYPE_FIELD = "type";

    /**
     * The failing test's class name on diagnostic/error lines, the SSE {@code error} event and the
     * journal's persisted diagnostics. One spelling everywhere; the retired {@code class} alias is
     * gone. (The test-worker protocol's {@code class} on {@code --list-only} discovery is a
     * separate, single-spelled contract.)
     */
    public static final String TEST_CLASS_FIELD = "testClass";

    /**
     * Client → server first line on loopback TCP only: the client's nonce, opening the handshake
     * {@link cc.jumpkick.wire.EngineHandshake} runs. The token itself never crosses the wire. Never
     * used on the Unix-domain socket (filesystem perms gate access).
     */
    public static final String AUTH = "auth";

    /**
     * Server → client reply to {@link #AUTH}: the engine's nonce and an HMAC of both nonces under the
     * token, which the client checks before it writes anything else.
     */
    public static final String AUTH_ACK = "auth-ack";

    /** Client → server after a verified {@link #AUTH_ACK}: the client's own HMAC of both nonces. */
    public static final String AUTH_PROOF = "auth-proof";

    /** Client → server, once per connection: announces the client's jk version. */
    public static final String HELLO = "hello";

    /** Server → client: the engine's own jk version, pid, and start time. */
    public static final String HELLO_ACK = "hello-ack";

    /** Client → server: liveness probe. */
    public static final String PING = "ping";

    /** Server → client: liveness reply. */
    public static final String PONG = "pong";

    /** Client → server: request a status snapshot. */
    public static final String STATUS = "status";

    /** Server → client: the status snapshot. */
    public static final String STATUS_ACK = "status-ack";

    /**
     * Client → server: run (or re-run) host hardware calibration. Optional {@code force},
     * {@code engineColdStartMs} (client-measured cold engine spawn).
     */
    public static final String CALIBRATE_REQUEST = "calibrate-request";

    /** Server → client: calibration finished ({@code ok}, component timings, summary text). */
    public static final String CALIBRATE_ACK = "calibrate-ack";

    /** Client → server: ask the engine to shut down gracefully. */
    public static final String SHUTDOWN = "shutdown";

    /** Server → client: acknowledges {@link #SHUTDOWN} just before closing the connection. */
    public static final String BYE = "bye";

    /**
     * Predecessor → successor while a displaced engine drains in-flight jobs. Additive; protocol
     * stays 1. Fields: {@code pid}, {@code plans}, {@code version}, and {@code runs}: the runs
     * finished since the last report, each the text of one JSON object the session log folds, omitted
     * when there are none.
     */
    public static final String DRAIN_STATUS = "drain-status";

    /** Predecessor → successor: drain finished; the predecessor is exiting. */
    public static final String DRAIN_DONE = "drain-done";

    /**
     * Successor → displaced predecessor, before the successor adopts the open sessions: stop writing
     * session records. Answered with {@link #SESSIONS_STOPPED} once the last write has landed.
     */
    public static final String STOP_SESSIONS = "stop-sessions";

    /** Predecessor → successor: the ack for {@link #STOP_SESSIONS}. Fields: {@code pid}. */
    public static final String SESSIONS_STOPPED = "sessions-stopped";

    /** Client → server: start a workspace build (see {@link BuildRequest}). */
    public static final String BUILD_REQUEST = "build-request";

    /**
     * Client → server (any connection): cancel a live job by {@code jid} (or {@code requestId}
     * alias). Terminal: {@link #CANCEL_ACK}.
     */
    public static final String CANCEL_REQUEST = "cancel-request";

    /** Server → client: outcome of {@link #CANCEL_REQUEST}. */
    public static final String CANCEL_ACK = "cancel-ack";

    /**
     * Client → server (any connection): suspend or resume a live job by {@code jid} — the client's
     * Ctrl-Z and {@code fg}. Terminal: {@link #JOB_CONTROL_ACK}.
     */
    public static final String JOB_CONTROL_REQUEST = "job-control-request";

    /** Server → client: outcome of {@link #JOB_CONTROL_REQUEST}. */
    public static final String JOB_CONTROL_ACK = "job-control-ack";

    /**
     * Server → client, on a job's own connection, when the request said it answers ({@code
     * envAsk}): a test JVM of the job looked up variables the request did not carry. Carries {@code
     * id} and either {@code names} (the variables wanted, by name) or {@code what}: {@code "names"}
     * for the names the shell sets, {@code "all"} for every variable with its value. Answered by
     * {@link #ENV_ANSWER} on the same connection ({@code EnvAskFrame}).
     */
    public static final String ENV_ASK = "env-ask";

    /**
     * Client → server, on the job's connection: the answer to {@link #ENV_ASK} {@code id}: {@code
     * vars} as {@code NAME=VALUE} for the variables the shell sets, {@code names} for a names ask.
     * A name asked for and not answered is unset.
     */
    public static final String ENV_ANSWER = "env-answer";

    /**
     * Server → client: the job is waiting for coordinator memory behind {@code ahead} others;
     * carries {@code jid} (already the cancel handle), {@code ahead}, {@code reason}, {@code
     * waitedMs} and the {@code live} jobs holding the heap. Sent when the job first queues and
     * again every report interval while it waits, all before {@link #JOB_START}; a job that fits
     * at once never sends it. With {@code reason} {@code cache} it is sent once after {@link
     * #JOB_START}: cache maintenance holds the cache and the job waits for it to let go.
     */
    public static final String JOB_QUEUED = "job-queued";

    /**
     * Server → client: job admitted; carries {@code jid} (and {@code requestId} alias), kind, dir,
     * optional {@code buildNumber}. Clients track this for Ctrl-C / {@code jk cancel}.
     */
    public static final String JOB_START = "job-start";

    /**
     * Server → client: the job is finished <em>and the engine has stopped touching the project
     * tree</em>; carries {@code jid}. Sent after the journal (and its {@code target/jk-results.md}
     * copy) is written, which happens strictly after the plan terminal
     * ({@link #BUILDPLAN_FINISH} / {@link #WORKSPACE_FINISH}). A client that returns on the
     * terminal alone hands control back while those writes are still in flight, so a following
     * {@code jk clean} races them. Waiting for this line is what makes "the command returned" mean
     * "the engine is done with this project tree". Stream EOF is the same signal from an engine
     * that died first.
     */
    public static final String JOB_FINISH = "job-finish";

    /**
     * Server → client: workspace preflight progress ({@code onPreflight}) before the plan burst
     * lock freshen, graph, prepare-module, etc.
     */
    public static final String PREFLIGHT = "preflight";

    /**
     * Server → client, during any job: the run's downloads in flight — the files a step planned and
     * settled, bytes so far, and up to a region's worth of per-file rows — sampled a few times a
     * second while anything streams, whichever verb, phase or caller asked for the bytes.
     */
    public static final String DOWNLOADS = "downloads";

    /** Server → client: outer InvocationPhase enter/leave ({@code phase}, {@code status}). */
    public static final String INVOCATION_PHASE = "invocation-phase";

    /**
     * Server → client: one workspace-level line the user keeps ({@code onNote}) — a fact about the
     * run as a whole, owned by no module, such as the lock following the running jk.
     */
    public static final String NOTE = "note";

    /** Server → client, repeated once per module: {@code onPlan}'s per-module identity/sizing. */
    public static final String PLAN_MODULE = "plan-module";

    /** Server → client, repeated once per (module, step): a plan-module's step list entry. */
    public static final String PLAN_TASK = "plan-task";

    /** Server → client: the plan burst ({@link #PLAN_MODULE}/{@link #PLAN_TASK}) is complete. */
    public static final String PLAN_DONE = "plan-done";

    /** Server → client: {@code onEtaEstimate}. */
    public static final String ETA = "eta";

    /**
     * Server → client: workspace-level aggregate progress. Filterable whole-job %
     * preflight reservation + module weight slices. Fine-grained {@link #PROGRESS} remains
     * module-local.
     */
    public static final String WORKSPACE_PROGRESS = "workspace-progress";

    /**
     * Server → client: the build went on hold for memory. A fork has waited past a moment for a
     * worker lease; until {@link #HOLD_END} the build is paused, its countdown stands still and
     * every {@link #WORKSPACE_PROGRESS} carries {@code "state": "on-hold"} and the time held.
     */
    public static final String HOLD_START = "hold-start";

    /** Server → client: the build resumed after a {@link #HOLD_START}; {@code heldMs} is how long it held. */
    public static final String HOLD_END = "hold-end";

    /**
     * Server → client: the engine was not running for {@code suspendedMs} (the machine slept or the
     * process was stopped), detected on resume. Like a hold that already ended: the countdown takes
     * the time off its clock ({@code monoMs} is how far the monotonic clock moved across it), and
     * the steps that ran across it teach no estimate.
     */
    public static final String SUSPENDED = "suspended";

    /** Server → client: a module's plan is about to run — {@code onModuleStart}. */
    public static final String MODULE_START = "module-start";

    /** Server → client: {@code BuildPlanListener.planStart}. */
    public static final String BUILDPLAN_START = "buildplan-start";

    /** Server → client: {@code BuildPlanListener.stepStart}. */
    public static final String TASK_START = "task-start";

    /** Server → client: {@code BuildPlanListener.progress}. */
    public static final String PROGRESS = "progress";

    /** Server → client: {@code BuildPlanListener.tickUpdate}. */
    public static final String TICK_UPDATE = "tick-update";

    /** Server → client: {@code BuildPlanListener.label}. */
    public static final String LABEL = "label";

    /** Server → client: {@code BuildPlanListener.waiting}, what a step waits for (a lease, a thread, a lock). */
    public static final String TASK_WAIT = "task-wait";

    /** Server → client: {@code BuildPlanListener.output}. */
    public static final String OUTPUT = "output";

    /** Server → client: {@code BuildPlanListener.warn}. */
    public static final String WARN = "warn";

    /** Server → client: {@code BuildPlanListener.error} — one line of error-stream diagnostics. */
    public static final String ERROR_LINE = "error-line";

    /** Server → client, repeated, immediately before {@link #BUILDPLAN_FINISH}: one of its result's diagnostics. */
    public static final String BUILDPLAN_DIAGNOSTIC = "buildplan-diagnostic";

    /** Server → client: {@code BuildPlanListener.testClass} — one test class finished. */
    public static final String CLASS_FINISH = "class-finish";

    /** Server → client: {@code BuildPlanListener.stepFinish}. */
    public static final String TASK_FINISH = "task-finish";

    /** Server → client: {@code BuildPlanListener.planFinish} (success flag only; see {@link #BUILDPLAN_DIAGNOSTIC}). */
    public static final String BUILDPLAN_FINISH = "buildplan-finish";

    /** Server → client: {@code onModuleFinish}. */
    public static final String MODULE_FINISH = "module-finish";

    /**
     * Client-side machine output: one guard violation row of the last run ({@code jk guard -O
     * json|jsonl}), the same fields as {@code target/jk-guards.jsonl}.
     */
    public static final String GUARD_EVENT = "guard";

    /**
     * Client-side machine output: a {@code jk test} run's slowest classes and methods, once, as
     * the run settles — ranked from the {@link #CLASS_FINISH} lines it carried.
     */
    public static final String SLOWEST_TESTS = "slowest-tests";

    /** Server → client, terminal: {@code onWorkspaceFinish}. */
    public static final String WORKSPACE_FINISH = "workspace-finish";

    /**
     * Server → client: chrome timeline written under the project's {@code target/} (or override).
     * Path is absolute. Engine owns the file; clients only announce or archive.
     */
    public static final String TIMELINE = "timeline";

    /**
     * Server → client transport/control error envelope ({@code code} + {@code message}). Not the
     * result-payload {@code errors} on finish messages (those are command output).
     */
    public static final String ERROR = "error";

    public static final String ERR_REQUEST_FAILED = "request-failed";
    public static final String ERR_PROTOCOL = "protocol";
    public static final String ERR_VERSION_SKEW = "version-skew";
    /** Engine is draining; job refused. A job client starts a successor and resends. */
    public static final String ERR_SHUTTING_DOWN = "shutting-down";

    public static final String ERR_AUTH = "auth";
    /** Engine cancelled a job at a wall deadline: the job's own, or the drain deadline of a stopping engine. */
    public static final String ERR_DEADLINE = "deadline";

    /** A job waited the engine's queue-wait bound for memory and gave up; the message names the live job. */
    public static final String ERR_QUEUE_WAIT = "queue-wait";
    /** A job's estimated heap exceeds the engine's whole cap; refused at once, the message names the cap to set. */
    public static final String ERR_ENGINE_HEAP = "engine-heap";

    /** The target or the store is under the free-space floor; the message names the path and the free space. */
    public static final String ERR_DISK = "disk";
    /**
     * A build/test with the same job fingerprint is already running. Message is human text
     * like {@code Build #27 is already running}; optional {@code buildNumber}/{@code requestId}
     * fields ride alongside when known.
     */
    public static final String ERR_ALREADY_RUNNING = "already-running";

    /**
     * Server → client keep-alive while a job, or a read served inline, runs. Resets client stream
     * idle ({@code JK_STREAM_IDLE_MS}); the client's protocol reader drops the line. Interval:
     * {@code JK_ENGINE_HEARTBEAT_MS} (default 30s; {@code 0} disables).
     */
    public static final String HEARTBEAT = "heartbeat";

    /** The {@code dir} tag a single (non-workspace) plan's events carry. */
    public static final String SINGLE_PLAN_DIR = "";

    /**
     * Client → server: build forecast ({@code jk explain}). Synchronous inline burst of
     * {@link #EXPLAIN_MODULE}/{@link #EXPLAIN_TASK}/{@link #EXPLAIN_EDGE} then {@link #EXPLAIN_DONE}.
     */
    public static final String EXPLAIN_REQUEST = "explain-request";

    /** Server → client, repeated once per module: {@code TaskForecast.Module}'s identity/sizing. */
    public static final String EXPLAIN_MODULE = "explain-module";

    /** Server → client, repeated once per (module, step): a {@code TaskForecast.Module}'s step list entry. */
    public static final String EXPLAIN_TASK = "explain-task";

    /** Server → client, repeated once per dependency edge. */
    public static final String EXPLAIN_EDGE = "explain-edge";

    /**
     * Client → server: dirty-set forecast without building ({@code force}/{@code rerun} honored).
     * Synchronous; one {@link #FORECAST_ACK}.
     */
    public static final String FORECAST_REQUEST = "forecast-request";

    /** Client → server: parsed-project summary at {@code dir}; one {@link #PROJECT_INFO_ACK}. */
    public static final String PROJECT_INFO_REQUEST = "project-info-request";

    /** Server → client, terminal for {@link #PROJECT_INFO_REQUEST}. */
    public static final String PROJECT_INFO_ACK = "project-info-ack";

    /**
     * Client → server: read-only outdated deps ({@code jk outdated}); {@link #OUTDATED_PROGRESS}
     * lines, then one {@link #OUTDATED_ACK}.
     */
    public static final String OUTDATED_REQUEST = "outdated-request";

    /** Server → client: one per dependency about to be checked ({@link OutdatedProgressEvent}). */
    public static final String OUTDATED_PROGRESS = "outdated-progress";

    /** Server → client, terminal for {@link #OUTDATED_REQUEST}. */
    public static final String OUTDATED_ACK = "outdated-ack";

    /** Client → server: ranked tests ({@code jk test -f} / {@code -e}). */
    public static final String AFFECTED_TESTS_REQUEST = "affected-tests-request";

    /** Server → client, terminal for {@link #AFFECTED_TESTS_REQUEST}. */
    public static final String AFFECTED_TESTS_ACK = "affected-tests-ack";

    /** Client → server: execution plan ({@link ExecPlan}) for {@code dir}; one {@link #EXEC_PLAN_ACK}. */
    public static final String EXEC_PLAN_REQUEST = "exec-plan-request";

    /** Server → client, terminal for {@link #EXEC_PLAN_REQUEST}. */
    public static final String EXEC_PLAN_ACK = "exec-plan-ack";

    /** Client → server: named {@code jk.toml} edit; one {@link #EDIT_ACK}. */
    public static final String EDIT_REQUEST = "edit-request";

    /** Server → client, terminal for {@link #EDIT_REQUEST}. */
    public static final String EDIT_ACK = "edit-ack";

    /**
     * Client → server: freshen a network-backed catalog ({@code templates}, {@code libraries}, or
     * {@code jdks}) on demand before {@code jk new}/{@code init} (templates), {@code jk lock}/{@code
     * update} (libraries), or JDK install/update (jdks) reads the local cache. Every fetch is
     * engine-hosted and always attempted (no client-side TTL to go stale across a per-invocation
     * process). {@code url}/{@code cacheFile} override the default source/destination ({@code
     * libraries}/{@code jdks} only, for tests and power users); one {@link #FRESHEN_CATALOG_ACK}.
     *
     * <p>JDK installs themselves ride one shared path everywhere: {@code JdkService.install}
     * fetches the catalog and installs (CLI {@code jk jdk install} and MCP {@code jdk} both
     * call it). This request is the engine-hosted <em>catalog refresh</em> channel; the CLI only
     * sends it when an engine already answers — the engine is a JVM process that needs a JDK to
     * run, so this cannot be the sole path to provisioning the first JDK on a bare machine.
     */
    public static final String FRESHEN_CATALOG_REQUEST = "freshen-catalog-request";

    /** Server → client, terminal for {@link #FRESHEN_CATALOG_REQUEST}. */
    public static final String FRESHEN_CATALOG_ACK = "freshen-catalog-ack";

    /**
     * Client → server: read the layered library catalog ({@code jk library list}/{@code search},
     * wizard picker). Engine walks {@code LibraryCatalog} + cached artifact versions; one {@link
     * #CATALOG_READ_ACK}.
     */
    public static final String CATALOG_READ_REQUEST = "catalog-read-request";

    /** Server → client, terminal for {@link #CATALOG_READ_REQUEST}. */
    public static final String CATALOG_READ_ACK = "catalog-read-ack";

    /**
     * Client → server: evaluate {@code [java.deny]} against the lock ({@code jk deny}). Engine-hosted so
     * policy is never client-parsed; one {@link #DENY_CHECK_ACK}.
     */
    public static final String DENY_CHECK_REQUEST = "deny-check-request";

    /** Server → client, terminal for {@link #DENY_CHECK_REQUEST}. */
    public static final String DENY_CHECK_ACK = "deny-check-ack";

    /** Client → server: dependency tree with marker tags; one {@link #TREE_ACK}. */
    public static final String TREE_REQUEST = "tree-request";

    /** Server → client, terminal for {@link #TREE_REQUEST}. */
    public static final String TREE_ACK = "tree-ack";

    /** Client → server: why a module is in the graph; one {@link #WHY_ACK}. */
    public static final String WHY_REQUEST = "why-request";

    /** Server → client, terminal for {@link #WHY_REQUEST}. */
    public static final String WHY_ACK = "why-ack";

    /**
     * Client → server: build or read the workspace's code graph; zero or more {@link
     * #GRAPH_PROGRESS}, then one {@link #GRAPH_ACK}.
     */
    public static final String GRAPH_REQUEST = "graph-request";

    /** Server → client, one per settled file while a graph refresh runs. */
    public static final String GRAPH_PROGRESS = "graph-progress";

    /** Server → client, terminal for {@link #GRAPH_REQUEST}. */
    public static final String GRAPH_ACK = "graph-ack";

    /** Client → server: full-model generator payloads; one {@link #GENERATE_ACK}. */
    public static final String GENERATE_REQUEST = "generate-request";

    /** Server → client, terminal for {@link #GENERATE_REQUEST}. */
    public static final String GENERATE_ACK = "generate-ack";

    /** Client → server: scaffold a project ({@code jk new} / HTTP / MCP). */
    public static final String NEW_PROJECT_REQUEST = "new-project-request";

    /** Server → client, terminal for {@link #NEW_PROJECT_REQUEST}. */
    public static final String NEW_PROJECT_ACK = "new-project-ack";

    /** Client → server: the new-project form, jk's step and a template's; one {@link #NEW_PROJECT_FORM_ACK}. */
    public static final String NEW_PROJECT_FORM_REQUEST = "new-project-form-request";

    /** Server → client, terminal for {@link #NEW_PROJECT_FORM_REQUEST}. */
    public static final String NEW_PROJECT_FORM_ACK = "new-project-form-ack";

    /** Client → server: list or answer the engine's decisions ({@code jk decide}); one {@link #DECISIONS_ACK}. */
    public static final String DECISIONS_REQUEST = "decisions-request";

    /** Server → client, terminal for {@link #DECISIONS_REQUEST}. */
    public static final String DECISIONS_ACK = "decisions-ack";

    /** Client → server: lint template directories ({@code jk template lint}); one {@link #TEMPLATE_LINT_ACK}. */
    public static final String TEMPLATE_LINT_REQUEST = "template-lint-request";

    /** Server → client, terminal for {@link #TEMPLATE_LINT_REQUEST}. */
    public static final String TEMPLATE_LINT_ACK = "template-lint-ack";

    /** Client → server: plugin-declared command; one {@link #PLUGIN_VERB_ACK}. */
    public static final String PLUGIN_VERB_REQUEST = "plugin-command-request";

    /** Server → client, terminal for {@link #PLUGIN_VERB_REQUEST}. */
    public static final String PLUGIN_VERB_ACK = "plugin-command-ack";

    /** Client → server: IDE-agnostic workspace model ({@link IdeWireModel}); one {@link #IDE_MODEL_ACK}. */
    public static final String IDE_MODEL_REQUEST = "ide-model-request";

    /** Server → client, terminal for {@link #IDE_MODEL_REQUEST}. */
    public static final String IDE_MODEL_ACK = "ide-model-ack";

    /**
     * Server → client forecast: {@code dirtyDirs}, {@code lockStale}, {@code empty}, {@code errors}
     * (non-empty errors ⇒ no forecast).
     */
    public static final String FORECAST_ACK = "forecast-ack";

    /** Server → client, terminal: the explain burst is complete. */
    public static final String EXPLAIN_DONE = "explain-done";

    /**
     * Client → server: module DAG for {@code jk explain -U} ({@code dot}/{@code mermaid}); one
     * {@link #MODULE_GRAPH_ACK}.
     */
    public static final String MODULE_GRAPH_REQUEST = "module-graph-request";

    /** Server → client, terminal for {@link #MODULE_GRAPH_REQUEST}. */
    public static final String MODULE_GRAPH_ACK = "module-graph-ack";

    /** Client → server: write {@code jk-lock.toml} ({@code jk lock}). Terminal: {@link #LOCK_FINISH}. */
    public static final String LOCK_REQUEST = "lock-request";

    /** Client → server: re-resolve {@code jk-lock.toml} ({@code jk update}); same events as lock. */
    public static final String UPDATE_REQUEST = "update-request";

    /** Server → client, repeated: opens one module's event scope in a lock/update cascade. */
    public static final String LOCK_MODULE = "lock-module";

    /** Server → client, repeated: one package was resolved and recorded ({@code ResolveObserver.onPackage}). */
    public static final String LOCK_PACKAGE = "lock-package";

    /**
     * Server → client, repeated: the lock's current phase line ({@code ResolveObserver.onPhase}) —
     * the graph phase's heartbeat with its package count included, so a client with no live region
     * can show a long solve moving.
     */
    public static final String LOCK_PHASE = "lock-phase";

    /** Server → client, terminal for {@link #LOCK_REQUEST}/{@link #UPDATE_REQUEST}: cascade outcome. */
    public static final String LOCK_FINISH = "lock-finish";

    /**
     * Server → client, repeated: one declared pin {@link #UPDATE_REQUEST} rewrote (or previews), or,
     * marked available, a release past the pin's major it did not take.
     */
    public static final String UPDATE_REWRITE = "update-rewrite";

    /**
     * Server → client, repeated: one package {@link #UPDATE_REQUEST}'s relock added, removed or moved,
     * sent before that module's {@link #BUILDPLAN_FINISH}.
     */
    public static final String UPDATE_CHANGE = "update-change";

    // ---- hosted worker commands (single-plan shape; structured results as repeated messages) ----

    /**
     * Client → server: {@code jk guard freeze} — accept a rule's current new violations into the
     * baseline with a reason, or retire a removed rule's entries; one {@link #GUARD_FREEZE_ACK}.
     */
    public static final String GUARD_FREEZE_REQUEST = "guard-freeze-request";

    /** Server → client, terminal for {@link #GUARD_FREEZE_REQUEST}. */
    public static final String GUARD_FREEZE_ACK = "guard-freeze-ack";

    /**
     * Client → server: {@code jk guard test} — compile every fixture once per owning module and prove
     * each fixture-bearing rule and guard test bites; one {@link #GUARD_TEST_ACK}.
     */
    public static final String GUARD_TEST_REQUEST = "guard-test-request";

    /** Server → client, terminal for {@link #GUARD_TEST_REQUEST}. */
    public static final String GUARD_TEST_ACK = "guard-test-ack";

    /**
     * Client → server: {@code jk guard commit-msg} — judge one commit message against the workspace's
     * {@code commit} rules; one {@link #GUARD_COMMIT_MSG_ACK}.
     */
    public static final String GUARD_COMMIT_MSG_REQUEST = "guard-commit-msg-request";

    /** Server → client, terminal for {@link #GUARD_COMMIT_MSG_REQUEST}. */
    public static final String GUARD_COMMIT_MSG_ACK = "guard-commit-msg-ack";

    /**
     * Client → server: {@code jk guard docs}, the text rules that read Markdown, over the tree with no
     * build; one {@link #GUARD_DOCS_ACK}.
     */
    public static final String GUARD_DOCS_REQUEST = "guard-docs-request";

    /** Server → client, terminal for {@link #GUARD_DOCS_REQUEST}. */
    public static final String GUARD_DOCS_ACK = "guard-docs-ack";

    /**
     * Client → server: {@code jk guard explain} — one rule's card, the catalog, or a kind's schema;
     * an inline read that never plans a build. One {@link #GUARD_EXPLAIN_ACK}.
     */
    public static final String GUARD_EXPLAIN_REQUEST = "guard-explain-request";

    /** Server → client, terminal for {@link #GUARD_EXPLAIN_REQUEST}. */
    public static final String GUARD_EXPLAIN_ACK = "guard-explain-ack";

    /** Client → server: OSV scan ({@code jk audit}). Findings stream as {@link #AUDIT_FINDING}. */
    public static final String AUDIT_REQUEST = "audit-request";

    /** Server → client, repeated: one OSV finding, streamed as the audit worker reports it. */
    public static final String AUDIT_FINDING = "audit-finding";

    /** Client → server: format sources ({@code jk format}); per-file {@link #FORMAT_FILE}. */
    public static final String FORMAT_REQUEST = "format-request";

    /** Server → client, repeated: one file's format result ({@code changed}/{@code clean}/{@code error}). */
    public static final String FORMAT_FILE = "format-file";

    /** Client → server: Maven/Gradle → {@code jk.toml} ({@code jk import}). */
    public static final String IMPORT_REQUEST = "import-request";

    /** Server → client, repeated: one import progress note ({@code kind} = {@code wrote}/{@code note}). */
    public static final String IMPORT_NOTE = "import-note";

    /** {@code jk node list -O jsonl}: one Node.js install ({@code version}, {@code source}, {@code home}). */
    public static final String NODE_LIST = "node-list";

    /** {@code jk node list-remote -O jsonl}: one release ({@code version}, {@code lts}, {@code npm}). */
    public static final String NODE_REMOTE = "node-remote";

    /** {@code jk node install -O jsonl}: the install ({@code version}, {@code home}, {@code source}). */
    public static final String NODE_INSTALLED = "node-provisioned";

    /** {@code jk node uninstall -O jsonl}: the removed install ({@code version}, {@code home}). */
    public static final String NODE_UNINSTALLED = "node-removed";

    /** {@code jk node which -O jsonl}: the project's Node.js ({@code version}, {@code node}, {@code source}). */
    public static final String NODE_WHICH = "node-which";

    /** {@code jk node pin -O jsonl}: the written pin ({@code manifest}, {@code spec}). */
    public static final String NODE_PINNED = "node-pinned";

    /** {@code jk node verify -O jsonl}: one checked install ({@code version}, {@code ok}, {@code detail}). */
    public static final String NODE_VERIFY = "node-verify";

    /** {@code jk node update -O jsonl}: the pin against the newest of its major. */
    public static final String NODE_UPDATE = "node-update";

    /** Client → server: provision Maven/Gradle ({@code jk mvn}/{@code jk gradle}). */
    public static final String PROVISION_REQUEST = "provision-request";

    /** Server → client during {@link #PROVISION_REQUEST}: a download's bytes, then the unpack. */
    public static final String PROVISION_PROGRESS = "provision-progress";

    /** Server → client, terminal for {@link #PROVISION_REQUEST}: the provisioned tool's bin path. */
    public static final String PROVISION_RESULT = "provision-result";

    /** Client → server: journal a finished {@code jk mvn} run from the spy's event file ({@code dir} is the project). */
    public static final String MVN_RESULTS_REQUEST = "mvn-results-request";

    /** Server → client, terminal for {@link #MVN_RESULTS_REQUEST}: the report path, or the failure. */
    public static final String MVN_RESULTS_RESULT = "mvn-results-result";

    // ---- hosted plan commands ------------------------------------------------------------------

    /** Client → server: materialize a git checkout for {@code jk install <git-url>}. */
    public static final String GIT_FETCH_REQUEST = "git-fetch-request";

    // ---- hosted long-tail commands -----------------------------------------------------------------

    /** Client → server: resolve a Maven CLI tool ({@code jk tool install|run}). */
    public static final String TOOL_RESOLVE_REQUEST = "tool-resolve-request";

    /**
     * Client → server: cache maintenance ({@code prune}/{@code purge}/{@code sweep}/{@code clear})
     * at an idle boundary under {@code .prune.lock}; may emit {@link #PRUNE_WAIT} first.
     */
    public static final String CACHE_PRUNE_REQUEST = "cache-prune-request";

    /**
     * Client → server: cache/store inventory ({@code usage}, {@code store-usage}, {@code
     * repo-search}, {@code repo-refresh}, {@code wipe-store}, {@code workers}, {@code drop-workers});
     * one {@link #CACHE_INVENTORY_ACK}.
     */
    public static final String CACHE_INVENTORY_REQUEST = "cache-inventory-request";

    /** Server → client, terminal for {@link #CACHE_INVENTORY_REQUEST}. */
    public static final String CACHE_INVENTORY_ACK = "cache-inventory-ack";

    /**
     * Client → server: prepare a script/jar for {@code jk tool run} (header parse, deps, compile);
     * client keeps the exec that owns the terminal.
     */
    public static final String SCRIPT_PREPARE_REQUEST = "script-prepare-request";

    /**
     * Server → client, before the plan burst of a {@link #CACHE_PRUNE_REQUEST}: the operation is
     * queued behind in-flight work — {@code plans} in-engine plans ({@code 0} with {@code
     * external=true} means another process's prune holds {@code .prune.lock}).
     */
    public static final String PRUNE_WAIT = "prune-wait";

    // ---- build-history journal ({@code jk history}) --------------------------------
    // The engine owns the journal on disk; the thin CLI reaches it only over these RPCs. Responses
    // are flat JSONL lines (one object per line, scalar fields) so the CLI renders them with the
    // Jsonl helpers it already has — it never parses nested JSON.

    /** Client → server: list journal entries (newest first, up to {@code limit}). */
    public static final String HISTORY_LIST_REQUEST = "history-list-request";

    /** Client → server: the full detail of one entry by {@code id}. */
    public static final String HISTORY_SHOW_REQUEST = "history-show-request";

    /** Client → server: delete one entry by {@code id}. */
    public static final String HISTORY_DELETE_REQUEST = "history-delete-request";

    /** Server → client, repeated for {@code HISTORY_LIST}: one entry's flat summary. */
    public static final String HISTORY_ENTRY = "history-entry";

    /** Server → client, once for {@code HISTORY_SHOW}: the entry's flat scalar header. */
    public static final String HISTORY_RECORD = "history-record";

    /** Server → client, repeated for {@code HISTORY_SHOW}: one module row. */
    public static final String HISTORY_MODULE = "history-module";

    /** Server → client, repeated for {@code HISTORY_SHOW}: one step row. */
    public static final String HISTORY_TASK = "history-task";

    /** Server → client, repeated for {@code HISTORY_SHOW}: one diagnostic row. */
    public static final String HISTORY_DIAG = "history-diag";

    /** Server → client: terminal for a list/show stream ({@code count} entries/rows emitted). */
    public static final String HISTORY_DONE = "history-done";

    /** Server → client: terminal for a delete ({@code deleted} true/false). */
    public static final String HISTORY_DELETED = "history-deleted";

    // ---- running build metrics ({@code jk status}) ----------------------------------
    // Aggregates (count/total/min/max/avg per outcome) the engine folds at every build/test finish:
    // global, per project, per step, and per project per step — same flat-JSONL discipline as
    // the history RPCs.

    /** Client → server: stream aggregate rows; optional {@code dir} filters project-tier rows. */
    public static final String METRICS_REQUEST = "metrics-request";

    /** Server → client, repeated: one aggregate row ({@code scope} names its tier). */
    public static final String METRICS_ENTRY = "metrics-entry";

    /** Server → client: terminal for a metrics stream ({@code count} rows emitted). */
    public static final String METRICS_DONE = "metrics-done";

    // ---- the savings ledger ({@code jk stats}) ---------------------------------------
    // What the cache, the code graph and the guards saved over a period, added up from the journal.

    /** Client → server: stream the savings rows for the runs and actions since {@code since}. */
    public static final String STATS_REQUEST = "stats-request";

    /** Server → client, repeated: one savings row, {@code scope} {@code all} first, then each project. */
    public static final String STATS = "stats";

    /** Server → client: terminal for a stats stream ({@code count} rows emitted). */
    public static final String STATS_DONE = "stats-done";

    /** Frozen handshake version. Add fields freely; never rename/retype/remove. */
    public static final int PROTOCOL = 1;

    /** The {@code "type"} discriminator of a decoded message, or {@code null} if absent/malformed. */
    public static @Nullable String typeOf(String json) {
        return ProtoLifecycle.typeOf(json);
    }

    static String quoteArray(List<String> values) {
        return Jsonl.array(values);
    }
}
