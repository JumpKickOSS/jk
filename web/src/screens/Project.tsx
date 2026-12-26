import { useNavigate, useParams, useSearchParams } from '@solidjs/router';
import { For, Loading, Show, createDeferred, createMemo, createSignal, useContext } from 'solid-js';
import { DashboardContext } from '../core/dashboard';
import { positive, projectHref } from '../core/routes';
import { ago, agoInFull, dateTime, duration } from '../lib/format';
import { outcomeOf } from '../jobs/outcome';
import { figuresOf, focusOf, originLabel, pathTail, projectsOf, type Project as ProjectRuns } from '../jobs/projects';
import { RunPanel } from '../run/RunPanel';
import { reliabilityColor } from '../run/reliability';
import { Icon } from '../ui/Icon';
import { OutcomeBadge } from '../ui/Outcome';
import { Panel, Tile, Tiles } from '../ui/Panel';
import { ScreenHead } from '../ui/ScreenHead';
import { Tip } from '../ui/Tip';
import { showProblem } from '../ui/notices';

/** A project: its newest run, or the one its address names, and the runs before it. */
export default function Project() {
  const params = useParams<{ id: string; build?: string }>();
  const [query] = useSearchParams<{ dir?: string }>();
  const { state } = useContext(DashboardContext);
  const project = createMemo<ProjectRuns>(
    () =>
      projectsOf(state.runs).find((p) => p.id === params.id) ?? {
        id: params.id,
        dir: query.dir ?? '',
        name: query.dir ? pathTail(query.dir) : 'Project',
        runs: [],
      },
  );
  const build = () => positive(params.build);
  const focus = createMemo(() => focusOf(project().runs, build()));
  return (
    <>
      <ScreenHead back="#projects" backTo="Back to projects" title={<Title project={project()} />}>
        <Tip text="Coming soon">
          <button type="button" disabled class="rounded-md border border-line bg-panel px-3.25 py-1.75 text-sm font-semibold text-muted opacity-45">
            Trends
          </button>
        </Tip>
        <Tip text="View this codebase">
          <a
            href={projectHref({ id: project().id, file: {} })}
            aria-label="View this codebase"
            class="sweep inline-flex size-9 items-center justify-center rounded-md border border-neon/40 bg-neon/10 text-neon hover:border-neon/65 hover:bg-neon/20 hover:shadow-glow"
          >
            <Icon name="code" class="size-4.25" />
          </a>
        </Tip>
        <Build project={project()} />
      </ScreenHead>
      <Show
        when={project().runs.length > 0}
        fallback={<p class="text-muted">{state.loaded ? 'No build history for this project yet.' : 'Loading…'}</p>}
      >
        <Figures project={project()} />
        {/* Keyed on the run: what one of them has open or counted is not the next one's. */}
        <For each={focus() ? [focus()] : []} keyed={(f) => f?.run.id}>
          {(f) => <Show when={f()}>{(shown) => <RunPanel project={project()} run={shown().run} pinned={shown().pinned} />}</Show>}
        </For>
        <History project={project()} pinned={focus()?.pinned ? build() : 0} />
      </Show>
    </>
  );
}

/** The name the project's manifest gives it, and until that is read its directory's. */
function Title(props: { project: ProjectRuns }) {
  const { api } = useContext(DashboardContext);
  const dir = createMemo(() => props.project.dir);
  // A build may have run on another branch, or after an edit: the name is read again after each.
  const finished = createMemo(() => props.project.runs.find((r) => r.finishedAt !== undefined)?.finishedAt);
  const info = createDeferred(async () => {
    const [of] = [dir(), finished()];
    // A manifest that cannot be read is the build's to report.
    return of ? { of, found: await api.project(of).catch(() => undefined) } : undefined;
  });
  const said = () => {
    const known = info();
    if (!known?.found?.name || known.of !== dir()) return props.project.name;
    return known.found.version ? `${known.found.name} ${known.found.version}` : known.found.name;
  };
  return <Loading fallback={props.project.name}>{said()}</Loading>;
}

