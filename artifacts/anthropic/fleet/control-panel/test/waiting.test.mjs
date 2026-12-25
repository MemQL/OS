// Changes that wait for the person: which ones do, how they are asked about,
// how they end, and what is said of each end.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { open, today, calls, asked, work, poll, decide, back, pass, eventually, textOf, sees, slab, bay, line, approve, button, inHand, unit, drag } from './open.mjs';

const people = async (t, set, how) => { const page = await open(t, set, { at: '#people', ...how }); await page.locator('.directory .person').first().waitFor(); return page; };
const share = async (page, who = 'person.u2') => { await inHand(page, who).click(); await button(bay(page, 'Inference'), /^Let .* use it$/).click(); await approve(bay(page, 'Inference')).first().waitFor(); };
const invite = async (page, email, group) => {
  await button(page.locator('.directory'), 'Invite').click();
  await page.getByLabel('Email address').fill(email);
  if (group) await page.locator('#invite-group').selectOption(group);
  await button(page.locator('.invite'), 'Invite').click();
};
const waiting = page => page.locator('.invitations [data-card]');
const expire = async page => { await pass(page, 601e3); await back(page); };

// ── An invitation ──

test('does not take an older invitation of the same address for the one that was asked for', async t => {
  const page = await people(t, door => { door.holdFor = 60; });
  await button(page.locator('.directory'), 'Invite').click();
  await page.getByLabel('Email address').fill('Noor@example.test');
  await sees(page.locator('.invite'), /This address already has an open invitation/);
  // The older one can end or be called off just before, and be on the list still.
  await page.evaluate(() => { door.actions['peopleInvite.invite'].no = () => null; });
  await button(page.locator('.invite'), 'Invite').click();
  await approve(page.locator('.invitations')).waitFor();
  await expire(page);
  await sees(waiting(page), /The request ran out\. Nothing was changed\. Try again/);
  assert.doesNotMatch(await textOf(line(page)), /is invited/);

  const lost = await people(t, door => { door.instead['peopleInvite.invite'] = [{ code: 'upstream_error' }]; });
  await invite(lost, 'noor@example.test');
  await sees(lost.locator('body'), /No answer came back\. It may have been done all the same/);
  assert.doesNotMatch(await textOf(lost.locator('body')), /is invited/);
});

test('says of an invitation how it goes out, as its row tells, and of a link only when there is one', async t => {
  for (const [delivery, says, never] of [
    ['page', /kim@example\.test is invited\. The link for them is on the page where this was approved\. Copy it there by \d+:\d\d [AP]M and send it to them\./, /email/],
    ['email', /kim@example\.test is invited\. The invitation was sent by email\./, /link/],
    ['failed', /kim@example\.test is invited, but the email could not be sent\./, /link/],
    [null, /kim@example\.test is invited\.$/, /link|email/],
    ['pigeon', /kim@example\.test is invited\.$/, /link|email|pigeon/],
  ]) {
    const page = await people(t, { fn: (door, d) => { door.delivery = d; }, with: delivery });
    await invite(page, 'kim@example.test', 'Support');
    await sees(waiting(page), /Leave that page open until this one says how the invitation goes out/);
    assert.doesNotMatch(await textOf(waiting(page)), /link/i, 'nobody knows yet whether there is one');
    await decide(page, 'approved');
    await sees(line(page), says);
    assert.doesNotMatch((await textOf(line(page))).replace('kim@example.test', ''), never);
    assert.equal(await button(line(page), 'Close').count(), 1, 'this stays until it was read');
    const row = page.locator('.invitations .person', { hasText: 'kim@example.test' });
    await sees(row, delivery === 'failed' ? /kim@example\.test Member · Support · until \S+ \d+ · email not sent Call off$/ : /kim@example\.test Member · Support · until \S+ \d+ Call off$/);
  }
});

// ── Which changes wait ──

