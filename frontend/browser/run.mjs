import { spawn } from 'node:child_process';
import { mkdir, mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import os from 'node:os';
import path from 'node:path';
import { setTimeout } from 'node:timers/promises';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { parseArgs } from 'node:util';
import { runBrowserChecks } from './checks.mjs';

const frontend = fileURLToPath(new URL('..', import.meta.url));
const { values } = parseArgs({ options: {
  'base-url': { type: 'string' },
  port: { type: 'string', default: '5179' },
  output: { type: 'string', default: path.join(frontend, 'browser-artifacts') },
  'playwright-module': { type: 'string' },
  'cdp-url': { type: 'string' },
  chrome: { type: 'string', default: process.platform === 'win32' ? 'D:/Software/Chrome/App/chrome.exe' : undefined },
} });

async function untilReady(operation, description) {
  const deadline = Date.now() + 30000;
  let lastError;
  while (Date.now() < deadline) {
    try { return await operation(); } catch (error) { lastError = error; }
    await setTimeout(100);
  }
  throw new Error(`${description}: ${lastError?.message || 'timed out'}`);
}

let server;
let chrome;
let browser;
let profile;
let playwright;
try {
  const moduleName = values['playwright-module'] ? pathToFileURL(path.resolve(values['playwright-module'])).href : 'playwright';
  try { playwright = await import(moduleName); }
  catch (cause) { throw new Error('Playwright is required. Use --playwright-module to reuse an existing installation. This runner does not install dependencies.', { cause }); }

  const baseURL = values['base-url'] || `http://127.0.0.1:${values.port}`;
  if (!values['base-url']) {
    server = spawn(process.execPath, [path.join(frontend, 'node_modules/vite/bin/vite.js'), '--host', '127.0.0.1', '--port', values.port, '--strictPort'], { cwd: frontend, stdio: 'inherit', windowsHide: true });
    server.on('error', error => console.error(error));
  }
  await untilReady(async () => {
    if (server?.exitCode != null) throw new Error(`Vite exited with ${server.exitCode}`);
    const response = await fetch(`${baseURL}/browser/`);
    if (!response.ok) throw new Error(`Vite returned ${response.status}`);
  }, 'Browser fixture server did not become ready');

  if (values['cdp-url']) {
    browser = await playwright.chromium.connectOverCDP(values['cdp-url']);
  } else if (values.chrome) {
    profile = await mkdtemp(path.join(os.tmpdir(), 'vane-browser-'));
    // A debugging port also works with the installed Chrome launcher that
    // exits after starting its child process and cannot retain a pipe.
    chrome = spawn(values.chrome, ['--headless=new', '--disable-gpu', '--no-first-run', '--no-default-browser-check', `--user-data-dir=${profile}`, '--remote-debugging-port=0', '--remote-debugging-address=127.0.0.1', 'about:blank'], { stdio: 'ignore', windowsHide: true });
    chrome.on('error', error => console.error(error));
    const port = await untilReady(async () => (await readFile(path.join(profile, 'DevToolsActivePort'), 'utf8')).split(/\r?\n/)[0], 'Chrome debugging port did not become ready');
    browser = await playwright.chromium.connectOverCDP(`http://127.0.0.1:${port}`);
  } else {
    browser = await playwright.chromium.launch({ headless: true });
  }

  await mkdir(values.output, { recursive: true });
  const results = await runBrowserChecks(browser, {
    baseURL,
    screenshot: (page, name) => page.screenshot({ path: path.join(values.output, `${name}.png`), fullPage: true }),
  });
  const report = { browser: browser.version(), results };
  await writeFile(path.join(values.output, 'results.json'), `${JSON.stringify(report, null, 2)}\n`, 'utf8');
  console.log(JSON.stringify(report, null, 2));
} catch (error) {
  console.error(error);
  process.exitCode = 1;
} finally {
  if (browser && profile) {
    const session = await browser.newBrowserCDPSession().catch(() => null);
    await session?.send('Browser.close').catch(() => {});
  }
  await browser?.close().catch(() => {});
  chrome?.kill();
  if (server && server.exitCode == null) server.kill();
  if (profile) await rm(profile, { recursive: true, force: true, maxRetries: 20, retryDelay: 100 });
}
