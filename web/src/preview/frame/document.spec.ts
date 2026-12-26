import { expect, it } from 'vitest';
import { cleaned, drawnWidth, holdImages, nameHeadings, placeholder, sectionOf } from './document';

const inDocument = (html: string) => {
  document.body.replaceChildren(cleaned(html));
  return document.body;
};

it('leaves nothing of a document that acts or paints over the page', () => {
  const body = inDocument(`<p class="x" style="position:fixed" onclick="a()">text</p><style>*{}</style><script>a()</script>
    <form action="/x"><input><button>b</button></form><iframe src="/"></iframe><a href="javascript:a()">link</a>
    <svg onload="a()"><style>*{}</style></svg><object data="x"></object><img src="a.png" srcset="https://evil.example/b.png 2x" onerror="a()">`);
  expect(body.querySelectorAll('style, script, form, button, iframe, svg, object')).toHaveLength(0);
  for (const e of body.querySelectorAll('*')) for (const name of ['style', 'onclick', 'onerror', 'srcset']) expect(e.hasAttribute(name)).toBe(false);
  expect(body.querySelector('a')?.hasAttribute('href')).toBe(false);
  expect(body.querySelector('p')).toHaveTextContent('text');
});

it('keeps the boxes of a list, which nobody can tick, and no field to fill in', () => {
  const body = inDocument('<input type="checkbox" checked><input type="password"><input name="q">');
  expect([...body.querySelectorAll('input')].map((i) => [i.type, i.checked, i.disabled])).toEqual([['checkbox', true, true]]);
});

it('knows how wide a diagram was drawn', () => {
  expect(drawnWidth('<svg id="d" width="100%" viewBox="-8 -8 449.2 262" style="max-width: 449px">')).toBe(450);
  expect(drawnWidth('<svg width="100%">')).toBeUndefined();
});

it('finds a section by the name a link gives it', () => {
  const body = inDocument('<h2>Getting started!</h2><h2>Getting started</h2><h3>Über <code>jk run</code></h3><h2 id="own">x</h2><a name="old">y</a>');
  nameHeadings(body);
  expect([...body.querySelectorAll('h2, h3')].map((h) => h.id)).toEqual(['getting-started', 'getting-started-1', 'über-jk-run', 'own']);
  expect(sectionOf(document, '#%C3%BCber-jk-run')?.tagName).toBe('H3');
  expect(sectionOf(document, '#old')?.tagName).toBe('A');
  expect(sectionOf(document, '#%zz')).toBeUndefined();
});

it('asks for the pictures of the workspace, and for none of the web', () => {
  const body = inDocument('<img src="a.png"><img src="a.png"><img src="https://evil.example/p.png" alt="badge"><img src="//evil.example/q.png"><img src="data:image/png;base64,AA==">');
  expect([...holdImages(body)].map(([src, images]) => [src, images.length])).toEqual([['a.png', 2]]);
  expect([...body.querySelectorAll('img')].map((i) => i.getAttribute('src'))).toEqual([null, null, 'data:image/png;base64,AA==']);
  expect([...body.querySelectorAll('.no-image')].map((e) => [e.textContent, e.getAttribute('title')])).toEqual([
    ['badge', 'Not shown: https://evil.example/p.png'],
    ['q.png', 'Not shown: //evil.example/q.png'],
  ]);
  expect(placeholder(new Image(), '')).toHaveTextContent('image');
});
