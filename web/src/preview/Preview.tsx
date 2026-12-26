import { onCleanup } from 'solid-js';
import type { PreviewKind } from './kinds';
import { fileOf, isWeb } from './links';
import type { FromFrame, OpenPreview, ToFrame } from './messages';

/** The names in styles.css of the colours that the frame's document uses. */
const COLORS = ['bright', 'code', 'console', 'line', 'muted', 'neon', 'panel', 'text', 'warn'];

/**
 * A repository's document, drawn. What is in it is hostile, so it is drawn in a frame that has an
 * origin of its own: no `allow-same-origin`, and no way out but the messages of `messages.ts`
 * (internal/httpapi/static, PreviewPolicy, says the rest). This component is for one text: another
 * document gets another one.
 */
export default function Preview(props: {
  kind: PreviewKind;
  text: string;
  /** The document's own path in the workspace, which its links go from. */
  path: string;
  /** A file's bytes. */
  raw: (path: string) => Promise<Blob>;
  /** The address of a file on this page. */
  hrefOf: (path: string) => string;
}) {
  let port: MessagePort | undefined;
  const close = () => {
    port?.close();
    port = undefined;
  };
  onCleanup(close);

  async function open(frame: HTMLIFrameElement) {
    close();
    const { port1, port2 } = new MessageChannel();
    port = port1;
    const say = (message: ToFrame) => {
      port1.postMessage(message); // to a port closed since, nothing
    };
    port1.onmessage = ({ data }: MessageEvent<FromFrame>) => {
      switch (data.type) {
        case 'want-diagrams':
          void script('diagrams').then((s) => {
            say({ type: 'diagrams', script: s });
          });
          break;
        case 'want-image':
          void image(data.src).then((blob) => {
            say({ type: 'image', src: data.src, ...(blob && { data: blob }) });
          });
          break;
        case 'link':
          follow(data.href);
      }
    };
    const styles = getComputedStyle(document.documentElement);
    const message: OpenPreview = {
      kind: props.kind,
      text: props.text,
      colors: Object.fromEntries(COLORS.map((name) => [name, styles.getPropertyValue(`--color-${name}`)])),
      markdown: await script('markdown'),
    };
    // '*': an origin that is nobody's has no name. Only this origin can be in the frame (frame-src).
    if (port === port1) frame.contentWindow?.postMessage(message, '*', [port2]);
  }

  async function image(src: string): Promise<Blob | undefined> {
    const path = fileOf(src, props.path);
    if (!path) return undefined;
    try {
      const blob = await props.raw(path);
      // The daemon gives an SVG no type. In an <img> it is a picture: nothing in it runs.
      return /\.svg$/i.test(path) ? blob.slice(0, blob.size, 'image/svg+xml') : blob;
    } catch {
      return undefined; // its description stands for it
    }
  }

  function follow(href: string) {
    if (isWeb(href)) {
      window.open(href, '_blank', 'noopener,noreferrer');
      return;
    }
    const path = fileOf(href, props.path);
    if (path) window.location.assign(props.hrefOf(path));
  }

  return (
    <iframe
      sandbox="allow-scripts"
      src="/preview/frame.html"
      title={`Preview of ${props.path}`}
      onLoad={(event) => {
        void open(event.currentTarget);
      }}
      class="min-h-0 w-full flex-1 bg-console"
    />
  );
}

/** The script of one of the frame's workers, which it cannot fetch itself; '' when there is none. */
async function script(name: 'markdown' | 'diagrams'): Promise<string> {
  const answer = await fetch(`/preview/${name}.js`).catch(() => undefined);
  return answer?.ok ? answer.text() : '';
}
