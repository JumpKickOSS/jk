import { For, Show, createEffect, createMemo, createSignal } from 'solid-js';
import type { FilePlace } from '../core/routes';
import { clipped } from '../lib/console-text';
import { createVirtualRows } from '../ui/virtual';
import { colorable, createColoring, type Coloring } from './coloring';
import { languageOf } from './language';
import { markWord } from './marked';

/** The height of a line, which the class of a row says too. */
const ROW = 20;

/**
 * A file's text, read only: any length of it, in its language's colours where jk's page knows them.
 * The line its address names is lit, and what was said of it stands under it.
 */
export function CodeView(props: { text: string; place: FilePlace }) {
  let box: HTMLDivElement | undefined;
  const lines = createMemo(() => props.text.split(/\r\n|\r|\n/));
  const target = createMemo(() => (props.place.line <= lines().length ? props.place.line - 1 : -1));
  const list = createVirtualRows(
    () => box,
    () => ({ count: lines().length, rowHeight: () => ROW }),
  );
  const path = createMemo(() => props.place.path ?? '');
  const [colored, setColored] = createSignal(0);
  const [coloring, setColoring] = createSignal<Coloring | undefined>(undefined);
  createEffect(
    () => ({ all: lines(), language: colorable(props.text.length, lines().length) ? languageOf(path()) : undefined }),
    ({ all, language }) => {
      if (!language) return undefined;
      let gone = false;
      let made: Coloring | undefined;
      void import('./tokenizer')
        .then(({ tokenizerOf }) => tokenizerOf(language))
        .then(
          (tokenize) => {
            if (gone) return;
            made = createColoring(all, tokenize, () => setColored((n) => n + 1));
            setColoring(made);
          },
          () => undefined, // without its grammar the file is plain text
        );
      return () => {
        gone = true;
        made?.stop();
        setColoring(undefined);
      };
    },
  );
  createEffect(
    () => ({ from: coloring(), rows: list.rows() }),
    ({ from, rows }) => {
      const [first, last] = [rows[0], rows.at(-1)];
      if (from && first && last) from.want(first.index, last.index);
    },
  );
  createEffect(
    () => target(),
    (at) => {
      if (at >= 0) list.show(at, 'center');
    },
  );

  const tokens = (index: number) => (colored() >= 0 ? coloring()?.tokens(index) : undefined) ?? [{ text: clipped(lines()[index] ?? '') }];
  const pieces = (index: number) => (index === target() ? markWord(tokens(index), props.place.col) : markWord(tokens(index), 0));
  const digits = () => `${String(lines().length).length + 2}ch`;
  return (
    <div ref={(el) => (box = el)} role="region" aria-label={path()} tabindex="0" class="min-h-0 flex-1 overflow-auto bg-console text-sm">
      <div class="relative min-w-full" style={{ height: `${list.height()}px` }}>
        <div class="absolute top-0 left-0 min-w-full" style={{ transform: `translateY(${list.rows()[0]?.start ?? 0}px)` }}>
          <For each={list.rows()} keyed={(row) => row.index}>
            {(row) => (
              <div
                ref={(el) => {
                  // The line with a message under it is taller than the rest.
                  queueMicrotask(() => {
                    if (el.isConnected) list.measure(el);
                  });
                }}
                data-index={row().index}
                aria-current={row().index === target() ? 'location' : undefined}
              >
                <div class={['flex h-5 leading-5 whitespace-pre', row().index === target() && (props.place.error ? 'bg-error/30' : 'bg-white/8')]}>
                  <span
                    class={[
                      'sticky left-0 shrink-0 border-l-2 bg-console pr-3 text-right select-none',
                      row().index !== target() ? 'border-transparent text-dim' : props.place.error ? 'border-error text-error' : 'border-neon text-neon',
                    ]}
                    style={{ width: digits() }}
                  >
                    {row().index + 1}
                  </span>
                  <span class="pr-4">
                    <For each={pieces(row().index)} keyed={false}>
                      {(token) => (
                        <span
                          class={token().marked && (props.place.error ? 'bg-error/45 underline decoration-error decoration-wavy underline-offset-2' : 'bg-neon/28 underline decoration-neon')}
                          style={{ color: token().color }}
                        >
                          {token().text}
                        </span>
                      )}
                    </For>
                  </span>
                </div>
                <Show when={row().index === target() && props.place.note}>
                  {(note) => (
                    <p
                      role="note"
                      class={[
                        'sticky left-0 w-fit max-w-[min(48rem,calc(100cqw-1rem))] border-l-2 py-1.5 pr-4 pl-4 wrap-anywhere whitespace-pre-wrap text-bright',
                        props.place.error ? 'border-error bg-error/12' : 'border-neon bg-neon/8',
                      ]}
                    >
                      {note()}
                    </p>
                  )}
                </Show>
              </div>
            )}
          </For>
        </div>
      </div>
    </div>
  );
}
