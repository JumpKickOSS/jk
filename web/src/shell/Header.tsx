import { useLocation } from '@solidjs/router';
import { For, Show, createSignal, lazy, useContext } from 'solid-js';
import logo from '../assets/jumpkick-logo.webp';
import { DashboardContext } from '../core/dashboard';
import { versionLabel } from '../core/vitals';
import { ICON_SQUARE, IconButton, LIT } from '../ui/Button';
import { Icon } from '../ui/Icon';
import { Tip } from '../ui/Tip';

const About = lazy(() => import('./About'));

const PLACES = [
  { href: '#projects', name: 'Projects' },
  { href: '#status', name: 'Admin' },
] as const;

/** The place a path is: the projects are what every path without a screen of its own shows (App.tsx). */
function placeOf(path: string): string | undefined {
  if (path === '/status') return '#status';
  return /^\/project\/./.test(path) ? undefined : '#projects';
}

/** Help and settings show a border under the pointer, and nothing more. */
const QUIET = 'border-transparent bg-panel hover:border-muted';

/**
 * The bar at the top of every screen. On a narrow window it gives up, in this order, the dividers
 * and the daemon's name, then the words beside the logo; never a place to go.
 */
export function Header() {
  const { state } = useContext(DashboardContext);
  const location = useLocation();
  const [about, setAbout] = createSignal(false);
  const identity = () => state.status?.identity;

  return (
    <header class="sticky top-0 z-10 flex h-header items-center gap-2 border-b border-neon/18 bg-bar px-3 shadow-[0_8px_24px_-14px_rgb(0_0_0/0.9)] sm:gap-4 sm:px-5">
      {/* The figure hangs below the bar, over the page. */}
      <img
        src={logo}
        alt="JumpKick"
        width="179"
        height="120"
        class="pointer-events-none relative z-20 mt-2.5 h-14 w-auto shrink-0 self-start drop-shadow-[0_0_14px_--alpha(var(--color-neon)/35%)] sm:-mr-2.5 sm:h-20.75 sm:-translate-x-1"
      />
      <div class="hidden min-w-0 flex-col gap-0.75 leading-[1.1] sm:flex">
        <div class="flex items-center gap-2">
          <span class="text-xl font-bold text-bright [text-shadow:0_0_12px_--alpha(var(--color-neon)/25%)]">JumpKick</span>
          <Show when={versionLabel(state.status)}>
            {(version) => (
              <span class="rounded-full border border-neon/45 bg-neon/10 px-2 py-0.75 text-2xs/none font-semibold text-neon shadow-[0_0_10px_--alpha(var(--color-neon)/18%)]">
                {version()}
              </span>
            )}
          </Show>
        </div>
        <Tip text={identity() && `daemon ${identity()?.id ?? ''}`} class="mt-0.75 max-md:hidden">
          <span class="truncate text-[9.5px] font-semibold tracking-[0.18em] text-dim uppercase">
            {identity()?.label || 'Build Daemon'}
          </span>
        </Tip>
      </div>

      <nav aria-label="Main" class="ml-auto flex gap-1">
        <For each={PLACES}>
          {(place) => (
            <a
              href={place.href}
              aria-current={placeOf(location.pathname) === place.href ? 'page' : undefined}
              class={[
                'sweep rounded-md border border-transparent px-2.5 py-1.75 text-sm font-semibold text-muted transition-colors sm:px-3.5',
                'aria-[current=page]:border-neon/40 aria-[current=page]:bg-neon/12 aria-[current=page]:text-neon aria-[current=page]:shadow-glow',
                LIT,
              ]}
            >
              {place.name}
            </a>
          )}
        </For>
      </nav>

      <span class="my-3.75 w-px shrink-0 self-stretch bg-neon/14 max-md:hidden" />

      <div class="flex gap-1 sm:gap-2">
        <Tip text="About & help">
          <IconButton icon="help" label="Help" class={QUIET} onClick={() => setAbout(true)} />
        </Tip>
        <Tip text="Daemon settings & vitals">
          <a href="#status" aria-label="Settings" class={[ICON_SQUARE, QUIET]}>
            <Icon name="settings" class="size-4.25" />
          </a>
        </Tip>
      </div>
      <Show when={about()}>
        <About onClose={() => setAbout(false)} />
      </Show>
    </header>
  );
}
