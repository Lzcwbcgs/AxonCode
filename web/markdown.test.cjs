const assert = require('node:assert/strict');
const { execFileSync } = require('node:child_process');
const { cpSync, existsSync, mkdtempSync, readFileSync, writeFileSync } = require('node:fs');
const { rm } = require('node:fs/promises');
const { tmpdir } = require('node:os');
const { join } = require('node:path');
const { test } = require('node:test');
const { pathToFileURL } = require('node:url');

const assets = join(__dirname, 'static');
const page = readFileSync(join(assets, 'index.html'), 'utf8');
test('dashboard scripts are bundled', () => {
  for (const [, src] of page.matchAll(/<script\b[^>]*src=["']([^"']+)/gi)) {
    assert.match(src, /^(vendor\/)?[\w.-]+\.js$/);
    assert.ok(existsSync(join(assets, src)), src);
  }
});

// Exercise the actual Vue templates and browser HTML parser with a local SSE stub.
async function checkMessages() {
  const send = (kind, data) => events.dispatchEvent(new MessageEvent(kind, { data: JSON.stringify(data) }));
  const content = [
    '# Title', '', '[link](https://example.org) [blocked](unknown:example)', '',
    '| A | B |', '|---|---|', '| 1 | 2 |', '',
    '<b style="color:red" data-extra="x">bold</b> <button>button</button>', '',
    '```html', '<i>literal</i>', '```',
  ].join('\n');
  send('delta', { kind: 'token', text: content });
  await Vue.nextTick();
  function check(count) {
    const bubbles = document.querySelectorAll('.bubble.md');
    if (bubbles.length !== count) throw Error('message count ' + bubbles.length);
    for (const el of bubbles) {
      if (!el.querySelector('h1') || !el.querySelector('table td') ||
          el.querySelector('pre code')?.textContent.trim() !== '<i>literal</i>' ||
          el.querySelectorAll('a[href]').length !== 1 ||
          el.querySelector('a[href]')?.getAttribute('href') !== 'https://example.org' ||
          el.querySelector('button') || el.querySelector('b')?.attributes.length !== 0) throw Error(el.innerHTML);
    }
  }
  check(1);
  send('snapshot', { messages: ['assistant', 'ask-record'].map(role => ({ role, content })) });
  await Vue.nextTick();
  check(2);
  for (const [lib, method] of [[marked, 'parse'], [DOMPurify, 'sanitize']]) {
    const original = lib[method];
    lib[method] = () => { throw Error(method + ' unavailable'); };
    const raw = '<b>' + method + '</b> &amp;';
    send('snapshot', { messages: [{ role: 'assistant', content: raw }] });
    await Vue.nextTick();
    const el = document.querySelector('.bubble.md');
    if (el.children.length || el.textContent !== raw) throw Error(el.innerHTML);
    lib[method] = original;
  }
  const text = '<b>Service unavailable</b> & **retry**';
  send('delta', { kind: 'review_request', requestId: 1, name: 'test' });
  await Vue.nextTick();
  if (!document.querySelector('.review-mask')) throw Error('missing review');
  for (let i = 0; i < 2; i++) {
    send('delta', { kind: 'error', text });
    await Vue.nextTick();
  }
  const errors = document.querySelectorAll('.stream-error');
  if (errors.length !== 1 || errors[0].children.length || errors[0].textContent !== text ||
      document.querySelector('.review-mask')) throw Error('expected a single plain-text error');
  const input = document.querySelector('textarea');
  if (!input || input.disabled || input.readOnly) throw Error('input unavailable after error');
  send('delta', { kind: 'user_message', text: 'retry' });
  await Vue.nextTick();
  if (document.querySelector('.stream-error')) throw Error('stale error on next turn');
  document.body.textContent = 'checks passed';
}

test('offline Markdown for messages and plain text for stream errors', t => {
  const chrome = process.env.CHROME_BIN || ({
    win32: 'C:/Program Files/Google/Chrome/Application/chrome.exe',
    darwin: '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  }[process.platform] || '/usr/bin/google-chrome');
  if (!existsSync(chrome)) return t.skip('Set CHROME_BIN to run browser checks');
  const dir = mkdtempSync(join(tmpdir(), 'axon-web-'));
  t.after(() => rm(dir, { recursive: true, force: true, maxRetries: 5 }));
  cpSync(assets, dir, { recursive: true });
  const file = join(dir, 'index.html');
  writeFileSync(file, page.replace('<head>', `<head>
    <meta http-equiv="Content-Security-Policy" content="default-src file: 'unsafe-inline' 'unsafe-eval'">
    <script>const events = new EventTarget(); window.EventSource = class { constructor() { return events; } };</script>`)
    .replace('</body>', `<script>(${checkMessages})().catch(e => document.body.textContent = e.message)</script></body>`));
  const dom = execFileSync(chrome, [
    '--headless', '--disable-gpu', '--no-first-run', '--disable-background-networking',
    '--user-data-dir=' + join(dir, 'profile'), '--dump-dom', pathToFileURL(file).href,
  ], { encoding: 'utf8', timeout: 20000, stdio: ['ignore', 'pipe', 'pipe'] });
  assert.ok(dom.includes('<body>checks passed'), dom.split('<body>')[1]?.slice(0, 500));
});
