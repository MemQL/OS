// What all tests share: a real browser, the page in front of the stand-in, and
// short words for what a person sees and does. `make test-artifacts` runs them. PAGE is
// the page as it was put together, ASSISTANT what the assistant is called in it,
// PLAYWRIGHT what drives a browser, ENGINE which kind, and BROWSER the program, where it
// is not the one that comes with PLAYWRIGHT.
import { before, after } from 'node:test';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import { serve } from './serve.mjs';

export const here = path.dirname(fileURLToPath(import.meta.url));
export const { ENGINE, ASSISTANT } = process.env;
const engines = createRequire(import.meta.url)(process.env.PLAYWRIGHT);

let browser, site;
before(async () => { site = await serve(); browser = await engines[ENGINE].launch({ executablePath: process.env.BROWSER || undefined }); });
after(async () => { await browser?.close(); site?.close(); });

// Shows the page to a viewer. set runs in the browser, on the stand-in with its
// company in it, before the page does. set can be { fn, with }. With clock, time
// passes as always, and page.clock.runFor() lets more of it pass.
export async function open(t, set, { width = 1200, height = 860, dark = false, theme, touch = false, at = '', live = false, clock = false } = {}) {
  const context = await browser.newContext({ viewport: { width, height }, colorScheme: dark ? 'dark' : 'light', locale: 'en-US', timezoneId: 'America/New_York', hasTouch: touch });
  t.after(() => context.close());
  context.setDefaultTimeout(3000);
  // The instance's own page, which this page only links to.
  await context.route('https://id.example.test/**', r => r.fulfill({ contentType: 'text/html', body: '<title>Approve</title>' }));
  const page = await context.newPage();
  page.outside = [];
  page.faults = [];
  page.on('request', r => { if (!r.url().startsWith(site.url) && !/^(data|blob):/.test(r.url())) page.outside.push(r.url()); });
  page.on('pageerror', e => page.faults.push(String(e.stack ?? e)));
  // The browser's clock can be moved on, for what takes minutes.
  if (clock) await page.clock.install();
  await page.addInitScript({ path: path.join(here, 'door.js') });
  await page.addInitScript(`door.fill(); door.live = ${live};`);
  if (set) await page.addInitScript(`(${set.fn ?? set})(window.door, ${JSON.stringify(set.with ?? null)})`);
  await page.goto(site.url + at);
  if (theme) await page.evaluate(t => { document.documentElement.dataset.theme = t; }, theme);
  t.after(() => { assert.deepEqual(page.faults, [], 'the page threw'); assert.deepEqual(page.outside, [], 'the page asked another site'); });
  return page;
}

export const today = door => { door.speaks = 'today'; };

export const calls = (page, tool) => page.evaluate(tool => door.calls.filter(c => !tool || c.tool === tool || c.input?.task === tool), tool);
// The changes that were asked for, without the questions whether one is approved.
export const asked = async page => (await calls(page, 'run_action')).map(c => c.input).filter(i => !i.approval);
export const work = page => page.evaluate(() => door.work.filter(w => w.status === 'done').map(w => w.task));
export const poll = (page, seconds) => page.evaluate(s => door.poll(s), seconds);
export const decide = (page, how) => page.evaluate(how => door.decide(undefined, how), how);
// So much time goes by at once, for the page and for the connector.
export const pass = (page, ms) => page.evaluate(ms => { const { now } = Date; Date.now = () => now() + ms; }, ms);
export const back = page => page.evaluate(() => { window.dispatchEvent(new Event('focus')); });

export const eventually = async (read, want, message) => {
  let got;
  for (let i = 0; i < 150; i++) {
    got = await read();
    try { assert.deepEqual(got, want); return; } catch { await new Promise(r => setTimeout(r, 20)); }
  }
  assert.deepEqual(got, want, message ?? 'it never came to that');
};
export const textOf = async locator => (await locator.innerText({ timeout: 200 }).catch(() => '')).replace(/[\s\u00a0]+/g, ' ');
export const sees = async (locator, pattern) => {
  let got;
  for (let i = 0; i < 150; i++) {
    got = await textOf(locator);
    if (pattern.test(got)) return;
    await new Promise(r => setTimeout(r, 20));
  }
  assert.fail(`never saw ${pattern}, but: ${got}`);
};

export const slab = page => page.locator('.slab').first();
export const bay = (page, name) => page.locator('.bay').filter({ has: page.locator('h3 .name, h3:not(:has(.name))', { hasText: new RegExp(`^${name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')}$`) }) });
export const inHand = (page, id) => page.locator(`.rail [data-from="${id}"]`);
export const unit = (page, id) => page.locator(`.strip [data-machine="${id}"]`);
export const line = page => page.locator('#say');
export const approve = place => place.getByRole('link', { name: 'Approve with your passkey' });
export const button = (place, name) => place.getByRole('button', { name, exact: true });

const middle = async locator => { await locator.scrollIntoViewIfNeeded(); const b = await locator.boundingBox(); return [b.x + b.width / 2, b.y + b.height / 2]; };
// Carries one thing over another, and lets go only when told to.
export async function carry(page, from, to) {
  const [x, y] = await middle(from), [a, b] = await middle(to);
  await page.mouse.move(x, y);
  await page.mouse.down();
  await page.mouse.move(x + 12, y + 4, { steps: 3 });
  await page.mouse.move(a, b, { steps: 6 });
  return { drop: () => page.mouse.up() };
}
export const drag = async (page, from, to) => (await carry(page, from, to)).drop();

// The same with a finger: it rests on the thing, moves and lets go. Chromium
// can be given real touches; WebKit gets the pointer events they lead to.
export async function dragByFinger(page, from, to, { rest = 350 } = {}) {
  const [x, y] = await middle(from), [a, b] = await middle(to), steps = 8;
  const way = Array.from({ length: steps }, (_, i) => [x + (a - x) * (i + 1) / steps, y + (b - y) * (i + 1) / steps]);
  if (ENGINE === 'chromium') {
    const cdp = await page.context().newCDPSession(page);
    const send = (type, points) => cdp.send('Input.dispatchTouchEvent', { type, touchPoints: points.map(([x, y]) => ({ x, y })) });
    await send('touchStart', [[x, y]]);
    await page.waitForTimeout(rest);
    for (const p of way) { await send('touchMove', [p]); await page.waitForTimeout(16); }
    await send('touchEnd', []);
    return;
  }
  await page.evaluate(async ({ x, y, way, rest }) => {
    const send = (type, [x, y]) => (document.elementFromPoint(x, y) ?? document.body).dispatchEvent(new PointerEvent(type, { bubbles: true, cancelable: true, composed: true, pointerId: 7, pointerType: 'touch', isPrimary: true, clientX: x, clientY: y }));
    const pause = ms => new Promise(go => setTimeout(go, ms));
    send('pointerdown', [x, y]);
    await pause(rest);
    for (const p of way) { send('pointermove', p); await pause(16); }
    send('pointerup', way.at(-1));
  }, { x, y, way, rest });
}
