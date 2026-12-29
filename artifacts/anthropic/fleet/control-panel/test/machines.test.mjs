// The machines: who may use them, how they stand, and adding one.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { open, today, calls, asked, work, poll, decide, back, pass, eventually, textOf, sees, slab, bay, inHand, unit, line, approve, button, carry, drag, dragByFinger } from './open.mjs';

const SHARE = { app: 'fleet', task: 'fleetLend.share', record: 'm1', recordType: 'machine', inputs: { capability: 'inference', kind: 'person', who: 'u2' }, revision: '0a1b2c3d4e5f', request: 'Share inference on Studio Mac with Ana Flores', surface: 'page' };
const shares = page => page.evaluate(() => door.machines.find(m => m.id === 'm1').shares.inference.map(s => `${s.kind}.${s.id}`));

// ── Sharing ──

test('drags a person into a slot: places show whether they take them, and the slot waits for the touch', async t => {
  const page = await open(t), slot = bay(page, 'Inference');
  await sees(slot, /Build team/);
  const hand = await carry(page, inHand(page, 'person.u2'), slot);
  await sees(slot, /Let Ana Flores use it/);
  assert.equal(await slot.getAttribute('data-take'), 'yes');
  assert.equal(await slot.getAttribute('data-over'), '');
  assert.equal(await bay(page, 'Workbench').getAttribute('data-take'), 'no');
  await sees(bay(page, 'Workbench'), /Not available yet/);
  assert.equal(await unit(page, 'm3').getAttribute('data-take'), 'no', 'somebody else’s machine steps back');
  assert.equal(await page.locator('.ghost').count(), 1);
  await hand.drop();

  await sees(slot, /Ana Flores Let "Ana Flores" use inference on "Studio Mac"\. It has Apple M4 Max and 64 GiB\. This is "ana@example\.test"\. Their requests run on this machine\. You can take this back at any time\. Approve with your passkey/);
  assert.deepEqual(await asked(page), [SHARE]);
  assert.deepEqual(await shares(page), ['group.g2'], 'nothing is changed before the touch');
  const link = approve(slot);
  assert.equal(await link.getAttribute('href'), 'https://id.example.test/approve?request=ap1');
  assert.equal(await link.getAttribute('target'), '_blank');
  assert.equal(await link.getAttribute('rel'), 'noopener');
  await eventually(() => page.locator('.ghost').count(), 0);

  await decide(page, 'approved');
  await sees(line(page), /Ana Flores can use inference on Studio Mac/);
  await eventually(() => approve(slot).count(), 0);
  await eventually(() => slot.locator('.token .name').allInnerTexts(), ['Build team', 'Ana Flores']);
  const kept = (await calls(page, 'run_action')).at(-1).input;
  assert.deepEqual(kept, { ...SHARE, approval: 'ap1' }, 'the same change, and the approval');
  assert.deepEqual(await work(page), ['fleetLend.share']);
});

test('what cannot be shared says why, and dropping there does nothing', async t => {
  const page = await open(t);
  await sees(bay(page, 'Inference'), /Build team/);
  const hand = await carry(page, inHand(page, 'group.g2'), bay(page, 'Inference'));
  await sees(bay(page, 'Inference'), /Build team has it already/);
  await hand.drop();
  await drag(page, inHand(page, 'person.u2'), bay(page, 'Workbench'));
  await drag(page, inHand(page, 'person.u2'), page.locator('.display').first());
  await unit(page, 'm3').click();
  await sees(slab(page), /Belongs to Ana Flores/);
  await inHand(page, 'person.u3').click();
  await sees(bay(page, 'Inference'), /Only Ana Flores can share it/);
  await bay(page, 'Inference').click();
  await page.waitForTimeout(150);
  assert.deepEqual(await asked(page), []);
});

test('puts back what was let go outside the page', async t => {
  const page = await open(t);
  await carry(page, inHand(page, 'person.u2'), bay(page, 'Inference'));
  await page.evaluate(() => document.dispatchEvent(new PointerEvent('pointermove', { bubbles: true, pointerId: 1, pointerType: 'mouse', isPrimary: true, buttons: 0, clientX: 300, clientY: 300 })));
  await eventually(() => page.locator('.ghost').count(), 0);
  assert.equal(await page.evaluate(() => document.documentElement.dataset.holding), undefined);
  assert.deepEqual(await asked(page), []);
});

test('picks up with a click and places with a click', async t => {
  const page = await open(t), slot = bay(page, 'Inference');
  await inHand(page, 'group.g3').click();
  await sees(line(page), /Support is picked up/);
  assert.equal(await inHand(page, 'group.g3').getAttribute('aria-pressed'), 'true');
  await slot.click({ position: { x: 90, y: 14 } });
  await sees(slot, /Let the group "Support" use inference on "Studio Mac"\. It has Apple M4 Max and 64 GiB\. The group has 1 person now, and whoever joins it later can use it too/);
  assert.deepEqual((await asked(page))[0].inputs, { capability: 'inference', kind: 'group', who: 'g3' });
  // What was put down again is not placed.
  await inHand(page, 'person.u4').click();
  await button(line(page), 'Put back').click();
  await slot.click({ position: { x: 90, y: 14 } });
  await inHand(page, 'person.u4').click();
  await page.locator('.top').click({ position: { x: 500, y: 10 } });
  await slot.click({ position: { x: 90, y: 14 } });
  await page.waitForTimeout(100);
  assert.equal((await asked(page)).length, 1);
});

