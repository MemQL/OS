// People, groups, roles and invitations.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { open as openAt, calls, asked, work, poll, decide, pass, eventually, textOf, sees, bay, line, approve, button, carry, drag, dragByFinger, slab } from './open.mjs';

const open = async (t, set, how) => { const page = await openAt(t, set, { at: '#people', ...how }); await page.locator('.directory li').first().waitFor(); return page; };
const row = (page, id) => page.locator('.directory li').filter({ has: page.locator(`[data-person="${id}"]`) });
const pick = (page, id) => page.locator(`.directory [data-from="person.${id}"]`);
const inside = (page, id) => page.evaluate(id => door.groups.find(g => g.id === id)?.people, id);

test('puts somebody into a group by dragging, after the touch', async t => {
  const page = await open(t), support = bay(page, 'Support');
  const hand = await carry(page, pick(page, 'u2'), support);
  await sees(support, /Put Ana Flores here/);
  await sees(bay(page, 'Build team'), /Ana Flores is in it already/);
  assert.equal(await bay(page, 'Example LLC').getAttribute('data-take'), 'no');
  await sees(bay(page, 'Example LLC'), /Everybody in the company is in it, always/);
  await hand.drop();
  await sees(support, /Put "Ana Flores" \(ana@example\.test\) into the group "Support" of "Example LLC"\. They get what is shared with the group, now and later\. Approve/);
  assert.deepEqual(await inside(page, 'g3'), ['u5']);
  assert.deepEqual((await asked(page))[0], { app: 'people', task: 'peopleGroupAdd.add', record: 'g3', recordType: 'group', inputs: { person: 'u2' }, revision: '0a1b2c3d4e5f', request: 'Add Ana Flores to Support', surface: 'page' });
  await decide(page, 'approved');
  await sees(line(page), /Ana Flores is in Support now/);
  assert.deepEqual(await inside(page, 'g3'), ['u5', 'u2']);
  await button(line(page), 'Undo').click();
  await sees(line(page), /Ana Flores is no longer in Support/);
  assert.deepEqual(await work(page), ['peopleGroupAdd.add', 'peopleGroupRemove.takeOut']);
});

test('puts somebody into a group by click, by keyboard and by finger', async t => {
  const page = await open(t), support = bay(page, 'Support');
  await pick(page, 'u3').click();
  await button(support, 'Put Leo Marsh here').click();
  await sees(support, /Put "Leo Marsh" .* into the group "Support"/);
  await pick(page, 'u4').focus();
  await page.keyboard.press('Enter');
  await eventually(() => page.evaluate(() => document.activeElement.textContent), 'Put Priya Nair here');
  await page.keyboard.press('ArrowDown');
  await eventually(() => page.evaluate(() => document.activeElement.closest('.bay')?.querySelector('h3').textContent), 'Support');
  await page.keyboard.press('Enter');
  await sees(support, /Put "Priya Nair" .* into the group "Support"/);
  assert.deepEqual((await asked(page)).map(c => c.inputs.person), ['u3', 'u4']);

  const phone = await open(t, null, { width: 400, height: 820, touch: true });
  await dragByFinger(phone, phone.locator('.rail [data-from="person.u2"]'), bay(phone, 'Support'));
  await sees(bay(phone, 'Support'), /Put "Ana Flores" .* into the group "Support"/);
});

test('says a declined place in a group in the group itself', async t => {
  const page = await open(t), support = bay(page, 'Support');
  await drag(page, pick(page, 'u2'), support);
  await approve(support).waitFor();
  await decide(page, 'declined');
  await sees(support, /You declined it\. Nothing was changed\. Try again/);
  assert.deepEqual(await inside(page, 'g3'), ['u5']);
});

test('takes somebody out at once', async t => {
  const page = await open(t);
  await button(bay(page, 'Build team'), 'Take Leo Marsh out of Build team').click();
  await sees(line(page), /Leo Marsh is no longer in Build team/);
  assert.deepEqual(await inside(page, 'g2'), ['u2']);
  await button(line(page), 'Add again').click();
  await sees(bay(page, 'Build team'), /Put "Leo Marsh".*Approve/);
});

test('has an x only where the connector says that somebody can be taken out, also for oneself', async t => {
  const names = page => page.locator('.bay.group').getByRole('button', { name: /^Take .* out of/ }).evaluateAll(all => all.map(el => el.getAttribute('aria-label')).sort());
  const set = door => { door.viewer = 'u4'; door.groups[1].people = ['u4', 'u2', 'u3', 'u9']; door.groups[2].people = ['u4', 'u5']; };
  // Priya is an administrator: Ana ranks above her, and somebody who left is nobody she can name.
  const page = await open(t, set);
  await sees(bay(page, 'Build team'), /Priya Nair/);
  await eventually(() => names(page), ['Take Leo Marsh out of Build team', 'Take Priya Nair out of Build team', 'Take Priya Nair out of Support', 'Take Tomasz Zieliński out of Support']);
  await button(bay(page, 'Support'), 'Take Priya Nair out of Support').click();
  await sees(line(page), /Priya Nair is no longer in Support/);
  assert.equal(await button(line(page), 'Add again').count(), 0, 'nobody can add themselves');
  const stays = await open(t, { fn: (door, set) => { eval(`(${set})`)(door); door.leaves = false; }, with: String(set) });
  await sees(bay(stays, 'Build team'), /Priya Nair/);
  await eventually(() => names(stays), ['Take Leo Marsh out of Build team', 'Take Tomasz Zieliński out of Support']);
});

