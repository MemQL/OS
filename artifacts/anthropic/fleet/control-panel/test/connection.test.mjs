// Today's connector, the brand, and everything that can stand between the page
// and its connector.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { open, ASSISTANT, today, calls, asked, poll, eventually, textOf, sees, slab, line, button, inHand, bay, unit } from './open.mjs';

const notice = page => page.locator('.notice');
const color = (page, selector, property) => page.locator(selector).first().evaluate((el, p) => getComputedStyle(el)[p], property);

// ── Today's connector: machines, pause, resume, and nothing that is not there ──

test('looks whole with the released connector: every machine, its state, pause and resume', async t => {
  const page = await open(t, today);
  const slabs = page.locator('.slab');
  await sees(slabs.nth(0), /^Studio Mac Last in touch \d+:\d\d [AP]M Ready It takes work as it comes\. Pause$/);
  await sees(slabs.nth(1), /^MacBook Pro .*Needs a model.*It is connected, but none of its AI models is chosen for your company yet\. Models cannot be chosen on this page yet\. Pause$/);
  await sees(slabs.nth(2), /^Mac mini Paused It gets no work until it is resumed\.$/);
  await sees(slabs.nth(3), /^Attic Last in touch [A-Z][a-z]{2} \d+.* Offline/);
  await sees(page.locator('.notes'), /^Not available here yet: adding, sharing, renaming and removing machines, choosing their models, and people and groups\.$/);
  assert.equal(await page.locator('.strip, .rail, .tabs, .bay, .sockets, .only, .add').count(), 0);
  await button(slabs.nth(0), 'Pause').click();
  await sees(slabs.nth(0), /Paused.*Resume/);
  await button(slabs.nth(0), 'Resume').click();
  await sees(line(page), /can take some minutes/);
  assert.deepEqual((await asked(page)).map(c => ({ ...c, revision: undefined })), ['fleetPause.pause', 'fleetPause.resume'].map((task, i) => ({ app: 'fleet', task, record: 'm1', recordType: 'machine', request: ['Pause Studio Mac', 'Resume Studio Mac'][i], surface: 'page', revision: undefined })));
  const tasks = new Set((await calls(page, 'read_data')).map(c => c.input.task));
  assert.deepEqual([...tasks], ['fleetMachines.list'], 'it asks for nothing this connector does not have');
});

test('gives a single machine the page, with what its button does in the app’s own words', async t => {
  const page = await open(t, door => { door.speaks = 'today'; door.machines.length = 1; });
  await sees(slab(page), /Studio Mac.*Ready.*Pause.*Stop assigning work to this machine/);
  assert.equal(await page.locator('.plain[data-one]').count(), 1);
});

test('says how many machines are not shown because their access was taken away', async t => {
  const page = await open(t, door => { door.speaks = 'today'; door.machines[3].revoked = true; });
  await sees(page.locator('.notes'), /1 machine whose access was taken away is not shown/);
  assert.equal(await page.locator('.slab').count(), 3);
});

test('says that there is no machine, and shows one as soon as it is paired', async t => {
  const page = await open(t, door => { door.speaks = 'today'; door.kept = door.machines; door.machines = []; });
  await sees(notice(page), /No machine yet.*as soon as it was added or shared with you\. Machines cannot be added on this page yet\.$/);
  await page.evaluate(() => { door.machines = door.kept; });
  await poll(page);
  await sees(slab(page), /Studio Mac/);
});

test('does not say that adding is not there yet to somebody who may not add', async t => {
  const page = await open(t, door => { door.viewer = 'u6'; door.machines = []; });
  await sees(notice(page), /No machine yet.*as soon as it was added or shared with you\.$/);
});

test('says when it could not be read what can be done with a machine, and asks again', async t => {
  for (const speaks of ['today', 'contract']) {
    const page = await open(t, { fn: (door, speaks) => { door.speaks = speaks; const { describe } = door; door.faulty = true; const { use } = window.claude; window.claude = Object.freeze({ use: async name => { const mcp = await use(name); return { ...mcp, callTool: (server, tool, input, how) => (door.faulty && tool === 'describe_app' && input.record ? Promise.reject(Object.assign(new Error('no'), { code: 'server_unavailable' })) : mcp.callTool(server, tool, input, how)) }; } }); }, with: speaks });
    await sees(slab(page), /Ready It takes work as it comes\. What you can do with it could not be read\. This page asks again by itself\./);
    assert.doesNotMatch(await textOf(slab(page)), /Reading what/);
    await page.evaluate(() => { door.faulty = false; });
    await poll(page);
    await button(slab(page), 'Pause').waitFor();
    assert.doesNotMatch(await textOf(slab(page)), /could not be read/);
  }
});

