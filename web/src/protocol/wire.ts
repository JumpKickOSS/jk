// Written by go run ./web/cmd/wiretypes from protocol/schema. Do not edit.
// A wire type of the client contract, as the dashboard's code sees it; the schemas say what each
// field means.

export interface AppExited extends EventBase {
  exit: number;
  module?: string;
  pid: number;
  type: 'app-exited';
}

export interface AppOutput extends EventBase {
  line: string;
  module?: string;
  stream: 'stdout' | 'stderr';
  type: 'app-output';
}

export interface AppStarted extends EventBase {
  module?: string;
  pid: number;
  type: 'app-started';
}

export interface AssembleRequest {
  mode?: 'fat' | 'minified';
}

export interface AuditRequest {
  severity?: string;
  source?: string;
  today?: string;
  vex?: string;
}

export interface BackgroundWork {
  dir: string;
  kind: 'graph-pass' | 'graph-refresh';
  member?: string;
  since?: number;
  state: 'running' | 'queued' | 'waiting';
  unasked?: boolean;
}

export interface BuildRequest {
  assemble?: AssembleRequest;
  audit?: AuditRequest;
  cacheDir?: string;
  check?: boolean;
  cut?: boolean;
  dirtyHint?: string[];
  ephemeralActions?: boolean;
  failFast?: boolean;
  force?: boolean;
  format?: FormatRequest;
  freshenLock?: boolean;
  guard?: GuardRequest;
  image?: ImageRequest;
  lockMembers?: string[];
  maxMemberConcurrency?: number;
  members?: Member[];
  membersOnly?: boolean;
  offline?: boolean;
  packs?: PackSections;
  profile?: string;
  progress?: 'auto' | 'steps' | 'bar' | 'none';
  publish?: PublishRequest;
  release?: boolean;
  relock?: boolean;
  rerunTests?: boolean;
  skipKinds?: string[];
  skipTests?: boolean;
  startupCache?: boolean;
  targetDir?: string;
  testOnly?: boolean;
  tests?: TestSelection;
  undo?: string[];
  update?: string[];
  variants?: string[];
  verbose?: boolean;
  workers?: number;
}

export type Bytes = number;

export interface CancelParams {
  dir?: string;
  job?: JobId;
}

export interface CancelResult {
  cancelled: boolean;
  jobs?: JobId[];
  note?: string;
}

export interface ClockGap extends EventBase {
  gapMs: Millis;
  monoMs: Millis;
  type: 'clock-gap';
}

export interface ControlResult {
  applied: boolean;
  job: JobId;
  note?: string;
}

export interface DaemonIdentity {
  commit?: string;
  id: string;
  label?: string;
}

export interface DaemonMemory {
  budgetBytes: Bytes;
  containment?: string;
  heapBytes?: Bytes;
  leasedBytes: Bytes;
  overBudget?: string;
  queuedJobs?: number;
  rssBytes: Bytes;
}

export interface DevReady extends EventBase {
  app?: string;
  type: 'dev-ready';
  url?: string;
  urls?: string[];
}

export interface DiagRecord {
  diagnostic: Diagnostic;
  member?: string;
  step?: string;
}

export interface Diagnostic {
  code?: string;
  data?: Record<string, unknown>;
  exception?: string;
  key?: string;
  location?: Location;
  manifestKey?: string;
  message: string;
  replayedFrom?: EpochMillis;
  sameAs?: number;
  severity: Severity;
  snippet?: Snippet;
  stack?: string;
  test?: TestId;
  textId?: number;
  worker?: number;
}

export interface DiagnosticEvent extends EventBase {
  diagnostic: Diagnostic;
  member?: Member;
  step?: string;
  type: 'diagnostic';
}

export interface DownloadRow {
  bytes: Bytes;
  name: string;
  totalBytes?: Bytes;
}

export interface Downloads extends EventBase {
  bytes: Bytes;
  files: number;
  rows?: DownloadRow[];
  settled: number;
  totalBytes?: Bytes;
  type: 'downloads';
}

export interface Endpoint {
  error?: string;
  tokenPath?: string;
  url?: string;
}

export type EpochMillis = number;

export interface Error {
  code: ErrorCode;
  data?: Record<string, unknown>;
  message: string;
}

export type ErrorCode = -32700 | -32600 | -32601 | -32602 | -32603 | -32800 | -32000 | -32001 | -32002 | -32003 | -32004 | -32005 | -32006 | -32007 | -32008 | -32009 | -32010 | unknown;

export interface Eta extends EventBase {
  confidence?: number;
  fullMs?: Millis;
  highMs?: Millis;
  lowMs?: Millis;
  remainingMs: Millis;
  type: 'eta';
}

export interface EventBase {
  job: JobId;
  seq: number;
  t?: Millis;
  type: string;
}