test('shows why somebody cannot be taken out of a group, in the words that came', async t => {
  // The group's own row says it, and offers nobody to take out.
  const page = await open(t, door => { door.groups[1].denies = 'exporting files'; });
  await sees(bay(page, 'Build team'), /It holds back from its people: exporting files\. So nobody can be taken out of it on this page\./);
  await eventually(() => bay(page, 'Build team').getByRole('button', { name: /^Take / }).count(), 0);
  assert.doesNotMatch(await textOf(bay(page, 'Support')), /holds back/);
  // What it holds back is enough, whatever else its row says.
  const both = await open(t, door => { door.groups[1].denies = 'exporting files'; door.groups[1].may = ['add', 'takeOut', 'rename', 'archive']; });
  await sees(bay(both, 'Build team'), /It holds back/);
  assert.equal(await bay(both, 'Build team').getByRole('button', { name: /^Take / }).count(), 0);
  // It began to while the page was open.
  const late = await open(t);
  await sees(bay(late, 'Build team'), /Leo Marsh/);
  await late.evaluate(() => { door.groups[1].denies = 'exporting files'; });
  await button(bay(late, 'Build team'), 'Take Leo Marsh out of Build team').click();
  await sees(line(late), /Nothing was changed\. This group holds something back from whoever is in it, and leaving it could give them that, so nobody can be taken out of it here\.$/);
  await sees(bay(late, 'Build team'), /Leo Marsh.*It holds back/);
  assert.deepEqual(await inside(late, 'g2'), ['u2', 'u3']);
  assert.deepEqual(await inside(page, 'g2'), ['u2', 'u3']);
});

test('does not take somebody else’s invitation of the same address for the one that waits', async t => {
  const page = await open(t);
  await button(page.locator('.directory'), 'Invite').click();
  await page.getByLabel('Email address').fill('kim@example.test');
  await button(page.locator('.invite'), 'Invite').click();
  await approve(page.locator('.invitations')).waitFor();
  await page.evaluate(() => { door.invitations.push({ id: 'theirs', email: 'kim@example.test', role: 'viewer', groups: [], expires: new Date(Date.now() + 864e5).toISOString(), delivery: 'email' }); });
  await poll(page);
  await sees(page.locator('.invitations'), /kim@example\.test Viewer/);
  assert.equal(await approve(page.locator('.invitations')).count(), 1, 'the request still waits');
  assert.equal(await page.locator('#say').textContent(), '');
});

test('does not take somebody else’s invitation for its own when the connector refuses this one', async t => {
  const theirs = page => page.evaluate(() => { door.invitations.push({ id: 'theirs', email: 'kim@example.test', role: 'viewer', groups: [], expires: new Date(Date.now() + 864e5).toISOString(), delivery: 'page' }); });
  // It came just before, and this page has not read it yet.
  const page = await inviting(t);
  await theirs(page);
  await page.getByLabel('Email address').fill('kim@example.test');
  await button(page.locator('.invite'), 'Invite').click();
  await sees(page.locator('.invite'), /This address has an open invitation already, which has to be called off/);
  await sees(page.locator('.invitations'), /kim@example\.test Viewer/);
  assert.equal(await line(page).innerText(), '');
  // It came while this one waited for the person.
  const late = await inviting(t);
  await late.getByLabel('Email address').fill('kim@example.test');
  await button(late.locator('.invite'), 'Invite').click();
  await approve(late.locator('.invitations')).waitFor();
  await theirs(late);
  await decide(late, 'approved');
  await sees(late.locator('.invitations [data-card]'), /What would happen has changed since you were asked, and nothing was done\..* This address has an open invitation now\. Try again/);
  assert.equal(await line(late).innerText(), '');
  assert.deepEqual(await work(late), []);
});

test('does not say twice that nothing was changed', async t => {
  const page = await open(t, door => { door.actions['peopleGroupRemove.takeOut'].no = () => ['try_again', 'Others were changing the people of this company just now, and nothing was changed.']; });
  await button(bay(page, 'Build team'), 'Take Leo Marsh out of Build team').click();
  await sees(line(page), /^Others were changing the people of this company just now, and nothing was changed\.$/);
});

