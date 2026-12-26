import { createSignal, onCleanup, type Accessor } from 'solid-js';
import { showProblem } from './notices';

/** Copies a text for a button, which says so for a moment. */
export function createCopy(problem: string): { copied: Accessor<boolean>; copy: (text: string) => void } {
  const [copied, setCopied] = createSignal(false);
  let timer: ReturnType<typeof setTimeout> | undefined;
  onCleanup(() => {
    clearTimeout(timer);
  });
  const copy = async (text: string) => {
    try {
      await navigator.clipboard.writeText(text);
    } catch {
      showProblem(problem);
      return;
    }
    setCopied(true);
    clearTimeout(timer);
    timer = setTimeout(() => setCopied(false), 1500);
  };
  return { copied, copy: (text) => void copy(text) };
}