export interface EventsOutput extends EventBase {
  line: string;
  member?: Member;
  step?: string;
  stream?: 'stdout' | 'stderr';
  type: 'output';
}

export interface FileWrite {
  after?: string;
  before?: string;
  path: string;
}

export interface FormatRequest {
  style?: string;
}

export interface GraphMemory {
  dir: string;
  heapBytes: Bytes;
  loads?: number;
  mappedBytes: Bytes;
  usedAt?: EpochMillis;
  waiting?: boolean;
  working?: boolean;
}

export interface GraphsMemory {
  budgetBytes: Bytes;
  heldBytes: Bytes;
  loaded?: GraphMemory[];
  maxLoaded?: number;
  ttlMs?: Millis;
}

export interface GuardRequest {
  acceptScope?: boolean;
  explain?: boolean;
  freeze?: boolean;
  reason?: string;
  retire?: boolean;
  rule?: string;
  schema?: string;
}

export interface HistoryDetailsResult {
  count: number;
  events?: {
    type: string;
  }[];
  next?: number;
  path: string;
  truncated?: boolean;
  types: string[];
}

export interface HoldEnded extends EventBase {
  heldMs: Millis;
  type: 'hold-ended';
}

export interface HoldStarted extends EventBase {
  freeBytes: Bytes;
  needBytes: Bytes;
  type: 'hold-started';
}

export interface Holder {
  dir: string;
  job: JobId;
  since: EpochMillis;
  verb: string;
}

export interface HostTraffic {
  coolingUntil?: EpochMillis;
  host: string;
  rateLimited?: number;
  refused?: number;
  requests: number;
  waitedMs?: Millis;
}

export interface HostVitals {
  availableMemoryBytes: Bytes;
  cores: number;
  cpuLoad?: number;
  loadAverage?: number;
  totalMemoryBytes: Bytes;
}

export interface ImageRequest {
  archive?: boolean;
  engine?: string;
  main?: string;
  registry?: string;
  sign?: boolean;
  tag?: string;
  tarball?: string;
}

export type JobEvent = JobQueued | JobStarted | JobSuspended | JobResumed | JobFinished | Phase | Note | Plan | MemberStarted | MemberFinished | StepStarted | StepProgress | StepLabel | StepWaiting | StepFinished | EventsOutput | DiagnosticEvent | TestContainer | TestCase | Progress | Eta | HoldStarted | HoldEnded | ClockGap | Downloads | SidecarStarted | SidecarOutput | SidecarReady | SidecarExited | AppStarted | AppOutput | AppExited | DevReady;

export interface JobFinished extends EventBase {
  outcome: JobOutcome;
  type: 'job-finished';
}

export type JobId = number;

export interface JobOutcome {
  buildNumber?: number;
  checks?: string[];
  detailsPath?: string;
  durationMs?: Millis;
  error?: Error;
  errors?: number;
  exitCode: number;
  job: JobId;
  network?: HostTraffic[];
  noop?: string;
  rerun?: Rerun;
  resultsPath?: string;
  run?: RunCommand;
  status: JobStatus;
  suitesLeft?: SuiteLeft[];
  warning?: string;
  wrote?: FileWrite[];
}

export interface JobQueued extends EventBase {
  ahead: number;
  holders?: Holder[];
  origin?: string;
  reason: 'memory' | 'cache';
  type: 'job-queued';
  waitedMs: Millis;
}

export interface JobResumed extends EventBase {
  suspendedMs: Millis;
  type: 'job-resumed';
}

export interface JobStarted extends EventBase {
  buildNumber?: number;
  detailsPath?: string;
  dir: string;
  etaMs?: Millis;
  origin?: string;
  type: 'job-started';
  verb: string;
}

export type JobState = 'queued' | 'live' | 'suspended' | 'finishing' | 'finished';

export type JobStatus = 'succeeded' | 'failed' | 'cancelled' | 'detached';

export interface JobSummary {
  ahead?: number;
  dir: string;
  job: JobId;
  lastEventAt?: EpochMillis;
  since: EpochMillis;
  state: JobState;
  verb: string;
  workers?: number;
}

export interface JobSuspended extends EventBase {
  type: 'job-suspended';
}

export interface Location {
  col?: number;
  endCol?: number;
  endLine?: number;
  file: string;
  line?: number;
}

export interface LogState {
  bytes: Bytes;
  path?: string;
  rolledAt?: EpochMillis;
}

export type Member = string;

export interface MemberFinished extends EventBase {
  durationMs: Millis;
  member: Member;
  status: 'succeeded' | 'failed' | 'cancelled' | 'skipped';
  type: 'member-finished';
}

export interface MemberInfo {
  dependsOn?: Member[];
  member: Member;
  name: string;
  packs?: PackName[];
  pathDeps?: string[];
  version?: string;
}