test('says at the field what is wrong with a name, before it is sent', async t => {
  const page = await open(t);
  await button(page.locator('.stage'), 'New group').click();
  await page.getByLabel('Name of the group').fill('support');
  await page.keyboard.press('Enter');
  await sees(page.locator('.stage'), /Another group has this name/);
  assert.deepEqual(await asked(page), []);
  assert.equal(await page.getByLabel('Name of the group').inputValue(), 'support');
  await page.getByLabel('Name of the group').fill('Support desk');
  await page.keyboard.press('Enter');
  await sees(bay(page, 'Support desk'), /0 people/);
});

test('shows at once that the press on a role was taken, however slow the connector is', async t => {
  const page = await open(t);
  await page.evaluate(() => { door.latency = 900; });
  const role = page.getByRole('button', { name: /^Role of Leo/ });
  await role.click();
  await eventually(() => role.getAttribute('aria-busy'), 'true');
  assert.equal(await page.getByRole('menu').count(), 0);
  await sees(page.getByRole('menu'), /Developer/);
  await eventually(() => role.getAttribute('aria-busy'), 'false');
});

test('keeps the name of a group that could not be created or renamed, and tries again with it', async t => {
  const says = 'Others were changing the people of this company just now, and nothing was changed.';
  const page = await open(t, { fn: (door, says) => {
    for (const task of ['peopleGroupCreate.create', 'peopleGroupRename.rename']) { door.actions[task].no = () => ['try_again', says]; door.actions[task].touch = null; }
  }, with: says });
  await button(page.locator('.stage'), 'New group').click();
  await page.keyboard.type('Night shift');
  await page.keyboard.press('Enter');
  await sees(line(page), new RegExp(`^Create the group Night shift: ${says} Try again`));
  await page.evaluate(() => { door.actions['peopleGroupCreate.create'].no = null; });
  await button(line(page), 'Try again').click();
  await sees(line(page), /^The group Night shift is there/);
  await button(bay(page, 'Night shift'), 'More for Night shift').click();
  await page.getByRole('menuitem', { name: 'Rename' }).click();
  await page.getByLabel('Name of the group').fill('Day shift');
  await button(page.locator('.stage'), 'Save').click();
  await sees(line(page), new RegExp(`^Rename the group Night shift to Day shift: ${says} Try again`));
  await page.evaluate(() => { door.actions['peopleGroupRename.rename'].no = null; });
  await button(line(page), 'Try again').click();
  await sees(line(page), /^Night shift is now called Day shift/);
  assert.deepEqual(await work(page), ['peopleGroupCreate.create', 'peopleGroupRename.rename']);
});

// Another name for a group needs a touch, so this one ends in a card.
test('shows the new name of a group that it could not be given, and takes no newer one away', async t => {
  const says = 'Others were changing the people of this company just now, and nothing was changed.';
  const page = await open(t, { fn: (door, says) => { door.actions['peopleGroupRename.rename'].no = () => ['try_again', says]; }, with: says }), field = page.getByLabel('Name of the group');
  const call = async (from, to) => {
    await button(bay(page, from), `More for ${from}`).click();
    await page.getByRole('menuitem', { name: 'Rename' }).click();
    await field.fill(to);
    await page.keyboard.press('Enter');
  };
  await call('Support', 'Help desk');
  await sees(bay(page, 'Support'), new RegExp(`Rename the group Support to Help desk ${says} Try again`));
  // Another name by now: it is typed anew, beside that one.
  await page.evaluate(() => { door.groups[2].name = 'Care'; door.actions['peopleGroupRename.rename'].no = null; });
  await poll(page);
  await button(bay(page, 'Care'), 'Try again').click();
  await sees(page.locator('.stage'), /It is called Care now\./);
  assert.equal(await field.inputValue(), 'Help desk');
  assert.equal(await page.locator('.card').count(), 0);
  assert.equal((await asked(page)).length, 1, 'nothing is sent by itself');
  await field.press('Enter');
  await sees(bay(page, 'Care'), /Rename the group "Care" of "Example LLC" to "Help desk"\..*Approve/);
  // No longer accepted once it was approved: asked for again, the input opens with it.
  await page.evaluate(() => { door.actions['peopleGroupRename.rename'].no = () => ['invalid_input', 'This name was not accepted.']; });
  await decide(page, 'approved');
  await sees(bay(page, 'Care'), /Rename the group Care to Help desk .* it is not done\. Try again/);
  await button(bay(page, 'Care'), 'Try again').click();
  await sees(page.locator('.stage'), /This name was not accepted\./);
  assert.equal(await field.inputValue(), 'Help desk');
  assert.equal(await page.getByRole('button', { name: 'Try again' }).count(), 0);
  await page.evaluate(() => { door.actions['peopleGroupRename.rename'].no = null; });
  await field.fill('Service desk');
  await page.keyboard.press('Enter');
  await sees(bay(page, 'Care'), /Rename the group "Care" of "Example LLC" to "Service desk"\..*Approve/);
  await decide(page, 'approved');
  await sees(line(page), /^Care is now called Service desk/);
});

