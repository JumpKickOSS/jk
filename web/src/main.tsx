import { render } from '@solidjs/web';
import { createApp } from './App';
import { createDashboard } from './core/dashboard';
import { fragmentHistory } from './core/routes';
import { takeToken } from './core/token';
import { installWorker } from './pwa/page';
import { showProblem } from './ui/notices';
import './styles.css';

const root = document.getElementById('root');
if (!root) throw new Error('index.html has no #root');

// The token leaves the address before anything else reads that.
const dashboard = createDashboard(takeToken(), { onProblem: showProblem });
// `jk web` followed in a tab that has the page open changes the fragment alone. This listener is
// before the router's, which so never sees the token.
window.addEventListener('hashchange', () => {
  const token = takeToken();
  if (token) dashboard.signIn(token);
});
// A part of the page that is loaded late is gone when jk was updated since.
window.addEventListener('vite:preloadError', () => {
  void dashboard.followUpdate();
});
// A page that leaves holds no connection, and can be kept for the way back.
window.addEventListener('pagehide', () => {
  dashboard.suspend();
});
window.addEventListener('pageshow', () => {
  dashboard.resume();
});

const App = createApp(dashboard, fragmentHistory());
render(() => <App />, root);
if (import.meta.env.PROD) installWorker();
