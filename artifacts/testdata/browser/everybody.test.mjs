// A page can be passed on to anybody. So browser_test.go opens every page there is with
// these tests: as each role, as somebody who does not have its app, and as somebody who is
// not connected. Each of them reads something, no error, and whom to ask for what they lack.
//
// PAGE is the page as it was put together, STANDIN its own test/door.js, APP the id of the
// app that it is for, CONNECTOR and ASSISTANT what it calls those two. ENGINE, BROWSER and
// PLAYWRIGHT are what a page's own tests get as well.
import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync } from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';

const { PAGE, STANDIN, APP, CONNECTOR, ASSISTANT, ENGINE, BROWSER, PLAYWRIGHT } = process.env;
const ROLES = ['Instance Owner', 'Organization Owner', 'Developer', 'Admin', 'Member', 'Viewer'];
const ORIGIN = 'http://localhost';

let browser;
before(async () => { browser = await createRequire(import.meta.url)(PLAYWRIGHT)[ENGINE].launch({ executablePath: BROWSER || undefined }); });
after(() => browser?.close());

// Runs in the page, between the stand-in and the page's own scripts: whatever the stand-in
// would say, the door has no such app for this person, or the assistant no such connection.
function without({ app, code }) {
  const { use } = window.claude;
  const text = JSON.stringify({ refused: { code: 'not_allowed', message: 'Your role or this record does not allow this.' } });
  const no = (server, given) => (code ? { code, server, message: 'turned down' }
    : given?.app === app ? { code: 'tool_error', server, message: text, result: { isError: true, content: [{ type: 'text', text }] } } : null);
  window.claude = Object.freeze({ use: async name => {
    const mcp = await use(name);
    return name !== 'mcp' || !mcp ? mcp : Object.freeze({
      ...mcp,
      async callTool(server, tool, given, options) {
        const error = no(server, given);
        if (error) throw error;
        return mcp.callTool(server, tool, given, options);
      },
      watchTool(server, tool, given, handler, options) {
        const error = no(server, given);
        if (!error) return mcp.watchTool(server, tool, given, handler, options);
        queueMicrotask(() => handler({ type: 'error', error }));
        return () => {};
      },
      listTools: async (...of) => (code ? { servers: [] } : mcp.listTools(...of)),
    });
  } });
}

// The page as somebody opens it. lacks is what without() takes.
async function open(t, role, lacks) {
  const context = await browser.newContext({ locale: 'en-US' });
  t.after(() => context.close());
  context.setDefaultTimeout(5000);
  await context.route('**/*', route => {
    const { origin, pathname } = new URL(route.request().url());
    const file = path.join(PAGE, pathname === '/' ? 'index.html' : decodeURIComponent(pathname));
    return origin === ORIGIN && existsSync(file) ? route.fulfill({ path: file }) : route.abort();
  });
  const page = await context.newPage();
  page.faults = [];
  page.on('pageerror', e => page.faults.push(String(e?.stack || e)));
  await page.addInitScript({ path: STANDIN });
  await page.addInitScript(`door.as(${JSON.stringify(role)});`);
  if (lacks) await page.addInitScript(`(${without})(${JSON.stringify(lacks)});`);
  await page.goto(ORIGIN);
  return page;
}

// What the instance calls the app, or null for somebody who does not have it.
const called = page => page.evaluate(async ([server, app]) => {
  const mcp = await window.claude.use('mcp');
  return mcp.callTool(server, 'describe_app', { app }).then(r => r.payload.value.name, () => null);
}, [CONNECTOR, APP]);
let app;
const name = t => app ??= open(t, 'Instance Owner').then(called);

// What somebody reads in the page once it has come to rest.
async function reads(page) {
  let was = '', since = Date.now(), busy = false;
  for (const end = since + 10e3; Date.now() < end; await new Promise(go => setTimeout(go, 50))) {
    let text;
    [text, busy] = await page.evaluate(() => {
      const main = document.querySelector('main');
      return [(main?.innerText ?? '').replace(/\s+/g, ' ').trim(), [...main?.querySelectorAll('.busy, [aria-busy=true]') ?? []].some(el => el.checkVisibility())];
    });
    if (!text || busy || text !== was) [was, since] = [text, Date.now()];
    else if (Date.now() - since > 500) break;
  }
  assert.deepEqual(page.faults, [], 'the page threw');
  assert.ok(was, 'it shows nothing');
  assert.ok(!busy, `it is still reading: ${was}`);
  assert.doesNotMatch(was, /could not be read|did not answer|no answer|went wrong|\bundefined\b|\[object |\bNaN\b/i, 'it shows an error');
  return was;
}

// Whoever lacks something is told in words for a person, and not in those of a program.
function saysWhomToAsk(text) {
  assert.match(text, /\bask your administrator\b/i, 'it does not say whom to ask');
  assert.doesNotMatch(text, /\berror\b|\w_\w|\bapp:|capabilit|\bgrant|\b(owner|developer|admin|member|viewer)\b/i, 'it does not say it in plain words');
}
async function saysWhichApp(t, text) {
  const its = await name(t);
  assert.ok(its, 'the stand-in does not give the Instance Owner the app');
  assert.ok(text.includes(its), `it does not say that the app is ${its}, but: ${text}`);
}

for (const role of ROLES) {
  test(`shows a person of the role ${role} something in each view, or whom to ask for the app`, async t => {
    const page = await open(t, role), text = await reads(page);
    if (!await called(page)) {
      saysWhomToAsk(text);
      await saysWhichApp(t, text);
    }
    for (const view of await page.locator('nav a[href^="#"]').all()) {
      await view.click();
      await reads(page);
    }
  });
}

test('tells somebody without the app which one it is and whom to ask for it', async t => {
  const text = await reads(await open(t, 'Member', { app: APP }));
  saysWhomToAsk(text);
  await saysWhichApp(t, text);
});

for (const [code, who] of [['server_not_connected', 'who is not connected'], ['server_not_found', 'whose assistant knows no such connector'], ['needs_reauth', 'whose connection has ended']]) {
  test(`tells somebody ${who} how to connect, and whom to ask`, async t => {
    const text = await reads(await open(t, 'Member', { code }));
    for (const its of [CONNECTOR, ASSISTANT]) assert.ok(text.includes(its), `it does not name ${its}, but: ${text}`);
    assert.match(text.replaceAll(CONNECTOR, ''), /\bconnect\b/i, 'it does not say how to connect');
    saysWhomToAsk(text.replaceAll(CONNECTOR, '').replaceAll(ASSISTANT, ''));
  });
}