// Whatever the connector says needs a touch gets one here, in both apps.
const TOUCH = { fn: (door, tasks) => { for (const task of tasks) door.actions[task].touch = () => ({ says: `Approve ${task}.`, details: [] }); } };
const EVERY = {
  'fleetPause.pause': async page => { await button(slab(page), 'Pause').click(); return /Studio Mac is paused/; },
  'fleetRename.rename': async page => { await button(slab(page), 'Rename').click(); await page.getByLabel('Name of the machine').fill('Den'); await button(slab(page), 'Save').click(); return /is now called Den/; },
  'fleetUnlend.unshare': async page => { await button(bay(page, 'Inference'), 'Stop sharing with Build team').click(); return /Build team can no longer use inference/; },
  'fleetModelUse.use': async page => { await page.locator('button.socket').nth(2).click(); await page.getByRole('menuitemradio', { name: /gemma4/ }).click(); return /Large work can use gemma4:12b/; },
  'fleetExpect.add': async page => { await button(page.locator('.strip'), 'Add machine').click(); await button(slab(page), 'Next').click(); return null; },
  'peopleGroupCreate.create': async page => { await button(page.locator('.stage'), 'New group').click(); await page.getByLabel('Name of the group').fill('Night shift'); await button(page.locator('.stage'), 'Save').click(); return /The group Night shift is there/; },
  'peopleGroupRename.rename': async page => { await button(bay(page, 'Support'), 'More for Support').click(); await page.getByRole('menuitem', { name: 'Rename' }).click(); await page.getByLabel('Name of the group').fill('Help desk'); await button(page.locator('.stage'), 'Save').click(); return /Support is now called Help desk/; },
  'peopleGroupRemove.takeOut': async page => { await button(bay(page, 'Build team'), 'Take Leo Marsh out of Build team').click(); return /Leo Marsh is no longer in Build team/; },
  'peopleCallOff.callOff': async page => { await button(page.locator('.invitations'), 'Call off the invitation of noor@example.test').click(); return /noor@example\.test was called off/; },
};
test('waits for a touch wherever the connector asks for one, whichever change it is', async t => {
  for (const [task, press] of Object.entries(EVERY)) {
    const page = await open(t, { ...TOUCH, with: [task] }, { at: task.startsWith('people') ? '#people' : '' });
    await page.locator('.slab, .directory .person').first().waitFor();
    const then = await press(page);
    const card = page.locator('[data-card]');
    await sees(card, new RegExp(`Approve ${task.replace('.', '\\.')}\\. Approve with your passkey`));
    assert.deepEqual(await work(page), [], `${task} waits`);
    await decide(page, 'approved');
    if (then) await sees(line(page), then);
    await eventually(() => work(page), [task]);
    await eventually(() => card.count(), 0);
    // And a no is said in the same place, or in the line.
    const other = await open(t, { ...TOUCH, with: [task] }, { at: task.startsWith('people') ? '#people' : '' });
    await other.locator('.slab, .directory .person').first().waitFor();
    await press(other);
    await approve(other).waitFor();
    await decide(other, 'declined');
    await sees(other.locator('[data-card]'), /You declined it\. Nothing was changed\. Try again/);
  }
});

test('shares, archives and removes at once where the connector asks for no touch, and does not speak of one', async t => {
  const page = await open(t, door => { for (const task of ['fleetLend.share', 'fleetRemove.remove', 'peopleGroupArchive.archive', 'peopleGroupRename.rename', 'peopleSetRole.setRole']) delete door.actions[task].touch; });
  await inHand(page, 'person.u2').click();
  await button(bay(page, 'Inference'), /use it$/).click();
  await sees(line(page), /Ana Flores can use inference on Studio Mac/);
  assert.equal(await page.locator('[data-card]').count(), 0);
  await button(slab(page), 'More for this machine').click();
  assert.doesNotMatch(await textOf(page.getByRole('menu')), /passkey/);
  await page.keyboard.press('Escape');
  await page.getByRole('link', { name: 'People' }).click();
  await button(bay(page, 'Support'), 'More for Support').click();
  assert.doesNotMatch(await textOf(page.getByRole('menu')), /passkey/);
  await page.keyboard.press('Escape');
  await page.getByRole('button', { name: /^Role of Leo/ }).click();
  await sees(page.getByRole('menu'), /Developer/);
  assert.doesNotMatch(await textOf(page.getByRole('menu')), /passkey/);
});

// ── How often it asks ──

test('leaves room for real changes, however many requests are open', async t => {
  const page = await open(t, door => { door.fill(true); }, { clock: true });
  for (const who of ['person.u2', 'person.u3', 'person.u4', 'person.u5', 'person.u6', 'person.u10', 'person.u11']) {
    await inHand(page, who).click();
    await button(bay(page, 'Inference'), /^Let .* use it$/).click();
    await page.locator(`[data-item="${who}"] a`).waitFor();
  }
  await page.clock.runFor(61e3);
  const before = (await calls(page, 'run_action')).length;
  await page.clock.runFor(60e3);
  const made = (await calls(page, 'run_action')).slice(before);
  assert.ok(made.length <= 12, `${made.length} in a minute`);
  assert.ok(new Set(made.map(c => c.input.approval)).size >= 5, 'in turns');
  assert.equal(await page.evaluate(() => door.turnedAway ?? 0), 0);
  assert.ok(await page.evaluate(() => door.held) <= 3);
});