test('shows more by itself once the connector can do more', async t => {
  const page = await open(t, today);
  await sees(slab(page), /Studio Mac/);
  await page.evaluate(() => { door.speaks = 'contract'; const real = Date.now; Date.now = () => real() + 400e3; Object.defineProperty(document, 'hidden', { configurable: true, get: () => false }); document.dispatchEvent(new Event('visibilitychange')); });
  await poll(page);
  await sees(page.locator('.tabs'), /Machines People/);
  await inHand(page, 'person.u2').waitFor();
  await sees(bay(page, 'Inference'), /Build team/);
});

test('says a refusal in plain words, and that nothing changed', async t => {
  const page = await open(t, today);
  await button(slab(page), 'Pause').waitFor();
  await page.evaluate(() => { door.instead.run_action = [{ refused: { code: 'not_allowed', message: 'Your role or this record does not allow this.' } }]; });
  await button(slab(page), 'Pause').click();
  await sees(line(page), /Nothing was changed\. You may not do this, or not any longer\./);
  await button(line(page), 'Close').click();
  await eventually(() => textOf(line(page)), '');
});

test('sends nobody to a screen that need not be there', async t => {
  const page = await open(t, today);
  await button(slab(page), 'Pause').waitFor();
  for (const [message, says] of [
    ['This needs you, signed in.', /^Nothing was changed\. This cannot be done on this page\.$/],
    ['Its owner has asked to keep it running until noon.', /^Nothing was changed\. Its owner has asked to keep it running until noon\.$/],
  ]) {
    await page.evaluate(message => { door.instead.run_action = [{ refused: { code: 'needs_confirmation', message } }]; }, message);
    await button(slab(page), 'Pause').click();
    await sees(line(page).locator('span').first(), says);
    assert.doesNotMatch(await textOf(page.locator('body')), /signed in/);
    await button(line(page), 'Close').click();
    await eventually(() => textOf(line(page)), '');
  }
});

test('says what of a machine cannot be approved here, and offers none of it', async t => {
  const page = await open(t, door => { door.asks = false; });
  await sees(page.locator('.notes'), /^Not possible here just now: sharing a machine and removing a machine\.$/);
  await sees(bay(page, 'Inference'), /Build team/);
  assert.equal(await page.locator('.rail').count(), 0);
  assert.equal(await button(slab(page), 'More for this machine').count(), 0);
  assert.doesNotMatch(await textOf(page.locator('.stage')), /Drag|Lend it|Your role/);
  for (const name of ['Pause', 'Rename']) await button(slab(page), name).waitFor();
  await button(bay(page, 'Inference'), 'Stop sharing with Build team').click();
  await sees(line(page), /Build team can no longer use inference/);
  assert.equal(await button(line(page), 'Share again').count(), 0);
  // Leo has no machine of his own, so he misses nothing.
  const leo = await open(t, door => { door.asks = false; door.viewer = 'u3'; });
  await sees(slab(leo), /Studio Mac/);
  await leo.waitForTimeout(200);
  assert.equal(await leo.locator('.notes').count(), 0);
});

test('gives the reference of a failure, and tells no answer from a no', async t => {
  const page = await open(t, today);
  await button(slab(page), 'Pause').waitFor();
  for (const [answer, says] of [
    [{ error: { message: 'Something went wrong. Contact an administrator with this reference.', error_id: 'ERR-42' } }, /ERR-42.*see how things stand/],
    [{ code: 'upstream_error' }, /No answer came back.*see how things stand/],
    [{ code: 'approval_required' }, new RegExp(`You did not allow it in ${ASSISTANT}, so nothing was changed`)],
  ]) {
    await page.evaluate(a => { door.instead.run_action = [a]; }, answer);
    await button(slab(page), 'Pause').click();
    await sees(line(page), says);
    await button(slab(page), 'Pause').waitFor();
  }
});

// ── Between the page and its connector ──

