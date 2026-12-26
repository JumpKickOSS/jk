/** What e2e/browser_test.go made for the tests. */
export interface Given {
  /** The daemon's address, without a slash at its end. */
  url: string;
  token: string;
  /** The jk executable. The environment it runs in is private to the tests. */
  jk: string;
  /** The workspace that is there, built once. */
  dir: string;
  browser: { name: 'chromium' | 'firefox'; path: string };
  /** Where the screenshots of what failed go. */
  artifacts: string;
}

export function given(): Given {
  const text = process.env.JK_E2E_WEB;
  if (!text) throw new Error('These tests need a daemon: run scripts/ci/browser.sh at the root of the repository.');
  return JSON.parse(text) as Given;
}