test('opens the input again with the name of a new group that was not accepted', async t => {
  const page = await open(t, door => { door.actions['peopleGroupCreate.create'].no = () => ['invalid_input', 'This name was not accepted.']; }), field = page.getByLabel('Name of the group');
  await button(page.locator('.stage'), 'New group').click();
  await field.fill('Night shift');
  await page.keyboard.press('Enter');
  await sees(page.locator('.stage'), /This name was not accepted\./);
  assert.equal(await field.inputValue(), 'Night shift');
  assert.equal(await page.getByRole('button', { name: 'Try again' }).count(), 0);
  // From the machines, the line leads back to it.
  await page.evaluate(() => { door.latency = 300; });
  await field.fill('Day shift');
  await page.keyboard.press('Enter');
  await page.getByRole('link', { name: 'Machines' }).click();
  await sees(line(page), /^Create the group Day shift: Nothing was changed\. This name was not accepted\. Change the name/);
  await button(line(page), 'Change the name').click();
  await sees(page.locator('.stage'), /This name was not accepted\./);
  assert.equal(await field.inputValue(), 'Day shift');
});

test('creates, renames and archives a group', async t => {
  const page = await open(t);
  await button(page.locator('.stage'), 'New group').click();
  await page.keyboard.type('Night shift');
  await page.keyboard.press('Enter');
  await sees(bay(page, 'Night shift'), /Drag somebody here, or choose them and then this group/);
  await button(bay(page, 'Night shift'), 'More for Night shift').click();
  await page.getByRole('menuitem', { name: 'Rename' }).click();
  await page.getByLabel('Name of the group').fill('Day shift');
  await button(page.locator('.stage'), 'Save').click();
  await sees(bay(page, 'Night shift'), /Rename the group "Night shift" of "Example LLC" to "Day shift"\..*Approve/);
  await decide(page, 'approved');
  await sees(bay(page, 'Day shift'), /Day shift/);
  await sees(line(page), /Night shift is now called Day shift/);
  await button(bay(page, 'Day shift'), 'More for Day shift').click();
  await page.getByRole('menuitem', { name: /Archive/ }).click();
  await sees(bay(page, 'Day shift'), /Archive the group "Day shift" .*cannot be brought back here.*Approve/);
  await decide(page, 'approved');
  await eventually(() => bay(page, 'Day shift').count(), 0);
  await sees(line(page), /Day shift was archived/);
  assert.deepEqual(await work(page), ['peopleGroupCreate.create', 'peopleGroupRename.rename', 'peopleGroupArchive.archive']);
  assert.equal(await button(bay(page, 'Example LLC'), 'More for Example LLC').count(), 0, 'the company is no group to change');
});

test('gives somebody another role after the touch, and says from which to which', async t => {
  const page = await open(t);
  await button(row(page, 'u3'), 'Role of Leo Marsh: Member').click();
  await sees(page.getByRole('menu'), /needs your passkey.*Developer.*Admin.*Member.*Viewer/);
  assert.equal(await page.getByRole('menuitemradio', { name: /^Member/ }).isDisabled(), true);
  await page.getByRole('menuitemradio', { name: /Developer/ }).click();
  await sees(row(page, 'u3'), /From Member to Developer Make "Leo Marsh" \(leo@example\.test\) a developer of .*Approve/);
  assert.deepEqual((await asked(page))[0].inputs, { role: 'developer' });
  await decide(page, 'approved');
  await sees(line(page), /Leo Marsh is now Developer/);
  await sees(row(page, 'u3'), /Developer/);
});

test('offers for somebody only the roles that they can be given', async t => {
  const page = await open(t, door => { door.withheld = ['developer']; });
  await button(row(page, 'u3'), 'Role of Leo Marsh: Member').click();
  await sees(page.getByRole('menu'), /Admin.*Member.*Viewer/);
  assert.equal(await page.getByRole('menuitemradio', { name: /Developer/ }).count(), 0);
});

test('calls off no invitation that says it cannot be', async t => {
  const page = await open(t, door => { door.invitations[0].may = []; });
  await sees(page.locator('.invitations'), /noor@example\.test Member · Support/);
  assert.equal(await page.locator('.invitations button').count(), 0);
});