export interface MemberRecord {
  durationMs?: Millis;
  member: Member;
  name?: string;
  packs?: string[];
  startMs?: number;
  status?: string;
  steps?: StepRecord[];
}

export interface MemberStarted extends EventBase {
  member: Member;
  type: 'member-started';
}

export interface MemberToolchain {
  level?: string;
  member: Member;
  toolchain: Toolchain;
}

export type Millis = number;

export interface Note extends EventBase {
  kind?: 'network' | 'result';
  text: string;
  type: 'note';
}

export interface PackHostState {
  pack: PackName;
  pid?: number;
  process?: string;
  rssBytes?: Bytes;
  startedAt?: EpochMillis;
  state: 'starting' | 'ready' | 'busy' | 'stopping';
  workspace?: string;
}

export type PackName = string;

export type PackSections = Record<string, Record<string, unknown>>;

export interface Phase extends EventBase {
  label?: string;
  phase: string;
  status: 'started' | 'finished' | 'skipped' | 'failed';
  type: 'phase';
}

export interface PhaseRecord {
  endMs?: number;
  label?: string;
  phase: string;
  startMs?: number;
  status: string;
}

export interface Plan extends EventBase {
  members?: PlanMember[];
  type: 'plan';
  weight: number;
}

export interface PlanMember {
  cached?: boolean;
  member: Member;
  name: string;
  packs?: PackName[];
  steps?: PlanStep[];
  weight: number;
}

export interface PlanStep {
  kind: StepKind;
  label?: string;
  stage?: string;
  step: string;
}

export interface Progress extends EventBase {
  done: number;
  heldMs?: Millis;
  membersDone?: number;
  membersTotal?: number;
  onHold?: boolean;
  phase?: string;
  remainingMs?: Millis;
  total: number;
  type: 'progress';
}

export interface ProjectInfo {
  dir: string;
  envReads?: string[];
  envRefs?: string[];
  members?: MemberInfo[];
  name: string;
  outputs?: ProjectOutput[];
  packs?: PackSections;
  projectFiles?: string[];
  publish?: Publish;
  release?: Release;
  toolchains?: MemberToolchain[];
  version?: string;
  workspaceRoot: string;
}

export interface ProjectOutput {
  kind: string;
  member: Member;
  pack?: PackName;
  path: string;
}

export interface Publish {
  imageRegistry?: string;
  repository?: string;
  signingKey?: string;
  skipped?: Member[];
}

export interface PublishRequest {
  allowSnapshot?: boolean;
  dryRun?: boolean;
  repository?: string;
}

export interface Release {
  files?: Record<string, string>;
  line?: string;
  publish?: string;
  tag?: string;
}

export interface Rerun {
  command?: string;
  failed: string[];
  members: number;
  passed: number;
  tests?: string[];
  wider?: boolean;
}

export interface RunCommand {
  argv: string[];
  capturedArgs?: string[];
  hint?: string;
  member: string;
  program: string;
}

export interface RunOwner {
  instance: string;
  pid: number;
  start?: string;
}

export interface RunRecord {
  args?: unknown;
  begunAt: EpochMillis;
  buildNumber: number;
  checks?: string[];
  client?: string;
  commit?: string;
  diagnostics?: DiagRecord[];
  diagnosticsDropped?: number;
  dir?: string;
  durationMs?: Millis;
  error?: Error;
  errors?: number;
  etaMs?: Millis;
  events?: number;
  exitCode?: number;
  finishedAt?: EpochMillis;
  heldMs?: Millis;
  incompleteReason?: string;
  job?: JobId;
  lastSeq?: number;
  members?: MemberRecord[];
  noop?: string;
  notes?: string[];
  origin?: string;
  outputDropped?: number;
  outputLines?: number;
  owner?: RunOwner;
  phases?: PhaseRecord[];
  queuedMs?: Millis;
  request?: BuildRequest;
  session?: string;
  shape?: string;
  startedAt?: EpochMillis;
  state: RunState;
  status?: JobStatus;
  suitesLeft?: SuiteLeft[];
  suspendedMs?: Millis;
  tests?: TestTotals;
  trigger?: string;
  verb: string;
  version?: string;
  warning?: string;
  warnings?: number;
  workspace: string;
}

export type RunState = 'running' | 'finished' | 'incomplete';

export type Severity = 'error' | 'warning' | 'notice' | 'info';

export interface SidecarExited extends EventBase {
  exit: number;
  gaveUp?: boolean;
  name: string;
  pid: number;
  restartInMs?: number;
  type: 'sidecar-exited';
}

export interface SidecarOutput extends EventBase {
  line: string;
  name: string;
  stream: 'stdout' | 'stderr';
  type: 'sidecar-output';
}

export interface SidecarReady extends EventBase {
  frontDoor?: boolean;
  name: string;
  type: 'sidecar-ready';
  url?: string;
}