test('shares by keyboard alone', async t => {
  const page = await open(t), slot = bay(page, 'Inference');
  const ana = inHand(page, 'person.u2');
  await ana.focus();
  await page.keyboard.press('Enter');
  await sees(slot, /Let Ana Flores use it/);
  const at = () => page.evaluate(() => (document.activeElement.closest('.bay')?.querySelector('h3') ?? document.activeElement).textContent);
  // The arrows go from one place to the next, and round.
  const seen = new Set();
  for (let i = 0; i < 6; i++) { seen.add(await at()); await page.keyboard.press('ArrowDown'); }
  assert.ok(seen.has('Inference'), [...seen].join());
  assert.ok(![...seen].some(s => /Workbench|Mac mini/.test(s)), 'only where it can go');
  await page.keyboard.press('Escape');
  await eventually(() => ana.evaluate(el => el === document.activeElement), true, 'putting back returns to it');
  await page.keyboard.press('Enter');
  for (let i = 0; i < 6 && await at() !== 'Inference'; i++) await page.keyboard.press('ArrowRight');
  await page.keyboard.press('Enter');
  await sees(slot, /Approve with your passkey/);
  assert.deepEqual((await asked(page)).map(c => c.inputs.who), ['u2']);
  await eventually(() => approve(slot).evaluate(el => el === document.activeElement), true, 'the keyboard goes on where the touch is asked for');
});

test('drags with a finger, and a swipe along the tray only scrolls it', async t => {
  const page = await open(t, null, { width: 400, height: 820, touch: true }), slot = bay(page, 'Inference');
  await sees(slot, /Build team/);
  const tray = page.locator('.rail');
  await dragByFinger(page, inHand(page, 'person.u2'), inHand(page, 'group.g3'), { rest: 0 });
  await page.waitForTimeout(80);
  assert.equal(await page.locator('.ghost').count(), 0);
  assert.deepEqual(await asked(page), []);
  await tray.evaluate(el => { el.scrollLeft = 0; });
  await dragByFinger(page, inHand(page, 'group.g3'), slot);
  await sees(slot, /Let the group "Support" use inference on "Studio Mac"/);
  assert.equal(await page.evaluate(() => { const r = document.querySelector('.bay .card a').getBoundingClientRect(); return r.top >= 0 && r.bottom <= document.querySelector('.rail').getBoundingClientRect().top; }), true, 'what to press is in sight, above the tray');
});

test('drags a machine onto somebody, and somebody onto a machine in the row', async t => {
  const page = await open(t);
  await sees(bay(page, 'Inference'), /Build team/);
  await drag(page, unit(page, 'm2'), inHand(page, 'person.u5'));
  await sees(slab(page), /MacBook Pro/);
  await sees(bay(page, 'Inference'), /Let "Tomasz Zieliński" use inference on "MacBook Pro"/);
  await drag(page, inHand(page, 'person.u3'), unit(page, 'm1'));
  await sees(slab(page), /Studio Mac/);
  await sees(bay(page, 'Inference'), /Let "Leo Marsh" use inference on "Studio Mac"/);
  assert.deepEqual((await asked(page)).map(c => [c.record, c.inputs.who]), [['m2', 'u5'], ['m1', 'u3']]);
});

test('asks which of the two is meant when a machine could share both', async t => {
  const page = await open(t, door => { door.exists.workbench = true; });
  await sees(bay(page, 'Workbench'), /Drag somebody here/);
  await drag(page, inHand(page, 'person.u5'), unit(page, 'm1'));
  await page.getByRole('menuitem', { name: 'Workbench' }).click();
  await sees(bay(page, 'Workbench'), /Let "Tomasz Zieliński" use workbench on "Studio Mac"/);
  await drag(page, inHand(page, 'person.u3'), bay(page, 'Workbench'));
  await eventually(async () => (await asked(page)).map(c => c.inputs.capability), ['workbench', 'workbench']);
});

test('stops sharing at once, and can share again', async t => {
  const page = await open(t), slot = bay(page, 'Inference');
  await button(slot, 'Stop sharing with Build team').click();
  await sees(line(page), /Build team can no longer use inference on Studio Mac/);
  assert.deepEqual(await shares(page), []);
  assert.deepEqual((await asked(page))[0].request, 'Stop sharing inference on Studio Mac with Build team');
  await sees(slot, /Drag somebody here, or choose them and then this slot/);
  await button(line(page), 'Share again').click();
  await sees(slot, /Let the group "Build team" use inference on "Studio Mac".*Approve/);
  assert.deepEqual(await shares(page), [], 'giving it again needs the touch');
});

test('lists a share with somebody or a group that is gone, and takes it back', async t => {
  const page = await open(t, door => { door.machines[0].shares.inference = [{ kind: 'person', id: 'u9' }, { kind: 'group', id: 'g9' }, { kind: 'everyone', id: 'everyone' }]; }), slot = bay(page, 'Inference');
  await sees(slot, /Somebody who left A group that is gone Everyone in the company/);
  await button(slot, 'Stop sharing with somebody who left').click();
  await sees(line(page), /Somebody who left can no longer use/);
  await button(slot, 'Stop sharing with a group that is gone').click();
  await eventually(() => shares(page), ['everyone.everyone']);
  await button(slot, 'Stop sharing with Everyone').click();
  await eventually(() => shares(page), []);
  assert.deepEqual((await asked(page)).map(c => c.inputs), [{ capability: 'inference', kind: 'person', who: 'u9' }, { capability: 'inference', kind: 'group', who: 'g9' }, { capability: 'inference', kind: 'everyone', who: 'everyone' }]);
});

test('says of a share that gives nothing that it does, and takes it back', async t => {
  const page = await open(t, door => { door.machines[0].shares.inference = [{ kind: 'group', id: 'g9', note: 'It gives nobody the machine, and can be taken back.' }]; }), slot = bay(page, 'Inference');
  await sees(slot, /A group that is gone It gives nobody the machine, and can be taken back\./);
  await button(slot, 'Stop sharing with a group that is gone').click();
  await eventually(() => shares(page), []);
});

