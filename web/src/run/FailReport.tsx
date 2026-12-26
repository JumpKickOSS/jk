import { For, Match, Show, Switch } from 'solid-js';
import { noteOf, reportOf, workspacePath, type LocatedReport, type PlainReport, type TestReport } from '../jobs/failure';
import type { MemberRun, RunDiagnostic } from '../jobs/run';
import { placeLabel, projectHref } from '../core/routes';
import type { Project } from '../jobs/projects';
import { Segments } from './Segments';

/** A member's errors, as the terminal shows them. */
export function Failures(props: { project: Project; member: MemberRun }) {
  return (
    <div class="mt-2.75 overflow-x-auto rounded-md border border-line-soft bg-console px-3 py-2.25 text-xs/[1.45] wrap-anywhere whitespace-pre-wrap text-muted">
      <For each={props.member.diagnostics} keyed={(d) => d.id}>
        {(item) => <Failure project={props.project} member={props.member} item={item()} />}
      </For>
    </div>
  );
}

function Failure(props: { project: Project; member: MemberRun; item: RunDiagnostic }) {
  const report = () => reportOf(props.member, props.item);
  const plain = () => (report().kind === 'plain' ? (report() as PlainReport) : undefined);
  const full = () => (report().kind === 'plain' ? undefined : (report() as TestReport | LocatedReport));
  return (
    <Switch>
      <Match when={plain()}>{(r) => <Plain member={props.member} report={r()} />}</Match>
      <Match when={full()}>{(r) => <Report project={props.project} member={props.member} report={r()} />}</Match>
    </Switch>
  );
}

function Plain(props: { member: MemberRun; report: PlainReport }) {
  const stage = () => props.member.steps.find((s) => s.step === props.report.step)?.stage ?? '';
  return (
    <div>
      <span class="text-error">✘ </span>
      <Show when={stage()}>
        <span class="capitalize">{stage()}</span>
        <Sep />
      </Show>
      <Show when={props.report.step}>
        <span class="text-neon">{props.report.step}</span>
        <Sep />
      </Show>
      <span>{props.report.message}</span>
    </div>
  );
}

const Sep = () => <span class="text-dim"> › </span>;

function Report(props: { project: Project; member: MemberRun; report: TestReport | LocatedReport }) {
  const test = () => (props.report.kind === 'test' ? props.report : undefined);
  const located = () => (props.report.kind === 'located' ? props.report : undefined);
  return (
    <div class="mt-1 mb-2.5 text-text">
      <Show when={props.report.head}>
        {(head) => (
          <div class="mb-[0.55em]">
            <span class="text-error">✘</span>
            <span class="text-muted">{located() ? ` ${head().label} in ` : ' Test failure in '}</span>
            <span class="text-neon">{head().member}</span>
            <Show when={test()}>
              <Sep />
              <span class="text-muted">{head().label}</span>
            </Show>
          </div>
        )}
      </Show>
      <Show when={located()?.code}>{(code) => <div class="text-dim">{code()}</div>}</Show>
      <Show when={located()}>{(r) => <div class="text-bright">{r().message}</div>}</Show>
      <Show when={test()}>{(r) => <TestSays report={r()} />}</Show>
      <Place project={props.project} member={props.member} report={props.report} />
    </div>
  );
}

function TestSays(props: { report: TestReport }) {
  return (
    <>
      <div class="mb-[0.55em]">
        <span class="font-bold text-error">FAILED </span>
        <Segments text={props.report.label} worker />
      </div>
      <Show when={props.report.comparison} fallback={<div class="text-muted">{props.report.message}</div>}>
        {(c) => (
          <>
            <Show when={c().about}>
              <div class="text-bright italic">"{c().about}"</div>
            </Show>
            <div>
              <span class="text-muted"> Expected: </span>
              {c().expected}
            </div>
            <div>
              <span class="text-muted">{'  But was: '}</span>
              {c().actual}
            </div>
          </>
        )}
      </Show>
    </>
  );
}

/** Where a failure is: the file, which opens at the line, and the source around it or the stack. */
function Place(props: { project: Project; member: MemberRun; report: TestReport | LocatedReport }) {
  const path = () => workspacePath(props.project.dir, props.member.member, props.report.file);
  const label = () => placeLabel({ path: path() ?? props.report.file, line: props.report.line, col: props.report.col });
  const href = () => {
    const file = { path: path() ?? '', line: props.report.line, col: props.report.col, error: true, note: noteOf(props.report) };
    return projectHref({ id: props.project.id, dir: props.project.dir, file });
  };
  const test = () => (props.report.kind === 'test' ? props.report : undefined);
  return (
    <>
      <Show when={props.report.file}>
        <div class="mt-[0.55em] pl-[4ch]">
          <Show when={path()} fallback={<span class="text-path">{label()}</span>}>
            <a href={href()} class="text-path underline underline-offset-2 hover:text-neon">
              {label()}
            </a>
          </Show>
        </div>
      </Show>
      <For each={props.report.rows} keyed={(row) => row.number}>
        {(row) => (
          <div class="flex whitespace-pre">
            <span class={['min-w-[4ch] shrink-0 text-right select-none', row().error ? 'text-error' : 'text-dim']}>{row().number}</span>
            <span class="shrink-0 pr-[0.35em] text-dim select-none">│</span>
            <span class={['min-w-0 flex-1', { 'bg-error/30': row().error }]}>{row().code || ' '}</span>
          </div>
        )}
      </For>
      <Show when={test()?.exception}>
        {(exception) => (
          <div class="pl-[4ch]">
            <span class="text-type">{exception()}</span>
            <Show when={props.report.file && props.report.line}>
              <span class="text-muted"> thrown at line </span>
              <span class="font-bold text-bright">{props.report.line}</span>
            </Show>
          </div>
        )}
      </Show>
      <For each={test()?.frames ?? []} keyed={false}>
        {(frame) => <div class="pl-[2ch] text-dim">{frame()}</div>}
      </For>
    </>
  );
}