const APART = {
  server_not_connected: /not connected.*MemQL - Example LLC.*Connectors/i,
  needs_reauth: /ended.*MemQL - Example LLC/i,
  selection_required: /more than one/i,
  not_in_manifest: /not allowed/i,
  consent_required: /not allowed/i,
  approval_required: /approv|allow/i,
  blocked_by_policy: /not available/i,
};
// Whom to ask is said where nobody can go on by themselves without ever having had access.
const ASKS = ['server_not_connected', 'needs_reauth'];
test('says for each way the assistant can turn it down what to do, no two alike, and blames nobody', async t => {
  const seen = new Map();
  for (const [code, says] of Object.entries(APART)) {
    const page = await open(t, { fn: (door, code) => { door.assistant = { code }; }, with: code });
    await sees(notice(page), says);
    assert.equal(await page.locator('.slab').count(), 0);
    const text = await textOf(notice(page));
    (ASKS.includes(code) ? assert.match : assert.doesNotMatch)(text, /administrator|admin/i);
    seen.set(code, text);
  }
  assert.equal(new Set(seen.values()).size, seen.size - 1, 'only not_in_manifest and consent_required are the same thing');
});

// Whoever publishes the page says what the assistant is called. The name here is of the
// tests' own, so a sentence that has another one says what it was not told.
test('calls the assistant by the name it was given, in every sentence that has it', async t => {
  const its = '“MemQL - Example LLC”', settings = `in ${ASSISTANT}’s settings, under Connectors. This page then goes on by itself.`;
  for (const [set, says] of [
    [{ noMcp: true }, `Open this page in ${ASSISTANT} It works through your own connector ${its}, which this view cannot reach.`],
    [{ assistant: { code: 'needs_reauth' } }, `The connection has ended Connect ${its} again ${settings} If that does not let you in, ask your administrator.`],
    [{ assistant: { code: 'server_not_connected' } }, `Not connected Add or connect ${its} ${settings} If you have never had access, ask your administrator.`],
    [{ assistant: { code: 'selection_required' } }, `You have more than one that is named ${its}. Choose one when ${ASSISTANT} asks, or keep only one ${settings}`],
    [{ assistant: { code: 'blocked_by_policy' } }, `${ASSISTANT} does not let the page use it.`],
    [{ assistant: { code: 'approval_required' } }, `${ASSISTANT} asks you when you press the button.`],
    [{ assistant: { code: 'upstream_error' } }, `If ${ASSISTANT} asked whether this page may use your connector, ask again and allow it.`],
    [{ instead: { get_brand: [{ never: true }] } }, `${ASSISTANT} may first ask whether this page may use your connector.`],
  ]) {
    const page = await open(t, { fn: (door, set) => { Object.assign(door, set); }, with: set });
    await sees(notice(page), new RegExp(says.replace(/[.]/g, '\\.')));
  }
  // What the page says before its scripts run.
  const early = await open(t);
  await early.setContent(readFileSync(path.join(process.env.PAGE, 'index.html'), 'utf8'));
  assert.match(await textOf(notice(early)), new RegExp(`${ASSISTANT} may first ask whether this page may use your connector\\.`));
  // What it says of a change.
  const page = await open(t);
  for (const [code, says] of [['bad_request', `${ASSISTANT} does not let this page do that, so`], ['approval_required', `You did not allow it in ${ASSISTANT}, so`]]) {
    await button(slab(page), 'Pause').waitFor();
    await page.evaluate(code => { door.instead.run_action = [{ code }]; }, code);
    await button(slab(page), 'Pause').click();
    await sees(line(page), new RegExp(`${says} nothing was changed\\.`));
  }
});

// ── Without Fleet ──

test('says that somebody does not have Fleet and whom to ask, and shows them the people all the same', async t => {
  const says = /^Fleet is not open to you This page works with the app Fleet\. Ask your administrator for it\. This page then goes on by itself\.$/;
  const page = await open(t, door => { door.lacks = ['fleet']; });
  await sees(notice(page), says);
  assert.equal(await page.locator('.slab, .strip, .rail').count(), 0);
  await page.getByRole('link', { name: 'People' }).click();
  await sees(page.locator('.directory'), /Ana Flores/);
  const neither = await open(t, door => { door.lacks = ['fleet', 'people']; });
  await sees(notice(neither), says);
  assert.equal(await neither.locator('.tabs').count(), 0);
  // An instance can also be without the app.
  const gone = await open(t, door => { door.instead['fleetMachines.list'] = Array(9).fill({ refused: { code: 'not_offered', message: 'This is not open to assistants.' } }); });
  await sees(notice(gone), says);
});

