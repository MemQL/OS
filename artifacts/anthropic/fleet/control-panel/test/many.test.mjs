// A large company: many machines, many people, many groups.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { open, calls, poll, eventually, textOf, sees, slab, bay, line, approve, button, inHand, unit, dragByFinger } from './open.mjs';

const MACHINES = { fn: (door, n) => { door.machines = Array.from({ length: n }, (_, i) => ({ ...door.machines[0], id: `m${i + 1}`, name: `Render node ${i + 1}`, shares: {} })); } };
const box = locator => locator.boundingBox();
const over = page => page.evaluate(() => document.documentElement.scrollWidth - innerWidth);

// ── Today's connector ──

test('has a button for every machine, also where there are more than it asks about at once', async t => {
  const page = await open(t, { fn: (door, n) => { door.speaks = 'today'; door.machines = Array.from({ length: n }, (_, i) => ({ ...door.machines[0], id: `m${i + 1}`, name: `Render node ${i + 1}` })); }, with: 47 }, { clock: true });
  await eventually(() => page.locator('.slab').count(), 47);
  await page.clock.runFor(3000);
  const pauses = () => page.locator('.slab').getByRole('button', { name: 'Pause' }).count();
  assert.equal(await pauses(), 20);
  assert.equal(await page.locator('.slab', { hasText: 'Reading what you can do with it' }).count(), 27, 'the others say what they wait for');
  // Whoever goes to the end is served there first.
  await page.locator('.slab').last().scrollIntoViewIfNeeded();
  await page.clock.runFor(21e3);
  assert.equal(await page.locator('.slab').last().getByRole('button', { name: 'Pause' }).count(), 1);
  await page.clock.runFor(21e3);
  await eventually(pauses, 47);
  assert.equal(await page.locator('.slab', { hasText: 'Reading what you can do' }).count(), 0);
  const made = (await calls(page, 'describe_app')).filter(c => c.input.record);
  assert.equal(made.length, 47, 'each was asked for once');
  assert.ok((await calls(page)).length < 65);
});

test('says nothing of a wait where the viewer simply may not', async t => {
  const page = await open(t, door => { door.speaks = 'today'; });
  await sees(page.locator('.slab').nth(2), /^Mac mini Paused It gets no work until it is resumed\.$/);
});

// ── The row of machines ──

test('has “Add machine” always in sight, and shows few machines in one calm row', async t => {
  for (const [width, n] of [[1200, 4], [1200, 8], [1200, 40], [960, 40], [720, 8], [400, 4], [400, 40]]) {
    const page = await open(t, { ...MACHINES, with: n }, { width });
    await eventually(() => page.locator('.strip [data-machine]').count(), n);
    const add = await box(button(page.locator('.strip'), 'Add machine')), strip = await box(page.locator('.strip'));
    assert.ok(add.x >= 0 && add.x + add.width <= width && add.y + add.height <= 700, `${n} at ${width}: ${JSON.stringify(add)}`);
    assert.ok(strip.height <= (n === 4 ? 76 : 240), `${n} at ${width}: ${strip.height} high`);
    assert.equal(await over(page), 0);
    // It stays where it is while the machines are looked through.
    const units = page.locator('.strip .units');
    await units.evaluate(el => { el.scrollTop = 1e6; el.scrollLeft = 1e6; });
    const last = await box(unit(page, `m${n}`)), again = await box(button(page.locator('.strip'), 'Add machine'));
    assert.deepEqual(again, add);
    assert.ok(last.x >= 0 && last.x + last.width <= width + 1, 'the last one can be reached');
  }
});

test('lets a mouse wheel look through many machines, and a name find one', async t => {
  const page = await open(t, { ...MACHINES, with: 40 });
  await eventually(() => page.locator('.strip [data-machine]').count(), 40);
  const units = page.locator('.strip .units'), b = await box(units);
  await page.mouse.move(b.x + 200, b.y + 40);
  await page.mouse.wheel(0, 300);
  await eventually(() => units.evaluate(el => el.scrollTop > 100), true);
  assert.ok(await units.evaluate(el => el.clientWidth / 5 > 170), 'names are not cut to a few letters');
  await page.getByLabel('Find a machine').fill('node 37');
  await eventually(() => page.locator('.strip [data-machine]').count(), 1);
  await unit(page, 'm37').click();
  await sees(slab(page), /^Render node 37/);
  await page.getByLabel('Find a machine').fill('');
  await eventually(() => page.locator('.strip [data-machine]').count(), 40);
  // The chosen one is in sight in its row.
  await eventually(async () => { const u = await box(unit(page, 'm37')), r = await box(units); return u.y >= r.y - 1 && u.y + u.height <= r.y + r.height + 1; }, true);
  const few = await open(t, { ...MACHINES, with: 6 });
  await unit(few, 'm1').waitFor();
  assert.equal(await few.getByLabel('Find a machine').count(), 0);
});

test('moves along when something is dragged to the edge of a row that scrolls', async t => {
  const page = await open(t, { ...MACHINES, with: 40 });
  const from = inHand(page, 'person.u2');
  await from.waitFor();
  const a = await box(from), units = page.locator('.strip .units'), r = await box(units);
  await page.mouse.move(a.x + 40, a.y + 20);
  await page.mouse.down();
  await page.mouse.move(a.x + 20, a.y, { steps: 3 });
  await page.mouse.move(r.x + 300, r.y + 40, { steps: 5 });
  await page.mouse.move(r.x + 300, r.y + r.height - 6, { steps: 5 });
  await eventually(() => units.evaluate(el => el.scrollTop > 120), true);
  await page.mouse.up();
  await approve(page).first().waitFor();
});

