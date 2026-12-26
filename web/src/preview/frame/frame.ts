import type { FromFrame, OpenPreview, ToFrame } from '../messages';
import { cleaned, drawnWidth, holdImages, nameHeadings, placeholder, sectionOf } from './document';
import { TooLong, createHelper, type Helper } from './work';

// The script of the preview's document (frame.html), which has an origin of its own, no network and
// no way to the page but the port that the page hands it. The renderers run in workers, so that a
// text which one never finishes is dropped, and the page, the document and its other diagrams go on.

/** A renderer that takes longer than this for one text is ended. */
const LIMIT_MS = 5000;
/** After so many diagrams that were not finished, the rest of a document's stay as text. */
const MAX_UNFINISHED = 3;

window.addEventListener('message', function opened(event: MessageEvent<OpenPreview>) {
  const [port] = event.ports;
  if (event.source !== window.parent || !port) return;
  window.removeEventListener('message', opened);
  void draw(event.data, port);
});

async function draw({ kind, text, colors, markdown }: OpenPreview, port: MessagePort): Promise<void> {
  const say = (message: FromFrame) => {
    port.postMessage(message);
  };
  for (const [name, color] of Object.entries(colors)) document.documentElement.style.setProperty(`--${name}`, color);

  const content = document.createElement('article');
  if (kind === 'diagram') {
    content.append(sourceOf(text, 'language-mermaid'));
  } else {
    try {
      content.append(cleaned(await helperOf(markdown).ask(text)));
    } catch (e) {
      content.append(note(`This document could not be drawn: ${says(e)}.`), sourceOf(text));
    }
  }
  nameHeadings(content);
  const images = holdImages(content);
  const sources = [...content.querySelectorAll<HTMLElement>('code.language-mermaid')];
  document.body.append(content);

  document.addEventListener('click', (event) => {
    const link = event.target instanceof Element ? event.target.closest('a') : undefined;
    if (!link) return;
    event.preventDefault();
    const href = link.getAttribute('href') ?? '';
    if (href.startsWith('#')) sectionOf(document, href)?.scrollIntoView();
    else if (href) say({ type: 'link', href });
  });

  port.onmessage = ({ data }: MessageEvent<ToFrame>) => {
    if (data.type === 'diagrams') {
      void drawDiagrams(sources, data.script);
      return;
    }
    for (const image of images.get(data.src) ?? []) {
      if (data.data) image.src = URL.createObjectURL(data.data);
      else image.replaceWith(placeholder(image, data.src));
    }
  };
  for (const src of images.keys()) say({ type: 'want-image', src });
  if (sources.length > 0) say({ type: 'want-diagrams' });
}

/** Puts each diagram in the place of its source, which stays where there is none to show. */
async function drawDiagrams(sources: HTMLElement[], script: string): Promise<void> {
  const helper = script ? helperOf(script) : undefined;
  let unfinished = 0;
  for (const source of sources) {
    const block = source.closest('pre') ?? source;
    try {
      if (!helper) throw new Error('the renderer could not be loaded');
      if (unfinished === MAX_UNFINISHED) throw new Error('too many before it were not finished');
      const svg = await helper.ask(source.textContent ?? '');
      const image = document.createElement('img');
      image.className = 'diagram';
      image.alt = 'Diagram';
      const width = drawnWidth(svg);
      if (width) image.width = width;
      // As a picture, an SVG's styles are its own, and nothing in it runs or loads.
      image.src = URL.createObjectURL(new Blob([svg], { type: 'image/svg+xml' }));
      await image.decode();
      block.replaceWith(image);
    } catch (e) {
      if (e instanceof TooLong) unfinished++;
      block.before(note(`This diagram could not be drawn: ${says(e)}.`));
    }
  }
}

const helperOf = (script: string): Helper =>
  createHelper(() => new Worker(URL.createObjectURL(new Blob([script], { type: 'text/javascript' }))), LIMIT_MS);

function note(text: string): HTMLElement {
  const p = document.createElement('p');
  p.className = 'note';
  p.setAttribute('role', 'note');
  p.textContent = text;
  return p;
}

function sourceOf(text: string, language = ''): HTMLElement {
  const pre = document.createElement('pre');
  const code = document.createElement('code');
  code.className = language;
  code.textContent = text;
  pre.append(code);
  return pre;
}

const says = (error: unknown): string => (error instanceof Error ? error.message : String(error)).trim().replace(/\.$/, '');
