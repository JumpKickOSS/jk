import { For, Match, Switch, createEffect, createMemo } from 'solid-js';
import { projectHref } from '../core/routes';
import { Icon } from '../ui/Icon';
import { createVirtualRows } from '../ui/virtual';
import type { FileTree, TreeRow } from './tree';

const ROW = 24;
const LINE = 'flex h-6 w-full items-center gap-1.25 overflow-hidden pr-2.5 text-left text-xs';

/** A workspace's files. A directory opens in place; a file opens beside it. */
export function TreeView(props: { tree: FileTree; id: string; dir: string; path: string | undefined }) {
  let box: HTMLElement | undefined;
  const rows = createMemo(() => props.tree.rows());
  const list = createVirtualRows(
    () => box,
    () => ({ count: rows().length, rowHeight: () => ROW }),
  );
  // Brings the open file into view, once: when its line is there for the first time.
  let shown: string | undefined;
  createEffect(
    () => ({ path: props.path, at: rows().findIndex((r) => r.kind === 'file' && r.path === props.path) }),
    ({ path, at }) => {
      if (at < 0 || shown === path) return;
      shown = path;
      list.show(at, 'auto');
    },
  );
  const inView = () => list.rows().flatMap(({ index }) => rows()[index] ?? []);
  return (
    <nav ref={(el) => (box = el)} aria-label="Files" class="min-h-0 flex-1 overflow-auto">
      <div class="relative" style={{ height: `${list.height()}px` }}>
        <div class="absolute inset-x-0 top-0" style={{ transform: `translateY(${list.rows()[0]?.start ?? 0}px)` }}>
          <For each={inView()} keyed={(row) => row.key}>
            {(row) => <Row row={row()} tree={props.tree} id={props.id} dir={props.dir} current={row().path === props.path} />}
          </For>
        </div>
      </div>
    </nav>
  );
}

function Row(props: { row: TreeRow; tree: FileTree; id: string; dir: string; current: boolean }) {
  const indent = () => ({ 'padding-left': `${8 + props.row.depth * 14}px` });
  return (
    <Switch fallback={<p class={[LINE, 'text-muted italic']} style={indent()}>{props.row.name}</p>}>
      <Match when={props.row.kind === 'dir'}>
        <button
          type="button"
          aria-expanded={props.row.open ? 'true' : 'false'}
          onClick={() => {
            props.tree.toggle(props.row.path);
          }}
          class={[LINE, 'text-bright hover:bg-raised']}
          style={indent()}
        >
          <Icon name={props.row.open ? 'chevron-down' : 'chevron-right'} class="size-3 text-muted" />
          <Icon name={props.row.open ? 'folder-open' : 'folder'} class="size-3.25 text-code" />
          <span class="truncate">{props.row.name}</span>
        </button>
      </Match>
      <Match when={props.row.kind === 'file'}>
        <a
          href={projectHref({ id: props.id, dir: props.dir, file: { path: props.row.path } })}
          aria-current={props.current ? 'page' : undefined}
          class={[LINE, props.current ? 'bg-strong text-neon' : 'text-text hover:bg-raised']}
          style={indent()}
        >
          <Icon name="file" class="ml-4.25 size-3.25 text-muted" />
          <span class="truncate">{props.row.name}</span>
        </a>
      </Match>
    </Switch>
  );
}