test('goes on by itself once somebody has Fleet, with all that they may do', async t => {
  const page = await open(t, door => { door.lacks = ['fleet']; });
  await sees(notice(page), /Fleet is not open to you/);
  await sees(page.locator('.tabs'), /People/);
  await page.evaluate(() => { door.lacks = []; });
  await poll(page);
  await button(slab(page), 'Pause').waitFor();
  await inHand(page, 'person.u2').waitFor();
  await button(page.locator('.strip'), 'Add machine').waitFor();
});

test('asks the viewer once, with the first call alone, and only for the four tools it was given', async t => {
  const page = await open(t);
  await sees(slab(page), /Studio Mac/);
  const made = await calls(page);
  assert.equal(made[0].tool, 'get_brand');
  assert.ok(made.every(c => c.server === 'MemQL - Example LLC'));
  assert.ok(made.every(c => ['get_brand', 'read_data', 'describe_app', 'run_action'].includes(c.tool)));
});

test('asks again after a no only when the viewer presses the button', async t => {
  const page = await open(t, door => { door.assistant = { code: 'not_in_manifest' }; });
  await sees(notice(page), /not allowed/);
  const before = (await calls(page)).length;
  assert.equal(await page.evaluate(() => door.watches.length), 0);
  await page.evaluate(() => { for (let i = 0; i < 5; i++) window.dispatchEvent(new Event('focus')); });
  await page.waitForTimeout(100);
  assert.equal((await calls(page)).length, before);
  await page.evaluate(() => { door.assistant = null; });
  await button(notice(page), 'Ask again').click();
  await sees(slab(page), /Studio Mac/);
});

test('goes on with a press where each read needs an approval', async t => {
  const page = await open(t, door => { door.assistant = { code: 'approval_required' }; });
  await sees(notice(page), /approval/i);
  const before = (await calls(page)).length;
  await page.evaluate(() => { door.assistant.allowsWhenAsked = true; });
  await poll(page);
  assert.equal((await calls(page)).length, before, 'nothing asks the viewer but the button');
  await button(notice(page), 'Go on').click();
  await sees(slab(page), /Studio Mac/);
});

test('does not nag when the assistant’s question was left without an answer', async t => {
  const page = await open(t, door => { door.authStatus = 'unknown'; door.assistant = { code: 'upstream_error', retryable: true }; });
  await sees(notice(page), /No answer/);
  assert.equal(await page.evaluate(() => door.watches.length), 0);
  const before = (await calls(page)).length;
  await page.evaluate(() => { window.dispatchEvent(new Event('focus')); });
  await page.waitForTimeout(100);
  assert.equal((await calls(page)).length, before);
  await page.evaluate(() => { door.assistant = null; });
  await button(notice(page), 'Ask again').click();
  await sees(slab(page), /Studio Mac/);
});

test('says when MemQL does not answer at the start, and shows everything once it does', async t => {
  const page = await open(t, door => { door.assistant = { code: 'server_unavailable', retryable: true }; });
  await sees(notice(page), /did not answer/);
  await page.evaluate(() => { door.assistant = null; });
  await poll(page);
  await sees(slab(page), /Studio Mac/);
  await sees(page.locator('h1'), /memql-example/);
  await sees(page.locator('.tabs'), /People/);
  await sees(bay(page, 'Inference'), /Build team/);
});

test('takes everything away when the connection ends, and comes back by itself', async t => {
  const page = await open(t);
  await sees(slab(page), /Studio Mac/);
  await inHand(page, 'person.u2').waitFor();
  await page.evaluate(() => { door.assistant = { code: 'needs_reauth' }; });
  await poll(page);
  await sees(notice(page), /connection has ended/i);
  assert.doesNotMatch(await textOf(page.locator('main')), /Studio Mac|Ana Flores/);
  assert.equal(await textOf(page.locator('.fresh')), '', 'nor does it say how fresh they are');
  await page.evaluate(() => { door.assistant = null; window.dispatchEvent(new Event('focus')); });
  await sees(slab(page), /Studio Mac/);
  await inHand(page, 'person.u2').waitFor();
  assert.equal(await page.evaluate(() => door.watches.length), 3);
});

