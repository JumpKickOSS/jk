import { For, Show, createMemo, useContext } from 'solid-js';
import { DashboardContext } from '../core/dashboard';
import { projectHref } from '../core/routes';
import { ago, dateTime, duration } from '../lib/format';
import { outcomeOf, type Outcome } from '../jobs/outcome';
import { RECENT, figuresOf, projectsOf, shortPath, type Project } from '../jobs/projects';
import { OUTCOME, OutcomeBadge } from '../ui/Outcome';
import { Tip } from '../ui/Tip';
import { BuildBars } from '../run/BuildBars';
import { reliabilityColor } from '../run/reliability';

/** Every workspace this machine has built, the one at work or last at work first. */
export default function Projects() {
  const { state } = useContext(DashboardContext);
  const projects = createMemo(() => projectsOf(state.runs));
  return (
    <>
      <div class="mb-3.5 flex flex-wrap items-center gap-2.5">
        <h1 class="text-lg font-bold text-bright">Projects</h1>
        <span class="rounded-sm border border-line px-2 py-0.5 text-[11px] text-muted">Every workspace JumpKick has built on this host</span>
      </div>
      <Show when={state.loaded && projects().length === 0}>
        <p class="text-muted">
          No projects yet. Run <code class="text-code">jk build</code> in a workspace.
        </p>
      </Show>
      <ul class="space-y-2.5">
        <For each={projects()} keyed={(p) => p.id}>
          {(project) => (
            <li>
              <ProjectRow project={project()} />
            </li>
          )}
        </For>
      </ul>
    </>
  );
}

const GLOW: Record<Outcome, string> = {
  queued: '[--glow:var(--color-dim)]',
  running: '[--glow:var(--color-run)]',
  success: '[--glow:var(--color-ok)]',
  failed: '[--glow:var(--color-error)]',
  cancelled: '[--glow:var(--color-dim)]',
  interrupted: '[--glow:var(--color-warn)]',
};

function ProjectRow(props: { project: Project }) {
  const now = useContext(DashboardContext).clock.every(60_000);
  const figures = createMemo(() => figuresOf(props.project));
  const outcome = (): Outcome => {
    const [newest] = props.project.runs;
    return newest ? outcomeOf(newest) : 'queued';
  };
  return (
    <a
      href={projectHref({ id: props.project.id })}
      class={[
        'flex flex-wrap items-center gap-x-4 gap-y-3 rounded-lg border border-line-soft bg-linear-135 from-panel to-raised py-3.5 pr-4.5 pl-6 shadow-[inset_8px_0_18px_-8px_--alpha(var(--glow)/70%)] transition-[border-color,box-shadow] duration-200 hover:border-(--glow)/55 hover:shadow-[inset_8px_0_18px_-8px_--alpha(var(--glow)/90%),0_0_20px_--alpha(var(--glow)/16%)]',
        GLOW[outcome()],
      ]}
    >
      <span class="flex min-w-0 items-center gap-3 max-sm:w-full sm:w-85 sm:max-w-[42%]">
        <span
          role="img"
          aria-label={OUTCOME[outcome()].word}
          class={['size-3.25 shrink-0 rounded-full shadow-[0_0_8px_--alpha(currentColor/60%)]', OUTCOME[outcome()].orb]}
        />
        <span class="flex min-w-0 flex-col gap-0.75">
          <span class="truncate font-bold text-neon">{props.project.name}</span>
          <span class="flex min-w-0 flex-wrap items-baseline gap-x-1.75 text-xs text-dim">
            <Tip text={props.project.dir} class="max-w-60">
              <span class="truncate text-path">{shortPath(props.project.dir)}</span>
            </Tip>
            <span class="whitespace-nowrap">
              · {figures().builds} {figures().builds === 1 ? 'build' : 'builds'}
            </span>
            <Show when={figures().avgMs}>
              <span class="whitespace-nowrap">· avg {duration(figures().avgMs)}</span>
            </Show>
            <Show when={figures().lastFinishedAt}>
              <Tip text={dateTime(figures().lastFinishedAt)}>
                <span class="whitespace-nowrap">· {ago(figures().lastFinishedAt, now())}</span>
              </Tip>
            </Show>
          </span>
        </span>
      </span>
      <span class="h-11.5 min-w-22.5 flex-1">
        <BuildBars runs={props.project.runs.slice(0, RECENT)} />
      </span>
      <span class="flex shrink-0 items-center gap-4">
        <OutcomeBadge outcome={outcome()}>#{figures().builds}</OutcomeBadge>
        <Tip text="Pass rate for these builds">
          <span class={['flex min-w-16 flex-col items-end text-xl/[1.1] font-bold', reliabilityColor(figures().reliability)]}>
            {figures().reliability === undefined ? '—' : `${figures().reliability}%`}
            <span class="text-2xs font-medium text-dim uppercase">reliability</span>
          </span>
        </Tip>
      </span>
    </a>
  );
}