test('asks slower when the connector does not hold a call, and at once when the person returns', async t => {
  const page = await open(t, door => { door.most.held = 0; }, { clock: true });
  for (const who of ['person.u2', 'person.u3', 'person.u4', 'person.u5']) { await inHand(page, who).click(); await button(bay(page, 'Inference'), /^Let .* use it$/).click(); await page.locator(`[data-item="${who}"] a`).waitFor(); }
  await page.clock.runFor(60e3);
  const before = (await calls(page, 'run_action')).length;
  await page.clock.runFor(60e3);
  const made = (await calls(page, 'run_action')).length - before;
  assert.ok(made <= 16, `${made} in a minute`);
  // The one that the person has just opened is the first to be asked about.
  await page.locator('[data-item="person.u4"] a').evaluate(a => { a.addEventListener('click', e => e.preventDefault(), { once: true }); a.click(); });
  await page.clock.runFor(3e3);
  await page.evaluate(() => { door.decide('ap3'); });
  await back(page);
  await page.clock.runFor(300);
  await sees(line(page), /Priya Nair can use inference on Studio Mac/);
});

test('goes on asking while the tab is hidden, because the change is made by its call', async t => {
  const page = await open(t, door => { door.holdFor = 100; }, { clock: true });
  await share(page);
  await page.evaluate(() => { Object.defineProperty(document, 'hidden', { configurable: true, get: () => true }); document.dispatchEvent(new Event('visibilitychange')); });
  await page.evaluate(() => door.decide());
  await page.clock.runFor(20e3);
  await eventually(() => work(page), ['fleetLend.share']);
});

// ── How it ends ──

test('tells what is true when an approval is over: made, run out, or changed in between', async t => {
  // Used already, by a call whose answer was lost.
  const made = await open(t, door => { door.holdFor = 60; });
  await share(made);
  await made.evaluate(() => { door.approvals.ap1.state = 'ended'; door.machines[0].shares.inference.push({ kind: 'person', id: 'u2' }); });
  await back(made);
  await sees(line(made), /Ana Flores can use inference on Studio Mac/);
  // What would happen is something else by now.
  const other = await open(t, door => { door.holdFor = 60; });
  await share(other, 'group.g3');
  await other.evaluate(() => { door.groups[2].people.push('u2'); });
  await other.evaluate(() => door.decide());
  await back(other);
  await sees(bay(other, 'Inference'), /(or what would happen has changed|What would happen has changed since you were asked).*This page has read again, and it is not done\. Try again/);
  assert.doesNotMatch(await textOf(bay(other, 'Inference')), /ran out/);
  // It could not look: then it claims nothing.
  const blind = await open(t, door => { door.holdFor = 60; });
  await share(blind);
  await blind.evaluate(() => { door.approvals.ap1.state = 'ended'; door.instead['fleetMachines.list'] = Array(9).fill({ code: 'server_unavailable' }); });
  await back(blind);
  await sees(bay(blind, 'Inference'), /may have been used already.*This page could not see how things stand just now\. Try again/);
  assert.doesNotMatch(await textOf(bay(blind, 'Inference')), /Nothing was changed|not done|ran out/);
  // The connector knows more, and says so.
  const known = await open(t);
  await share(known, 'group.g3');
  await known.evaluate(() => { door.groups[2].people.push('u2'); door.decide(); });
  await sees(bay(known, 'Inference'), /What would happen has changed since you were asked, and nothing was done\..*This page has read again, and it is not done\. Try again/);
});

test('says a stale offer without a claim it has not looked at', async t => {
  const page = await open(t);
  await share(page);
  await page.evaluate(() => { door.revision = 'ffffffffffff'; });
  await decide(page, 'approved');
  await sees(bay(page, 'Inference'), /What can be done here has changed\. Nothing was changed\. This is how it stands now\. Try again/);
  await button(bay(page, 'Inference'), 'Try again').click();
  await approve(bay(page, 'Inference')).waitFor();
  await decide(page, 'approved');
  await sees(line(page), /Ana Flores can use inference/);
});