test('shows nobody of before the connection ended until they were read again', async t => {
  const page = await open(t, null, { at: '#people' });
  await sees(page.locator('.directory'), /Ana Flores/);
  await page.evaluate(() => { door.assistant = { code: 'needs_reauth' }; });
  await poll(page);
  await sees(notice(page), /connection has ended/i);
  await page.evaluate(() => { door.instead['peopleList.list'] = [{ never: true }]; door.assistant = null; window.dispatchEvent(new Event('focus')); });
  await sees(page.locator('main'), /Reading the people/);
  assert.doesNotMatch(await textOf(page.locator('main')), /Ana Flores/);
});

test('shows nothing to somebody else who signs in meanwhile', async t => {
  const page = await open(t);
  await sees(slab(page), /Studio Mac/);
  await page.getByRole('link', { name: 'People' }).click();
  await button(page.locator('.directory'), 'Invite').click();
  await page.getByLabel('Email address').fill('secret@example.test');
  await page.evaluate(() => { door.assistant = { code: 'user_changed' }; });
  await poll(page);
  await eventually(async () => /Studio Mac|Ana Flores/.test(await textOf(page.locator('body'))), false);
  assert.equal(await page.evaluate(() => sessionStorage.length), 0, 'nor is anything kept that the first one typed');
  const before = (await calls(page)).length;
  await page.evaluate(() => { window.dispatchEvent(new Event('focus')); });
  await page.waitForTimeout(100);
  assert.equal((await calls(page)).length, before);
  assert.equal(await page.evaluate(() => door.watches.length), 0);
});

test('shows the assistant’s own sentence where no connector may run, and where to open it when there is none', async t => {
  const held = await open(t, door => { door.assistant = { code: 'held_export', message: 'Connectors are off for this <b>artifact</b>.' }; });
  await sees(notice(held), /Connectors are off for this <b>artifact<\/b>\./);
  const none = await open(t, door => { door.noMcp = true; });
  await sees(notice(none), new RegExp(`^Open this page in ${ASSISTANT} `));
});

test('keeps what it read when one read fails, says so, and asks later what may be done', async t => {
  const page = await open(t, today);
  await sees(slab(page), /Studio Mac/);
  for (const answer of [{ code: 'server_unavailable', retryable: true }, { refused: { code: 'try_again', message: 'Try again shortly.', retryAfterSeconds: 5 } }, { error: { message: 'Something went wrong.', error_id: 'ERR-99' } }]) {
    await page.evaluate(a => { door.instead.read_data = [a]; }, answer);
    await poll(page);
    await sees(page.locator('.fresh'), /Last read .*Trying again/);
    await sees(slab(page), /Studio Mac/);
    await poll(page);
    await sees(page.locator('.fresh'), /^Updated/);
  }
  const later = await open(t, door => { door.speaks = 'today'; door.instead.describe_app = Array(99).fill({ code: 'server_unavailable' }); });
  await sees(slab(later), /Studio Mac/);
  assert.equal(await later.locator('.slab button').count(), 0);
  await later.evaluate(() => { door.instead = {}; });
  await poll(later);
  await button(slab(later), 'Pause').waitFor();
  // One of the two apps can fail alone. It is asked for again with the next
  // reading, and then what waited for it goes on as well.
  const half = await open(t, door => {
    door.instead['describe_app people'] = [{ code: 'server_unavailable' }];
    sessionStorage.setItem('page.who', '"u1"');
    sessionStorage.setItem('page.inviting', JSON.stringify({ email: 'kim@example.test', role: 'member', group: '' }));
  }, { at: '#people' });
  await sees(slab(half), /Studio Mac/);
  await eventually(async () => (await calls(half, 'describe_app')).filter(c => c.input.app === 'people').length, 1);
  assert.equal(await half.locator('.tabs').count(), 0);
  await poll(half);
  await half.locator('.tabs').getByRole('link', { name: 'People' }).waitFor();
  await eventually(() => half.getByLabel('Email address').inputValue().catch(() => ''), 'kim@example.test');
  // A connector without the app is not asked again and again.
  const without = await open(t, today);
  await sees(slab(without), /Studio Mac/);
  for (let i = 0; i < 3; i++) await poll(without);
  assert.equal((await calls(without, 'describe_app')).filter(c => c.input.app === 'people').length, 1);
});

// ── What others wrote ──

