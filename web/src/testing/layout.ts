import { vi } from 'vitest';

/** Gives every element of the test this height, and a scroll that answers, as far as a virtual list asks. */
export function layOut(height: number): void {
  for (const side of ['offsetHeight', 'offsetWidth'] as const) vi.spyOn(HTMLElement.prototype, side, 'get').mockReturnValue(height);
  for (const side of ['clientHeight', 'clientWidth'] as const) vi.spyOn(Element.prototype, side, 'get').mockReturnValue(height);
  vi.spyOn(Element.prototype, 'scrollHeight', 'get').mockReturnValue(1e9);
  Element.prototype.scrollTo = function (this: Element, to?: ScrollToOptions | number) {
    this.scrollTop = typeof to === 'object' ? (to.top ?? 0) : 0;
    this.dispatchEvent(new Event('scroll'));
  };
}
