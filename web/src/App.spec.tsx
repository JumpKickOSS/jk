import { cleanup, fireEvent, render, screen, waitFor, within } from '@solidjs/testing-library';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { createApp } from './App';
import { createDashboard, type Dashboard } from './core/dashboard';
import { fragmentHistory } from './core/routes';
import { FakeDaemon } from './testing/daemon';

let daemon: FakeDaemon;
let dashboard: Dashboard;

beforeEach(() => {
  daemon = new FakeDaemon();
  vi.spyOn(window, 'scrollTo').mockReturnValue();
});
afterEach(() => {
  dashboard.dispose();
  vi.unstubAllGlobals();
  window.history.replaceState(null, '', '/');
});

/** Opens the page at an address, as the browser would. */
function open(fragment = '', token = 'tok') {
  window.history.replaceState(null, '', `/next/${fragment}`);
  dashboard = createDashboard(token);
  const App = createApp(dashboard, fragmentHistory());
  render(() => <App />);
}

describe('the addresses', () => {
  it('lead to the projects when they say nothing, or name a screen that is no more', async () => {
    for (const fragment of ['', '#', '#console', '#console/s-1', '#activity', '#new', '#decision/d1', '#project/']) {
      open(fragment);
      expect(await screen.findByRole('heading', { name: 'Projects' })).toBeVisible();
      expect(screen.getByRole('link', { name: 'Projects' })).toHaveAttribute('aria-current', 'page');
      dashboard.dispose();
      cleanup();
    }
  });

  it.each([
    ['#status', 'Admin', []],
    ['#project/ab12', 'Project', ['Project ab12']],
    ['#project/ab12?dir=%2Fws%2Fmy%20app', 'Project', ['Checkout /ws/my app']],
    ['#project/ab12/run/7?dir=%2Fws', 'Project', ['Run #7', 'Checkout /ws']],
    ['#project/ab12/files', 'Files', ['Project ab12']],
    [
      '#project/ab12/files/src/A%2BB.java?line=2&col=5&err=true&msg=error%3A%20%3Cb%3Eno%3C%2Fb%3E',
      'Files',
      ['src/A+B.java:2:5', 'error: <b>no</b>'],
    ],
  ])('%s', async (fragment, title, says) => {
    open(fragment);
    expect(await screen.findByRole('heading', { name: title })).toBeVisible();
    for (const text of says) expect(screen.getByText(text)).toBeVisible();
    expect(window.location.hash).toBe(fragment);
  });

  it('keep their form when the page goes to one, and follow the way back', async () => {
    open('#projects');
    await screen.findByRole('heading', { name: 'Projects' });
    const nav = within(screen.getByRole('navigation', { name: 'Main' }));
    expect(nav.getByRole('link', { name: 'Projects' })).toHaveAttribute('aria-current', 'page');
    fireEvent.click(nav.getByRole('link', { name: 'Admin' }));
    expect(await screen.findByRole('heading', { name: 'Admin' })).toBeVisible();
    expect(window.location.hash).toBe('#status');
    await waitFor(() => {
      expect(nav.getByRole('link', { name: 'Admin' })).toHaveAttribute('aria-current', 'page');
    });
    expect(nav.getByRole('link', { name: 'Projects' })).not.toHaveAttribute('aria-current');
    window.history.back();
    expect(await screen.findByRole('heading', { name: 'Projects' })).toBeVisible();
  });
});

describe('the bars', () => {
  it('say which daemon this is, and how the page stands to it', async () => {
    open();
    expect(await screen.findByText('v0.75.0')).toBeVisible();
    expect(screen.getByText('jk on box')).toBeVisible();
    expect(screen.getByRole('status')).toHaveTextContent('Live');
    daemon.stop();
    await waitFor(() => {
      expect(screen.getByRole('status')).toHaveTextContent('Offline');
    });
  });

  it('count the builds that run', async () => {
    open();
    await screen.findByText('v0.75.0');
    daemon.event({ type: 'job-started', job: 1, seq: 1, verb: 'build', dir: '/w' });
    await waitFor(() => {
      expect(screen.getByText(/Builds Running/)).toHaveTextContent('Builds Running 1');
    });
  });
});

describe('About', () => {
  it('opens and closes from the keyboard, and gives the focus back', async () => {
    open();
    const help = screen.getByRole('button', { name: 'Help' });
    help.focus();
    fireEvent.click(help); // what Enter does on a button
    const dialog = await screen.findByRole('dialog', { name: /JumpKick daemon/ });
    await waitFor(() => {
      expect(dialog).toContainElement(document.activeElement as HTMLElement);
    });
    for (const text of ['4711', '25%', '1.3', '16.0 GiB', '8.0 GiB']) expect(within(dialog).getByText(text)).toBeVisible();
    fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Escape' });
    await waitFor(() => {
      expect(screen.queryByRole('dialog')).toBeNull();
    });
    await waitFor(() => {
      expect(help).toHaveFocus();
    });
  });
});

describe('a page that may not show the daemon', () => {
  it('says what to run, copies it, and cannot be dismissed', async () => {
    const writeText = vi.fn(() => Promise.resolve());
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
    open('', '');
    const dialog = await screen.findByRole('alertdialog', { name: 'Access Denied' });
    expect(dialog).toHaveAccessibleDescription(/Run jk web from your command-line/);
    const copy = within(dialog).getByRole('button', { name: 'Copy jk web' });
    fireEvent.click(copy);
    expect(await within(dialog).findByRole('button', { name: 'Copied' })).toBeVisible();
    expect(writeText).toHaveBeenCalledWith('jk web');
    fireEvent.keyDown(dialog, { key: 'Escape' });
    fireEvent.pointerDown(document.body);
    await new Promise((resolve) => setTimeout(resolve, 20));
    expect(screen.getByRole('alertdialog')).toBeVisible();
    dashboard.signIn('tok');
    await waitFor(() => {
      expect(screen.queryByRole('alertdialog')).toBeNull();
    });
  });

  it('names both daemons when another answers', async () => {
    open();
    await screen.findByText('v0.75.0');
    daemon.id = 'daemon-2';
    daemon.label = 'the test home';
    daemon.restart();
    const dialog = await screen.findByRole('alertdialog', { name: 'Another daemon answers here' });
    expect(dialog).toHaveTextContent('This tab showed jk on box. This address now answers the test home.');
    fireEvent.click(within(dialog).getByRole('button', { name: 'Show the test home' }));
    await waitFor(() => {
      expect(screen.queryByRole('alertdialog')).toBeNull();
    });
    expect(await screen.findByText('the test home')).toBeVisible();
  });
});
