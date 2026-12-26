import { Show, createSignal, onCleanup, useContext } from 'solid-js';
import { DashboardContext, type Access } from '../core/dashboard';
import { Button, IconButton } from '../ui/Button';
import { Icon } from '../ui/Icon';
import { Blocker } from '../ui/Modal';
import { showProblem } from '../ui/notices';
import { Tip } from '../ui/Tip';

/** What stands before the page when it may not show the daemon that answers. */
export function Gates() {
  const { access, showThisDaemon } = useContext(DashboardContext);
  const other = () => {
    const a = access();
    return a.kind === 'other' ? a : undefined;
  };
  return (
    <>
      <Blocker open={access().kind === 'denied'} mark={<Warning />} title="Access Denied">
        <p>
          Run <Code>jk web</Code> from your command-line and follow the instructions.
        </p>
        <Command />
      </Blocker>
      <Show when={other()}>
        {(a) => <OtherDaemon access={a()} onShow={showThisDaemon} />}
      </Show>
    </>
  );
}

function OtherDaemon(props: { access: Extract<Access, { kind: 'other' }>; onShow: () => void }) {
  return (
    <Blocker open mark={<Warning />} title="Another daemon answers here">
      <p>
        This tab showed <b>{props.access.was}</b>. This address now answers <b>{props.access.now}</b>.
      </p>
      <p>
        Run <Code>jk web</Code> on the machine you meant, and open the URL it prints.
      </p>
      <Button
        onClick={() => {
          props.onShow();
        }}
      >
        Show {props.access.now}
      </Button>
    </Blocker>
  );
}

const Warning = () => <Icon name="alert" class="size-[1.4rem] text-warn" />;
const Code = (props: { children: string }) => <code class="text-xs text-code">{props.children}</code>;

/** The command to run, as a terminal shows it, with a button that copies it. */
function Command() {
  const [copied, setCopied] = createSignal(false);
  let timer: ReturnType<typeof setTimeout> | undefined;
  onCleanup(() => {
    clearTimeout(timer);
  });

  async function copy() {
    try {
      await navigator.clipboard.writeText('jk web');
    } catch {
      showProblem('The browser did not let the page copy. Select the command instead.');
      return;
    }
    setCopied(true);
    clearTimeout(timer);
    timer = setTimeout(() => setCopied(false), 1500);
  }

  return (
    <div
      role="group"
      aria-label="Command to run"
      class="flex items-center gap-2 rounded-md border border-line bg-console py-2.5 pr-2.5 pl-3"
    >
      <pre class="flex-1 overflow-x-auto text-sm text-bright">
        <span class="text-dim select-none" aria-hidden="true">
          {'> '}
        </span>
        <code class="text-neon">jk web</code>
      </pre>
      <Tip text={copied() ? 'Copied' : 'Copy jk web'}>
        <IconButton icon={copied() ? 'check' : 'copy'} label={copied() ? 'Copied' : 'Copy jk web'} onClick={() => void copy()} />
      </Tip>
    </div>
  );
}
