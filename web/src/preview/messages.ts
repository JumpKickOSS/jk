import type { PreviewKind } from './kinds';

// What the page and the preview's frame say to each other, over a port that the page hands to the
// frame when that has loaded. The page takes nothing of the frame for true but that a person may
// have pressed a link or that a picture is wanted; the frame has no other way out.

/** The first message, with the port. */
export interface OpenPreview {
  kind: PreviewKind;
  text: string;
  /** The page's colours, by their names in styles.css. */
  colors: Record<string, string>;
  /** The script of the worker that reads Markdown. */
  markdown: string;
}

export type ToFrame =
  /** The script of the worker that draws diagrams; '' when it could not be had. */
  | { type: 'diagrams'; script: string }
  /** A picture that was asked for, or none when there is none to show. */
  | { type: 'image'; src: string; data?: Blob };

export type FromFrame =
  /** The document has a diagram. */
  | { type: 'want-diagrams' }
  | { type: 'want-image'; src: string }
  /** A link was followed that leads out of the document. */
  | { type: 'link'; href: string };

/** A piece of work for a worker of the frame, and what became of it. */
export interface Task {
  text: string;
}
export type TaskResult = { result: string } | { error: string };