const NASTY = '<img src=x onerror="window.ran=1">"\'&amp; ' + 'x'.repeat(62);
const RTL = '\u202eevil\u202c \u05e9\u05dc\u05d5\u05dd';
test('writes hostile, right-to-left and very long names as text everywhere', async t => {
  assert.equal(NASTY.length, 104);
  const set = { fn: (door, [nasty, rtl]) => {
    door.brand = { name: nasty };
    door.people[1].name = nasty; door.people[2].name = rtl; door.people[2].email = `${nasty}@example.test`;
    door.groups[1].name = nasty; door.groups[2].name = rtl;
    door.machines[0].name = nasty; door.machines[0].chip = nasty; door.machines[0].system = nasty; door.machines[0].models = [nasty];
    door.machines[1].name = rtl; door.chosen.small = [nasty]; door.needs = [nasty]; door.command = nasty;
    door.invitations[0].email = `${nasty}@example.test`; door.roles[2].name = nasty; door.roles[2].says = nasty;
  }, with: [NASTY, RTL] };
  for (const width of [1200, 400]) {
    const page = await open(t, set, { width });
    // Names the innermost thing that is too wide.
    const whole = async () => assert.equal(await page.evaluate(() => {
      const d = document.documentElement;
      if (d.scrollWidth <= innerWidth) return '';
      for (let at = document.body; ;) {
        const kid = [...at.children].find(k => { const was = k.style.cssText; k.style.setProperty('overflow', 'clip', 'important'); const fits = d.scrollWidth <= innerWidth; k.style.cssText = was; return fits; });
        if (!kid) return `${at.tagName}.${at.className} by ${d.scrollWidth - innerWidth}: ${at.textContent.slice(0, 60)}`;
        at = kid;
      }
    }), '', `overflows at ${width}`);
    await eventually(() => slab(page).locator('h2').evaluate(el => el.firstChild.data), NASTY);
    await eventually(() => page.locator('h1 bdi').textContent(), NASTY);
    await whole();
    await inHand(page, 'person.u2').click();
    await button(bay(page, 'Inference'), /use it$/).click();
    const says = bay(page, 'Inference').locator('.says');
    await eventually(() => says.textContent().catch(() => ''), `Let "${NASTY}" use inference on "${NASTY}".`);
    assert.equal((await asked(page))[0].request, `Share inference on ${NASTY} with ${NASTY}`);
    await whole();
    await page.evaluate(() => door.decide(undefined, 'approved'));
    await sees(line(page), /can use inference on/);
    await whole();
    await page.locator('.socket').first().evaluate(el => el.scrollIntoView({ block: 'center' }));
    await page.locator('.socket').first().click();
    await sees(page.getByRole('menu'), /<img src=x/);
    await page.keyboard.press('Escape');
    await page.getByRole('link', { name: 'People' }).click();
    await sees(page.locator('.directory'), /<img src=x/);
    await whole();
    await page.locator('.strip, .tabs').first().waitFor();
    await page.getByRole('link', { name: 'Machines' }).click();
    await page.locator('.add').click();
    await button(slab(page), 'Next').click();
    await eventually(() => page.locator('.command code').textContent().catch(() => ''), NASTY);
    await whole();
    assert.equal(await page.evaluate(() => window.ran), undefined);
    assert.equal(await page.locator('main img, main script, .say img').count(), 0);
  }
});

// ── The company's look ──

