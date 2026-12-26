import { Toaster, toast } from 'solid-sonner';

/** Says, for a few seconds and over whatever the page shows, that something did not work. */
export function showProblem(text: string): void {
  toast.error(text, { id: text }); // the same one again renews it
}

/** Where short notices appear: above the bar at the foot. */
export function Notices() {
  return (
    <Toaster
      theme="dark"
      position="bottom-right"
      offset={{ bottom: '46px', right: '16px' }}
      mobileOffset={{ bottom: '46px' }}
      style={{
        '--normal-bg': 'var(--color-raised)',
        '--normal-border': 'var(--color-line)',
        '--normal-text': 'var(--color-text)',
        'font-family': 'var(--font-mono)',
      }}
    />
  );
}
