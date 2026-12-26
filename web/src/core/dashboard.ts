import { createContext, createSignal, createStore, reconcile, type Accessor, type Store } from 'solid-js';
import { foldEvents } from '../jobs/fold';
import { addTests, forgetJobs, historySince, mergeRecords, type TestEvent } from '../jobs/history';
import { isJobEvent, type Run } from '../jobs/run';
import type { JobEvent, StatusResult } from '../protocol/wire';
import { ApiError, createApi, type Api } from './api';
import { createClock, type Clock } from './clock';
import { isPageReplaced } from '../pwa/page';
import { openStream, type Connection, type Frame } from './stream';
import { leaveToken } from './token';

/**
 * Whether the page may show the daemon's runs. `denied`: it has no token, or one the daemon does not
 * take. `other`: another daemon answers here than the one the page was showing, and its runs are not
 * to be taken for that one's.
 */
export type Access = { kind: 'granted' } | { kind: 'denied' } | { kind: 'other'; was: string; now: string };

/** What the page knows of its daemon. */
export interface DashboardState {
  /** The daemon's newest account of itself: every two seconds while the stream lives. */
  status?: StatusResult;
  /** Its runs, what goes on first and then the newest: the live ones as they go, the rest from its history. */
  runs: Run[];
  /** The history has been read once: until then no runs means not yet known. */
  loaded: boolean;
}

export interface Dashboard {
  api: Api;
  clock: Clock;
  state: Store<DashboardState>;
  connection: Accessor<Connection>;
  access: Accessor<Access>;
  /** Shows the daemon this token is for: the page's first, or one a new `jk web` brought. */
  signIn(token: string): void;
  /** Shows the daemon that answers now, after `other`. */
  showThisDaemon(): void;
  /** Loads the page anew, which keeps its token and its address. */
  reload(): void;
  /** Loads the page anew if the daemon now serves another one: jk was updated under it. */
  followUpdate(): Promise<void>;
  /** Lets go of the stream as the page leaves, and takes it up when it is brought back. */
  suspend(): void;
  resume(): void;
  /**
   * What to do with a request that failed: a refused token closes the page, and anything else is
   * the caller's to show, as the text this returns.
   */
  failed(error: unknown): string | undefined;
  /** Reads which tests of a finished run failed: its record only counts them. */
  readTests(record: string): Promise<void>;
  /** Ends the stream for good. */
  dispose(): void;
}

/** The daemon writes a run's record just after its events: this long after one, the record is there. */
const RECORD_DELAY_MS = 500;
/** How often a finished run's record is asked for. */
const RECORD_TRIES = 3;
/** The pages of a run's test results that are read, which hold more failures than a page shows. */
const TEST_PAGES = 5;

export interface DashboardOptions {
  /** Takes what went wrong with the page's own reading, to show it. */
  onProblem?: (text: string) => void;
  /** Loads the page anew: the browser's own reload, but in a test. */
  reloadPage?: () => void;
  /** Whether the daemon serves another page than this one. */
  pageReplaced?: () => Promise<boolean>;
}