test('has no slot for what stays with the owner, and no way to hand a machine over', async t => {
  const page = await open(t, door => { for (const c of Object.keys(door.exists)) door.exists[c] = true; });
  await sees(slab(page), /Only you: commands, computer use and apps\./);
  assert.deepEqual(await page.locator('.bay h3').allInnerTexts(), ['Inference', 'Workbench']);
  await button(slab(page), 'More for this machine').click();
  assert.deepEqual((await page.getByRole('menuitem').allInnerTexts()).map(s => s.split('\n')[0]), ['Remove machine']);
  assert.doesNotMatch(await textOf(page.locator('body')), /transfer|hand over|give (it )?to|new owner/i);
});

// ── The touch ──

const askFor = async (page, who = 'person.u2') => { await inHand(page, who).click(); await button(bay(page, 'Inference'), /^Let .* use it$/).click(); await approve(bay(page, 'Inference')).waitFor(); };

test('says that a declined request changed nothing, and offers to try again', async t => {
  const page = await open(t), slot = bay(page, 'Inference');
  await askFor(page);
  await decide(page, 'declined');
  await sees(slot, /You declined it\. Nothing was changed\. Try again Close/);
  assert.deepEqual(await shares(page), ['group.g2']);
  assert.equal(await slot.locator('[data-state=waiting]').count(), 0, 'nothing turns any more');
  await button(slot, 'Try again').click();
  await sees(slot, /Approve with your passkey/);
  assert.equal((await asked(page)).length, 2);
  assert.match(await approve(slot).getAttribute('href'), /ap2$/);
  await button(slot, 'Cancel').click();
  await eventually(() => slot.locator('.token').count(), 1);
});

test('makes nothing of a request that was cancelled, also when it is approved a moment later', async t => {
  const page = await open(t), slot = bay(page, 'Inference');
  await askFor(page);
  await button(slot, 'Cancel').click();
  await eventually(() => slot.locator('.token').count(), 1);
  await decide(page);
  await page.waitForTimeout(300);
  assert.deepEqual(await work(page), []);
  assert.deepEqual(await shares(page), ['group.g2']);
});

test('does not say that nothing was changed when it could not look', async t => {
  const page = await open(t, door => { door.holdFor = 60; }), slot = bay(page, 'Inference');
  await askFor(page);
  await page.evaluate(() => { door.instead['fleetMachines.list'] = Array(9).fill({ code: 'server_unavailable' }); });
  await pass(page, 601e3);
  await back(page);
  await sees(slot, /The request ran out\..*It may have been done all the same/);
});

test('says that a request ran out when the person comes back after ten minutes', async t => {
  const page = await open(t, door => { door.holdFor = 60; }), slot = bay(page, 'Inference');
  await askFor(page);
  await sees(slot, /Waits until \d+:\d\d [AP]M/);
  await pass(page, 601e3);
  await back(page);
  await sees(slot, /The request ran out\. Nothing was changed\. Try again/);
  assert.deepEqual(await shares(page), ['group.g2']);
  assert.deepEqual(await work(page), []);
});

test('goes on by itself when the person returns from the tab in which they approved', async t => {
  const page = await open(t, door => { door.holdFor = 60; }), slot = bay(page, 'Inference');
  await askFor(page);
  const [tab] = await Promise.all([page.context().waitForEvent('page'), approve(slot).click()]);
  await sees(slot, /Decide in the tab that opened/);
  // Closing it decides nothing.
  await tab.close();
  await back(page);
  await page.waitForTimeout(200);
  await sees(slot, /Approve with your passkey/);
  const before = Date.now();
  await decide(page, 'approved');
  await back(page);
  await sees(line(page), /Ana Flores can use inference/);
  assert.ok(Date.now() - before < 2000, 'at once, not at the next question');
});

test('waits on while nobody decides, without asking all the time', async t => {
  const page = await open(t, door => { door.holdFor = 100; });
  await askFor(page);
  await page.waitForTimeout(2600);
  const made = (await calls(page, 'run_action')).filter(c => c.input.approval);
  assert.ok(made.length <= 2, `${made.length} questions in three seconds`);
  assert.ok(made.every(c => c.options.cache === false));
});

test('links only to an https address', async t => {
  for (const url of ['javascript:window.ran=1', 'http://id.example.test/approve?request=ap1', 'data:text/html,x', 'not an address']) {
    const page = await open(t, { fn: (door, url) => { door.url = url; }, with: url }), slot = bay(page, 'Inference');
    await inHand(page, 'person.u2').click();
    await button(slot, /^Let .* use it$/).click();
    await sees(slot, /without a safe address, so it cannot be approved from here\. Nothing was changed/);
    assert.equal(await page.locator('main a[href]').count(), 0);
    assert.equal(await page.evaluate(() => window.ran), undefined);
  }
});

test('goes on waiting after the page was loaded anew, and not for somebody else', async t => {
  const page = await open(t, door => { if (sessionStorage.getItem('approvals')) door.approvals = Object.fromEntries(Object.entries(JSON.parse(sessionStorage.getItem('approvals'))).map(([k, a]) => [k, { ...a, told: [] }])); });
  await askFor(page);
  await page.evaluate(() => sessionStorage.setItem('approvals', JSON.stringify(door.approvals)));
  await page.reload();
  await sees(bay(page, 'Inference'), /Let "Ana Flores" use inference on "Studio Mac".*Approve/);
  assert.deepEqual(await asked(page), [], 'it asks nothing new');
  await page.evaluate(() => { door.assistant = { code: 'user_changed' }; });
  await poll(page);
  await eventually(() => page.evaluate(() => sessionStorage.getItem('page.waiting')), null);
});