test('invites somebody with a role and a group, and calls it off', async t => {
  const page = await open(t);
  await button(page.locator('.directory'), 'Invite').click();
  await page.getByLabel('Email address').fill('kim@');
  await button(page.locator('.invite'), 'Invite').click();
  await sees(page.locator('.invite'), /not a whole email address/);
  assert.deepEqual(await asked(page), []);
  await page.getByLabel('Email address').fill('kim@example.test');
  assert.equal(await page.locator('#invite-role').inputValue(), 'member', 'the least that is of use, unless somebody chooses more');
  await page.locator('#invite-role').selectOption('Viewer');
  await page.locator('#invite-group').selectOption('Support');
  await button(page.locator('.invite'), 'Invite').click();
  await sees(page.locator('.invitations'), /kim@example\.test Viewer Invite "kim@example\.test" as a viewer of "Example LLC", and into the group "Support"\. Viewer: looks at the apps that are open to them, and manages nobody\. They get what is shared with the group, now and later\. Approve.*Leave that page open/);
  assert.deepEqual((await asked(page))[0].inputs, { email: 'kim@example.test', role: 'viewer', group: 'g3' });
  await decide(page, 'approved');
  // The link never comes through the connector: the person finds it where they
  // approved, and has to be told so.
  await sees(line(page), /kim@example\.test is invited\. The link for them is on the page where this was approved/);
  assert.equal(await button(line(page), 'Close').count(), 1, 'this stays until it was read');
  assert.doesNotMatch(await textOf(page.locator('body')), /by email|on its way/);
  await sees(page.locator('.invitations'), /kim@example\.test Viewer · Support · until/);
  await button(page.locator('.invitations'), 'Call off the invitation of kim@example.test').click();
  await sees(line(page), /was called off/);
  assert.deepEqual(await work(page), ['peopleInvite.invite', 'peopleCallOff.callOff']);
});

const options = select => select.locator('option').allTextContents();
const inviting = async (t, set, how) => {
  const page = await open(t, set, how);
  await button(page.locator('.directory'), 'Invite').click();
  return page;
};
const choose = (what, name) => `door.actions['peopleInvite.invite'].inputs = () => [{ name: 'email', type: 'string', required: true }, { name: 'role', type: 'string', required: true }, { name: 'group', type: 'string', required: false }].map(i => (i.name === '${name}' ? { ...i, choices: ${JSON.stringify(what)} } : i));`;

test('lets nobody choose a role for an invitation that would then be refused', async t => {
  // The connector says which: into the company of the instance itself, a link
  // gives none of the higher ones, though this person may give them otherwise.
  const page = await inviting(t);
  const role = page.locator('#invite-role');
  assert.deepEqual(await options(role), ['Member', 'Viewer']);
  assert.equal(await role.inputValue(), 'member');
  // Where it names none, all that this person may give.
  const all = await inviting(t, door => { door.byLink = null; });
  assert.deepEqual(await options(all.locator('#invite-role')), ['Developer', 'Admin', 'Member', 'Viewer']);
  // One that the list of roles does not have is still called something, and
  // without a member's the lowest is the one that is set.
  const odd = await inviting(t, door => { door.byLink = ['admin', 'viewer']; door.roles = door.roles.filter(r => r.id !== 'viewer'); });
  assert.deepEqual(await options(odd.locator('#invite-role')), ['Admin', 'Viewer']);
  assert.equal(await odd.locator('#invite-role').inputValue(), 'viewer');
});

test('takes the choices of a group too, where the connector names any', async t => {
  const page = await inviting(t, { fn: (door, how) => { eval(how); }, with: choose(['g3', 'gone'], 'group') });
  assert.deepEqual(await options(page.locator('#invite-group')), ['None', 'Support']);
});

test('sends nothing of a kept draft that cannot be chosen any more', async t => {
  const page = await open(t, () => {
    sessionStorage.setItem('page.who', '"u1"');
    sessionStorage.setItem('page.inviting', JSON.stringify({ email: 'kim@example.test', role: 'developer', group: 'gone' }));
  });
  await eventually(() => page.getByLabel('Email address').inputValue().catch(() => ''), 'kim@example.test');
  assert.equal(await page.locator('#invite-role').inputValue(), 'member');
  await button(page.locator('.invite'), 'Invite').click();
  await approve(page.locator('.invitations')).waitFor();
  assert.deepEqual((await asked(page))[0].inputs, { email: 'kim@example.test', role: 'member' });
});

test('sends the role that is seen when the choices change while the form is open', async t => {
  const page = await inviting(t, door => { door.byLink = null; });
  const role = page.locator('#invite-role');
  await page.getByLabel('Email address').fill('kim@example.test');
  await role.selectOption('Developer');
  await page.evaluate(() => { door.byLink = ['admin', 'viewer']; });
  await pass(page, 301e3);
  await page.evaluate(() => { document.dispatchEvent(new Event('visibilitychange')); });
  await eventually(() => options(role), ['Admin', 'Viewer']);
  assert.equal(await role.inputValue(), 'viewer');
  await button(page.locator('.invite'), 'Invite').click();
  await approve(page.locator('.invitations')).waitFor();
  assert.equal((await asked(page))[0].inputs.role, 'viewer');
});