export function createDashboard(token: string, options: DashboardOptions = {}): Dashboard {
  const {
    onProblem,
    reloadPage = () => {
      window.location.reload();
    },
    pageReplaced = isPageReplaced,
  } = options;
  const [state, setState] = createStore<DashboardState>({ runs: [], loaded: false });
  const [connection, setConnection] = createSignal<Connection>('connecting');
  const [access, setAccess] = createSignal<Access>({ kind: 'granted' });
  const api = createApi({ onEpoch: newProcess });

  /** The daemon the page shows, once a status has named it. */
  let shown: StatusResult['identity'] | undefined;
  let startedAt = 0;
  /** The process whose page was last held against this one. */
  let compared = '';
  let stream: { stop(): void } | undefined;
  /** This stream has not yet said which daemon it is from. */
  let greeting = true;
  let reading: Promise<void> | undefined;
  let recordTimer: ReturnType<typeof setTimeout> | undefined;
  let complete = false;

  function connect() {
    stream?.stop();
    stream = openStream({
      api,
      onFrames,
      onState: (next) => {
        if (next === 'live') greeting = true;
        setConnection(next);
        if (next === 'refused') void refused();
      },
    });
  }

  function onFrames(frames: Frame[]) {
    let events: JobEvent[] = [];
    let snapshot = false;
    const fold = () => {
      if (events.length === 0) return;
      const batch = events;
      events = [];
      const context = { at: Date.now(), epoch: api.epoch(), snapshot };
      setState((s) => {
        foldEvents(s.runs, batch, context);
      });
      if (batch.some((e) => e.type === 'job-started' || e.type === 'job-finished')) readRecordsSoon(RECORD_TRIES);
    };
    for (const frame of frames) {
      if (isJobEvent(frame.type)) {
        // The snapshot's frames alone are no place to go on from.
        if (snapshot !== (frame.id === '')) fold();
        snapshot = frame.id === '';
        events.push(frame.data as JobEvent);
      } else if (frame.type === 'status') {
        fold(); // what came before it may be another process's
        if (!onStatus(frame.data as StatusResult)) return;
      }
    }
    fold();
  }

  /** Takes a status; false when it is another daemon's. */
  function onStatus(status: StatusResult): boolean {
    if (shown && shown.id !== status.identity.id) {
      otherDaemon(shown.label, status.identity.label);
      return false;
    }
    shown = status.identity;
    startedAt = status.startedAt;
    api.noteEpoch(`${status.version}@${status.startedAt}`);
    if (compared !== api.epoch()) {
      compared = api.epoch();
      void followUpdate();
    }
    setState((s) => {
      if (s.status) reconcile(status, 'job')(s.status);
      else s.status = status;
    });
    if (greeting) {
      greeting = false;
      void readRecords();
    }
    return true;
  }

  /** Another process of the daemon answers: job numbers begin again, and it may know of more runs. */
  function newProcess() {
    complete = false;
    setState((s) => {
      forgetJobs(s.runs);
    });
  }

  /**
   * Reads the history into the runs: all of it the first time, then what is new since. One read at a
   * time: whoever asks meanwhile gets the one under way.
   */
  function readRecords(): Promise<void> {
    reading ??= (async () => {
      const epoch = api.epoch();
      const since = complete ? historySince(state.runs) : 0;
      try {
        const rows = await api.history(since > 0 ? { since } : {});
        if (api.epoch() !== epoch || access().kind !== 'granted') return;
        complete = true;
        setState((s) => {
          mergeRecords(s.runs, rows, { startedAt, behind: api.behind() });
          s.loaded = true;
        });
      } catch (e) {
        const problem = failed(e);
        // That nothing answers is said at the foot of the page.
        if (problem && !(e instanceof ApiError && e.status === 0)) onProblem?.(`Cannot read the history: ${problem}`);
      } finally {
        reading = undefined;
        if (api.epoch() !== epoch) void readRecords();
      }
    })();
    return reading;
  }

  /** Reads the records of the runs that started or ended just now, together. */
  function readRecordsSoon(tries: number) {
    clearTimeout(recordTimer);
    recordTimer = setTimeout(() => {
      void readRecords().then(() => {
        const missing = state.runs.some((r) => r.job !== undefined && r.record === undefined && r.state === 'finished');
        if (missing && tries > 1) readRecordsSoon(tries - 1);
      });
    }, RECORD_DELAY_MS);
  }

  async function readTests(record: string): Promise<void> {
    let events: TestEvent[] = [];
    try {
      let next: number | undefined = 0;
      // The transcript holds the tests that failed, and of the others few: the newest are at its end.
      for (let page = 0; next !== undefined && page < TEST_PAGES; page++) {
        const got = await api.details(record, { types: 'test-case', tail: 400, next, maxBytes: 1 << 20 });
        events = [...((got.events ?? []) as unknown as TestEvent[]), ...events];
        next = got.next;
      }
    } catch (e) {
      const problem = failed(e);
      if (problem) onProblem?.(`Cannot read the failed tests: ${problem}`);
      return;
    }
    setState((s) => {
      const run = s.runs.find((r) => r.record === record);
      if (run) addTests(run, events);
    });
  }

  /** Empties the page: what it held is of a daemon it may not show. */
  function close(why: Access) {
    stream?.stop();
    stream = undefined;
    clearTimeout(recordTimer);
    complete = false;
    setAccess(why);
    setState((s) => {
      s.runs = [];
      s.loaded = false;
      delete s.status;
    });
  }

  function otherDaemon(was: string | undefined, now: string | undefined) {
    setConnection('refused');
    close({ kind: 'other', was: was || 'another daemon', now: now || 'another daemon' });
  }

  /** The token was refused: by another daemon than the page's, which it was never for, or by its own. */
  async function refused() {
    if (access().kind !== 'granted') return;
    const was = shown;
    const now = was && (await api.identity().catch(() => undefined));
    if (now && now.id !== was.id) {
      otherDaemon(was.label, now.label);
      return;
    }
    api.setToken('');
    setConnection('refused');
    close({ kind: 'denied' });
  }

  function reload() {
    if (api.token()) leaveToken(api.token());
    reloadPage();
  }

  async function followUpdate() {
    if (await pageReplaced()) reload();
  }

  function failed(error: unknown): string | undefined {
    if (error instanceof ApiError && error.status === 401) {
      void refused();
      return undefined;
    }
    return error instanceof Error ? error.message : String(error);
  }

  function signIn(next: string) {
    api.setToken(next);
    shown = undefined;
    if (!next) {
      setConnection('refused');
      close({ kind: 'denied' });
      return;
    }
    setAccess({ kind: 'granted' });
    connect();
  }
  signIn(token);

  return {
    api,
    clock: createClock(),
    state,
    connection,
    access,
    signIn,
    showThisDaemon: () => {
      shown = undefined;
      setAccess({ kind: 'granted' });
      connect();
    },
    suspend: () => {
      if (!stream) return;
      stream.stop();
      stream = undefined;
      setConnection('offline');
    },
    resume: () => {
      if (!stream && access().kind === 'granted') connect();
    },
    reload,
    followUpdate,
    failed,
    readTests,
    dispose: () => {
      stream?.stop();
      stream = undefined;
      clearTimeout(recordTimer);
    },
  };
}

/** The page's daemon, for every component. */
export const DashboardContext = createContext<Dashboard>();
