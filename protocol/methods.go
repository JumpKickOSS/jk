package protocol

// Contract is one of the three wire contracts.
type Contract string

// The contracts.
const (
	ContractClient Contract = "client"
	ContractPack   Contract = "pack"
	ContractWorker Contract = "worker"
)

// Party is a side of a connection.
type Party string

// The parties.
const (
	PartyClient Party = "client"
	PartyJkd    Party = "jkd"
	PartyPack   Party = "pack"
	PartyWorker Party = "worker"
)

// Peer returns the other side of a contract from p.
func (c Contract) Peer(p Party) Party {
	if p != PartyJkd {
		return PartyJkd
	}
	switch c {
	case ContractClient:
		return PartyClient
	case ContractPack:
		return PartyPack
	default:
		return PartyWorker
	}
}

// Method describes one method of a contract.
type Method struct {
	Name         string
	Contract     Contract
	From         []Party // who sends it
	Notification bool
	Params       string // schema reference of the params
	Result       string // schema reference of the result; empty for a notification
	Summary      string
	// NewParams and NewResult return a pointer to a zero Go value of the params and result.
	NewParams func() any
	NewResult func() any
}

// SentBy reports whether p may send the method.
func (m Method) SentBy(p Party) bool {
	for _, f := range m.From {
		if f == p {
			return true
		}
	}
	return false
}

const (
	sEnv     = "envelope.schema.json"
	sSession = "client-session.schema.json"
	sJob     = "client-job.schema.json"
	sEvents  = "client-events.schema.json"
	sProject = "client-project.schema.json"
	sPrompt  = "client-prompt.schema.json"
	sHistory = "client-history.schema.json"
	sCode    = "client-graph.schema.json"
	sPack    = "pack-describe.schema.json"
	sTool    = "pack-toolchain.schema.json"
	sResolve = "pack-resolve.schema.json"
	sPlan    = "pack-plan.schema.json"
	sTest    = "pack-test.schema.json"
	sGraph   = "pack-graph.schema.json"
	sWorker  = "worker.schema.json"
	sDeps    = "deps.schema.json"
	sAgents  = "client-agents.schema.json"
	sOps     = "client-ops.schema.json"
	sLife    = "project.schema.json"
	sIde     = "ide.schema.json"
)

func def(file, name string) string { return file + "#/$defs/" + name }

func newOf[T any]() func() any { return func() any { return new(T) } }

var (
	fromClient = []Party{PartyClient}
	fromJkd    = []Party{PartyJkd}
	fromPack   = []Party{PartyPack}
	fromWorker = []Party{PartyWorker}
)

func cancelMethod(c Contract) Method {
	return Method{
		Name: "$/cancel", Contract: c, From: []Party{PartyJkd, c.Peer(PartyJkd)}, Notification: true,
		Params: def(sEnv, "CancelParams"), Summary: "Cancel the request with this id.",
		NewParams: newOf[cancelParams](),
	}
}

type cancelParams struct {
	ID any `json:"id"`
}