test('finds out that something was removed or archived when the answer got lost and a second try is refused', async t => {
  const page = await open(t, door => { door.holdFor = 60; });
  await button(slab(page), 'More for this machine').click();
  await page.getByRole('menuitem', { name: /Remove/ }).click();
  await approve(slab(page)).waitFor();
  await page.waitForTimeout(150); // the first question has its answer
  // Made, but the answer was lost, and just then the machines could not be read.
  await page.evaluate(() => { door.instead['fleetRemove.remove'] = [{ after: { error: { message: 'Something went wrong.', error_id: 'ERR-7' } } }]; });
  await page.evaluate(() => { const { run } = door.actions['fleetRemove.remove']; door.actions['fleetRemove.remove'].run = m => { run(m); door.instead['fleetMachines.list'] = Array(4).fill({ code: 'server_unavailable' }); }; });
  await page.evaluate(() => { door.decide(); });
  await back(page);
  await eventually(() => page.evaluate(() => door.machines[0].removed), true);
  await pass(page, 700e3);
  await back(page);
  await sees(slab(page), /(The request ran out|You may not do this, or not any longer)\. It may have been done all the same/);
  assert.doesNotMatch(await textOf(slab(page)), /Nothing was changed/);
  await page.evaluate(() => { door.instead = {}; });
  await button(slab(page), 'Try again').click();
  await sees(line(page), /Studio Mac was removed/);
  assert.doesNotMatch(await textOf(page.locator('body')), /not allowed|may not do/);

  const group = await people(t);
  await button(bay(group, 'Support'), 'More for Support').click();
  await group.getByRole('menuitem', { name: /Archive/ }).click();
  await approve(bay(group, 'Support')).waitFor();
  await group.evaluate(() => { door.groups = door.groups.filter(g => g.id !== 'g3'); });
  await decide(group, 'approved');
  await sees(line(group), /The group Support was archived/);
});

test('does not say that a machine was removed when it only went out of sight', async t => {
  const page = await open(t);
  await unit(page, 'm3').click();
  await sees(slab(page), /Mac mini Belongs to Ana Flores/);
  await button(slab(page), 'More for this machine').click();
  await page.getByRole('menuitem', { name: /Remove/ }).click();
  await approve(slab(page)).waitFor();
  await page.evaluate(() => { door.people[0].role = 'member'; door.machines[2].shares = {}; });
  await decide(page, 'approved');
  await sees(line(page), /Mac mini is no longer in your list\. It was removed, or you may not see it any more/);
});

test('says when the connection ended during a change, and goes on with what waits once it is back', async t => {
  const page = await open(t);
  await button(slab(page), 'Pause').waitFor();
  await page.evaluate(() => { door.instead['fleetPause.pause'] = [{ code: 'needs_reauth' }]; });
  await button(slab(page), 'Pause').click();
  await sees(line(page), /The connection ended first, so nothing was changed/);
  await sees(page.locator('.notice'), /connection has ended/i);
  await page.evaluate(() => { window.dispatchEvent(new Event('focus')); });
  await sees(slab(page), /Studio Mac/);

  const other = await open(t, door => { door.holdFor = 60; });
  await share(other);
  await other.evaluate(() => { door.instead['fleetLend.share'] = [{ code: 'needs_reauth' }]; });
  await back(other);
  await sees(other.locator('.notice'), /connection has ended/i);
  await other.evaluate(() => { door.decide(); window.dispatchEvent(new Event('focus')); });
  await sees(line(other), /Ana Flores can use inference on Studio Mac/);
  assert.equal((await asked(other)).length, 1, 'the same request');
});

test('takes an answer it does not know for no answer', async t => {
  const page = await open(t, today);
  await button(slab(page), 'Pause').waitFor();
  await page.evaluate(() => { door.instead.run_action = [{ code: 'something_new' }]; });
  await button(slab(page), 'Pause').click();
  await sees(line(page), /No answer came back\. It may have been done all the same/);
  // What was never sent cannot have been made.
  const before = await open(t, today);
  await button(slab(before), 'Pause').waitFor();
  await before.evaluate(() => { door.instead.describe_app = [{ code: 'upstream_error' }]; door.machines[0].name = 'Studio'; });
  await poll(before);
  await before.evaluate(() => { door.instead.describe_app = Array(5).fill({ code: 'upstream_error' }); });
  await button(slab(before), 'Pause').click();
  await sees(line(before), /No answer came back.*nothing was changed/i);
  assert.equal((await calls(before, 'run_action')).length, 0);
});

// ── Out of sight ──

test('shows where something waits when another machine or the other view is open', async t => {
  const page = await open(t, door => { door.holdFor = 60; });
  assert.doesNotMatch(await textOf(page.locator('.strip')), /Waits for you/);
  await share(page);
  assert.doesNotMatch(await textOf(unit(page, 'm1')), /Waits for you/, 'it is on the stage');
  await unit(page, 'm2').click();
  await sees(unit(page, 'm1'), /Studio Mac Waits for you/);
  await page.getByRole('link', { name: /^People/ }).click();
  await sees(page.locator('.directory'), /Ana Flores/);
  await sees(page.locator('.tabs'), /Machines ?, waits for you/);
  await decide(page, 'declined');
  await back(page);
  await sees(line(page), /Share inference on Studio Mac with Ana Flores: You declined it\. Nothing was changed\. Show/);
  await button(line(page), 'Show').click();
  await sees(slab(page), /^Studio Mac/);
  await sees(bay(page, 'Inference'), /You declined it\. Nothing was changed\. Try again/);
});