test('changes nothing when the rights went away between asking and touching', async t => {
  const page = await open(t), slot = bay(page, 'Inference');
  await askFor(page);
  await page.evaluate(() => { door.people[0].role = 'member'; });
  await decide(page, 'approved');
  await sees(line(page).or(slot).first(), /Nothing was changed/);
  assert.deepEqual(await work(page), []);
  assert.deepEqual(await shares(page), ['group.g2']);

  const other = await open(t);
  await askFor(other);
  await other.evaluate(() => { door.machines[0].removed = true; });
  await decide(other, 'approved');
  await eventually(() => unit(other, 'm1').count(), 0, 'the machine is gone from the page too');
  assert.deepEqual(await work(other), []);
});

test('makes a change once, however often it is asked for, and shows what another tab did', async t => {
  const page = await open(t, door => { door.latency = 40; }), slot = bay(page, 'Inference');
  await inHand(page, 'person.u2').click();
  await button(slot, /^Let .* use it$/).dblclick();
  await sees(slot, /Approve with your passkey/);
  await inHand(page, 'person.u2').click();
  await sees(slot, /Waiting for you/);
  await page.keyboard.press('Escape');
  assert.equal((await asked(page)).length, 1);
  // The other tab was faster: its share is there, and this request ran out.
  await page.evaluate(() => { door.machines[0].shares.inference.push({ kind: 'person', id: 'u2' }); door.approvals.ap1.state = 'ended'; door.decide('ap1'); });
  await sees(line(page), /Ana Flores can use inference on Studio Mac/);
  await eventually(() => slot.locator('.token .name').allInnerTexts(), ['Build team', 'Ana Flores']);
});

test('finds out how things stand when an answer got lost', async t => {
  const page = await open(t), slot = bay(page, 'Inference');
  await askFor(page);
  // It was made, but the answer never arrived.
  await page.evaluate(() => { door.instead['fleetLend.share'] = [{ after: { code: 'upstream_error' } }]; });
  await back(page);
  await page.evaluate(() => door.decide(undefined, 'approved'));
  await sees(line(page), /Ana Flores can use inference/);
  assert.deepEqual(await shares(page), ['group.g2', 'person.u2']);
  assert.deepEqual(await work(page), ['fleetLend.share'], 'made once');
});

// ── How a machine stands ──

test('pauses and resumes at once, once for each press, and can be undone', async t => {
  const page = await open(t, door => { door.holding = false; });
  await button(slab(page), 'Pause').waitFor();
  await page.evaluate(() => { door.holding = true; });
  // Twice before the page has drawn anything in between.
  await button(slab(page), 'Pause').evaluate(el => { el.click(); el.click(); });
  await sees(slab(page), /Pausing/);
  assert.equal(await page.locator('.display button').isDisabled(), true);
  await page.evaluate(() => { door.holding = false; door.release(); });
  await sees(slab(page), /Paused It gets no work until it is resumed\. Resume/);
  await sees(line(page), /Studio Mac is paused/);
  assert.deepEqual((await asked(page)).map(c => [c.task, c.request]), [['fleetPause.pause', 'Pause Studio Mac']]);
  await button(line(page), 'Undo').click();
  await sees(line(page), /is back.*some minutes/);
  await sees(slab(page), /Ready|Offline/);
  assert.deepEqual(await work(page), ['fleetPause.pause', 'fleetPause.resume']);
});

test('keeps the keyboard on the button through a pause', async t => {
  const page = await open(t);
  await button(slab(page), 'Pause').focus(); // Safari's Tab passes buttons by, unless the viewer set it otherwise
  await page.keyboard.press('Enter');
  await button(slab(page), 'Resume').waitFor();
  await eventually(() => page.evaluate(() => document.activeElement.textContent), 'Resume');
});

test('says how it stands when somebody else was faster', async t => {
  const page = await open(t);
  await button(slab(page), 'Pause').waitFor();
  await page.evaluate(() => { door.machines[0].paused = true; });
  await button(slab(page), 'Pause').click();
  await sees(line(page), /Studio Mac is paused/);
  assert.equal(await button(slab(page), 'Resume').count(), 1);
});

test('keeps a name that a machine could not be given, and tries again with it', async t => {
  const page = await open(t, door => { door.actions['fleetRename.rename'].no = () => 'try_again'; });
  const call = async to => {
    await button(slab(page), 'Rename').click();
    await page.getByLabel('Name of the machine').fill(to);
    await page.keyboard.press('Enter');
  };
  await call('Front desk');
  const refused = /^Rename Studio Mac to Front desk: Nothing was changed\. It cannot be done just now\. Try again in a moment\. Try again/;
  await sees(line(page), refused);
  await button(line(page), 'Try again').click();
  await eventually(async () => (await asked(page)).length, 2);
  await sees(line(page), refused);
  // An answer that got lost took nothing of it along either.
  await page.evaluate(() => { door.instead['fleetRename.rename'] = [{ error: { message: 'Something went wrong.', error_id: 'ERR-7' } }]; });
  await button(line(page), 'Try again').click();
  await sees(line(page), /^Rename Studio Mac to Front desk: .*ERR-7.* Try again/);
  await page.evaluate(() => { door.actions['fleetRename.rename'].no = null; });
  await button(line(page), 'Try again').click();
  await sees(slab(page), /^Front desk/);
  await sees(line(page), /^Studio Mac is now called Front desk\./);
  assert.deepEqual((await asked(page)).map(c => c.inputs), Array(4).fill({ name: 'Front desk' }));
  // What this person may not do is not offered to them once more.
  await page.evaluate(() => { door.actions['fleetRename.rename'].no = () => 'not_allowed'; });
  await call('Den');
  await sees(line(page), /^Nothing was changed\. You may not do this, or not any longer\./);
  assert.equal(await button(line(page), 'Try again').count(), 0);
});