test('offers a group for somebody new also when nobody of now can be put into it', async t => {
  // Somebody who is alone in the company, or whose group has everybody.
  const page = await inviting(t, door => { door.people = door.people.filter(p => p.id === 'u1'); for (const g of door.groups) if (g.people) g.people = []; });
  assert.deepEqual(await options(page.locator('#invite-group')), ['None', 'Build team', 'Support']);
  // But none of which the connector does not say what it does: it puts nobody there.
  const unsure = await inviting(t, door => { door.groups[1].denies = null; });
  assert.deepEqual(await options(unsure.locator('#invite-group')), ['None', 'Support']);
  assert.equal(await bay(unsure, 'Build team').getByRole('button', { name: /^Take / }).count(), 0);
  await button(bay(unsure, 'Build team'), 'More for Build team').click();
  assert.deepEqual((await unsure.getByRole('menuitem').allInnerTexts()).map(s => s.split('\n')[0]), ['Rename']);
});

test('says at the field that an address is too long, before it is sent', async t => {
  const page = await inviting(t), field = page.getByLabel('Email address');
  await field.fill(`${'a'.repeat(60)}@${'b'.repeat(36)}.test`); // 102 characters
  await button(page.locator('.invite'), 'Invite').click();
  await sees(page.locator('.invite'), /That address is too long\. It can have at most 100 characters\./);
  assert.equal(await field.getAttribute('aria-invalid'), 'true');
  assert.deepEqual(await asked(page), []);
  await field.fill(`${'a'.repeat(60)}@${'b'.repeat(34)}.test`); // 100
  assert.doesNotMatch(await textOf(page.locator('.invite')), /too long/);
  await button(page.locator('.invite'), 'Invite').click();
  await approve(page.locator('.invitations')).waitFor();
});

test('opens the form again only where that takes nothing from what somebody does now', async t => {
  const refused = async (t, meanwhile) => {
    const page = await inviting(t, door => { door.holding = true; });
    await page.getByLabel('Email address').fill('ana@example.test');
    await button(page.locator('.invite'), 'Invite').click();
    await eventually(async () => (await asked(page)).length, 1);
    await meanwhile(page);
    await page.evaluate(() => { door.holding = false; door.release(); });
    return page;
  };
  // They are at the next one.
  const next = await refused(t, async page => { await page.locator('#invite').click(); await page.getByLabel('Email address').fill('kim@example.test'); });
  await sees(next.locator('.invitations [data-card]'), /Nothing was changed\. Somebody in this company has this address already\./);
  assert.equal(await next.getByLabel('Email address').inputValue(), 'kim@example.test');
  assert.equal(await next.locator('.invite .wrong').count(), 0);
  // They are at the machines, where no form can be seen.
  const away = await refused(t, async page => { await page.getByRole('link', { name: 'Machines' }).click(); await slab(page).waitFor(); });
  await sees(line(away), /ana@example\.test as Member: Nothing was changed\. Somebody in this company has this address already\. Show/);
});

test('says why nobody was invited in the connector’s own words, once', async t => {
  const page = await open(t);
  const invite = async email => {
    await button(page.locator('.directory'), 'Invite').click();
    await page.getByLabel('Email address').fill(email);
    await button(page.locator('.invite'), 'Invite').click();
  };
  const form = page.locator('.invite'), wrong = form.locator('.wrong');
  // What is wrong with the address is said where it was typed, and can be put
  // right there. Trying the same again would come to the same.
  await page.locator('#invite').click();
  await page.getByLabel('Email address').fill('Ana@example.test');
  await page.locator('#invite-role').selectOption('Viewer');
  await page.locator('#invite-group').selectOption('Support');
  await button(form, 'Invite').click();
  await eventually(() => textOf(wrong), 'Somebody in this company has this address already.');
  const field = page.getByLabel('Email address');
  assert.deepEqual([await field.inputValue(), await page.locator('#invite-role').inputValue(), await page.locator('#invite-group').inputValue()], ['Ana@example.test', 'viewer', 'g3']);
  assert.equal(await field.getAttribute('aria-invalid'), 'true');
  assert.equal(await field.evaluate(el => el === document.activeElement), true);
  assert.equal(await page.locator('.invitations [data-card]').count(), 0);
  await field.fill('noor@example.test');
  assert.equal(await wrong.count(), 0);
  await button(form, 'Invite').click();
  await eventually(() => textOf(wrong), 'This address has an open invitation already, which has to be called off or to end before there is another one.');
  assert.equal((await textOf(form)).match(/open invitation/g).length, 1, 'said once');
  for (const says of ['An address can have at most 100 characters here, so that the approval shows all of it.', 'Only a plain email address can be invited, such as ana@example.com.', 'Nobody is invited here as a developer or an admin, so invite them as a member and change their role once they have joined.', 'This MemQL lets in only addresses of certain domains, and this one is of none of them.']) {
    await page.evaluate(no => { door.actions['peopleInvite.invite'].no = () => no; }, ['invalid_input', says]);
    await field.fill('kim@example.test');
    await button(form, 'Invite').click();
    await eventually(() => textOf(wrong), says);
  }
  // Whoever has gone on to something else is not fetched back.
  await page.evaluate(() => { door.holding = true; });
  await button(form, 'Invite').click();
  await page.locator('#new-group').focus();
  await page.evaluate(() => { door.holding = false; door.release(); });
  await sees(wrong, /certain domains/);
  assert.equal(await field.evaluate(el => el === document.activeElement), false);
  await button(form, 'Cancel').click();
  // The rest is said of the request.
  for (const [code, says, shown = `Nothing was changed. ${says}`] of [
    ['not_allowed', 'Nobody can be invited from here yet, because this MemQL has no page on which an invitation is accepted.'],
    ['try_again', 'The invitation could not be handed over just now, and nobody was invited.', 'The invitation could not be handed over just now, and nobody was invited.'],
    ['try_again', 'Others were changing the people of this company just now, and nothing was changed.', 'Others were changing the people of this company just now, and nothing was changed.'],
  ]) {
    await page.evaluate(no => { door.actions['peopleInvite.invite'].no = () => no; }, [code, says]);
    await invite('kim@example.test');
    await eventually(() => textOf(page.locator('.invitations [data-card] p').first()), shown);
    assert.equal(await form.count(), 0);
  }
  assert.deepEqual(await work(page), []);
});

