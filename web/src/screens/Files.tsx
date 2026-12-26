import { useParams, useSearchParams } from '@solidjs/router';
import { For, Loading, Match, Show, Switch, createEffect, createMemo, createSignal, lazy, useContext } from 'solid-js';
import { ApiError, type FileResult } from '../core/api';
import { DashboardContext } from '../core/dashboard';
import { filePlace, projectHref, type FilePlace, type Query } from '../core/routes';
import { bytes } from '../lib/format';
import { pathTail, projectsOf } from '../jobs/projects';
import { CodeView } from '../files/CodeView';
import { TreeView } from '../files/TreeView';
import { createFileTree } from '../files/tree';
import { previewOf } from '../preview/kinds';
import { Button } from '../ui/Button';
import { Icon } from '../ui/Icon';
import { ScreenHead } from '../ui/ScreenHead';
import { createCopy } from '../ui/copy';

const Preview = lazy(() => import('../preview/Preview'));

/** A project's files, and the one its address names, open at the line it names. */
export default function Files() {
  const params = useParams<{ id: string; path?: string }>();
  const [query] = useSearchParams<Query>();
  const { state } = useContext(DashboardContext);
  const place = createMemo(() => filePlace(params.path, query));
  // The id says which workspace; its runs say where that is. A link from outside the page says it itself.
  const dir = createMemo(() => projectsOf(state.runs).find((p) => p.id === params.id)?.dir ?? one(query.dir));
  return (
    <>
      <ScreenHead back={projectHref({ id: params.id })} backTo="Back to project" title={dir() ? pathTail(dir()) : 'Files'} />
      <Show when={dir()} fallback={<p class="text-muted">{state.loaded ? 'No build history for this project yet.' : 'Loading…'}</p>}>
        {/* Keyed on the workspace: a tree is one workspace's. */}
        <For each={[dir()]}>{(of) => <Browser id={params.id} dir={of} place={place()} />}</For>
      </Show>
    </>
  );
}

const one = (value: string | string[] | undefined): string => (Array.isArray(value) ? value[0] : value) ?? '';

function Browser(props: { id: string; dir: string; place: FilePlace }) {
  const { api, failed } = useContext(DashboardContext);
  const tree = createMemo(() => createFileTree(api, props.dir, failed));
  createEffect(
    () => ({ files: tree(), path: props.place.path ?? '' }),
    ({ files, path }) => {
      files.reveal(path);
    },
  );
  return (
    <div
      data-wide
      class="grid h-[calc(100dvh-13.5rem)] min-h-112 grid-cols-1 grid-rows-[12rem_minmax(0,1fr)] overflow-hidden rounded-lg border border-line bg-panel md:grid-cols-[minmax(13rem,21rem)_minmax(0,1fr)] md:grid-rows-1"
    >
      <div class="flex min-h-0 flex-col border-line pt-2 max-md:border-b md:border-r">
        <TreeView tree={tree()} id={props.id} dir={props.dir} path={props.place.path} />
      </div>
      <div class="@container flex min-h-0 min-w-0 flex-col">
        <Show when={props.place.path} fallback={<Nothing />}>
          {(path) => (
            <Loading fallback={<p class="p-4 text-muted">Loading…</p>} on={path()}>
              <OpenFile id={props.id} dir={props.dir} path={path()} place={props.place} />
            </Loading>
          )}
        </Show>
      </div>
    </div>
  );
}

function Nothing() {
  return (
    <div class="flex flex-1 flex-col items-center justify-center gap-2 bg-console p-6 text-center">
      <Icon name="file" class="size-8.5 text-dim" />
      <p class="text-sm font-semibold text-muted">No file open</p>
      <p class="text-xs text-dim">Pick one from the tree</p>
    </div>
  );
}