test('does not take a name away that a machine was given meanwhile, when it tries again', async t => {
  const page = await open(t, door => { door.actions['fleetRename.rename'].no = () => 'try_again'; }), field = page.getByLabel('Name of the machine');
  await button(slab(page), 'Rename').click();
  await field.fill('Front desk');
  await page.keyboard.press('Enter');
  await sees(line(page), /^Rename Studio Mac to Front desk: .* Try again/);
  // Somebody else calls it something else, and the person has gone on to another machine.
  await page.evaluate(() => { door.machines[0].name = 'Kitchen'; door.actions['fleetRename.rename'].no = null; });
  await poll(page);
  await unit(page, 'm3').click();
  await button(line(page), 'Try again').click();
  await sees(slab(page), /It is called Kitchen now\./);
  assert.equal(await field.inputValue(), 'Front desk');
  assert.equal((await asked(page)).length, 1, 'nothing is sent by itself');
  await field.press('Enter');
  await sees(line(page), /^Kitchen is now called Front desk\./);
  await button(line(page), 'Undo').click();
  await sees(line(page), /^Front desk is now called Kitchen\./);
  assert.equal(await page.evaluate(() => door.machines[0].name), 'Kitchen');
});

test('opens the input again with a name that was not accepted, and does not try again with it', async t => {
  const page = await open(t, door => { door.actions['fleetRename.rename'].no = () => ['invalid_input', 'This name cannot be used.']; }), field = page.getByLabel('Name of the machine');
  await button(slab(page), 'Rename').click();
  await field.fill('Front desk');
  await page.keyboard.press('Enter');
  await sees(slab(page), /This name cannot be used\./);
  assert.equal(await field.inputValue(), 'Front desk');
  assert.equal(await field.evaluate(el => el === document.activeElement), true);
  assert.equal(await page.getByRole('button', { name: 'Try again' }).count(), 0);
  // Whoever is at something else by then stays there.
  await page.evaluate(() => { door.latency = 300; });
  await page.keyboard.press('Enter');
  await button(slab(page), 'More for this machine').focus();
  await sees(slab(page), /This name cannot be used\./);
  assert.equal(await button(slab(page), 'More for this machine').evaluate(el => el === document.activeElement), true);
  // From another machine nobody is fetched back. The line leads there.
  await field.fill('Den');
  await page.keyboard.press('Enter');
  await unit(page, 'm3').click();
  await sees(line(page), /^Rename Studio Mac to Den: Nothing was changed\. This name cannot be used\. Change the name/);
  assert.equal(await field.count(), 0);
  await button(line(page), 'Change the name').click();
  await sees(slab(page), /This name cannot be used\./);
  assert.equal(await field.inputValue(), 'Den');
  assert.equal(await unit(page, 'm1').getAttribute('aria-current'), 'true');
  assert.equal((await asked(page)).length, 3);
});

test('names a machine, and leaves it as it was on Escape', async t => {
  const page = await open(t);
  await button(slab(page), 'Rename').click();
  const field = page.getByLabel('Name of the machine');
  await eventually(() => field.evaluate(el => el === document.activeElement && el.value), 'Studio Mac');
  await field.fill('Something');
  await page.keyboard.press('Escape');
  await sees(slab(page), /^Studio Mac/);
  await button(slab(page), 'Rename').click();
  await field.fill('  Front desk  ');
  // A reading in between takes nothing away from who is typing.
  await poll(page);
  assert.equal(await field.inputValue(), '  Front desk  ');
  await page.keyboard.press('Enter');
  await sees(slab(page), /^Front desk/);
  await sees(unit(page, 'm1'), /Front desk/);
  assert.deepEqual((await asked(page)).map(c => [c.task, c.inputs]), [['fleetRename.rename', { name: 'Front desk' }]]);
  await button(line(page), 'Undo').click();
  await sees(slab(page), /^Studio Mac/);
});

test('removes a machine only after the touch', async t => {
  const page = await open(t);
  await button(slab(page), 'More for this machine').click();
  await page.getByRole('menuitem', { name: /Remove machine/ }).click();
  await sees(slab(page), /Remove your machine "Studio Mac" from the fleet\..*as a new machine\. Approve with your passkey/);
  assert.equal(await unit(page, 'm1').count(), 1);
  await decide(page, 'approved');
  await eventually(() => unit(page, 'm1').count(), 0);
  await sees(line(page), /Studio Mac was removed\. Its access has ended/);
  await sees(slab(page), /^MacBook Pro/);
});

test('chooses the models for each size of work, for the whole company', async t => {
  const page = await open(t);
  await unit(page, 'm2').click();
  await sees(slab(page), /Needs a model It is connected\. Choose one of its models below/);
  const small = page.locator('.socket').filter({ hasText: 'Small' });
  await sees(small, /Not on this machine/);
  await small.click();
  await sees(page.getByRole('menu'), /For small work on every machine of the company gemma4:12b on this machine/);
  await page.getByRole('menuitemradio', { name: /gemma4:12b/ }).click();
  await sees(small, /gemma4:12b/);
  await sees(slab(page), /Ready/);
  await sees(line(page), /Small work can use gemma4:12b, on every machine that has it/);
  await small.click();
  await page.getByRole('menuitemradio', { name: /gemma4:12b/ }).click();
  await sees(slab(page), /Needs a model/);
  assert.deepEqual((await asked(page)).map(c => [c.task, c.inputs]), [['fleetModelUse.use', { size: 'small', model: 'gemma4:12b' }], ['fleetModelUse.stop', { size: 'small', model: 'gemma4:12b' }]]);
});