test('says a refusal above the rest when its place is gone', async t => {
  const page = await people(t, door => { door.viewer = 'u4'; });
  await drag(page, page.locator('.directory [data-from="person.u3"]'), bay(page, 'Support'));
  await approve(bay(page, 'Support')).waitFor();
  await page.evaluate(() => { door.people.find(p => p.id === 'u4').role = 'member'; });
  await decide(page, 'approved');
  await sees(page.locator('.stage .asks'), /Add Leo Marsh to Support Nothing was changed\. You may not do this, or not any longer\. Try again Close/);
  // And what they may do is asked for again.
  await eventually(() => page.getByRole('button', { name: 'New group' }).count(), 0);
});

test('is done as soon as a reading shows that it is so, and stops asking', async t => {
  const page = await open(t, door => { door.holdFor = 60000; });
  await share(page);
  await page.evaluate(() => { door.machines[0].shares.inference.push({ kind: 'person', id: 'u2' }); });
  await poll(page);
  await sees(line(page), /Ana Flores can use inference on Studio Mac/);
  const before = (await calls(page, 'run_action')).length;
  await back(page);
  await page.waitForTimeout(300);
  assert.equal((await calls(page, 'run_action')).length, before);
});

// ── Whose it is ──

const stay = door => {
  const kept = sessionStorage.getItem('approvals');
  if (kept) door.approvals = Object.fromEntries(Object.entries(JSON.parse(kept)).map(([k, a]) => [k, { ...a, told: [] }]));
  if (sessionStorage.getItem('viewer')) door.viewer = sessionStorage.getItem('viewer');
};
test('gives nothing of what one person left to another one who loads the page in the same tab', async t => {
  const page = await people(t, stay);
  await button(page.locator('.directory'), 'Invite').click();
  await page.getByLabel('Email address').fill('secret@example.test');
  await page.getByRole('link', { name: 'Machines' }).click();
  await share(page);
  await eventually(() => page.evaluate(() => JSON.parse(sessionStorage.getItem('page.who'))), 'u1');
  await page.evaluate(() => { sessionStorage.setItem('approvals', JSON.stringify(door.approvals)); sessionStorage.setItem('viewer', 'u4'); });
  await page.reload();
  await sees(slab(page), /Studio Mac|Mac mini|Add/);
  await eventually(() => page.evaluate(() => Object.keys(sessionStorage).filter(k => k.startsWith('page.') && k !== 'page.machine' && k !== 'page.who')), []);
  assert.equal(await approve(page).count(), 0);
  assert.deepEqual(await calls(page, 'run_action'), []);
  await page.goto(page.url().replace(/#.*$/, '') + '#people');
  await sees(page.locator('.directory'), /Priya Nair/);
  assert.equal(await page.getByLabel('Email address').count(), 0);
  assert.doesNotMatch(await page.content(), /secret@example\.test/);
});

test('does not ask about a request for a second person whom nobody can name, when the first one is known', async t => {
  // The owner left it, and Leo's list of people is empty: so it is not Leo's.
  const page = await open(t, stay);
  await share(page);
  await eventually(() => page.evaluate(() => JSON.parse(sessionStorage.getItem('page.who'))), 'u1');
  await page.evaluate(() => { sessionStorage.setItem('approvals', JSON.stringify(door.approvals)); sessionStorage.setItem('viewer', 'u3'); });
  await page.reload();
  await eventually(() => page.evaluate(() => sessionStorage.getItem('page.waiting')), null);
  await page.waitForTimeout(200);
  assert.deepEqual(await calls(page, 'run_action'), []);
  assert.equal(await line(page).innerText(), '');
  assert.equal(await approve(page).count(), 0);
});

test('keeps of a request nothing that it does not need', async t => {
  const page = await open(t, stay);
  await share(page);
  const kept = await page.evaluate(() => sessionStorage.getItem('page.waiting'));
  assert.match(kept, /Ana Flores/);
  assert.doesNotMatch(kept, /Build team|stamp/, 'with whom else the machine is shared');
  // It goes on without, and can be asked for again.
  await eventually(() => page.evaluate(() => JSON.parse(sessionStorage.getItem('page.who'))), 'u1');
  await page.evaluate(() => sessionStorage.setItem('approvals', JSON.stringify(door.approvals)));
  await page.reload();
  await approve(bay(page, 'Inference')).waitFor();
  await decide(page, 'declined');
  await sees(bay(page, 'Inference'), /You declined it\. Nothing was changed\./);
  await button(bay(page, 'Inference'), 'Try again').click();
  await approve(bay(page, 'Inference')).waitFor();
  await decide(page, 'approved');
  await sees(line(page), /Ana Flores can use inference on Studio Mac/);
});

test('says only what it sees of an invitation that may have been made while the page was loaded anew', async t => {
  const page = await people(t, { fn: stay });
  await page.addInitScript(() => { door.invitations.push(...JSON.parse(sessionStorage.getItem('made') ?? '[]')); });
  await invite(page, 'kim@example.test');
  await approve(page.locator('.invitations')).waitFor();
  await eventually(() => page.evaluate(() => JSON.parse(sessionStorage.getItem('page.who'))), 'u1');
  // The call of before has used the approval, and its answer came to nobody.
  await page.evaluate(() => {
    door.approvals.ap1.state = 'ended';
    sessionStorage.setItem('approvals', JSON.stringify(door.approvals));
    sessionStorage.setItem('made', JSON.stringify([{ id: 'ours', email: 'kim@example.test', role: 'member', groups: [], expires: new Date(Date.now() + 7 * 864e5).toISOString(), delivery: 'email' }]));
  });
  await page.reload();
  await sees(waiting(page), /This address has an open invitation now\. Try again/);
  assert.doesNotMatch(await said(page), /is invited|not done|Nothing was changed/);
});

// An open invitation of the address can be this one or somebody else's, and
// nobody tells the page which.
const invitedNow = page => page.evaluate(() => { door.invitations.push({ id: 'now', email: 'kim@example.test', role: 'viewer', groups: [], expires: new Date(Date.now() + 864e5).toISOString(), delivery: 'page' }); });

test('claims neither that an invitation was made nor that it was not, when the approval is over and one is there', async t => {
  // A second copy of the tab has used the approval.
  const used = await people(t, door => { door.holdFor = 60; });
  await invite(used, 'kim@example.test');
  await approve(used.locator('.invitations')).waitFor();
  await invitedNow(used);
  await used.evaluate(() => { door.approvals.ap1.state = 'ended'; });
  await back(used);
  await sees(waiting(used), /It may have been used already.* This address has an open invitation now\. Try again/);
  assert.doesNotMatch(await said(used), /is invited|not done|Nothing was changed/);
  // It ran out, after the page was loaded again, and somebody else was quicker.
  const late = await people(t, stay);
  await invite(late, 'kim@example.test');
  await approve(late.locator('.invitations')).waitFor();
  await eventually(() => late.evaluate(() => JSON.parse(sessionStorage.getItem('page.who'))), 'u1');
  await late.evaluate(() => sessionStorage.setItem('approvals', JSON.stringify(door.approvals)));
  await late.reload();
  await approve(late.locator('.invitations')).waitFor();
  await invitedNow(late);
  await late.evaluate(() => { door.holdFor = 60; });
  await expire(late);
  await late.evaluate(() => door.decide(undefined, 'ended'));
  await sees(waiting(late), /The request ran out\. This address has an open invitation now\. Try again/);
  assert.doesNotMatch(await said(late), /is invited|not done|Nothing was changed/);
  // What was read before says nothing of now.
  const blind = await people(t, door => { door.holdFor = 60; });
  await invite(blind, 'kim@example.test');
  await approve(blind.locator('.invitations')).waitFor();
  await invitedNow(blind);
  await poll(blind);
  await sees(blind.locator('.invitations'), /kim@example\.test Viewer/);
  await blind.evaluate(() => { door.instead['peopleInvitations.list'] = Array(9).fill({ code: 'server_unavailable' }); door.approvals.ap1.state = 'ended'; });
  await back(blind);
  await sees(waiting(blind), /This page could not see how things stand just now\. Try again/);
});

test('asks again without the doubt about the request before', async t => {
  for (const [meanwhile, says] of [
    [invitedNow, 'This address has an open invitation already, which has to be called off or to end before there is another one.'],
    [page => page.evaluate(() => { door.people.push({ id: 'u7', name: 'Kim', email: 'kim@example.test', role: 'member' }); }), 'Somebody in this company has this address already.'],
  ]) {
    const page = await people(t, stay);
    await invite(page, 'kim@example.test');
    await approve(page.locator('.invitations')).waitFor();
    await eventually(() => page.evaluate(() => JSON.parse(sessionStorage.getItem('page.who'))), 'u1');
    await page.evaluate(() => sessionStorage.setItem('approvals', JSON.stringify(door.approvals)));
    await page.reload();
    await approve(page.locator('.invitations')).waitFor();
    await decide(page, 'declined');
    await sees(waiting(page), /You declined it\. Nothing was changed\./);
    await meanwhile(page);
    await button(waiting(page), 'Try again').click();
    await eventually(() => textOf(page.locator('.invite .wrong')), says);
    assert.doesNotMatch(await said(page), /is invited/);
  }
});

test('gives the same person back what they had begun', async t => {
  const page = await people(t, stay);
  await button(page.locator('.directory'), 'Invite').click();
  await page.getByLabel('Email address').fill('kim@example.test');
  await eventually(() => page.evaluate(() => JSON.parse(sessionStorage.getItem('page.who'))), 'u1');
  await page.reload();
  await eventually(() => page.getByLabel('Email address').inputValue().catch(() => ''), 'kim@example.test');
});

// Leo has a machine and may not see who is in the company, so nobody can say
// whose page it is but the connector, which knows whose approval it is.
const leo = door => {
  const kept = sessionStorage.getItem('approvals');
  if (kept) door.approvals = Object.fromEntries(Object.entries(JSON.parse(kept)).map(([k, a]) => [k, { ...a, told: [] }]));
  door.viewer = sessionStorage.getItem('viewer') ?? 'u3';
  for (const m of door.machines) m.owner = 'u3';
  door.holdFor = 700;
  door.instead = JSON.parse(sessionStorage.getItem('instead') ?? '{}');
};
const removing = async t => {
  const page = await open(t, leo);
  await button(slab(page), 'More for this machine').click();
  await page.getByRole('menuitem', { name: /Remove/ }).click();
  await approve(slab(page)).waitFor();
  await page.waitForTimeout(150);
  return page;
};
const again = async (page, how, keep = {}) => {
  await page.evaluate(([how, keep]) => {
    if (how) door.approvals.ap1.state = how;
    for (const [k, v] of Object.entries(keep)) sessionStorage.setItem(k, typeof v === 'string' ? v : JSON.stringify(v));
    sessionStorage.setItem('approvals', JSON.stringify(door.approvals));
  }, [how, keep]);
  await page.reload();
};
const OVER = /^A request from before this page was loaded again is over\. See how things stand before you ask again\.$/;
const said = page => page.evaluate(() => document.querySelector('#main, main').innerText + document.querySelector('#say').innerText);

test('goes on after a reload with what somebody approved whom nobody but the connector knows', async t => {
  const page = await removing(t);
  await again(page, 'approved');
  await sees(line(page), /Studio Mac was removed\. Its access has ended\./);
  assert.deepEqual(await work(page), ['fleetRemove.remove']);
  assert.equal((await calls(page, 'run_action')).length, 1);
});

test('shows a request again only once the connector says that it waits for this person', async t => {
  const page = await removing(t);
  await again(page);
  await eventually(async () => (await calls(page, 'run_action')).length, 1);
  await sees(slab(page), /Studio Mac.*Ready/);
  assert.doesNotMatch(await said(page), /Remove|from the fleet|Waits/i);
  await approve(slab(page)).waitFor();
  assert.equal(await line(page).innerText(), '');
  await page.evaluate(() => door.decide());
  await back(page);
  await sees(line(page), /Studio Mac was removed/);
  assert.deepEqual(await work(page), ['fleetRemove.remove']);
});

test('says without names that a request of before is over, when it is not this person’s or cannot be used', async t => {
  for (const [how, keep] of [[null, { viewer: 'u5' }], ['approved', { viewer: 'u5' }], ['declined', {}], ['ended', {}]]) {
    const page = await removing(t);
    await again(page, how, keep);
    await sees(line(page), OVER);
    assert.doesNotMatch(await said(page), /Remove|from the fleet|declined/i);
    assert.equal(await approve(page).count(), 0);
    assert.deepEqual(await work(page), []);
    await eventually(() => page.evaluate(() => sessionStorage.getItem('page.waiting')), null);
    await page.context().close();
  }
});

test('does not take a missing answer for the end of a request', async t => {
  for (const code of ['server_unavailable', 'rate_limited']) {
    // One from before the page was loaded,
    const page = await removing(t);
    await again(page, null, { instead: { 'fleetRemove.remove': [{ code }] } });
    await eventually(async () => (await calls(page, 'run_action')).length, 1);
    await page.waitForTimeout(200);
    assert.equal(await line(page).innerText(), '', code);
    assert.notEqual(await page.evaluate(() => sessionStorage.getItem('page.waiting')), null, code);
    await page.evaluate(() => { door.approvals.ap1.state = 'approved'; });
    await pass(page, 3000);
    await back(page);
    await sees(line(page), /Studio Mac was removed/);
    // and one that is shown.
    const shown = await open(t, door => { door.holdFor = 50; });
    await share(shown);
    await shown.evaluate(code => { door.instead['fleetLend.share'] = [{ code }]; }, code);
    await pass(shown, 9000);
    await back(shown);
    await eventually(() => shown.evaluate(() => door.instead['fleetLend.share'].length), 0);
    await shown.waitForTimeout(200);
    assert.equal(await approve(bay(shown, 'Inference')).count(), 1, code);
    await shown.evaluate(() => door.decide());
    await pass(shown, 9000);
    await back(shown);
    await sees(line(shown), /Ana Flores can use inference on Studio Mac/);
  }
});

// The connector says "try again" of a request when nobody can read whether it was approved.
test('keeps a request while nobody can read whether it is approved, and offers it again once it ran out', async t => {
  const unread = { refused: { code: 'try_again', message: 'Whether you approved this could not be read just now, so nothing was changed this time. Try again shortly.', retryAfterSeconds: 5 } };
  const page = await open(t, { fn: (door, no) => { door.unread = no; door.holdFor = 50; }, with: unread }, { clock: true });
  await share(page);
  await page.evaluate(() => { door.instead['fleetLend.share'] = Array(2).fill(door.unread); });
  for (const left of [1, 0]) {
    while (await page.evaluate(() => door.instead['fleetLend.share'].length) > left) await page.clock.runFor(1000);
    assert.equal(await approve(bay(page, 'Inference')).count(), 1);
    if (left) await page.evaluate(() => { door.decide(); });
  }
  await page.clock.runFor(40e3);
  await eventually(() => work(page), ['fleetLend.share']);
  assert.equal(await page.locator('[data-card]').count(), 0);
  // One that stays so is never told as declined, and waits until its time is up.
  await share(page, 'person.u3');
  await page.evaluate(() => { door.instead['fleetLend.share'] = Array(200).fill(door.unread); });
  await page.clock.runFor(300e3);
  assert.equal(await approve(bay(page, 'Inference')).count(), 1);
  await page.clock.runFor(380e3);
  await sees(bay(page, 'Inference'), /The request ran out\. Nothing was changed\. Try again/);
  assert.deepEqual(await work(page), ['fleetLend.share']);
});

test('tells the person it knows how a request ended that ran out while the page was away', async t => {
  const page = await open(t, stay);
  await share(page);
  await eventually(() => page.evaluate(() => JSON.parse(sessionStorage.getItem('page.who'))), 'u1');
  await page.evaluate(() => {
    const [kept] = JSON.parse(sessionStorage.getItem('page.waiting')), past = new Date(Date.now() - 1000).toISOString();
    kept.approval.expires = door.approvals.ap1.expires = past;
    sessionStorage.setItem('approvals', JSON.stringify(door.approvals));
    addEventListener('pagehide', () => sessionStorage.setItem('page.waiting', JSON.stringify([kept])));
  });
  await page.reload();
  await sees(bay(page, 'Inference'), /Ana Flores The request ran out\. Nothing was changed\. Try again/);
});

test('keeps a request of before through a lost connection', async t => {
  const page = await removing(t);
  await again(page, null, { instead: { 'fleetRemove.remove': [{ code: 'needs_reauth' }] } });
  await sees(page.locator('.notice'), /The connection has ended/);
  assert.doesNotMatch(await said(page), /Remove|from the fleet/i);
  await page.evaluate(() => { door.approvals.ap1.state = 'approved'; });
  await button(page.locator('.notice'), 'Try again').click();
  await sees(line(page), /Studio Mac was removed/);
});

test('does not leave a request of before alone because the people cannot be read', async t => {
  const blind = await open(t, door => {
    const kept = sessionStorage.getItem('approvals');
    if (!kept) return;
    door.approvals = Object.fromEntries(Object.entries(JSON.parse(kept)).map(([k, a]) => [k, { ...a, told: [] }]));
    door.instead['peopleList.list'] = Array(50).fill({ code: 'server_unavailable' });
  });
  await share(blind);
  await eventually(() => blind.evaluate(() => JSON.parse(sessionStorage.getItem('page.who'))), 'u1');
  await again(blind, 'approved');
  await sees(line(blind), /Ana Flores can use inference on Studio Mac/);
  assert.deepEqual(await work(blind), ['fleetLend.share']);
});