function Build(props: { project: ProjectRuns }) {
  const { api, failed } = useContext(DashboardContext);
  const navigate = useNavigate();
  const [asked, setAsked] = createSignal(false);
  const build = async () => {
    const { id, dir } = props.project;
    setAsked(true);
    try {
      await api.submit({ verb: 'build', dir });
      // The page follows the run that starts now, whichever it showed.
      navigate(projectHref({ id }).replace('#', '/'));
    } catch (e) {
      const problem = failed(e);
      if (problem) showProblem(`Cannot build: ${problem}`);
    }
    setAsked(false);
  };
  return (
    <Tip text="Build this project now">
      <button
        type="button"
        disabled={asked() || !props.project.dir}
        onClick={() => void build()}
        class="sweep inline-flex min-w-27 items-center justify-center gap-1.5 rounded-md border border-ok/40 bg-ok/12 px-3.25 py-1.75 text-sm font-semibold text-ok transition-colors enabled:hover:border-ok/65 enabled:hover:bg-ok/22 disabled:opacity-45"
      >
        <Icon name="bolt" />
        Build
      </button>
    </Tip>
  );
}

function Figures(props: { project: ProjectRuns }) {
  const now = useContext(DashboardContext).clock.every(1000);
  const figures = createMemo(() => figuresOf(props.project));
  return (
    <Tiles>
      <Tile label="reliability" class={reliabilityColor(figures().reliability)}>
        {figures().reliability === undefined ? '—' : `${figures().reliability}%`}
      </Tile>
      <Tile label="avg build">{duration(figures().avgMs) || '—'}</Tile>
      <Tile label="min / max" small>
        {duration(figures().minMs) || '—'} / {duration(figures().maxMs) || '—'}
      </Tile>
      <Tile label="last built" small>
        <Tip text={dateTime(figures().lastFinishedAt)}>
          <span>{agoInFull(figures().lastFinishedAt, now())}</span>
        </Tip>
      </Tile>
    </Tiles>
  );
}

/** The most runs the table lists. */
const MAX_ROWS = 50;

function History(props: { project: ProjectRuns; pinned: number }) {
  const now = useContext(DashboardContext).clock.every(60_000);
  const rows = () => props.project.runs.slice(0, MAX_ROWS);
  const total = () => figuresOf(props.project).builds;
  // The whole row is a target for the pointer; the keyboard has the link in it.
  const openRow = (event: MouseEvent & { currentTarget: HTMLElement }) => {
    if (!(event.target as Element).closest('a')) event.currentTarget.querySelector('a')?.click();
  };
  return (
    <Panel label="build history" aside={`${total()} ${total() === 1 ? 'build' : 'builds'} total · click a row to pin it`}>
      <div class="overflow-x-auto">
        <table class="w-full border-collapse text-left text-sm whitespace-nowrap">
          <thead class="text-muted">
            <tr>
              <For each={['Build', 'Trigger', 'Commit', 'Tests', 'Duration', 'When']}>{(name) => <th class="py-1 pr-4 font-medium">{name}</th>}</For>
            </tr>
          </thead>
          <tbody>
            <For each={rows()} keyed={(r) => r.id}>
              {(run) => (
                <tr
                  onClick={openRow}
                  class={[
                    'cursor-pointer border-t border-line-soft hover:bg-neon/6',
                    { 'bg-neon/12': props.pinned > 0 && run().buildNumber === props.pinned },
                  ]}
                >
                  <td class="py-1 pr-4">
                    <a href={projectHref({ id: props.project.id, run: run().buildNumber })} class="inline-flex">
                      <OutcomeBadge outcome={outcomeOf(run())}>{run().buildNumber ? `#${run().buildNumber}` : outcomeOf(run())}</OutcomeBadge>
                    </a>
                  </td>
                  <td class="py-1 pr-4">{originLabel(run()) || '—'}</td>
                  <td class="py-1 pr-4">{run().commit ?? '—'}</td>
                  <td class="py-1 pr-4">
                    <Show when={run().tests} fallback="—">
                      {(tests) => (
                        <>
                          {tests().passed} / {tests().total}
                        </>
                      )}
                    </Show>
                  </td>
                  <td class="py-1 pr-4">{duration(run().durationMs) || '—'}</td>
                  <td class="py-1">
                    <Tip text={dateTime(run().finishedAt)}>
                      <span>{ago(run().finishedAt, now()) || '—'}</span>
                    </Tip>
                  </td>
                </tr>
              )}
            </For>
          </tbody>
        </table>
      </div>
    </Panel>
  );
}