const KIT = {
  name: 'Harbour & Pine',
  light: { background: '#FBF7EF', text: '#1D2A24', accent: '#C8442B', onAccent: '#FFFFFF' },
  dark: { background: '#13201B', text: '#F1EADC', accent: '#FF8A6B', onAccent: '#2A0D05' },
};
const svg = c => ({ mediaType: 'image/svg+xml', data: Buffer.from(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 9 9"><rect width="9" height="9" fill="${c}"/></svg>`).toString('base64') });

test('wears the brand of the viewer’s company, by day and by night', async t => {
  const kit = { fn: (door, kit) => { door.brand = kit; }, with: { ...KIT, markLight: svg('#111111'), markDark: svg('#eeeeee') } };
  const mark = async page => Buffer.from((await page.locator('.mark').getAttribute('src').catch(() => ',')).split(',')[1], 'base64').toString();
  for (const [dark, bg, ink, accent, drawn] of [[false, 'rgb(251, 247, 239)', 'rgb(29, 42, 36)', 'rgb(255, 138, 107)', /#111111/], [true, 'rgb(19, 32, 27)', 'rgb(241, 234, 220)', 'rgb(255, 138, 107)', /#eeeeee/]]) {
    const page = await open(t, kit, { dark });
    await sees(page.locator('h1'), /Harbour & Pine/);
    await sees(slab(page), /Ready/);
    assert.equal(await color(page, 'body', 'backgroundColor'), bg);
    assert.equal(await color(page, 'body', 'color'), ink);
    await eventually(() => color(page, '.display', 'backgroundColor'), accent, 'a machine at work is lit in the accent');
    assert.match(await mark(page), drawn);
  }
  const other = await open(t, kit, { theme: 'dark' });
  await sees(other.locator('h1'), /Harbour/);
  await eventually(() => color(other, 'body', 'backgroundColor'), 'rgb(19, 32, 27)', 'the viewer’s own choice of theme wins');
  await eventually(async () => /#eeeeee/.test(await mark(other)), true);
});

test('puts the brand on later when it could not be read as the page began', async t => {
  const page = await open(t, { fn: (door, kit) => {
    door.brand = kit;
    door.instead.get_brand = [{ refused: { code: 'try_again', message: 'This cannot be done just now. Try again shortly.', retryAfterSeconds: 5 } }];
  }, with: KIT });
  await sees(slab(page), /Studio Mac/);
  await eventually(async () => (await calls(page, 'get_brand')).length, 1);
  assert.doesNotMatch(await textOf(page.locator('h1')), /Harbour/);
  await poll(page);
  await sees(page.locator('h1'), /Harbour & Pine/);
  // Once it has the brand, or was told that there is none for it, it does not ask again.
  await poll(page);
  await page.waitForTimeout(100);
  assert.equal((await calls(page, 'get_brand')).length, 2);
  const none = await open(t, door => { door.instead.get_brand = [{ refused: { code: 'not_offered', message: 'This is not open to assistants.' } }]; });
  await sees(slab(none), /Studio Mac/);
  await poll(none);
  await none.waitForTimeout(100);
  assert.equal((await calls(none, 'get_brand')).length, 1);
});

test('is plain, with the name as given, when there is no kit, and takes only colours and pictures from one', async t => {
  const page = await open(t);
  await sees(page.locator('h1'), /memql-example/);
  assert.equal(await page.locator('.mark').count(), 0);
  const bad = await open(t, door => {
    door.brand = { name: 'X', light: { background: 'url(https://example.test/x)', text: '#111111', accent: '#222222', onAccent: '#ffffff' }, dark: { background: '#000000', text: '#ffffff', accent: '#dddddd', onAccent: '#000000' }, mark: { mediaType: 'text/html', data: 'PHNjcmlwdD4=' } };
  });
  await sees(bad.locator('h1'), /X/);
  assert.equal(await color(bad, 'body', 'backgroundColor'), 'rgb(244, 244, 242)');
  assert.equal(await bad.locator('.mark').count(), 0);
});

test('names MemQL only where a person needs it', async t => {
  const page = await open(t);
  await sees(bay(page, 'Inference'), /Build team/);
  const word = async () => (await textOf(page.locator('body'))).match(/MemQL/g)?.length ?? 0;
  assert.equal(await word(), 0);
  await unit(page, 'm4').click();
  assert.equal(await word(), 0);
  await page.getByRole('link', { name: 'People' }).click();
  await sees(page.locator('.directory'), /Ana Flores/);
  assert.equal(await word(), 0);
  await page.getByRole('link', { name: 'Machines' }).click();
  await unit(page, 'm1').click();
  await inHand(page, 'person.u2').click();
  await button(bay(page, 'Inference'), /use it$/).click();
  await sees(bay(page, 'Inference'), /Your company’s sign-in page opens in a new tab and shows you the same sentence/);
  assert.equal(await word(), 0);
  // Where the connector has to be found, it is called by its name, and nothing else is.
  for (const code of [...Object.keys(APART), 'server_unavailable', 'upstream_error']) {
    const page = await open(t, { fn: (door, code) => { door.assistant = { code }; }, with: code });
    await sees(notice(page), /\w/);
    await eventually(async () => /Reading the machines/.test(await textOf(notice(page))), false);
    assert.doesNotMatch((await textOf(page.locator('body'))).replaceAll('“MemQL - Example LLC”', ''), /MemQL/, code);
  }
});

// ── Readings that fail ──

test('says how fresh the view is that is open, and what could not be read, in its place', async t => {
  // The first reading of the people fails.
  const page = await open(t, door => { door.instead['peopleList.list'] = Array(50).fill({ error: { message: 'Something went wrong. Contact an administrator with this reference.', error_id: 'ERR-51' } }); }, { at: '#people' });
  await sees(page.locator('main'), /The people could not be read.*ERR-51.*asks again by itself/);
  assert.doesNotMatch(await textOf(page.locator('main')), /Reading the people/);
  assert.doesNotMatch(await textOf(page.locator('.fresh')), /^Updated/);
  await page.evaluate(() => { door.instead = {}; });
  await poll(page);
  await sees(page.locator('.directory'), /Ana Flores/);
  await sees(page.locator('.fresh'), /^Updated/);
  // A later one fails: the rows stay, with their time.
  const time = async () => (await textOf(page.locator('.fresh'))).match(/\d+:\d\d [AP]M/)?.[0];
  const was = await time();
  await page.evaluate(() => { door.shift += 600e3; door.instead['peopleList.list'] = Array(50).fill({ code: 'server_unavailable' }); });
  await poll(page);
  await sees(page.locator('.fresh'), /Last read .* Trying again/);
  assert.equal(await time(), was, 'the machines, which could be read, do not make the people any newer');
  // And in the view of the machines, which are fine, it is not said.
  await page.getByRole('link', { name: 'Machines' }).click();
  await poll(page);
  await sees(page.locator('.fresh'), /^Updated/);
});

test('says why there is nobody to share with, no group and no next step', async t => {
  const FAULT = { error: { message: 'Something went wrong. Contact an administrator with this reference.', error_id: 'ERR-52' } };
  const page = await open(t, { fn: (door, f) => { for (const task of ['fleetRecipients.list', 'fleetExpected.status', 'peopleGroups.list', 'peopleInvitations.list', 'fleetModels.list']) door.instead[task] = Array(50).fill(f); }, with: FAULT });
  await sees(page.locator('.rail'), /People and groups could not be read.*ERR-52/);
  await sees(page.locator('.sockets'), /could not be read.*ERR-52/);
  await sees(page.locator('.fresh'), /Trying again/);
  await button(page.locator('.strip'), 'Add machine').click();
  await sees(slab(page), /could not be read.*ERR-52/);
  assert.equal(await button(slab(page), 'Next').isDisabled(), true);
  await page.getByRole('link', { name: 'People' }).click();
  await sees(page.locator('.stage'), /The groups could not be read.*ERR-52/);
  await sees(page.locator('.directory'), /Ana Flores.*The invitations could not be read.*ERR-52/);
});

test('goes on by itself also when the assistant cannot say how the connection stands, and lets the viewer try', async t => {
  const page = await open(t);
  await sees(slab(page), /Studio Mac/);
  await page.evaluate(() => { door.authStatus = 'unknown'; door.assistant = { code: 'server_not_connected' }; });
  await poll(page);
  await sees(notice(page), /Not connected/);
  await page.evaluate(() => { door.assistant = null; window.dispatchEvent(new Event('focus')); });
  await sees(slab(page), /Studio Mac/);
  const other = await open(t, door => { door.assistant = { code: 'needs_reauth' }; });
  await sees(notice(other), /connection has ended/i);
  await other.evaluate(() => { door.assistant = null; });
  await button(notice(other), 'Try again').click();
  await sees(slab(other), /Studio Mac/);
});

test('draws whatever comes in place of a text as text', async t => {
  const page = await open(t, door => {
    door.machines[0].name = { tag: 'a', props: { href: 'javascript:window.ran=1' }, kids: [{ text: 'Press me' }] };
    door.machines[1].name = { tag: 'iframe', props: { srcdoc: '<script>parent.ran=1</script>' }, kids: [] };
    door.machines[2].system = { tag: 'img', props: { src: 'x', onerror: 'window.ran=1' }, kids: [] };
    door.people[1].name = { tag: 'a', props: { href: 'javascript:window.ran=1' }, kids: [] };
  });
  await page.locator('.unit').nth(1).waitFor();
  await page.waitForTimeout(200);
  assert.equal(await page.evaluate(() => window.ran), undefined);
  assert.equal(await page.locator('main a, main iframe, main img').count(), 0);
});
