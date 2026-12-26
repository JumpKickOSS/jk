import { render } from '@solidjs/testing-library';
import { vi } from 'vitest';
import { createApp } from '../App';
import { createDashboard, type Dashboard } from '../core/dashboard';
import { fragmentHistory } from '../core/routes';

/** Opens the page at an address, as the browser would. The caller disposes of what it returns. */
export function openPage(fragment = '', token = 'tok'): Dashboard {
  vi.spyOn(window, 'scrollTo').mockReturnValue();
  window.history.replaceState(null, '', `/next/${fragment}`);
  const dashboard = createDashboard(token);
  const App = createApp(dashboard, fragmentHistory());
  render(() => <App />);
  return dashboard;
}