export interface SidecarStarted extends EventBase {
  name: string;
  pid: number;
  type: 'sidecar-started';
}

export interface SlowCase {
  case: string;
  durationMs: Millis;
}

export interface Snippet {
  lines?: string[];
  start: number;
}

export interface StatusResult {
  activeRequests: number;
  background?: BackgroundWork[];
  buildId?: string;
  drainDeadline?: EpochMillis;
  draining: boolean;
  graphs?: GraphsMemory;
  host: HostVitals;
  http?: Endpoint;
  identity: DaemonIdentity;
  jobs?: JobSummary[];
  log?: LogState;
  mcp?: Endpoint;
  memory: DaemonMemory;
  network?: HostTraffic[];
  packs?: PackHostState[];
  pid: number;
  startedAt: EpochMillis;
  updates?: string;
  version: string;
  workers?: WorkerCounts;
}

export interface StepFinished extends EventBase, StepRef {
  durationMs: Millis;
  key?: string;
  label?: string;
  phases?: StepPhase[];
  predictedMs?: Millis;
  restored?: boolean;
  rung?: string;
  status: 'succeeded' | 'failed' | 'cached' | 'skipped' | 'cancelled';
  type: 'step-finished';
  waitMs?: Millis;
}

export type StepKind = string;

export interface StepLabel extends EventBase, StepRef {
  phase?: 'run' | 'save' | 'restore';
  text: string;
  type: 'step-label';
}

export interface StepPhase {
  bytes?: number;
  durationMs: Millis;
  files?: number;
  phase: 'run' | 'save' | 'restore';
}

export interface StepProgress extends EventBase, StepRef {
  done: number;
  total: number;
  type: 'step-progress';
}

export interface StepRecord {
  cacheHit?: boolean;
  durationMs?: Millis;
  endMs?: number;
  holdMs?: Millis;
  kind?: string;
  label?: string;
  phases?: StepPhase[];
  predictedMs?: Millis;
  rung?: string;
  stage?: string;
  startMs?: number;
  status?: string;
  step: string;
  suspended?: boolean;
  tests?: boolean;
  waitMs?: Millis;
  waiting?: string;
}

export interface StepRef {
  member: Member;
  step: string;
}

export interface StepStarted extends EventBase, StepRef {
  kind: StepKind;
  ticks?: number;
  type: 'step-started';
}

export interface StepWaiting extends EventBase, StepRef {
  for: string;
  type: 'step-waiting';
}

export interface SubmitParams {
  args?: Record<string, unknown>;
  build?: BuildRequest;
  detach?: boolean;
  dir: string;
  env?: Record<string, string>;
  failedCasesOnly?: boolean;
  origin: string;
  trigger?: string;
  verb: Verb;
}

export interface SuiteLeft {
  containers?: number;
  members?: string[];
  suite: string;
  tests?: number;
}

export interface TestCase extends EventBase, StepRef {
  result: TestResult;
  type: 'test-case';
}

export interface TestContainer extends EventBase, StepRef {
  result: TestContainerResult;
  type: 'test-container';
}

export interface TestContainerResult {
  container: string[];
  cut?: boolean;
  durationMs: Millis;
  failed: number;
  fromCache?: boolean;
  passedOnRerun?: boolean;
  replayedFrom?: EpochMillis;
  skipped: number;
  slow?: SlowCase[];
  tests: number;
  tier?: string;
}

export interface TestCut {
  beforeMs?: Millis;
  boundMs?: Millis;
}

export interface TestId {
  case?: string;
  container: string[];
}

export type TestOutcome = 'passed' | 'failed' | 'skipped' | 'aborted';

export interface TestResult {
  attempt?: number;
  cut?: TestCut;
  durationMs?: Millis;
  exception?: string;
  location?: Location;
  message?: string;
  outcome: TestOutcome;
  output?: string;
  replayedFrom?: EpochMillis;
  selector?: TestSelector;
  stack?: string;
  test: TestId;
}

export interface TestSelection {
  allSuites?: boolean;
  cases?: string[];
  containers?: string[];
  coverage?: boolean;
  debug?: string;
  excludeTags?: string[];
  failures?: 'fail' | 'report';
  guard?: boolean;
  includeTags?: string[];
  onlyMembers?: Member[];
  parallel?: boolean;
  quarantined?: boolean;
  suites?: string[];
}

export interface TestSelector {
  case?: string;
  container?: string;
}

export interface TestTotals {
  aborted?: number;
  containers?: number;
  durationMs?: Millis;
  failed?: number;
  failedContainers?: number;
  passed: number;
  passedOnRerun?: number;
  replayed?: number;
  skipped?: number;
  total: number;
}

export type Toolchain = string;

export type Verb = string;

export interface WorkerCounts {
  busy: number;
  idle: number;
  rssBytes?: Bytes;
}