test('does not say that nothing was changed where the connector is not certain', async t => {
  const says = 'It is not certain that the invitation was called off, so look at the list again, and try once more if it is still there.';
  const page = await open(t, { fn: (door, says) => { door.actions['peopleCallOff.callOff'].no = () => ['try_again', says]; }, with: says });
  await button(page.locator('.invitations'), 'Call off the invitation of noor@example.test').click();
  await eventually(() => textOf(line(page).locator('span').first()), says);
});

test('invites nobody where nobody could accept it', async t => {
  const page = await open(t, door => { door.accepts = false; });
  await sees(page.locator('.directory'), /Priya Nair/);
  await sees(bay(page, 'Build team'), /Leo Marsh/);
  assert.equal(await button(page.locator('.directory'), 'Invite').count(), 0);
  // What was typed when it was possible hides nothing now.
  const kept = await open(t, door => {
    door.accepts = false;
    sessionStorage.setItem('page.who', '"u1"');
    sessionStorage.setItem('page.inviting', JSON.stringify({ email: 'kim@example.test', role: 'member', group: '' }));
  }, { width: 400 });
  await sees(kept.locator('.directory'), /Priya Nair/);
  await kept.locator('.tray').waitFor();
  assert.equal(await kept.getByLabel('Email address').count(), 0);
});

// Where nobody can be asked for a touch, a row still says what this person may
// do, and the connector that it cannot be done.
const TOUCHED = /^Not possible here just now: inviting somebody, changing a role, putting somebody into a group, renaming a group and archiving a group\.$/;
test('says plainly what cannot be approved here, offers none of it, and leaves the rest', async t => {
  const page = await open(t, door => { door.asks = false; });
  await sees(page.locator('.notes'), TOUCHED);
  assert.equal(await page.locator('#invite, button.role, .rail, [data-from]').count(), 0);
  assert.equal(await page.getByRole('button', { name: /^More for/ }).count(), 0);
  assert.doesNotMatch(await textOf(page.locator('.stage')), /Drag|Your role/);
  await button(bay(page, 'Build team'), 'Take Leo Marsh out of Build team').click();
  await sees(line(page), /Leo Marsh is no longer in Build team\./);
  assert.equal(await button(line(page), 'Add again').count(), 0);
  await button(page.locator('.invitations'), 'Call off the invitation of noor@example.test').waitFor();
  await button(page.locator('.stage'), 'New group').waitFor();
  // Only what this person might have done is named: Priya gives no role above her
  // own, and somebody who manages nobody reads nothing of it.
  const viewer = await openAt(t, door => { door.asks = false; door.viewer = 'u6'; }, { at: '#people' });
  await sees(viewer.locator('.directory'), /Your role does not show you/);
  assert.equal(await viewer.locator('.notes').count(), 0);
  const without = await open(t, door => { door.asks = false; door.accepts = false; });
  await sees(without.locator('.notes'), /^Not possible here just now: changing a role, /);
  // Everything is as always where somebody can be asked.
  const always = await open(t);
  await always.locator('#invite').waitFor();
  assert.equal(await always.locator('.notes').count(), 0);
});

test('says it as plainly when it stops being possible while the page is open', async t => {
  const page = await inviting(t);
  await page.getByLabel('Email address').fill('kim@example.test');
  await page.evaluate(() => { door.asks = false; });
  await button(page.locator('.invite'), 'Invite').click();
  const card = page.locator('.invitations [data-card]');
  await sees(card, /^Nothing was changed\. This is not possible here just now\./);
  await sees(page.locator('.notes'), TOUCHED);
  assert.equal(await page.locator('#invite').count(), 0);
  await button(card, 'Try again').click();
  await sees(line(page), /^Nothing was changed\. This is not possible here just now\.$/);
  assert.equal(await card.count(), 0);
  // It says "just now", so it does not go on saying it for as long as the page is open.
  await page.evaluate(() => { door.asks = true; });
  await poll(page);
  assert.equal(await page.locator('.notes').count(), 1);
  await pass(page, 301e3);
  await poll(page);
  await page.locator('#invite').waitFor();
  assert.equal(await page.locator('.notes').count(), 0);
});

