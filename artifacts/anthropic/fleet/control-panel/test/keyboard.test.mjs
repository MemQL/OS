// By keyboard alone: what has the focus after something that had it is gone.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { open, asked, decide, eventually, sees, slab, bay, line, approve, button, inHand, unit } from './open.mjs';

const at = page => page.evaluate(() => { const el = document.activeElement; return el === document.body ? 'nothing' : el.getAttribute('aria-label') || el.labels?.[0]?.firstChild.data || el.textContent.trim(); });
const press = async (page, locator, key = 'Enter') => { await locator.focus(); await page.keyboard.press(key); };
const people = async t => { const page = await open(t, null, { at: '#people' }); await page.locator('.directory .person').first().waitFor(); return page; };

test('stays at the slot after a name was taken out, and keeps the way back open', async t => {
  const page = await open(t), slot = bay(page, 'Inference');
  await press(page, button(slot, 'Stop sharing with Build team'));
  await sees(line(page), /can no longer use inference/);
  await eventually(() => at(page), 'Inference on Studio Mac');
  assert.equal(await button(line(page), 'Close').count(), 1, 'the line with the way back stays until it is used or closed');
  await press(page, button(line(page), 'Share again'));
  await eventually(() => at(page), 'Approve with your passkey');
  await press(page, button(slot, 'Cancel'));
  await eventually(() => at(page), 'Inference on Studio Mac');
  // Tab goes on from there.
  if (process.env.ENGINE !== 'webkit') {
    await page.keyboard.press('Shift+Tab');
    assert.notEqual(await at(page), 'nothing');
  }
});

test('goes back to where a line was opened from when it is closed', async t => {
  const page = await open(t);
  await press(page, button(slab(page), 'Pause'));
  await sees(line(page), /is paused/);
  await eventually(() => at(page), 'Resume');
  await press(page, button(line(page), 'Close'));
  await eventually(() => at(page), 'Resume');
});

test('goes back to the pencil after a new name, whether it was saved or not', async t => {
  const page = await open(t);
  await press(page, button(slab(page), 'Rename'));
  await eventually(() => at(page), 'Name of the machine');
  await page.keyboard.press('Escape');
  await eventually(() => at(page), 'Rename');
  await page.keyboard.press('Enter');
  await page.getByLabel('Name of the machine').fill('Den');
  await page.keyboard.press('Enter');
  await sees(slab(page), /^Den/);
  await eventually(() => at(page), 'Rename');
});

test('goes to the approval wherever somebody was placed by keyboard', async t => {
  const page = await open(t);
  await press(page, inHand(page, 'person.u2'));
  await unit(page, 'm2').focus();
  await page.keyboard.press('Enter');
  await sees(slab(page), /^MacBook Pro/);
  await eventually(() => at(page), 'Approve with your passkey');
  await decide(page, 'approved');
  await sees(line(page), /Ana Flores can use inference on MacBook Pro/);
  await eventually(() => at(page), 'Inference on MacBook Pro');
  assert.equal((await asked(page)).length, 1);
});

test('does not take the focus from somebody who has gone on to something else', async t => {
  const page = await open(t, door => { door.holding = true; });
  await press(page, inHand(page, 'person.u2'));
  await page.keyboard.press('Enter');
  await sees(bay(page, 'Inference'), /Asking/);
  await button(slab(page), 'Rename').focus();
  await page.evaluate(() => { door.holding = false; door.release(); });
  await approve(bay(page, 'Inference')).waitFor();
  await page.waitForTimeout(100);
  assert.equal(await at(page), 'Rename');
});

test('stays with the groups after making, renaming and archiving one', async t => {
  const page = await people(t);
  await press(page, button(page.locator('.stage'), 'New group'));
  await eventually(() => at(page), 'Name of the group');
  await page.keyboard.type('Night shift');
  await page.keyboard.press('Enter');
  await sees(line(page), /Night shift is there/);
  await eventually(() => at(page), 'New group');
  await press(page, button(bay(page, 'Night shift'), 'More for Night shift'));
  await page.getByRole('menuitem', { name: 'Rename' }).focus();
  await page.keyboard.press('Enter');
  await eventually(() => at(page), 'Name of the group');
  await page.keyboard.press('Escape');
  await eventually(() => at(page), 'More for Night shift');
  await page.keyboard.press('Enter');
  await page.getByRole('menuitem', { name: /Archive/ }).focus();
  await page.keyboard.press('Enter');
  await approve(bay(page, 'Night shift')).waitFor();
  await eventually(() => at(page), 'Approve with your passkey');
  await decide(page, 'approved');
  await eventually(() => bay(page, 'Night shift').count(), 0);
  await eventually(() => at(page), 'Groups');
});

test('stays with the machines after one was removed, and with the people after an invitation', async t => {
  const page = await open(t);
  await press(page, button(slab(page), 'More for this machine'));
  await page.getByRole('menuitem', { name: /Remove/ }).focus();
  await page.keyboard.press('Enter');
  await eventually(() => at(page), 'Approve with your passkey');
  await decide(page, 'approved');
  await sees(line(page), /Studio Mac was removed/);
  await eventually(() => at(page), 'The chosen machine');

  const other = await people(t);
  await press(other, button(other.locator('.directory'), 'Invite'));
  await eventually(() => at(other), 'Email address');
  await other.keyboard.press('Escape');
  await eventually(() => at(other), 'Invite');
  await press(other, button(other.locator('.invitations'), 'Call off the invitation of noor@example.test'));
  await sees(line(other), /was called off/);
  await eventually(() => at(other), 'People');
});

test('leaves the focus alone where the last thing used was a mouse', async t => {
  const page = await open(t);
  // Safari itself gives the focus to the section around a pressed button. The
  // page moves it nowhere, and no frame is drawn.
  await page.evaluate(() => { const { focus } = HTMLElement.prototype; window.moved = 0; HTMLElement.prototype.focus = function (how) { window.moved++; focus.call(this, how); }; });
  await button(bay(page, 'Inference'), 'Stop sharing with Build team').click();
  await sees(line(page), /can no longer use inference/);
  assert.equal(await page.evaluate(() => window.moved), 0);
  assert.equal(await page.evaluate(() => document.activeElement.matches('[data-home]:focus-visible')), false);
  assert.equal(await button(line(page), 'Close').count(), 0, 'the line goes by itself');
});
