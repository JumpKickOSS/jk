import { existsSync } from 'node:fs';
import { chromium, firefox } from '@playwright/test';

// Prints, as JSON, the browser that the tests can run in: {"name","path"}, or {"reason"} where none
// starts. JK_E2E_BROWSER names one: `firefox`, or the path of a Chromium, a Chrome or an Edge.
const asked = process.env.JK_E2E_BROWSER ?? '';
const installed: Record<string, string[]> = {
  linux: ['/usr/bin/google-chrome', '/usr/bin/chromium', '/usr/bin/chromium-browser', '/usr/bin/microsoft-edge'],
  darwin: ['/Applications/Google Chrome.app/Contents/MacOS/Google Chrome', '/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge'],
  win32: [
    'C:\\Program Files\\Google\\Chrome\\Application\\chrome.exe',
    'C:\\Program Files (x86)\\Microsoft\\Edge\\Application\\msedge.exe',
  ],
};
const type = asked === 'firefox' ? firefox : chromium;
const candidates = type === firefox ? [firefox.executablePath()] : asked ? [asked] : [chromium.executablePath(), ...(installed[process.platform] ?? [])];

let reason = `no browser is installed (looked for ${candidates.join(', ')}); \`npx playwright install chromium\` in web/ gets one`;
let found: { name: string; path: string } | undefined;
for (const path of candidates) {
  if (found || !existsSync(path)) continue;
  try {
    await (await type.launch({ executablePath: path })).close();
    found = { name: type.name(), path };
  } catch (e) {
    const lines = String(e).split('\n');
    reason = `${path} does not start: ${(lines.find((l) => /error|cannot|missing/i.test(l) && !l.includes('Error: browserType')) ?? lines[0] ?? '').trim()}`;
  }
}
console.log(JSON.stringify(found ?? { reason }));
