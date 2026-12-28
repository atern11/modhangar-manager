// Drives the real program on Windows: the box in Settings that opens it when Windows starts, and that start itself.
// Needs EXE, playwright-core, and WebView2 open to debugging on port 9333 (see .github/workflows/app.yml). Not for a player's PC.
const { chromium } = require('playwright-core');
const { spawn, execSync } = require('node:child_process');
const fs = require('node:fs');
const path = require('node:path');

const root = 'C:\\mh e2e';
const exe = path.join(root, 'app', 'ModhangarManager.exe');
// Without a data folder of its own: such a copy leaves Windows alone.
const run = { detached: true, stdio: 'ignore' };
const sleep = (ms) => new Promise((ok) => setTimeout(ok, ms));
let bad = 0;
const is = (name, ok, got) => { if (!ok) bad++; console.log(ok ? 'OK  ' : 'FAIL', name, ok ? '' : JSON.stringify(got)); };

const entry = () => {
  try {
    return /REG_SZ\s+(.*)/.exec(execSync('reg query HKCU\\Software\\Microsoft\\Windows\\CurrentVersion\\Run /v "Modhangar Manager"', { stdio: ['ignore', 'pipe', 'ignore'] }).toString())[1].trim();
  } catch { return ''; }
};
// The windows on screen, one per running copy: 0 when it has none.
const windows = () => execSync('powershell -c "(Get-Process ModhangarManager -ErrorAction SilentlyContinue | % { $_.MainWindowHandle }) -join \' \'"').toString().trim();
const call = (p, name, ...args) => p.evaluate(([name, args]) => window.go.main.App[name](...args), [name, args]);
const stop = async () => { execSync('taskkill /f /t /im ModhangarManager.exe', { stdio: 'ignore' }); await sleep(2000); };

async function page() {
  for (let i = 0; i < 100; i++, await sleep(300)) {
    try {
      const p = (await chromium.connectOverCDP('http://127.0.0.1:9333')).contexts()[0].pages()[0];
      await p.waitForSelector('#app *', { timeout: 15000 });
      p.setDefaultTimeout(15000);
      return p;
    } catch { /* not open yet */ }
  }
  throw Error('the program did not open');
}
const box = async (p) => {
  await p.locator('nav.tabs button', { hasText: 'Settings' }).click();
  const b = p.locator('label.check', { hasText: 'Open the app when you sign in to Windows' }).locator('input');
  await b.first().waitFor({ state: 'attached' }); // count() does not wait for Settings to be painted
  return b;
};

(async () => {
  const dirs = Object.fromEntries(['savedDir', 'mainDir', 'downloads', 'libSaved', 'libMain', 'backupDir'].map((k) => [k, path.join(root, k)]));
  for (const d of [path.dirname(exe), ...Object.values(dirs)]) fs.mkdirSync(d, { recursive: true });
  fs.copyFileSync(process.env.EXE, exe);
  fs.mkdirSync(path.join(dirs.mainDir, 'bin'));
  fs.writeFileSync(path.join(dirs.mainDir, 'bin', 'DCS.exe'), 'x'); // what makes it a DCS folder

  spawn(exe, [], run);
  let p = await page();
  await call(p, 'SetConfig', { ...dirs, lang: 'en', ready: true });
  await p.reload();
  let b = await box(p);
  is('it is one box, off', await b.count() === 1 && !(await b.isChecked()) && entry() === '', entry());
  await b.click();
  await sleep(1000);
  const cmd = entry();
  is('Windows has it written down', cmd === `"${exe}" --tray`, cmd);
  is('its window is open', /[1-9]/.test(windows()), windows());
  await stop();

  spawn(cmd, { ...run, shell: true });
  p = await page();
  await sleep(3000);
  is('started by Windows, it shows no window', windows() === '0', windows());
  is('and it is running', (await call(p, 'State')).config.atLogin);
  spawn(exe, [], run);
  await sleep(4000);
  is('opened by hand, its window appears', /^[1-9]\d*$/.test(windows()), windows());
  b = await box(p);
  await b.click();
  await sleep(1000);
  is('unticked, Windows forgets it', entry() === '', entry());
  await stop();
  process.exit(bad ? 1 : 0);
})().catch((e) => { console.log('FAIL', e.stack); process.exit(1); });
