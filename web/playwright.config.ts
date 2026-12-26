import { defineConfig } from '@playwright/test';
import { given } from './e2e/given.ts';

// The page in a real browser over a real jkd. e2e/browser_test.go in the repository's root starts
// the daemon, makes the projects and runs this (scripts/ci/browser.sh); it is nothing alone.
const { url, browser, artifacts } = given();

export default defineConfig({
  testDir: 'e2e',
  outputDir: artifacts,
  // One daemon, and tests that restart it.
  workers: 1,
  forbidOnly: true,
  reporter: 'list',
  timeout: 60_000,
  expect: { timeout: 15_000 },
  use: {
    baseURL: url,
    browserName: browser.name,
    launchOptions: { executablePath: browser.path },
    viewport: { width: 1280, height: 900 },
    // Requests are watched and, in places, answered: the page's worker would do it unseen.
    serviceWorkers: 'block',
    screenshot: 'only-on-failure',
    trace: 'retain-on-failure',
  },
});