test('says that a model leaves the size it had, and puts it back there', async t => {
  const page = await open(t), large = page.locator('.socket').filter({ hasText: 'Large' }), medium = page.locator('.socket').filter({ hasText: 'Medium' });
  await sees(large, /No model chosen/);
  await large.click();
  await sees(page.getByRole('menu'), /qwen3\.5:14b on this machine, now for medium work/);
  await page.getByRole('menuitemradio', { name: /qwen3\.5:14b/ }).click();
  await sees(large, /qwen3\.5:14b/);
  await sees(medium, /No model chosen/);
  await button(line(page), 'Undo').click();
  await sees(medium, /qwen3\.5:14b/);
  await sees(large, /No model chosen/);
});

test('reads only the machines again when they change, however busy they are', async t => {
  const page = await open(t);
  await inHand(page, 'person.u2').waitFor();
  await eventually(async () => (await calls(page, 'fleetChanges.wait')).length, 2);
  const before = (await calls(page)).length;
  await page.evaluate(() => { window.busy = setInterval(() => { door.machines[0].working = !door.machines[0].working; door.touched(); }, 150); });
  await page.waitForTimeout(6000);
  await page.evaluate(() => clearInterval(busy));
  const made = (await calls(page)).slice(before).map(c => c.input.task);
  assert.ok(made.length <= 7, made.join());
  assert.deepEqual([...new Set(made)].sort(), ['fleetChanges.wait', 'fleetMachines.list']);
});

test('says for each state what it means', async t => {
  const page = await open(t, door => {
    const like = (id, more) => ({ ...door.machines[0], id, name: id, shares: {}, ...more });
    door.machines = [like('a', { working: true }), like('b', { models: [] }), like('c', { online: false, seen: new Date(Date.now() - 864e5 * 3).toISOString() })];
  });
  await sees(slab(page), /Working It is answering a request now/);
  await unit(page, 'b').click();
  await sees(slab(page), /Needs a model.*no AI model it can use yet\. Install one in Ollama, the program that runs AI models on that machine/);
  await unit(page, 'c').click();
  await sees(slab(page), /Offline It is not in touch\. It may be switched off, asleep, on battery or without a network, or its Ollama is closed\..*Last in touch [A-Z][a-z]{2} \d+/);
});

// ── Whoever looks sees what they may ──

test('shows somebody a machine that is only shared with them without a control or a detail', async t => {
  const page = await open(t, door => { door.viewer = 'u3'; });
  await sees(slab(page), /Studio Mac Belongs to Sam Rivera Ready It takes work as it comes\. Inference Lent to you for AI requests\. No app uses shared machines yet\.$/);
  assert.equal(await page.locator('.slab button, .rail, .sockets, .only').count(), 0);
  assert.equal(await page.locator('.bay').count(), 1);
});

test('offers a group’s owner nothing they may not do: an administrator shares no machine', async t => {
  const page = await open(t, door => { door.viewer = 'u4'; door.machines[1].owner = 'u4'; });
  await sees(slab(page), /MacBook Pro Yours/);
  assert.equal(await page.locator('.rail').count(), 0);
  assert.equal(await button(slab(page), 'Rename').count(), 1);
  assert.equal(await page.locator('button.socket').count(), 0);
  await sees(bay(page, 'Inference'), /Only you use it/);
});

// Their program runs, and Fleet turns it away: so "switched off" would be the wrong thing to look for.
test('tells somebody who may only look why their own machine takes no work, and where they can disconnect it', async t => {
  const words = /It takes no work here while you may only look\. You can disconnect it in Cockpit on the Mac itself\./;
  const page = await open(t, door => {
    door.viewer = 'u6';
    door.machines = [{ ...door.machines[1], owner: 'u6', online: false }, { ...door.machines[1], id: 'm9', name: 'Attic', owner: 'u6', paused: true }];
  });
  await sees(slab(page), /MacBook Pro Yours.*Offline /);
  await sees(slab(page), words);
  assert.doesNotMatch(await slab(page).innerText(), /switched off|not in touch/);
  assert.equal(await page.locator('.slab button, .rail').count(), 0);
  await unit(page, 'm9').click();
  await sees(slab(page), /Attic.*Paused /);
  await sees(slab(page), words);
});

// ── Adding ──

test('adds a machine: a name, one command, the arrival, the checks', async t => {
  const page = await open(t);
  await button(page.locator('.strip'), 'Add machine').click();
  await sees(slab(page), /Name it It needs Apple Silicon, macOS 13 or later, 16 GB of memory and Ollama\. Next/);
  assert.equal(await page.locator('.rail').count(), 0);
  await page.getByLabel('Name of the new machine').fill('Kitchen');
  await button(slab(page), 'Next').click();
  await sees(slab(page), /Name: Kitchen Run one command on it.*curl -fsSL https:\/\/os\.example\.test\/fleet\/cockpit \| sh Copy.*until \d+:\d\d.*Your browser opens there\. Type the six digits that the Mac shows, then touch your passkey\..*Waiting for the machine/);
  assert.deepEqual((await asked(page)).map(c => [c.task, c.inputs]), [['fleetExpect.add', { name: 'Kitchen' }]]);
  await page.evaluate(() => { Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async s => { window.copied = s; } } }); });
  await button(slab(page), 'Copy').click();
  await sees(slab(page), /Copied/);
  assert.equal(await page.evaluate(() => window.copied), 'curl -fsSL https://os.example.test/fleet/cockpit | sh');
  await page.evaluate(() => door.arrive());
  await sees(slab(page), /Kitchen is here Connected Enough memory: 32 GB Its AI model is ready Open it/);
  assert.equal((await asked(page)).length, 1, 'it came with its name, so nothing is renamed');
  await button(slab(page), 'Open it').click();
  await sees(slab(page), /^Kitchen/);
});

