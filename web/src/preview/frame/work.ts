import type { Task, TaskResult } from '../messages';

/** Hands a worker one text at a time, and gives up on one that takes too long. */
export interface Helper {
  /** The worker's result. It rejects with what the worker says is wrong, or with a {@link TooLong}. */
  ask(text: string): Promise<string>;
}

/** The text is one the renderer does not finish: the worker that was at it has been ended. */
export class TooLong extends Error {
  override name = 'TooLong';
}

/** The part of a worker that is used here. */
export type WorkerLike = Pick<Worker, 'postMessage' | 'terminate' | 'onmessage' | 'onerror'>;

export function createHelper(start: () => WorkerLike, limitMs: number): Helper {
  let worker: WorkerLike | undefined;
  return {
    ask: (text) =>
      new Promise((resolve, reject) => {
        const at = (worker ??= start());
        const end = (error: Error) => {
          clearTimeout(limit);
          at.terminate();
          worker = undefined;
          reject(error);
        };
        const limit = setTimeout(() => {
          end(new TooLong(`not finished after ${limitMs / 1000} seconds`));
        }, limitMs);
        at.onerror = (event) => {
          end(new Error(event.message || 'the renderer did not start'));
        };
        at.onmessage = ({ data }: MessageEvent<TaskResult>) => {
          clearTimeout(limit);
          if ('error' in data) reject(new Error(data.error));
          else resolve(data.result);
        };
        at.postMessage({ text } satisfies Task);
      }),
  };
}

/** The other side: answers each task of a worker's global with what `render` makes of its text. */
export function answerTasks(render: (text: string) => string | Promise<string>): void {
  const scope = self as unknown as { onmessage: (event: MessageEvent<Task>) => void; postMessage(result: TaskResult): void };
  scope.onmessage = ({ data }) => {
    void (async () => {
      try {
        scope.postMessage({ result: await render(data.text) });
      } catch (e) {
        scope.postMessage({ error: e instanceof Error ? e.message : String(e) });
      }
    })();
  };
}