test('shows what of the machines somebody can use', async t => {
  const page = await open(t);
  await sees(row(page, 'u2'), /Ana Flores.*Inference on Studio Mac through Build team/);
  assert.equal(await row(page, 'u5').locator('.uses').count(), 0);
});

test('offers an administrator only whom they rank above', async t => {
  const page = await open(t, door => { door.viewer = 'u4'; });
  await sees(row(page, 'u1'), /Owner/);
  assert.equal(await row(page, 'u1').getByRole('button', { name: /^Role/ }).count(), 0);
  assert.equal(await row(page, 'u4').getByRole('button', { name: /^Role/ }).count(), 0, 'nor themselves');
  await pick(page, 'u2').click();
  await sees(bay(page, 'Support'), /Ana Flores does not rank below you/);
  await page.keyboard.press('Escape');
  await pick(page, 'u4').click();
  await sees(bay(page, 'Support'), /Nobody can add themselves/);
  assert.deepEqual(await asked(page), []);
});

test('tells somebody without rights that their role shows them nobody, and offers nothing', async t => {
  const page = await openAt(t, door => { door.viewer = 'u6'; }, { at: '#people' });
  await sees(page.locator('.directory'), /Your role does not show you who is in the company/);
  assert.equal(await page.locator('.stage button, .directory button.role, .directory button.plain, .rail').count(), 0);
});

test('changes nothing when a role went away between asking and touching', async t => {
  const page = await open(t, door => { door.viewer = 'u4'; });
  await drag(page, pick(page, 'u3'), bay(page, 'Support'));
  await approve(bay(page, 'Support')).waitFor();
  await page.evaluate(() => { door.people.find(p => p.id === 'u4').role = 'member'; });
  await decide(page, 'approved');
  await sees(page.locator('body'), /Nothing was changed/);
  assert.deepEqual(await inside(page, 'g3'), ['u5']);
  assert.deepEqual(await work(page), []);
});

test('moves nothing when somebody is picked up, in either view and at any width', async t => {
  for (const width of [1200, 720, 400]) for (const at of ['#machines', '#people']) {
    const page = await openAt(t, null, { at, width });
    const from = page.locator(`${at === '#people' && width === 1200 ? '.directory' : '.rail'} [data-from="person.u2"]`);
    await from.waitFor();
    await page.waitForTimeout(300);
    const where = () => page.evaluate(() => [...document.querySelectorAll('.bay, .unit, .display, .sockets, .directory li')].map(el => { const r = el.getBoundingClientRect(); return [Math.round(r.top + scrollY), Math.round(r.height)]; }));
    const before = await where();
    await from.click();
    await sees(line(page), /is picked up/);
    assert.deepEqual(await where(), before, `${at} at ${width}`);
  }
});

test('knows how a change among the people ended, also while the machines are shown', async t => {
  const page = await open(t, door => { door.holdFor = 60; }, { at: '#people' });
  await drag(page, page.locator('.directory [data-from="person.u3"]'), bay(page, 'Support'));
  await approve(bay(page, 'Support')).waitFor();
  await page.getByRole('link', { name: 'Machines' }).click();
  await sees(slab(page), /Studio Mac/);
  // Another tab was faster.
  await page.evaluate(() => { door.groups.find(g => g.id === 'g3').people.push('u3'); Object.values(door.approvals).at(-1).state = 'ended'; window.dispatchEvent(new Event('focus')); });
  await sees(line(page), /Leo Marsh is in Support now/);
});

test('has no view of people where the connector has no such app', async t => {
  const page = await openAt(t, door => { door.speaks = 'today'; }, { at: '#people' });
  await sees(page.locator('.slab').first(), /Studio Mac/);
  assert.equal(await page.locator('.tabs').count(), 0);
  assert.equal((await calls(page)).filter(c => /^people/.test(c.input?.task ?? '')).length, 0);
});

test('reads in each view only what that view shows', async t => {
  const page = await open(t);
  const watched = () => page.evaluate(() => door.watches.map(w => w.input.task).sort());
  await eventually(watched, ['fleetMachines.list', 'peopleGroups.list', 'peopleInvitations.list', 'peopleList.list', 'peopleRoles.list']);
  await page.getByRole('link', { name: 'Machines' }).click();
  await eventually(watched, ['fleetMachines.list', 'fleetModels.list', 'fleetRecipients.list']);
  await poll(page);
});
