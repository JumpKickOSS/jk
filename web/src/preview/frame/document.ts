import DOMPurify from 'dompurify';
import { isWeb } from '../links';

/**
 * What a renderer made of a document, without what acts: scripts, handlers, forms, and styles that
 * would paint over the rest. It is the second wall and not the first, which are the frame's sandbox
 * and policy.
 */
export function cleaned(html: string): DocumentFragment {
  const content = DOMPurify.sanitize(html, {
    RETURN_DOM_FRAGMENT: true,
    USE_PROFILES: { html: true },
    FORBID_TAGS: ['style', 'form', 'button', 'textarea', 'select', 'audio', 'video', 'source'],
    FORBID_ATTR: ['style', 'srcset'],
  });
  if (!content) throw new Error('the document could not be cleaned');
  // A list's boxes to tick are all that a document has of these; nothing here is to be filled in.
  for (const input of content.querySelectorAll('input')) {
    if (input.type === 'checkbox') input.disabled = true;
    else input.remove();
  }
  return content;
}

/** Gives each heading the id that GitHub does, so that a document's links to its own sections work. */
export function nameHeadings(content: ParentNode): void {
  const seen = new Map<string, number>();
  for (const heading of content.querySelectorAll('h1, h2, h3, h4, h5, h6')) {
    const name = (heading.textContent ?? '')
      .trim()
      .toLowerCase()
      .replace(/[^\p{L}\p{M}\p{N}\p{Pc}\- ]/gu, '')
      .replaceAll(' ', '-');
    const before = seen.get(name) ?? 0;
    seen.set(name, before + 1);
    if (name && !heading.id) heading.id = before ? `${name}-${before}` : name;
  }
}

/** The element a `#name` leads to: by its id, or an `<a name>`. */
export function sectionOf(doc: Document, fragment: string): Element | undefined {
  let name = fragment.slice(1);
  try {
    name = decodeURIComponent(name);
  } catch {
    // It is its own name then.
  }
  return doc.getElementById(name) ?? doc.getElementsByName(name)[0];
}

/**
 * Takes the pictures out of a document's hands: one of the workspace waits for its bytes, by its
 * address, and one of the web is not fetched, which would tell a stranger who reads what. Its
 * description stands for it.
 */
export function holdImages(content: ParentNode): Map<string, HTMLImageElement[]> {
  const waiting = new Map<string, HTMLImageElement[]>();
  for (const image of content.querySelectorAll('img')) {
    const src = image.getAttribute('src') ?? '';
    if (/^data:image\//i.test(src)) continue;
    image.removeAttribute('src');
    if (!src || isWeb(src) || src.startsWith('//')) {
      image.replaceWith(placeholder(image, src));
      continue;
    }
    waiting.set(src, [...(waiting.get(src) ?? []), image]);
  }
  return waiting;
}

/** How wide a diagram was drawn, in pixels: its SVG asks for all the room there is. */
export function drawnWidth(svg: string): number | undefined {
  const width = Number(/<svg[^>]*\sviewBox="[-\d.]+[ ,]+[-\d.]+[ ,]+([\d.]+)/.exec(svg)?.[1]);
  return width > 0 ? Math.ceil(width) : undefined;
}

/** What stands for a picture that is not shown. */
export function placeholder(image: HTMLImageElement, src: string): HTMLElement {
  const text = image.ownerDocument.createElement('span');
  text.className = 'no-image';
  text.textContent = image.alt || src.split('/').at(-1) || 'image';
  text.title = src ? `Not shown: ${src}` : 'Not shown';
  return text;
}
