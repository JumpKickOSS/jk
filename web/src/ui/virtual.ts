import {
  Virtualizer,
  elementScroll,
  observeElementOffset,
  observeElementRect,
  type VirtualItem,
} from '@tanstack/virtual-core';
import { createEffect, createSignal, onSettled, type Accessor } from 'solid-js';

/** The rows of a long list that are in view, where they are, and how tall the whole is. */
export interface VirtualRows {
  rows: Accessor<VirtualItem[]>;
  height: Accessor<number>;
  /** Brings a row into view; it does nothing before the list is on the page. */
  show(index: number, align: 'start' | 'center' | 'end' | 'auto'): void;
  /** Takes the height a row came to have, by its `data-index`: for one that is not as tall as `rowHeight` says. */
  measure(row: Element): void;
}

export interface VirtualOptions {
  count: number;
  rowHeight: (index: number) => number;
}

/** Draws of a list, however long, only the rows in view and a few around them. */
export function createVirtualRows(scroller: () => HTMLElement | undefined, options: () => VirtualOptions): VirtualRows {
  const [rows, setRows] = createSignal<VirtualItem[]>([], { ownedWrite: true });
  const [height, setHeight] = createSignal(0, { ownedWrite: true });
  let list: Virtualizer<HTMLElement, Element> | undefined;
  let unmount: (() => void) | undefined;

  const read = (from: Virtualizer<HTMLElement, Element>) => {
    setRows(from.getVirtualItems());
    setHeight(from.getTotalSize());
  };

  createEffect(options, ({ count, rowHeight }) => {
    const full = {
      count,
      estimateSize: rowHeight,
      getScrollElement: () => scroller() ?? null,
      overscan: 12,
      observeElementRect,
      observeElementOffset,
      scrollToFn: elementScroll,
      onChange: read,
    };
    if (list) {
      list.setOptions(full);
    } else {
      list = new Virtualizer(full);
      unmount = list._didMount();
    }
    list._willUpdate();
    read(list);
  });
  onSettled(() => () => {
    unmount?.();
    list = undefined;
  });

  return {
    rows,
    height,
    show: (index, align) => {
      list?.scrollToIndex(index, { align });
    },
    measure: (row) => {
      list?.measureElement(row);
    },
  };
}