// Methods is every method of the three contracts.
var Methods = []Method{
	// ---- client ----
	{Name: "hello", Contract: ContractClient, From: fromClient,
		Params: def(sSession, "HelloParams"), Result: def(sSession, "HelloResult"),
		Summary:   "First on every connection: versions, purpose, capabilities.",
		NewParams: newOf[HelloParams](), NewResult: newOf[HelloResult]()},
	{Name: "ping", Contract: ContractClient, From: []Party{PartyClient, PartyJkd},
		Params: def(sSession, "PingParams"), Result: def(sSession, "PingResult"),
		Summary:   "Liveness.",
		NewParams: newOf[PingParams](), NewResult: newOf[PingResult]()},
	{Name: "daemon/status", Contract: ContractClient, From: fromClient,
		Params: def(sSession, "StatusParams"), Result: def(sSession, "StatusResult"),
		Summary:   "The daemon's vitals and its jobs.",
		NewParams: newOf[StatusParams](), NewResult: newOf[StatusResult]()},
	{Name: "daemon/shutdown", Contract: ContractClient, From: fromClient,
		Params: def(sSession, "ShutdownParams"), Result: def(sSession, "ShutdownResult"),
		Summary:   "Drain (finish running jobs, refuse new) or stop now.",
		NewParams: newOf[ShutdownParams](), NewResult: newOf[ShutdownResult]()},
	{Name: "daemon/update", Contract: ContractClient, From: fromClient,
		Params: def(sSession, "UpdateParams"), Result: def(sSession, "UpdateResult"),
		Summary:   "Update jk now for a project of a newer form: stage a release that writes it, swap it in when no job runs.",
		NewParams: newOf[UpdateParams](), NewResult: newOf[UpdateResult]()},
	{Name: MethodProgress, Contract: ContractClient, From: fromJkd, Notification: true,
		Params:    def(sSession, "ProgressParams"),
		Summary:   "A fetch's progress while jkd serves a request that is not a job (a pack's files, a runtime, a toolchain).",
		NewParams: newOf[ProgressParams]()},
	{Name: "job/submit", Contract: ContractClient, From: fromClient,
		Params: def(sJob, "SubmitParams"), Result: def(sJob, "JobOutcome"),
		Summary:   "Start a job; open until it settles (unless detached), its events arrive first.",
		NewParams: newOf[SubmitParams](), NewResult: newOf[JobOutcome]()},
	{Name: "job/attach", Contract: ContractClient, From: fromClient,
		Params: def(sJob, "AttachParams"), Result: def(sJob, "JobOutcome"),
		Summary:   "Watch an existing job: its events from fromSeq, then its outcome.",
		NewParams: newOf[AttachParams](), NewResult: newOf[JobOutcome]()},
	{Name: "job/cancel", Contract: ContractClient, From: fromClient,
		Params: def(sJob, "CancelParams"), Result: def(sJob, "CancelResult"),
		Summary:   "Cancel a job by id, or every live job under a directory.",
		NewParams: newOf[CancelParams](), NewResult: newOf[CancelResult]()},
	{Name: "job/suspend", Contract: ContractClient, From: fromClient,
		Params: def(sJob, "ControlParams"), Result: def(sJob, "ControlResult"),
		Summary:   "Stop a job's processes (Ctrl-Z).",
		NewParams: newOf[ControlParams](), NewResult: newOf[ControlResult]()},
	{Name: "job/resume", Contract: ContractClient, From: fromClient,
		Params: def(sJob, "ControlParams"), Result: def(sJob, "ControlResult"),
		Summary:   "Continue a suspended job (fg).",
		NewParams: newOf[ControlParams](), NewResult: newOf[ControlResult]()},
	{Name: MethodJobEvent, Contract: ContractClient, From: fromJkd, Notification: true,
		Params:    def(sEvents, "JobEvent"),
		Summary:   "One event of a job's stream.",
		NewParams: newOf[jobEventHolder]()},
	{Name: "deps/tree", Contract: ContractClient, From: fromClient,
		Params: def(sDeps, "DepsParams"), Result: def(sDeps, "DepsResult"),
		Summary:   "The resolved dependency tree of a project's members.",
		NewParams: newOf[DepsParams](), NewResult: newOf[DepsResult]()},
	{Name: "deps/why", Contract: ContractClient, From: fromClient,
		Params: def(sDeps, "DepsParams"), Result: def(sDeps, "DepsResult"),
		Summary:   "Every path from a member to a package, and why it has its version.",
		NewParams: newOf[DepsParams](), NewResult: newOf[DepsResult]()},
	{Name: "deps/outdated", Contract: ContractClient, From: fromClient,
		Params: def(sDeps, "DepsParams"), Result: def(sDeps, "DepsResult"),
		Summary:   "The packages with a newer version than the one resolved.",
		NewParams: newOf[DepsParams](), NewResult: newOf[DepsResult]()},
	{Name: "deps/edit", Contract: ContractClient, From: fromClient,
		Params: def(sDeps, "DepsEditParams"), Result: def(sDeps, "DepsEditResult"),
		Summary:   "Declare or remove dependencies in a member's manifest (jkd writes the pack's edits).",
		NewParams: newOf[DepsEditParams](), NewResult: newOf[DepsEditResult]()},
	{Name: "project/templates", Contract: ContractClient, From: fromClient,
		Params: def(sLife, "TemplatesParams"), Result: def(sLife, "TemplatesResult"),
		Summary:   "The templates the packs ship, each with the pack that renders it.",
		NewParams: newOf[TemplatesParams](), NewResult: newOf[TemplatesResult]()},
	{Name: "project/new", Contract: ContractClient, From: fromClient,
		Params: def(sLife, "NewProjectParams"), Result: def(sLife, "NewProjectResult"),
		Summary:   "Make a project from a pack's template; inside a workspace, list it as a member.",
		NewParams: newOf[NewProjectParams](), NewResult: newOf[NewProjectResult]()},
	{Name: "project/lint", Contract: ContractClient, From: fromClient,
		Params: def(sLife, "TemplateLintParams"), Result: def(sLife, "TemplateLintResult"),
		Summary:   "Check template sources as the pack's catalogue does.",
		NewParams: newOf[TemplateLintParams](), NewResult: newOf[TemplateLintResult]()},
	{Name: "project/import", Contract: ContractClient, From: fromClient,
		Params: def(sLife, "ImportParams"), Result: def(sLife, "ImportResult"),
		Summary:   "Write jk.toml from another build tool's files (the pack that gives the file the role import).",
		NewParams: newOf[ImportParams](), NewResult: newOf[ImportResult]()},
	{Name: "ide/model", Contract: ContractClient, From: fromClient,
		Params: def(sIde, "IdeModelParams"), Result: def(sIde, "IdeModelResult"),
		Summary:   "The packs' IDE models of a workspace after a sync (and the IDE files they write when asked).",
		NewParams: newOf[IdeModelParams](), NewResult: newOf[IdeModelResult]()},
	{Name: "deps/sync", Contract: ContractClient, From: fromClient,
		Params: def(sIde, "SyncParams"), Result: def(sIde, "SyncResult"),
		Summary:   "Freshen the lock and lay every resolved package file down on this machine.",
		NewParams: newOf[SyncParams](), NewResult: newOf[SyncResult]()},
	{Name: "project/export", Contract: ContractClient, From: fromClient,
		Params: def(sExport, "ExportParams"), Result: def(sExport, "ExportResult"),
		Summary:   "Write the project's model out in another build tool's format (the pack's word); jkd writes the files.",
		NewParams: newOf[ExportParams](), NewResult: newOf[ExportResult]()},
	{Name: "agents/setup", Contract: ContractClient, From: fromClient,
		Params: def(sAgents, "AgentsSetupParams"), Result: def(sAgents, "AgentsSetupResult"),
		Summary:   "Wire coding agents to a project: AGENTS.md, each agent's MCP registration, hook and rules (jkd writes them).",
		NewParams: newOf[AgentsSetupParams](), NewResult: newOf[AgentsSetupResult]()},
	{Name: "agents/skill", Contract: ContractClient, From: fromClient,
		Params: def(sAgents, "AgentsSkillParams"), Result: def(sAgents, "AgentsSkillResult"),
		Summary:   "The skill: its core page or one topic, and every topic.",
		NewParams: newOf[AgentsSkillParams](), NewResult: newOf[AgentsSkillResult]()},
	{Name: "agents/verdict", Contract: ContractClient, From: fromClient,
		Params: def(sAgents, "AgentsVerdictParams"), Result: def(sAgents, "AgentsVerdictResult"),
		Summary:   "A settled job's verdict as an agent in a shell reads it.",
		NewParams: newOf[AgentsVerdictParams](), NewResult: newOf[AgentsVerdictResult]()},
	{Name: "tool/resolve", Contract: ContractClient, From: fromClient,
		Params: def(sResolve, "ToolResolveParams"), Result: def(sResolve, "ToolResolveResult"),
		Summary:   "A tool by the spec the user wrote (jkx, jk tool), resolved to a program by the pack that claims it.",
		NewParams: newOf[ToolResolveParams](), NewResult: newOf[ToolResolveResult]()},
	{Name: "workspace/clean", Contract: ContractClient, From: fromClient,
		Params: def(sOps, "CleanParams"), Result: def(sOps, "CleanResult"),
		Summary:   "Remove a workspace's build outputs (between its jobs).",
		NewParams: newOf[CleanParams](), NewResult: newOf[CleanResult]()},
	{Name: "workspace/group", Contract: ContractClient, From: fromClient,
		Params: def(sOps, "GroupParams"), Result: def(sOps, "GroupResult"),
		Summary:   "A group root's members: what a verb run there runs, one job each, and what it leaves out and why.",
		NewParams: newOf[GroupParams](), NewResult: newOf[GroupResult]()},
	{Name: "storage/usage", Contract: ContractClient, From: fromClient,
		Params: def(sOps, "StorageParams"), Result: def(sOps, "StorageResult"),
		Summary:   "The size of each part of jkd's state under the jk home.",
		NewParams: newOf[StorageParams](), NewResult: newOf[StorageResult]()},
	{Name: "storage/clean", Contract: ContractClient, From: fromClient,
		Params: def(sOps, "StorageCleanParams"), Result: def(sOps, "StorageCleanResult"),
		Summary:   "Run the cache's retention now, or empty the caches.",
		NewParams: newOf[StorageCleanParams](), NewResult: newOf[StorageCleanResult]()},
	{Name: "toolchains/list", Contract: ContractClient, From: fromClient,
		Params: def(sOps, "ToolchainsParams"), Result: def(sOps, "ToolchainsResult"),
		Summary:   "The toolchain kinds, the installs jkd knows, and a project's pins.",
		NewParams: newOf[ToolchainsParams](), NewResult: newOf[ToolchainsResult]()},
	{Name: "toolchains/install", Contract: ContractClient, From: fromClient,
		Params: def(sOps, "ToolchainsParams"), Result: def(sOps, "ToolchainsResult"),
		Summary:   "Ensure an install satisfying a request: the installed one, else a verified download into jk's store.",
		NewParams: newOf[ToolchainsParams](), NewResult: newOf[ToolchainsResult]()},
	{Name: "toolchains/uninstall", Contract: ContractClient, From: fromClient,
		Params: def(sOps, "ToolchainsParams"), Result: def(sOps, "ToolchainsResult"),
		Summary:   "Remove installs from jk's store.",
		NewParams: newOf[ToolchainsParams](), NewResult: newOf[ToolchainsResult]()},
	{Name: "toolchains/verify", Contract: ContractClient, From: fromClient,
		Params: def(sOps, "ToolchainsParams"), Result: def(sOps, "ToolchainsResult"),
		Summary:   "Check jk's installs (and a project's pins) against what was installed.",
		NewParams: newOf[ToolchainsParams](), NewResult: newOf[ToolchainsResult]()},
	{Name: "toolchains/pin", Contract: ContractClient, From: fromClient,
		Params: def(sOps, "ToolchainsParams"), Result: def(sOps, "ToolchainsResult"),
		Summary:   "Write (or remove) a toolchain pin in a project's lock.",
		NewParams: newOf[ToolchainsParams](), NewResult: newOf[ToolchainsResult]()},
	{Name: "build/explain", Contract: ContractClient, From: fromClient,
		Params: def(sOps, "ExplainParams"), Result: def(sOps, "ExplainResult"),
		Summary:   "Why each step of a run ran or was a cache hit: what its key's inputs changed from.",
		NewParams: newOf[ExplainParams](), NewResult: newOf[ExplainResult]()},
	{Name: "build/affected", Contract: ContractClient, From: fromClient,
		Params: def(sOps, "AffectedParams"), Result: def(sOps, "AffectedResult"),
		Summary:   "The members and tests a change reaches, from the build graph and the code graph.",
		NewParams: newOf[AffectedParams](), NewResult: newOf[AffectedResult]()},
	{Name: "project/info", Contract: ContractClient, From: fromClient,
		Params: def(sProject, "ProjectInfoParams"), Result: def(sProject, "ProjectInfo"),
		Summary:   "The parsed project: neutral fields plus per-pack sections.",
		NewParams: newOf[ProjectInfoParams](), NewResult: newOf[ProjectInfo]()},
	{Name: "history/list", Contract: ContractClient, From: fromClient,
		Params: def(sHistory, "HistoryListParams"), Result: def(sHistory, "HistoryListResult"),
		Summary:   "Runs newest first, a page at a time, filtered.",
		NewParams: newOf[HistoryListParams](), NewResult: newOf[HistoryListResult]()},
	{Name: "history/get", Contract: ContractClient, From: fromClient,
		Params: def(sHistory, "HistoryGetParams"), Result: def(sHistory, "RunRecord"),
		Summary:   "One run's record, by directory and build number or by job id.",
		NewParams: newOf[HistoryGetParams](), NewResult: newOf[RunRecord]()},
	{Name: "history/details", Contract: ContractClient, From: fromClient,
		Params: def(sHistory, "HistoryDetailsParams"), Result: def(sHistory, "HistoryDetailsResult"),
		Summary:   "A page of a run's details transcript, from its newest end.",
		NewParams: newOf[HistoryDetailsParams](), NewResult: newOf[HistoryDetailsResult]()},
	{Name: "history/last", Contract: ContractClient, From: fromClient,
		Params: def(sHistory, "HistoryLastParams"), Result: def(sHistory, "HistoryLastResult"),
		Summary:   "The newest settled run of a workspace matching a filter.",
		NewParams: newOf[HistoryLastParams](), NewResult: newOf[HistoryLastResult]()},
	{Name: "tests/flaky", Contract: ContractClient, From: fromClient,
		Params: def(sHistory, "TestsFlakyParams"), Result: def(sHistory, "TestsFlakyResult"),
		Summary:   "The workspace's flaky tests from their recent outcomes.",
		NewParams: newOf[TestsFlakyParams](), NewResult: newOf[TestsFlakyResult]()},
	{Name: "tests/quarantine", Contract: ContractClient, From: fromClient,
		Params: def(sHistory, "TestsQuarantineParams"), Result: def(sHistory, "TestsQuarantineResult"),
		Summary:   "Track a quarantined test under an issue, or release it from quarantine.",
		NewParams: newOf[TestsQuarantineParams](), NewResult: newOf[TestsQuarantineResult]()},
	{Name: "tests/slowest", Contract: ContractClient, From: fromClient,
		Params: def(sHistory, "TestsSlowestParams"), Result: def(sHistory, "TestsSlowestResult"),
		Summary:   "The workspace's slowest tests by median recent wall.",
		NewParams: newOf[TestsSlowestParams](), NewResult: newOf[TestsSlowestResult]()},
	{Name: "steps/slowest", Contract: ContractClient, From: fromClient,
		Params: def(sHistory, "StepsSlowestParams"), Result: def(sHistory, "StepsSlowestResult"),
		Summary:   "The workspace's slowest steps by median recent wall.",
		NewParams: newOf[StepsSlowestParams](), NewResult: newOf[StepsSlowestResult]()},
	{Name: "graph/usages", Contract: ContractClient, From: fromClient,
		Params: def(sCode, "GraphUsagesParams"), Result: def(sCode, "GraphUsagesResult"),
		Summary:   "Every use of a symbol or anchor, with an honest complete flag.",
		NewParams: newOf[GraphUsagesParams](), NewResult: newOf[GraphUsagesResult]()},
	{Name: "graph/find", Contract: ContractClient, From: fromClient,
		Params: def(sCode, "GraphFindParams"), Result: def(sCode, "GraphFindResult"),
		Summary:   "Declarations and anchors whose name matches a glob.",
		NewParams: newOf[GraphFindParams](), NewResult: newOf[GraphFindResult]()},
	{Name: "graph/outline", Contract: ContractClient, From: fromClient,
		Params: def(sCode, "GraphOutlineParams"), Result: def(sCode, "GraphOutlineResult"),
		Summary:   "A file's declarations, nested, and the anchors it names.",
		NewParams: newOf[GraphOutlineParams](), NewResult: newOf[GraphOutlineResult]()},
	{Name: "graph/impact", Contract: ContractClient, From: fromClient,
		Params: def(sCode, "GraphImpactParams"), Result: def(sCode, "GraphImpactResult"),
		Summary:   "Everything that depends, transitively, on the symbols or files named.",
		NewParams: newOf[GraphImpactParams](), NewResult: newOf[GraphImpactResult]()},
	{Name: "graph/status", Contract: ContractClient, From: fromClient,
		Params: def(sCode, "GraphStatusParams"), Result: def(sCode, "GraphStatusResult"),
		Summary:   "The workspace's graph: size, tiers, last index and refresh.",
		NewParams: newOf[GraphStatusParams](), NewResult: newOf[GraphStatusResult]()},
	{Name: "env/ask", Contract: ContractClient, From: fromJkd,
		Params: def(sPrompt, "EnvAskParams"), Result: def(sPrompt, "EnvAskResult"),
		Summary:   "Ask the submitting client for environment variables a job's process read.",
		NewParams: newOf[EnvAskParams](), NewResult: newOf[EnvAskResult]()},
	cancelMethod(ContractClient),

	// ---- pack ----
	{Name: "pack/describe", Contract: ContractPack, From: fromJkd,
		Params: def(sPack, "DescribeParams"), Result: def(sPack, "Descriptor"),
		Summary:   "First on the pipe: the pack's descriptor.",
		NewParams: newOf[DescribeParams](), NewResult: newOf[Descriptor]()},
	{Name: "toolchain/discover", Contract: ContractPack, From: fromJkd,
		Params: def(sTool, "DiscoverParams"), Result: def(sTool, "DiscoverResult"),
		Summary:   "Where installs of a toolchain kind may be on this machine.",
		NewParams: newOf[DiscoverParams](), NewResult: newOf[DiscoverResult]()},
	{Name: "toolchain/inspect", Contract: ContractPack, From: fromJkd,
		Params: def(sTool, "InspectParams"), Result: def(sTool, "InspectResult"),
		Summary:   "Identify toolchain installs.",
		NewParams: newOf[InspectParams](), NewResult: newOf[InspectResult]()},
	{Name: "toolchain/select", Contract: ContractPack, From: fromJkd,
		Params: def(sTool, "SelectParams"), Result: def(sTool, "SelectResult"),
		Summary:   "Turn a member's toolchain request into a pin: an install, or a download.",
		NewParams: newOf[SelectParams](), NewResult: newOf[SelectResult]()},
	{Name: "toolchain/catalog", Contract: ContractPack, From: fromJkd,
		Params: def(sTool, "CatalogParams"), Result: def(sTool, "CatalogResult"),
		Summary:   "A kind's downloadable builds in jkd's catalog format, translated by the pack from its upstream feed.",
		NewParams: newOf[CatalogParams](), NewResult: newOf[CatalogResult](),
	},
	{Name: "member/read", Contract: ContractPack, From: fromJkd,
		Params: def(sResolve, "MemberReadParams"), Result: def(sResolve, "MemberReadResult"),
		Summary:   "A member's neutral facts from its manifest tables and native files.",
		NewParams: newOf[MemberReadParams](), NewResult: newOf[MemberReadResult]()},
	{Name: "workspace/members", Contract: ContractPack, From: fromJkd,
		Params: def(sResolve, "WorkspaceMembersParams"), Result: def(sResolve, "WorkspaceMembersResult"),
		Summary:   "The members a native workspace file names, for a workspace with no jk.toml.",
		NewParams: newOf[WorkspaceMembersParams](), NewResult: newOf[WorkspaceMembersResult]()},
	{Name: "tool/resolve", Contract: ContractPack, From: fromJkd,
		Params: def(sResolve, "ToolResolveParams"), Result: def(sResolve, "ToolResolveResult"),
		Summary:   "A tool by the spec the user wrote, resolved to a program (or not claimed).",
		NewParams: newOf[ToolResolveParams](), NewResult: newOf[ToolResolveResult]()},
	{Name: "deps/resolve", Contract: ContractPack, From: fromJkd,
		Params: def(sResolve, "ResolveParams"), Result: def(sResolve, "ResolveResult"),
		Summary:   "Resolve (own) or read the native lock (lock adapter).",
		NewParams: newOf[ResolveParams](), NewResult: newOf[ResolveResult]()},
	{Name: "fetch/get", Contract: ContractPack, From: fromPack,
		Params: def(sResolve, "FetchParams"), Result: def(sResolve, "FetchResult"),
		Summary:   "A document a resolution reads, fetched by jkd under its credentials, proxies and offline setting.",
		NewParams: newOf[FetchParams](), NewResult: newOf[FetchResult]()},
	{Name: "fetch/put", Contract: ContractPack, From: fromPack,
		Params: def(sResolve, "PutParams"), Result: def(sResolve, "PutResult"),
		Summary:   "A file a publish sends, uploaded by jkd under its credentials, proxies and offline setting.",
		NewParams: newOf[PutParams](), NewResult: newOf[PutResult]()},
	{Name: "trust/plugins", Contract: ContractPack, From: fromPack,
		Params: def(sResolve, "TrustPluginsParams"), Result: def(sResolve, "TrustPluginsResult"),
		Summary:   "The user's plugin trust list, checked and read by jkd: a pack runs a third-party build plugin only if it is listed, and never reads the file itself.",
		NewParams: newOf[TrustPluginsParams](), NewResult: newOf[TrustPluginsResult]()},
	{Name: "creds/lookup", Contract: ContractPack, From: fromJkd,
		Params: def(sResolve, "CredsLookupParams"), Result: def(sResolve, "CredsLookupResult"),
		Summary:   "The login a registry request needs when jkd's store holds none, from where the pack's ecosystem keeps logins (optional: the descriptor lists it).",
		NewParams: newOf[CredsLookupParams](), NewResult: newOf[CredsLookupResult]()},
	{Name: "creds/login", Contract: ContractPack, From: fromPack,
		Params: def(sResolve, "CredsLoginParams"), Result: def(sResolve, "CredsLookupResult"),
		Summary:   "The login jkd sends a registry, for a client of the pack's that opens it while the pack plans.",
		NewParams: newOf[CredsLoginParams](), NewResult: newOf[CredsLookupResult]()},
	{Name: "creds/forge", Contract: ContractPack, From: fromPack,
		Params: def(sResolve, "CredsForgeParams"), Result: def(sResolve, "CredsLookupResult"),
		Summary:   "The token jkd holds for a git forge, for a package registry the forge runs.",
		NewParams: newOf[CredsForgeParams](), NewResult: newOf[CredsLookupResult]()},
	{Name: "job/env", Contract: ContractPack, From: fromPack,
		Params: def(sResolve, "JobEnvParams"), Result: def(sResolve, "JobEnvResult"),
		Summary:   "Variables of the environment of the job a pack's request serves, by name or all of them.",
		NewParams: newOf[JobEnvParams](), NewResult: newOf[JobEnvResult]()},
	{Name: "deps/tree", Contract: ContractPack, From: fromJkd,
		Params: def(sDeps, "DepsParams"), Result: def(sDeps, "DepsResult"),
		Summary:   "The resolved dependency tree of members (optional: the descriptor lists it).",
		NewParams: newOf[DepsParams](), NewResult: newOf[DepsResult]()},
	{Name: "deps/why", Contract: ContractPack, From: fromJkd,
		Params: def(sDeps, "DepsParams"), Result: def(sDeps, "DepsResult"),
		Summary:   "Every path from a member to a package, and why it has its version.",
		NewParams: newOf[DepsParams](), NewResult: newOf[DepsResult]()},
	{Name: "deps/outdated", Contract: ContractPack, From: fromJkd,
		Params: def(sDeps, "DepsParams"), Result: def(sDeps, "DepsResult"),
		Summary:   "The packages with a newer version than the one resolved.",
		NewParams: newOf[DepsParams](), NewResult: newOf[DepsResult]()},
	{Name: "deps/edit", Contract: ContractPack, From: fromJkd,
		Params: def(sDeps, "DepsEditParams"), Result: def(sDeps, "DepsEditResult"),
		Summary:   "Declare or remove dependencies in a member's manifest (jkd writes the pack's edits).",
		NewParams: newOf[DepsEditParams](), NewResult: newOf[DepsEditResult]()},
	{Name: "project/templates", Contract: ContractPack, From: fromJkd,
		Params: def(sLife, "TemplatesParams"), Result: def(sLife, "TemplatesResult"),
		Summary:   "The templates the packs ship, each with the pack that renders it.",
		NewParams: newOf[TemplatesParams](), NewResult: newOf[TemplatesResult]()},
	{Name: "project/new", Contract: ContractPack, From: fromJkd,
		Params: def(sLife, "NewProjectParams"), Result: def(sLife, "NewProjectResult"),
		Summary:   "Make a project from a pack's template; inside a workspace, list it as a member.",
		NewParams: newOf[NewProjectParams](), NewResult: newOf[NewProjectResult]()},
	{Name: "project/lint", Contract: ContractPack, From: fromJkd,
		Params: def(sLife, "TemplateLintParams"), Result: def(sLife, "TemplateLintResult"),
		Summary:   "Check template sources as the pack's catalogue does.",
		NewParams: newOf[TemplateLintParams](), NewResult: newOf[TemplateLintResult]()},
	{Name: "project/import", Contract: ContractPack, From: fromJkd,
		Params: def(sLife, "ImportParams"), Result: def(sLife, "ImportResult"),
		Summary:   "Write jk.toml from another build tool's files (the pack that gives the file the role import).",
		NewParams: newOf[ImportParams](), NewResult: newOf[ImportResult]()},
	{Name: "ide/model", Contract: ContractPack, From: fromJkd,
		Params: def(sIde, "IdeModelParams"), Result: def(sIde, "IdeModelResult"),
		Summary:   "The pack's IDE model of its members, from the resolution jkd laid down (optional: the descriptor lists it).",
		NewParams: newOf[IdeModelParams](), NewResult: newOf[IdeModelResult]()},
	{Name: "project/export", Contract: ContractPack, From: fromJkd,
		Params: def(sExport, "ExportParams"), Result: def(sExport, "ExportResult"),
		Summary:   "Write the project's model out in another build tool's format (the pack's word); jkd writes the files.",
		NewParams: newOf[ExportParams](), NewResult: newOf[ExportResult]()},
	{Name: "plan/actions", Contract: ContractPack, From: fromJkd,
		Params: def(sPlan, "PlanParams"), Result: def(sPlan, "PlanResult"),
		Summary:   "Plan members into actions with inputs, outputs and key material.",
		NewParams: newOf[PlanParams](), NewResult: newOf[PlanResult]()},
	{Name: "test/collect", Contract: ContractPack, From: fromJkd,
		Params: def(sTest, "CollectParams"), Result: def(sTest, "CollectResult"),
		Summary:   "Translate native test reports into the neutral model.",
		NewParams: newOf[CollectParams](), NewResult: newOf[CollectResult]()},
	{Name: "graph/extract", Contract: ContractPack, From: fromJkd,
		Params: def(sGraph, "ExtractParams"), Result: def(sGraph, "ExtractResult"),
		Summary:   "Graph fact fragments for files, per tier (syntactic, exact).",
		NewParams: newOf[ExtractParams](), NewResult: newOf[ExtractResult]()},
	{Name: "pack/event", Contract: ContractPack, From: fromPack, Notification: true,
		Params:    def(sPack, "PackEventParams"),
		Summary:   "Progress of a long request that passed a token.",
		NewParams: newOf[PackEventParams]()},
	{Name: MethodWorkspaceHold, Contract: ContractPack, From: fromJkd, Notification: true,
		Params:    def(sPack, "WorkspaceHoldParams"),
		Summary:   "A workspace the host serves is held (what it was told stays), or no longer.",
		NewParams: newOf[WorkspaceHoldParams]()},
	{Name: "pack/shutdown", Contract: ContractPack, From: fromJkd,
		Params: def(sPack, "ShutdownParams"), Result: def(sPack, "ShutdownResult"),
		Summary:   "Finish, answer, exit.",
		NewParams: newOf[PackShutdownParams](), NewResult: newOf[PackShutdownResult]()},
	cancelMethod(ContractPack),

	// ---- worker ----
	{Name: "worker/hello", Contract: ContractWorker, From: fromJkd,
		Params: def(sWorker, "HelloParams"), Result: def(sWorker, "HelloResult"),
		Summary:   "First on the pipe: budget, concurrency, network policy.",
		NewParams: newOf[WorkerHelloParams](), NewResult: newOf[WorkerHelloResult]()},
	{Name: "worker/execute", Contract: ContractWorker, From: fromJkd,
		Params: def(sWorker, "ExecuteParams"), Result: def(sWorker, "ExecuteResult"),
		Summary:   "Run one action; its events carry the exec token.",
		NewParams: newOf[ExecuteParams](), NewResult: newOf[ExecuteResult]()},
	{Name: "worker/extract", Contract: ContractWorker, From: fromJkd,
		Params: def(sWorker, "ExtractParams"), Result: def(sGraph, "ExtractResult"),
		Summary:   "A pack's exact pass, on a worker of the pool its descriptor names for the graph; its events carry the exec token.",
		NewParams: newOf[WorkerExtractParams](), NewResult: newOf[ExtractResult]()},
	{Name: MethodWorkerEvent, Contract: ContractWorker, From: fromWorker, Notification: true,
		Params:    def(sWorker, "WorkerEvent"),
		Summary:   "Progress, label, output, diagnostic or test result of an execution.",
		NewParams: newOf[WorkerEvent]()},
	{Name: "worker/report", Contract: ContractWorker, From: fromWorker, Notification: true,
		Params:    def(sWorker, "Report"),
		Summary:   "The worker's memory, about once a second while busy.",
		NewParams: newOf[WorkerReport]()},
	{Name: "worker/lease", Contract: ContractWorker, From: fromWorker,
		Params: def(sWorker, "LeaseParams"), Result: def(sWorker, "LeaseResult"),
		Summary:   "An execution's processes need more memory: jkd leases it, or refuses.",
		NewParams: newOf[WorkerLeaseParams](), NewResult: newOf[WorkerLeaseResult]()},
	{Name: "worker/logins", Contract: ContractWorker, From: fromWorker,
		Params: def(sWorker, "LoginsParams"), Result: def(sWorker, "LoginsResult"),
		Summary:   "The logins of the registries the execution's action declared, handed at run time for the step's own client.",
		NewParams: newOf[WorkerLoginsParams](), NewResult: newOf[WorkerLoginsResult]()},
	{Name: "fetch/get", Contract: ContractWorker, From: fromWorker,
		Params: def(sResolve, "FetchParams"), Result: def(sResolve, "FetchResult"),
		Summary:   "A document an execution reads from a registry (a publish's metadata), fetched by jkd under its credentials.",
		NewParams: newOf[FetchParams](), NewResult: newOf[FetchResult]()},
	{Name: "fetch/put", Contract: ContractWorker, From: fromWorker,
		Params: def(sResolve, "PutParams"), Result: def(sResolve, "PutResult"),
		Summary:   "A file an execution publishes, uploaded by jkd under its credentials.",
		NewParams: newOf[PutParams](), NewResult: newOf[PutResult]()},
	{Name: "trust/plugins", Contract: ContractWorker, From: fromWorker,
		Params: def(sResolve, "TrustPluginsParams"), Result: def(sResolve, "TrustPluginsResult"),
		Summary:   "The user's plugin trust list, checked and read by jkd, before an execution forks a third-party plugin's code.",
		NewParams: newOf[TrustPluginsParams](), NewResult: newOf[TrustPluginsResult]()},
	{Name: "worker/trim", Contract: ContractWorker, From: fromJkd,
		Params: def(sWorker, "TrimParams"), Result: def(sWorker, "Report"),
		Summary:   "Nothing in flight, or memory wanted: give memory back, report.",
		NewParams: newOf[TrimParams](), NewResult: newOf[WorkerReport]()},
	{Name: "worker/shutdown", Contract: ContractWorker, From: fromJkd,
		Params: def(sWorker, "ShutdownParams"), Result: def(sWorker, "ShutdownResult"),
		Summary:   "Finish what is in flight, answer, exit.",
		NewParams: newOf[WorkerShutdownParams](), NewResult: newOf[WorkerShutdownResult]()},
	cancelMethod(ContractWorker),
}

// jobEventHolder decodes any job/event payload into its Go type.
type jobEventHolder struct{ Event JobEvent }

func (h *jobEventHolder) UnmarshalJSON(b []byte) error {
	e, err := DecodeJobEvent(b)
	h.Event = e
	return err
}

func (h jobEventHolder) MarshalJSON() ([]byte, error) { return jsonMarshal(h.Event) }

// Lookup returns the method of a contract by name.
func Lookup(c Contract, name string) (Method, bool) {
	for _, m := range Methods {
		if m.Contract == c && m.Name == name {
			return m, true
		}
	}
	return Method{}, false
}