// ── People ──

const CROWD = door => {
  for (let i = 10; i < 460; i++) door.people.push({ id: `u${i}`, name: `Person ${i}`, email: `person${i}@example.test`, role: 'member' });
  door.people.push({ id: 'last', name: 'Zoë Last', email: 'zoe@example.test', role: 'member' });
  door.groups[1].people = door.people.slice(0, 80).map(p => p.id);
};
test('knows everybody, also from the pages that follow, and finds somebody on the last one', async t => {
  const page = await open(t, CROWD, { at: '#people' });
  await sees(bay(page, 'Example LLC'), /457 people now/);
  const pages = (await calls(page, 'peopleList.list')).map(c => c.input.after ?? '');
  assert.deepEqual(pages.filter(Boolean).slice(0, 2), ['c200', 'c400']);
  await page.getByLabel('Find a person', { exact: true }).fill('zoe@');
  await eventually(() => page.locator('.directory .person [data-person]').count(), 1);
  await sees(page.locator('.directory'), /Zoë Last/);
  await page.getByLabel('Find a person', { exact: true }).fill('zoe last');
  await sees(page.locator('.directory'), /Zoë Last/);
  await page.locator('.directory [data-from="person.last"]').click();
  await button(bay(page, 'Support'), 'Put Zoë Last here').click();
  await approve(bay(page, 'Support')).waitFor();
});

test('draws a long list as it is read, and stays quick', async t => {
  const page = await open(t, CROWD, { at: '#people' });
  const drawn = () => page.locator('.directory .person [data-person]').count();
  await page.locator('.directory .person').first().waitFor();
  assert.ok(await drawn() <= 120, 'not all at once');
  await page.locator('.directory .more-rows').scrollIntoViewIfNeeded();
  await eventually(async () => await drawn() > 60, true);
  for (let i = 0; i < 12 && await page.locator('.directory .more-rows').count(); i++) { await page.locator('.directory .more-rows').scrollIntoViewIfNeeded().catch(() => {}); await page.waitForTimeout(60); }
  await eventually(drawn, 457);
  // A large group shows some of its people, and all of them when asked.
  assert.ok(await bay(page, 'Build team').locator('.token').count() <= 12);
  await button(bay(page, 'Build team'), 'Show all 80').click();
  await eventually(() => bay(page, 'Build team').locator('.token').count(), 80);
  const took = await page.evaluate(async () => { const began = performance.now(); for (let i = 0; i < 5; i++) { door.people[1].name = `Ana ${i}`; await door.poll(0); await new Promise(requestAnimationFrame); } return (performance.now() - began) / 5; });
  assert.ok(took < 250, `${Math.round(took)} ms for a new reading`);
});

test('folds many groups on a phone, so that people are near, and still puts somebody into one', async t => {
  const page = await open(t, door => { door.fill(true); }, { at: '#people', width: 400, height: 820, touch: true });
  await page.locator('.directory .person').first().waitFor();
  const support = bay(page, 'Support'), fold = support.locator('.fold');
  assert.equal(await fold.getAttribute('aria-expanded'), 'false');
  await sees(support, /^Support 1 person$/);
  assert.ok((await page.locator('.directory').evaluate(el => el.getBoundingClientRect().top + scrollY)) < 1100);
  await fold.click();
  await sees(support, /Tomasz Zieliński/);
  await fold.click();
  await eventually(() => support.locator('.token').count(), 0);
  // What does not take somebody says so, folded or not, and nothing moves.
  const heights = () => page.evaluate(() => [...document.querySelectorAll('.bay')].map(el => Math.round(el.getBoundingClientRect().height)));
  const before = await heights();
  await page.locator('.rail [data-from="person.u3"]').click();
  await sees(bay(page, 'Build team'), /Leo Marsh is in it already/);
  assert.deepEqual(await heights(), before);
  await fold.click();
  await sees(support, /Put "Leo Marsh" .* into the group "Support".*Approve/);
  await page.evaluate(() => scrollTo(0, 0));
  await dragByFinger(page, page.locator('.rail [data-from="person.u2"]'), bay(page, 'Group 10'));
  await sees(bay(page, 'Group 10'), /Put "Ana Flores"/);
  const few = await open(t, null, { at: '#people', width: 400, height: 820 });
  await few.locator('.directory .person').first().waitFor();
  assert.equal(await few.locator('.fold').count(), 0, 'a few stay open');
});

test('follows the pages of groups and invitations too', async t => {
  const page = await open(t, door => {
    door.fill(true);
    Object.assign(door.pages, { 'peopleGroups.list': 3, 'peopleInvitations.list': 2 });
    door.invitations = Array.from({ length: 5 }, (_, i) => ({ ...door.invitations[0], id: `i${i}`, email: `guest${i}@example.test` }));
  }, { at: '#people' });
  await eventually(() => page.locator('.bay.group').count(), await page.evaluate(() => door.groups.length));
  await eventually(() => page.locator('.invitations .person').count(), 5);
});

test('keeps its people when a later page of them cannot be read, and says so', async t => {
  const page = await open(t, CROWD, { at: '#people' });
  await sees(bay(page, 'Example LLC'), /457 people now/);
  await page.evaluate(() => { let n = 0; const list = door.instead['peopleList.list'] = [undefined, { code: 'server_unavailable' }]; });
  await page.evaluate(() => door.watches.find(w => w.input.task === 'peopleList.list') && door.poll());
  await sees(page.locator('.fresh'), /Last read .*Trying again/);
  await sees(bay(page, 'Example LLC'), /457 people now/);
});
