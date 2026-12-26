import { createRouter, type RouterHistory } from '@solidjs/router';
import Home from './Home';

/** The application over a history: the address bar's fragment in a browser, a memory in a test. */
export function createApp(history: RouterHistory) {
  return createRouter({ history, routes: [{ path: '*', component: Home }] });
}
