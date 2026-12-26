import type { JSX } from '@solidjs/web';

/** Stands where a screen will, with what its address names. */
export function Unfinished(props: { title: string; children?: JSX.Element }) {
  return (
    <>
      <h1 class="text-lg font-bold text-bright">{props.title}</h1>
      <div class="mt-2 text-sm wrap-anywhere text-muted">{props.children}</div>
      <p class="mt-6 text-sm text-muted">
        This screen is not finished. The dashboard in use is at{' '}
        <a href="/" rel="external" class="text-neon underline">
          /
        </a>
        .
      </p>
    </>
  );
}
