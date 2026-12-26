import type { JSX } from '@solidjs/web';
import { Errored, Loading, useContext } from 'solid-js';
import { DashboardContext } from '../core/dashboard';
import { Button } from '../ui/Button';
import { Notices } from '../ui/notices';
import { Footer } from './Footer';
import { Gates } from './Gates';
import { Header } from './Header';

/** What every screen stands in. */
export function Shell(props: { children?: JSX.Element }) {
  return (
    <div class="flex min-h-dvh flex-col pb-footer">
      <Header />
      {/* Where the column begins under the figure that hangs from the header, it starts below it. */}
      <main class="mx-auto w-full max-w-264 min-w-0 flex-1 px-3 has-data-wide:max-w-384 pt-10 pb-12 sm:px-5 min-[1305px]:not-has-data-wide:pt-4.5">
        <Errored fallback={(error, retry) => <Broken error={error()} onRetry={retry} />}>
          <Loading fallback={<p class="text-muted">Loading…</p>}>{props.children}</Loading>
        </Errored>
      </main>
      <Footer />
      <Gates />
      <Notices />
    </div>
  );
}

/** Stands for a screen that failed; the rest of the page goes on. */
function Broken(props: { error: unknown; onRetry: () => void }) {
  const { reload } = useContext(DashboardContext);
  return (
    <div role="alert" class="space-y-3">
      <p class="text-error">This screen failed.</p>
      <pre class="text-sm whitespace-pre-wrap wrap-anywhere">
        {props.error instanceof Error ? props.error.message : String(props.error)}
      </pre>
      <div class="flex gap-2">
        <Button
          onClick={() => {
            props.onRetry();
          }}
        >
          Try again
        </Button>
        <Button onClick={reload}>Reload the page</Button>
      </div>
    </div>
  );
}
