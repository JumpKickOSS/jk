import { render } from '@solidjs/web';
import { createApp } from './App';
import { createDashboard } from './core/dashboard';
import { fragmentHistory } from './core/routes';
import { signInWith, takeCode, takeToken } from './core/token';
import { installWorker } from './pwa/page';
import { showProblem } from './ui/notices';
import './styles.css';

const root = document.getElementById('root');
if (!root) throw new Error('index.html has no #root');

// The token or the code for it leaves the address before anything else reads that.
const code = takeCode();
const dashboard = createDashboard(code ? await signInWith(code) : takeToken(), { onProblem: showProblem });
// `jk web` followed in a tab that has the page open changes the fragment alone. This listener is
// before the router's, which so never sees the code or the token.
window.addEventListener('hashchange', () => {
  const next = takeCode();
  if (next) {
    void signInWith(next).then((token) => {
      // A spent address does not sign out a page that is signed in.
      if (token) dashboard.signIn(token);
    });
    return;
  }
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