// Cockpit keeps running by itself. What keeps a new one away is its battery, or Ollama.
test('says what a new machine needs that is not in touch yet, and when it is', async t => {
  const page = await open(t);
  await button(page.locator('.strip'), 'Add machine').click();
  await button(slab(page), 'Next').click();
  await sees(slab(page), /Waiting for the machine/);
  await page.evaluate(() => door.arrive({ online: false }));
  await sees(slab(page), /Local worker is here Not in touch yet\. It has to be plugged in, with Ollama open\. Enough memory: 32 GB/);
  await page.evaluate(() => { door.machines.at(-1).online = true; door.touched(); });
  await sees(slab(page), /Local worker is here Connected Enough memory: 32 GB/);
});

test('marks the command when the frame does not let the page copy', async t => {
  const page = await open(t);
  await button(page.locator('.strip'), 'Add machine').click();
  await button(slab(page), 'Next').click();
  await page.evaluate(() => { Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async () => { throw new Error('no'); } } }); });
  await button(slab(page), 'Copy').click();
  await sees(line(page), /marked/);
  assert.match(await page.evaluate(() => String(getSelection())), /^curl/);
});

test('says plainly when the instance cannot add machines, and when the time is over', async t => {
  const none = await open(t, door => { door.command = null; door.why = 'This instance has no MemQL Cockpit to hand out, so no machine can be added. Ask whoever runs this instance.'; });
  await button(none.locator('.strip'), 'Add machine').click();
  await sees(slab(none), /Add a machine This instance has no MemQL Cockpit to hand out, so no machine can be added\. Ask whoever runs this instance\.$/);
  assert.equal(await button(slab(none), 'Next').count(), 0);

  const page = await open(t);
  await button(page.locator('.strip'), 'Add machine').click();
  await button(slab(page), 'Next').click();
  await sees(slab(page), /Waiting for the machine/);
  await poll(page, 1900);
  await sees(slab(page), /The time is over, and no machine was added\. Start again/);
  await button(slab(page), 'Start again').click();
  await sees(slab(page), /Waiting for the machine/);
});

test('begins with adding one where there is none, and tells what a small machine lacks', async t => {
  const page = await open(t, door => { door.machines = []; });
  await sees(slab(page), /Add your first machine Name it It needs Apple Silicon/);
  await button(slab(page), 'Next').click();
  await sees(slab(page), /Waiting for the machine/);
  await page.evaluate(() => door.arrive({ memory: 8, models: [] }));
  await sees(slab(page), /Local worker is here Connected It has 8 GB of memory and needs 16 GB\..*No AI model it can use yet/);
});

// ── Staying current ──

test('shows a change made elsewhere at once, through the call that waits for one', async t => {
  const page = await open(t);
  await sees(slab(page), /Ready/);
  await eventually(async () => (await calls(page, 'fleetChanges.wait')).length, 2, 'it knows the mark and waits');
  await page.evaluate(() => { door.machines[0].name = 'Renamed elsewhere'; door.touched(); });
  await sees(slab(page), /^Renamed elsewhere/);
});

test('lives without the waiting call, and does not insist on it', async t => {
  for (const answer of [{ code: 'server_unavailable' }, { refused: { code: 'not_offered', message: 'No.' } }, { value: { rows: [], readAt: '2026-01-02T03:04:05Z', readAgainSeconds: 30 } }]) {
    const page = await open(t, { fn: (door, answer) => { door.instead['fleetChanges.wait'] = Array(50).fill(answer); }, with: answer });
    await sees(slab(page), /Ready/);
    await page.evaluate(() => { door.machines[0].name = 'Later'; });
    await poll(page);
    await sees(slab(page), /^Later/);
    assert.ok((await calls(page, 'fleetChanges.wait')).length <= 2);
  }
});

test('gives up a waiting call that never waits, and stays far below what the connector takes', async t => {
  const page = await open(t, door => { door.waitFor = 0; });
  await sees(slab(page), /Ready/);
  await page.waitForTimeout(13500);
  const made = await calls(page);
  assert.equal(made.filter(c => c.input?.task === 'fleetChanges.wait').length, 4, 'then it leaves it alone for ten minutes');
  assert.ok(made.length < 30, `${made.length} calls`);
});

test('rests while nobody looks', async t => {
  const page = await open(t);
  await eventually(async () => (await calls(page, 'fleetChanges.wait')).length, 2);
  await page.evaluate(() => { Object.defineProperty(document, 'hidden', { configurable: true, get: () => window.away }); window.away = true; document.dispatchEvent(new Event('visibilitychange')); });
  const before = (await calls(page)).length;
  await page.evaluate(() => { door.machines[0].name = 'While away'; door.touched(); });
  await page.waitForTimeout(1800);
  assert.equal((await calls(page)).length, before);
  await page.evaluate(() => { window.away = false; document.dispatchEvent(new Event('visibilitychange')); });
  await sees(slab(page), /^While away/);
});

test('reads the pages that follow, and says when there is more than fits', async t => {
  const page = await open(t, door => { door.pageSize = 2; door.cut = true; });
  await eventually(() => page.locator('.strip [data-machine]').count(), 4);
  await sees(page.locator('.notes'), /There are more than fit into one answer/);
});

test('shows the whole list when only its first page says that it is cut', async t => {
  const page = await open(t, door => { door.pageSize = 2; Object.defineProperty(door, 'cut', { get: () => !door.calls.at(-1)?.input.after }); });
  await eventually(() => page.locator('.strip [data-machine]').count(), 4);
  assert.doesNotMatch(await textOf(page.locator('.notes')), /more than fit/);
});

