import { createSignal } from 'solid-js';
import type { Api, TreeResult } from '../core/api';

/** A directory of the tree, by its path; '' is the root's. */
interface Directory {
  open: boolean;
  reading?: boolean;
  /** Undefined until it has been read. */
  entries?: TreeResult['entries'];
  truncated?: boolean;
  problem?: string;
}

/** A line of the tree. `note` is a word about a directory in the place of its entries. */
export interface TreeRow {
  key: string;
  path: string;
  name: string;
  depth: number;
  kind: 'dir' | 'file' | 'note';
  open?: boolean;
}

export interface FileTree {
  rows(): TreeRow[];
  toggle(path: string): void;
  /** Opens the directories a file lies in. */
  reveal(path: string): void;
}

/** A workspace's files, each directory read when it is opened. */
export function createFileTree(api: Pick<Api, 'tree'>, dir: string, failed: (error: unknown) => string | undefined): FileTree {
  const dirs = new Map<string, Directory>();
  const [changes, setChanges] = createSignal(0);
  const set = (path: string, directory: Directory) => {
    dirs.set(path, directory);
    setChanges((n) => n + 1);
  };

  function open(path: string) {
    const known = dirs.get(path);
    if (known?.open && !known.problem) return;
    set(path, { ...known, open: true });
    if (known?.entries || known?.reading) return;
    set(path, { open: true, reading: true });
    void api
      .tree(dir, path)
      .then(
        ({ entries, truncated = false }) => ({ entries, truncated }),
        (e: unknown) => ({ problem: failed(e) ?? 'Cannot read this directory' }),
      )
      .then((read) => {
        set(path, { ...read, open: dirs.get(path)?.open ?? true });
      });
  }

  return {
    rows: () => (changes() >= 0 ? rowsOf(dirs) : []),
    toggle: (path) => {
      const known = dirs.get(path);
      if (known?.open) set(path, { ...known, open: false });
      else open(path);
    },
    reveal: (path) => {
      open('');
      const parts = path.split('/').slice(0, -1);
      parts.forEach((_, i) => {
        open(parts.slice(0, i + 1).join('/'));
      });
    },
  };
}

/** The lines of the open directories, each one's own directories before its files. */
function rowsOf(dirs: ReadonlyMap<string, Directory>): TreeRow[] {
  const rows: TreeRow[] = [];
  const walk = (path: string, depth: number) => {
    const at = dirs.get(path);
    const note = (name: string) => rows.push({ key: `${path}/`, path, name, depth, kind: 'note' });
    if (at?.problem) {
      note(at.problem);
      return;
    }
    if (!at?.entries) {
      note('Loading…');
      return;
    }
    const sorted = [...at.entries.filter((e) => e.dir), ...at.entries.filter((e) => !e.dir)];
    for (const entry of sorted) {
      const own = path ? `${path}/${entry.name}` : entry.name;
      const open = entry.dir === true && dirs.get(own)?.open === true;
      rows.push({ key: own, path: own, name: entry.name, depth, kind: entry.dir ? 'dir' : 'file', open });
      if (open) walk(own, depth + 1);
    }
    if (at.truncated) note('More files than are listed here');
    else if (sorted.length === 0) note('Empty');
  };
  walk('', 0);
  return rows;
}
