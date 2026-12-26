import { keepShell, type Shell, type WorkerScope } from './keep';

// The page's service worker, a script of its own at /sw.js (scripts/shell-worker.ts).
declare const SHELL: Shell;
keepShell(self as unknown as WorkerScope, SHELL);
