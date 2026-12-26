import { createRouter, type RouterHistory } from '@solidjs/router';
import { lazy } from 'solid-js';
import { DashboardContext, type Dashboard } from './core/dashboard';
import { Shell } from './shell/Shell';

const Projects = lazy(() => import('./screens/Projects'));
const Project = lazy(() => import('./screens/Project'));
const Files = lazy(() => import('./screens/Files'));
const Status = lazy(() => import('./screens/Status'));

/** The application over a daemon and a history: the address bar's fragment in a browser, a memory in a test. */
export function createApp(dashboard: Dashboard, history: RouterHistory) {
  const Router = createRouter({
    history,
    routes: [
      { path: '/project/:id', component: Project },
      { path: '/project/:id/run/:build', component: Project },
      { path: '/project/:id/files/*path', component: Files },
      { path: '/status', component: Status },
      // `#projects`, the bare address, and any that names a screen there is no more.
      { path: '*', component: Projects },
    ],
  });
  return () => (
    <DashboardContext value={dashboard}>
      <Router>{(route) => <Shell>{route.children}</Shell>}</Router>
    </DashboardContext>
  );
}