test('finds somebody among many', async t => {
  const page = await open(t, door => { door.fill(true); });
  await page.getByLabel('Find a person or group').fill('zielinski');
  await eventually(() => page.locator('.rail [data-from]').count(), 1);
  await sees(page.locator('.rail'), /Tomasz Zieliński/);
  await page.getByLabel('Find a person or group').fill('nobody at all');
  await sees(page.locator('.rail'), /Nobody by that name/);
});

test('tells what a new machine lacks before there is a reason in words', async t => {
  const page = await open(t, door => { door.command = null; });
  await button(page.locator('.strip'), 'Add machine').click();
  await sees(slab(page), /No machine can be added from here yet\. Ask whoever looks after your company’s apps/);
});

test('keeps the name for a new machine through a reload, and says at the field when it is too long', async t => {
  const page = await open(t);
  await button(page.locator('.strip'), 'Add machine').click();
  const field = page.getByLabel('Name of the new machine');
  await field.fill('مختبر '.repeat(15));
  await button(slab(page), 'Next').click();
  await sees(slab(page), /This name is too long/);
  assert.deepEqual(await asked(page), []);
  await field.fill('Kitchen');
  await eventually(() => page.evaluate(() => JSON.parse(sessionStorage.getItem('page.who'))), 'u1');
  await page.reload();
  await eventually(() => page.getByLabel('Name of the new machine').inputValue().catch(() => ''), 'Kitchen');
  await button(slab(page), 'Next').click();
  await sees(slab(page), /Name: Kitchen Run one command/);
  // Without a name it names itself.
  const plain = await open(t);
  await button(plain.locator('.strip'), 'Add machine').click();
  await plain.getByLabel('Name of the new machine').fill('   ');
  await button(slab(plain), 'Next').click();
  await sees(slab(plain), /It names itself/);
  assert.deepEqual((await asked(plain))[0].inputs, undefined);
});

test('says that the time is over only after it has looked for the machine', async t => {
  const page = await open(t);
  await button(page.locator('.strip'), 'Add machine').click();
  await button(slab(page), 'Next').click();
  await sees(slab(page), /Waiting for the machine/);
  // It joins, which closes the window, just when the machines cannot be read.
  await page.evaluate(() => { door.instead['fleetMachines.list'] = Array(50).fill({ code: 'server_unavailable' }); door.arrive(); });
  await poll(page);
  await page.waitForTimeout(200);
  assert.doesNotMatch(await textOf(slab(page)), /time is over/);
  await page.evaluate(() => { door.instead = {}; });
  await poll(page);
  await sees(slab(page), /Local worker is here/);
});

test('is not taken in by a press of before when “Add machine” gets no answer', async t => {
  const page = await open(t, door => { door.expect = { until: Date.now() + 600e3, name: 'Older' }; });
  await button(page.locator('.strip'), 'Add machine').click();
  await page.evaluate(() => { door.instead['fleetExpect.add'] = [{ code: 'upstream_error' }]; });
  await button(slab(page), 'Next').click();
  await sees(line(page), /No answer came back/);
  await sees(slab(page), /Name it/);
});

test('offers no way back to somebody who left', async t => {
  const page = await open(t, door => { door.machines[0].shares.inference.push({ kind: 'person', id: 'u9' }, { kind: 'group', id: 'g9' }); });
  await button(bay(page, 'Inference'), 'Stop sharing with somebody who left').click();
  await sees(line(page), /Somebody who left can no longer use inference on Studio Mac/);
  assert.equal(await button(line(page), 'Share again').count(), 0);
  await button(bay(page, 'Inference'), 'Stop sharing with a group that is gone').click();
  await sees(line(page), /A group that is gone can no longer/);
  assert.equal(await button(line(page), 'Share again').count(), 0);
  await button(bay(page, 'Inference'), 'Stop sharing with Build team').click();
  await button(line(page), 'Share again').waitFor();
});

test('sends nobody to a choice of models that they do not have', async t => {
  const page = await open(t, door => { door.viewer = 'u3'; door.machines = []; });
  await page.locator('.slab.new').waitFor();
  await button(page.locator('.slab.new'), 'Next').click();
  await sees(page.locator('.slab.new'), /Waiting for the machine/);
  await page.evaluate(() => { door.arrive({ models: ['gemma4:12b'], owner: 'u3' }); });
  await poll(page);
  await sees(page.locator('.slab.new .checks'), /It has an AI model\. Whoever manages the machines chooses what it is used for\./);
});

test('says in a few words what lending a capability means', async t => {
  const page = await open(t, door => { door.exists.workbench = true; });
  await sees(bay(page, 'Inference'), /^Inference Lend it for AI requests\. No app uses shared machines yet\. Build team/);
  await sees(bay(page, 'Workbench'), /^Workbench Lend it for a workspace\./);
  const lent = await open(t, door => { door.viewer = 'u3'; });
  await sees(bay(lent, 'Inference'), /^Inference Lent to you for AI requests\. No app uses shared machines yet\.$/);
  // Nobody is told to lend what they cannot lend.
  const others = await open(t);
  await unit(others, 'm3').click();
  await sees(bay(others, 'Inference'), /^Inference (Lent to you for|For) AI requests\./);
  const without = await open(t, door => { door.notes = {}; });
  await sees(bay(without, 'Inference'), /^Inference Lend it for AI requests\. Build team/);
});

test('shows for somebody else’s machine no empty space where a button would be', async t => {
  const page = await open(t, today, { width: 400 });
  const height = n => page.locator('.display').nth(n).evaluate(el => el.getBoundingClientRect().height);
  await button(page.locator('.slab').first(), 'Pause').waitFor();
  await sees(page.locator('.slab').nth(2), /Mac mini/);
  assert.ok(await height(0) > 120);
  assert.ok(await height(2) < 100, `${await height(2)} high`);
});