function OpenFile(props: { id: string; dir: string; path: string; place: FilePlace }) {
  const { api, failed } = useContext(DashboardContext);
  const from = createMemo(() => `${props.dir}\n${props.path}`);
  const answer = createMemo(async (): Promise<FileResult | string> => {
    const [dir = '', path = ''] = from().split('\n');
    try {
      return await api.file(dir, path);
    } catch (e) {
      return refusal(e, failed);
    }
  });
  const file = () => {
    const a = answer();
    return typeof a === 'string' ? undefined : a;
  };
  const kind = () => previewOf(file()?.path ?? '');
  // The person's choice, for the file it was made on. A link to a line is to the text.
  const [chosen, setChosen] = createSignal<{ path: string; drawn: boolean }>();
  const drawn = () => kind() !== undefined && (chosen()?.path === props.path ? chosen()?.drawn === true : props.place.line === 0);
  return (
    <>
      <div class="flex items-end gap-2.5 border-b border-neon/22 bg-linear-to-b from-neon/5 to-transparent px-2.5 pt-2">
        <h2 class="-mb-px inline-flex min-w-0 items-center gap-2 rounded-t-lg border border-b-0 border-neon/40 bg-console px-4.5 py-2.25 text-[14.5px]/[1.2] font-semibold text-neon">
          <Icon name="file" class="size-3.75 opacity-90" />
          <span class="truncate" title={props.path}>
            {pathTail(props.path)}
          </span>
        </h2>
        <Show when={file()}>
          {(f) => (
            <div class="mb-1.5 ml-auto flex shrink-0 items-center gap-2">
              <span class="text-xs text-dim">{bytes(f().size)}</span>
              <Show when={kind()}>
                <Button
                  onClick={() => {
                    setChosen({ path: props.path, drawn: !drawn() });
                  }}
                >
                  <Icon name={drawn() ? 'code' : 'file'} />
                  {drawn() ? 'Source' : 'Preview'}
                </Button>
              </Show>
              <Copy text={f().content} />
            </div>
          )}
        </Show>
      </div>
      <Switch fallback={<p class="flex-1 bg-console p-4 whitespace-pre-wrap text-muted">{answer() as string}</p>}>
        <Match when={drawn() && file()}>
          {/* Keyed on the file: a preview is one text's. */}
          <For each={[file()]}>
            {(f) => (
              <Preview
                kind={kind() ?? 'markdown'}
                text={f?.content ?? ''}
                path={f?.path ?? ''}
                raw={(path) => api.raw(props.dir, path)}
                hrefOf={(path) => projectHref({ id: props.id, dir: props.dir, file: { path } })}
              />
            )}
          </For>
        </Match>
        <Match when={file()}>{(f) => <CodeView text={f().content} place={props.place} />}</Match>
      </Switch>
      <Show when={file() && props.place.note && props.place.line > (file()?.content.split('\n').length ?? 0)}>
        <p class="border-t border-line px-4 py-2 text-xs text-muted">Line {props.place.line} is no longer there. It said: {props.place.note}</p>
      </Show>
    </>
  );
}

/** Why there is no text to show, in the page's words. */
function refusal(error: unknown, failed: (error: unknown) => string | undefined): string {
  if (error instanceof ApiError) {
    const { reason, size, maxBytes } = (error.body as { data?: Record<string, unknown> } | undefined)?.data ?? {};
    switch (reason) {
      case 'binary':
        return `This file is not text (${bytes(Number(size))}).`;
      case 'too-large':
        return `This file is too large to show: ${bytes(Number(size))}, and the page takes ${bytes(Number(maxBytes))}.`;
      case 'not-found':
        return 'There is no such file, or it is one that is never shown: hidden, ignored by git, or a key.';
      case 'not-a-file':
        return 'This is a directory.';
    }
  }
  return `Cannot read this file: ${failed(error) ?? 'the page may not see it'}`;
}

function Copy(props: { text: string }) {
  const { copied, copy } = createCopy('The browser did not let the page copy');
  return (
    <Button onClick={() => { copy(props.text); }}>
      <Icon name={copied() ? 'check' : 'copy'} />
      {copied() ? 'Copied' : 'Copy'}
    </Button>
  );
}
