// The page: the machines of a company, and who may use them. What is general
// is in kit/; the view of people and groups is in people-view.js. Everything
// shown comes through the viewer's connector, with the viewer's rights.
import { CONNECTOR, ASSISTANT } from './instance.js';
import { expectation, expected, notHere, NOT_HERE } from './fields.js';
import { connector, denial, withoutApp, because } from './kit/connector.js';
import { wear, onTheme } from './kit/brand.js';
import { live, signal, unread } from './kit/live.js';
import { changes, card, standing, needsPerson } from './kit/approval.js';
import { makeHand, offerPlace, foot } from './kit/drag.js';
import { byKeys, elsewhere, keepFocus } from './kit/focus.js';
import { roster, token, plain, MANY } from './kit/people.js';
import { h, draw, name, icon, iconButton, button, openMenu, sayer, memory, onKeys, clock, when, count, list } from './kit/ui.js';
import { peopleView } from './people-view.js';

const $ = id => document.getElementById(id);
const con = connector(CONNECTOR);

// What the page shows apart from what it read.
const page = {
  view: 'machines',
  told: { title: 'Reading the machines', text: `${ASSISTANT} may first ask whether this page may use your connector.`, busy: true },
  picked: memory.get('machine'),
  adding: null,
  renaming: null,
  wanted: '',   // whom somebody looks for
  find: '',     // and which machine
  copied: false,
  resumed: new Map(), // machines resumed a moment ago, and when
};
let brand = { name: '', mark: () => '' };
const apps = {};
const offers = new Map(); // by machine: what the viewer may do with it now
const closed = new Map(); // by machine: what they might, and nobody can here just now

let due = false;
const paint = () => {
  if (due) return;
  due = true;
  queueMicrotask(() => { due = false; show(); });
};
const hand = makeHand(paint);
const voice = sayer(() => $('say'), paint);
const say = (words, how) => voice.say(words, how);

// ── What is read ──

const lives = {
  machines: live(con, 'fleet', 'fleetMachines.list', { changed: machinesRead, failed: machinesLost }),
  recipients: live(con, 'fleet', 'fleetRecipients.list', { changed: otherRead, failed: otherLost }),
  models: live(con, 'fleet', 'fleetModels.list', { changed: otherRead, failed: otherLost }),
  expected: live(con, 'fleet', 'fleetExpected.status', { changed: expectedRead, failed: otherLost }),
  people: live(con, 'people', 'peopleList.list', { changed: otherRead, failed: otherLost }),
  groups: live(con, 'people', 'peopleGroups.list', { changed: otherRead, failed: otherLost }),
  invitations: live(con, 'people', 'peopleInvitations.list', { changed: otherRead, failed: otherLost }),
  roles: live(con, 'people', 'peopleRoles.list', { changed: otherRead, failed: otherLost }),
};
const SHOWN = { machines: ['machines', 'recipients', 'models', 'expected'], people: ['people', 'groups', 'invitations', 'roles'] };
let changesSignal = null;
const running = new Set();
const reads = l => !!apps[l.app]?.reads.has(l.task);
const acts = (app, task) => apps[app]?.actions.has(task) ?? false;
// Whether a change needs a touch is for the connector to say.
const passkey = offer => (offer?.touch ? ' Needs your passkey.' : '');

// Each view reads what it shows, and nothing else.
function tune() {
  // Without a machine there is one thing to do, so the page begins with it.
  if (machines && !machines.length && acts('fleet', 'fleetExpect.add')) page.adding ??= { step: 'name', name: '' };
  const want = new Set(['machines', ...SHOWN[page.view].filter(l => l !== 'expected')]);
  if (page.adding) want.add('expected');
  for (const [key, l] of Object.entries(lives)) {
    const on = want.has(key) && (key === 'machines' || reads(l));
    if (on === running.has(key)) continue;
    if (on) { running.add(key); l.start(); } else { running.delete(key); l.stop(); }
  }
  const wait = apps.fleet?.reads.get('fleetChanges.wait');
  if (wait && !changesSignal) {
    changesSignal = signal(con, { app: 'fleet', task: 'fleetChanges.wait', needsAfter: wait.inputs?.some(i => i.name === 'after' && i.required) },
      // It tells of the machines, and of nothing else. A busy company changes
      // with every job, so nothing else is read with them.
      () => { lives.machines.read(); if (page.adding) lives.expected.read(); });
    changesSignal.start();
  }
}
function rest() {
  for (const key of running) lives[key].stop();
  running.clear();
  changesSignal?.stop();
  changesSignal = null;
}
// Reads again what a change is about, also when the other view is shown: how a
// change ended is told by what was read. Answers for each whether it was read.
const refresh = (c, tasks) => Promise.all(Object.entries(lives)
  .filter(([key, l]) => (running.has(key) || l.rows) && (tasks.length ? tasks.includes(l.task) : l.app === c.app)).map(([, l]) => l.read()));

const KNOWN = ['ready', 'working', 'needs_model', 'paused', 'offline'];
let machines = null; // as the page speaks of them, or null before the first answer
let gone = 0;        // machines whose access was taken away; today's list has them

function machinesRead({ rows }) {
  const before = machines;
  gone = rows.filter(r => r.fields.revoked).length;
  machines = rows.filter(r => !r.fields.revoked).map(({ id, fields: f }) => ({
    ...f, id,
    state: KNOWN.includes(f.state) ? f.state : f.paused ? 'paused' : f.available ? 'ready' : f.online ? 'needs_model' : 'offline',
    capabilities: Array.isArray(f.capabilities) ? f.capabilities : null,
    stamp: JSON.stringify([f.name, f.paused, f.mine, f.owner, f.capabilities]),
  }));
  for (const m of machines) {
    const was = before?.find(b => b.id === m.id);
    if (was?.paused && !m.paused) page.resumed.set(m.id, Date.now());
  }
  if (!machines.some(m => m.id === page.picked)) page.picked = (machines.find(m => m.mine) ?? machines[0])?.id ?? null;
  looking = false;
  if (!opening) page.told = null;
  // Somebody who did not have Fleet has it now, and perhaps more than that.
  if (apps.fleet === null) { con.forget(); apps.fleet = undefined; }
  // What can be done changes too, also while the page stays open.
  if (!beginning && (apps.fleet === undefined || apps.people === undefined || !worn || Date.now() - learnt > 300e3)) dress().then(learnApps);
  learn();
  arrived();
  if (!machines.length && !page.adding) tune();
  ways.look();
  paint();
}
function otherRead() {
  ways.look();
  paint();
}

// Whether this is a connector that tells of a machine only how it is.
const plainly = () => machines.length > 0 && machines.every(m => !m.capabilities);

// The released connector tells of the machines and of nothing else, also when
// there are none yet.
const listsOnly = () => !!apps.fleet && [...apps.fleet.reads.keys()].every(task => task === 'fleetMachines.list');

// Asks what the viewer may do with the machine they see, and with the first
// few, so that choosing one shows its controls at once. Where every machine
// has its panel, all of them are asked for, some at a time, and those in sight
// before the others.
const PASS = 20, PASS_TAKES = 20e3;
const passed = []; // when each of the last ones was asked for
const unlearnt = new Set(); // machines for which the last answer did not come
let passing;
function learn() {
  clearTimeout(passing);
  const inSight = m => { const r = document.querySelector(`[data-slab="${CSS.escape(m.id)}"]`)?.getBoundingClientRect(); return !!r && r.bottom > 0 && r.top < innerHeight; };
  const seen = plainly() ? new Set(machines.filter(inSight)) : null;
  const some = seen ? [...seen, ...machines.filter(m => !seen.has(m))] : machines.filter((m, i) => i < 8 || m.id === page.picked);
  const at = Date.now();
  while (passed[0] <= at - PASS_TAKES) passed.shift();
  let picked, more = false;
  for (const m of some) {
    if (!con.knows('fleet', m.id, 'machine', m.stamp)) {
      if (passed.length >= PASS && (seen || m.id !== page.picked)) { more = true; continue; }
      passed.push(at);
    }
    const asked = con.describe('fleet', m.id, 'machine', m.stamp).then(d => {
      const actions = d?.actions ?? new Map();
      if (offers.get(m.id) === actions && !unlearnt.has(m.id)) return;
      unlearnt.delete(m.id);
      offers.set(m.id, actions);
      closed.set(m.id, Object.keys(CLOSED).filter(task => notHere(d, task)));
      paint();
    }, () => { unlearnt.add(m.id); paint(); }); // asked again with the next reading
    if (m.id === page.picked) picked = asked;
  }
  if (more) passing = setTimeout(() => machines && learn(), passed[0] + PASS_TAKES - at + 50);
  return picked;
}

// ── Whose page it is ──

// What this tab has kept from before the page was loaded: names and addresses
// that somebody typed, and what they were asked to approve. It is given back
// only to the one who left it, and until that is known it is not shown. The
// list of people says who the viewer is, but members and viewers may not see
// it. Then the connector says whose a request is, and what was typed is gone.
let left = { who: memory.get('who'), adding: memory.get('adding'), inviting: memory.get('inviting') };
let viewer = null, finding = false, findAgain = 0; // viewer: false when nobody can say who it is
const KEPT = ['waiting', 'adding', 'inviting'];

async function findViewer() {
  if (viewer !== null || finding || apps.people === undefined || Date.now() < findAgain || !KEPT.some(key => memory.get(key))) return;
  finding = true;
  const read = !reads(lives.people) || lives.people.rows || await lives.people.read();
  finding = false;
  if (!read) {
    if (!stuck) ways.resume(null);
    return void (findAgain = Date.now() + 20e3);
  }
  const id = lives.people.rows?.find(r => r.fields.me === true)?.id;
  // Somebody whom the list does not name is not the one it did name.
  const theirs = left?.who ? left.who === id : null;
  viewer = id ?? false;
  if (theirs) {
    page.adding ??= left.adding;
    people.restore(left.inviting);
  } else if (left) {
    if (!page.adding) memory.set('adding', null);
    if (!people.drafting) memory.set('inviting', null);
  }
  left = null;
  memory.set('who', id ?? null);
  ways.resume(theirs);
  tune();
  paint();
}
function forgetViewer() {
  viewer = left = null;
  ways.clear();
  voice.clear();
  people.clear();
  page.adding = null;
  memory.clear();
}

// ── When the connector does not answer ──

let beginning = null, looker, looking = false;
let opening = true; // while the page waits to appear whole and not piece by piece
let stuck = false; // whether nothing is read until the viewer or the connector moves

// The assistant did not let a call through. What was shown is taken away, because the
// viewer may not see it any more.
function denied(e) {
  const no = e.from === 'assistant' && denial(e.code, CONNECTOR, e.says);
  if (!no) return false;
  machines = null;
  for (const l of Object.values(lives)) l.rows = null;
  offers.clear();
  closed.clear();
  con.forget();
  tell(no);
  // A watch asks the viewer nothing, and brings the machines once they allow it.
  if (e.code === 'approval_required') return true;
  stuck = true;
  rest();
  if (e.code === 'user_changed') forgetViewer();
  if (no.looks) later();
  return true;
}
function machinesLost(l, e) {
  if (denied(e)) return;
  const lacks = withoutApp(e, 'Fleet');
  if (lacks) {
    machines = null;
    return tell({ ...lacks, only: 'machines' });
  }
  if (machines) return paint(); // the last reading stays, and the page says when it was
  if (e.code === 'upstream_error') {
    // Perhaps the assistant's question was closed without an answer: no asking again
    // but by the viewer.
    stuck = true;
    later(true);
    return tell({ title: 'No answer yet', text: `If ${ASSISTANT} asked whether this page may use your connector, ask again and allow it.`, button: 'Ask again' });
  }
  tell({ title: `${brand.name || 'Your company'} did not answer`, text: `${e.from === 'assistant' ? 'It could not be reached just now.' : because(e)} This page asks again by itself.` });
}
function otherLost(l, e) {
  if (e.code === 'approval_required' || !denied(e)) paint();
}
function tell(what) {
  page.told = what;
  paint();
}

// Looks every half minute, and when the viewer comes back, whether the
// connector is there again. When the assistant cannot say, the page tries, but not
// where that would ask the viewer again what they have just waved away.
let waved = false;
function later(asked = false) {
  waved = asked;
  looking = true;
  clearTimeout(looker);
  looker = setTimeout(look, 30e3);
}
async function look() {
  if (!looking || document.hidden) return;
  const there = await con.there();
  if (!looking) return;
  if (there === 'yes' || (there === 'perhaps' && !waved)) begin();
  else later(waved);
}
addEventListener('focus', look);
document.addEventListener('visibilitychange', look);

// The first call is the one with which the assistant asks the viewer, so it goes
// alone.
const begin = () => beginning ??= (async () => {
  clearTimeout(looker);
  if (!await con.open()) return tell(denial('capability_disabled', CONNECTOR));
  stuck = false;
  await dress();
  // Where the assistant has let the first call through, the others go together.
  const reading = lives.machines.read();
  const learning = (worn ? Promise.resolve() : reading).then(() => stuck || learnApps());
  const whole = Promise.all([learning, reading.then(() => machines?.length && learn())]);
  await Promise.race([whole, new Promise(go => setTimeout(go, 2500))]);
  opening = false;
  if (machines) page.told = null;
  paint();
  await whole;
  if (stuck) return;
  tune();
  ways.goOn();
})().finally(() => { beginning = null; opening = false; });

// What the connector offers in the two apps. undefined: not known yet; null:
// the viewer does not have the app, or it is not open to assistants.
let learnt = 0;
async function learnApps() {
  learnt = Date.now();
  await Promise.all(['fleet', 'people'].map(async app => { apps[app] = await con.describe(app).catch(() => apps[app]); }));
  if (stuck) return;
  route();
  tune();
  paint();
}
// After a while away it may be more, or less.
document.addEventListener('visibilitychange', () => { if (!document.hidden && machines && Date.now() - learnt > 300e3) learnApps(); });

let worn = false;
async function dress() {
  if (worn) return;
  try {
    brand = wear(await con.ask('get_brand', {}));
    worn = true;
    paint();
  } catch (e) { worn = e.from === 'app' && e.code !== 'try_again'; }
  // Without one the page stays plain. It asks again with the next reading, or, when the
  // connector said no, the next time it begins.
}
onTheme(paint);

function route() {
  page.view = location.hash === '#people' && apps.people ? 'people' : 'machines';
}
addEventListener('hashchange', () => { if (stuck) return; route(); hand.putDown(); tune(); paint(); });

// ── What can be done ──

const SHARED = ['inference', 'workbench']; // the only two that ever can be
const same = (a, b) => a.kind === b.kind && a.id === b.id;
const lower = c => c.name.toLowerCase();
const machineOf = id => machines?.find(m => m.id === id);
const may = (m, task) => offers.get(m.id)?.has(task) ?? false;
const sharesOf = (m, capability) => m?.capabilities?.find(c => c.id === capability)?.shares ?? [];

const onMachine = (m, task, more) => ({ app: 'fleet', task, record: m.id, recordType: 'machine', stamp: m.stamp, ...more });

const kinds = {
  pause: {
    holds: c => machineOf(c.record)?.paused === c.with.paused,
    done: ({ with: { machine, paused } }) => say([name(machine.name), paused ? ' is paused. It gets no work until you resume it.' : ' is back. It can take some minutes until it takes work again.'],
      { act: { text: 'Undo', run: () => { const m = machineOf(machine.id); if (m) pause(m, !paused); } } }),
  },
  rename: {
    typed: true,
    holds: c => machineOf(c.record)?.name === c.inputs.name,
    moved: c => ![undefined, c.with.was, c.inputs.name].includes(machineOf(c.record)?.name),
    mend(c, wrong, pressed) {
      if (!machineOf(c.record)) return false;
      if (pressed) lead(c);
      else if (page.view === 'people' || page.adding || page.renaming || page.picked !== c.record) return false;
      page.renaming = { id: c.record, was: c.with.was, draft: c.inputs.name, wrong, back: !pressed };
      return true;
    },
    done: ({ record, inputs, with: { was } }) => say([name(was), ' is now called ', name(inputs.name), '.'],
      { act: { text: 'Undo', run: () => { const m = machineOf(record); if (m) rename(m, was); } } }),
  },
  share: {
    holds: ({ record, with: { capability, who } }) => sharesOf(machineOf(record), capability.id).some(s => same(s, who)),
    done: ({ record, with: { machine, capability, who } }) => say([name(who.name), ` can use ${lower(capability)} on `, name(machine.name), '.'],
      { act: { text: 'Undo', run: () => { const m = machineOf(record); if (m) unshare(m, capability, who); } } }),
  },
  unshare: {
    holds: ({ record, with: { capability, who } }) => {
      const shares = machineOf(record)?.capabilities?.find(c => c.id === capability.id)?.shares;
      return Array.isArray(shares) && !shares.some(s => same(s, who));
    },
    done: ({ record, with: { machine, capability, who } }) => say([name(title(who.name)), ` can no longer use ${lower(capability)} on `, name(machine.name), '.'],
      who.kind !== 'everyone' && !who.gone && offers.get(record)?.has('fleetLend.share') && { act: { text: 'Share again', run: () => { const m = machineOf(record); if (m) share(m, capability, who); } } }),
  },
  remove: {
    holds: c => !!machines && !machineOf(c.record),
    // That somebody else's machine is not in the list any more can also mean
    // that the viewer may not see it any more.
    done: ({ with: { machine, mine } }, looked) => say([name(machine.name), looked && !mine ? ' is no longer in your list. It was removed, or you may not see it any more.' : ' was removed. Its access has ended.']),
  },
  model: {
    holds: ({ inputs, with: { use } }) => !!lives.models.rows?.some(r => sizeOf(r) === inputs.size && names(r.fields.models).includes(inputs.model)) === use,
    done: ({ inputs: { size, model }, with: { use, was } }) => say([`${title(size)} work ${use ? 'can use' : 'no longer uses'} `, name(model), ', on every machine that has it.'],
      { act: { text: 'Undo', run: () => (use && was ? useModel(was, model, true, size) : useModel(size, model, !use)) } }),
  },
  expect: {
    // Not taken in by one that was pressed before.
    holds: c => { const s = status(); return !!s?.open && pressed(s) !== c.with.before; },
    done: () => {
      if (!page.adding) return;
      Object.assign(page.adding, { step: 'run', known: machines.map(m => m.id), found: null, over: false });
      memory.set('adding', page.adding);
      paint();
    },
  },
};
const placed = new Set(); // the changes that have their card in what is drawn
const ways = changes(con, {
  kinds, changed: paint, refresh, say, lost: denied,
  refused: () => { con.forget(); learnApps(); if (machines) learn(); }, shown: c => placed.has(c.key), way: lead, barred: notHere,
});
const todo = { again: ways.again, drop: ways.drop, opened: ways.opened, placed };
const people = peopleView({ con, hand, lives, acts, offer: task => apps.people?.actions.get(task), barred: task => notHere(apps.people, task), passkey: task => passkey(apps.people?.actions.get(task)), say, paint, ways, todo, machines: () => machines });
Object.assign(kinds, people.kinds);

// To where a change has its card.
function lead(c) {
  if (c.app === 'people') { location.hash = '#people'; return; }
  if (page.view === 'people') location.hash = '#machines';
  if (c.kind === 'expect') page.adding ??= { step: 'name', name: '' };
  else if (machineOf(c.record)) pick(c.record);
}
// What the person has to see to, where it is not in sight: 'waits' or 'ended'.
function sees(some) {
  const all = ways.all().filter(c => needsPerson(c) && some(c));
  return all.some(c => standing(c) === 'waiting') ? 'waits' : all.length ? 'ended' : null;
}
const SEES = { waits: 'Waits for you', ended: 'Was not done' };
// Any change can turn out to need the person. One that has no place of its own
// in what is shown stands above it, under what was pressed.
function others(app) {
  const some = ways.all().filter(c => needsPerson(c) && !placed.has(c.key) && c.app === app
    && (app === 'people' || plainly() || !c.record || !machineOf(c.record) || (c.record === page.picked && !page.adding)));
  return some.length > 0 && h('section', { key: 'asks', class: 'asks', 'aria-label': 'Waiting for you', 'data-home': true, tabindex: -1 },
    some.map(c => h('div', { key: c.key, class: 'bay' }, h('h3', { dir: 'auto' }, c.request), card(c, todo))));
}

function pause(m, paused) {
  ways.run(onMachine(m, paused ? 'fleetPause.pause' : 'fleetPause.resume', { key: `pause:${m.id}`, kind: 'pause', request: `${paused ? 'Pause' : 'Resume'} ${m.name}`, with: { machine: { id: m.id, name: m.name }, paused } }));
}
function rename(m, to) {
  ways.run(onMachine(m, 'fleetRename.rename', { key: `rename:${m.id}`, kind: 'rename', inputs: { name: to }, request: `Rename ${m.name} to ${to}`, with: { was: m.name } }));
}
function share(m, { id, name: called }, { kind, id: who, name: whose }) {
  ways.run(onMachine(m, 'fleetLend.share', {
    key: `share:${m.id}:${id}:${kind}.${who}`, kind: 'share', inputs: { capability: id, kind, who }, request: `Share ${called.toLowerCase()} on ${m.name} with ${whose}`,
    with: { machine: { id: m.id, name: m.name }, capability: { id, name: called }, who: { kind, id: who, name: whose } },
  }));
}
function unshare(m, { id, name: called }, { kind, id: who, name: whose, gone }) {
  ways.run(onMachine(m, 'fleetUnlend.unshare', {
    key: `unshare:${m.id}:${id}:${kind}.${who}`, kind: 'unshare', inputs: { capability: id, kind, who }, request: `Stop sharing ${called.toLowerCase()} on ${m.name} with ${whose}`,
    with: { machine: { id: m.id, name: m.name }, capability: { id, name: called }, who: { kind, id: who, name: whose, gone } },
  }));
}
function remove(m) {
  ways.run(onMachine(m, 'fleetRemove.remove', { key: `remove:${m.id}`, kind: 'remove', request: `Remove ${m.name}`, with: { machine: { id: m.id, name: m.name }, mine: m.mine === true } }));
}
function useModel(size, model, use, was) {
  ways.run({ key: `model:${size}:${model}`, kind: 'model', app: 'fleet', task: use ? 'fleetModelUse.use' : 'fleetModelUse.stop', inputs: { size, model }, request: `${use ? 'Use' : 'Stop using'} ${model} for ${size} work`, with: { use, was } });
}

// Which of the two a machine can share with somebody now, or why neither.
function takes(m, c, who) {
  if (!c?.exists) return 'Not available yet';
  if (sharesOf(m, c.id).some(s => same(s, who))) return `${who.name} has it already`;
  if (ways.busy(`share:${m.id}:${c.id}:${who.kind}.${who.id}`)) return 'Waiting for you';
  if (!m.mine) return m.owner ? `Only ${m.owner} can share it` : 'Only its owner can share it';
  if (closed.get(m.id)?.includes('fleetLend.share')) return NOT_HERE;
  const offer = offers.get(m.id);
  const choices = offer?.get('fleetLend.share')?.inputs?.find(i => i.name === 'capability')?.choices;
  if (!c.shareable || !acts('fleet', 'fleetLend.share') || (offer && !offer.has('fleetLend.share')) || (choices && !choices.includes(c.id))) return 'Your role cannot share it';
  return true;
}
const slots = m => SHARED.map(id => m.capabilities?.find(c => c.id === id)).filter(Boolean);
const openSlots = (m, who) => slots(m).filter(c => takes(m, c, who) === true);
// c.shareable is about the capability. Whether this viewer may share it is in
// what they are offered for the machine.
const shareable = m => !!m.mine && slots(m).some(c => c.exists && c.shareable) && (offers.get(m.id)?.has('fleetLend.share') ?? reads(lives.recipients));

// Somebody and a machine meet outside a slot: with two to choose from, it asks.
function meet(m, who, anchor) {
  const some = openSlots(m, who);
  if (some.length === 1) return shareAndShow(m, some[0], who);
  openMenu(anchor, { label: 'What to share', note: ['Share with ', name(who.name)], items: some.map(c => ({ text: c.name, run: () => shareAndShow(m, c, who) })) });
}
// What waits for the person has to be in sight.
function shareAndShow(m, c, who) {
  pick(m.id);
  share(m, c, who);
}
const placeOnMachine = m => ({
  takes: item => (item.kind === 'machine' ? null : openSlots(m, item).length ? true : takes(m, slots(m).find(c => c.exists) ?? slots(m)[0], item)),
  drop: (item, el) => meet(m, item, el),
});
const placeOnSomebody = who => offerPlace(hand, {
  takes: item => {
    const m = item.kind === 'machine' && machineOf(item.id);
    return m ? (openSlots(m, who).length ? true : takes(m, slots(m).find(c => c.exists), who)) : null;
  },
  drop: (item, el) => { const m = machineOf(item.id); if (m) meet(m, who, el); },
});

function pick(id) {
  Object.assign(page, { picked: id, adding: null, renaming: null });
  memory.set('machine', id);
  saveAdding();
  if (machines) learn();
  tune();
  paint();
}

// ── The machines ──

const WORDS = { ready: 'Ready', working: 'Working', needs_model: 'Needs a model', paused: 'Paused', offline: 'Offline' };
const title = text => text.charAt(0).toUpperCase() + text.slice(1);
const nameOf = x => (typeof x === 'string' ? x : x?.name ?? '');
const names = some => (Array.isArray(some) ? some : some ? [some] : []).map(nameOf).filter(Boolean);
const sizeOf = r => r.fields.size ?? r.id;
const whose = m => (m.mine ? 'Yours' : m.owner ? `${m.owner}’s` : '');

function means(m) {
  // Whoever has a machine can do something with it, unless they may only look. Its
  // program runs all the same, and is turned away here.
  if (m.mine && offers.get(m.id)?.size === 0) return 'It takes no work here while you may only look. You can disconnect it in Cockpit on the Mac itself.';
  const canChoose = acts('fleet', 'fleetModelUse.use');
  switch (m.state) {
    case 'ready': return 'It takes work as it comes.';
    case 'working': return 'It is answering a request now.';
    case 'paused': return 'It gets no work until it is resumed.';
    case 'needs_model':
      if (!m.capabilities) return 'It is connected, but none of its AI models is chosen for your company yet. Models cannot be chosen on this page yet.';
      if (!m.models) return 'It is connected, but cannot take work yet.';
      if (!m.models.length) return 'It is connected, but has no AI model it can use yet. Install one in Ollama, the program that runs AI models on that machine.';
      return canChoose ? 'It is connected. Choose one of its models below and it can start.' : 'It is connected. Whoever manages the machines chooses which models are used.';
    default: {
      if (Date.now() - page.resumed.get(m.id) < 360e3) return 'It was resumed a moment ago. It can take some minutes until it takes work again.';
      return 'It is not in touch. It may be switched off, asleep, on battery or without a network, or its Ollama is closed.';
    }
  }
}

function strip() {
  const add = acts('fleet', 'fleetExpect.add'), many = machines.length > MANY;
  if (!machines.length || (machines.length < 2 && !add)) return null;
  const found = many && page.find.trim() ? machines.filter(m => plain(`${m.name} ${m.owner ?? ''}`).includes(plain(page.find.trim()))) : machines;
  return h('nav', { key: 'strip', class: 'strip', 'aria-label': 'Machines', 'data-many': many }, h('ul', { class: 'units', 'data-scrolls': true }, found.map(m => {
    const at = offerPlace(hand, placeOnMachine(m));
    const now = m.id === page.picked && !page.adding, asks = !now && sees(c => c.app === 'fleet' && c.record === m.id);
    return h('li', { key: m.id }, button({
      class: 'unit', ...at.props, 'aria-current': now ? 'true' : null, 'data-machine': m.id, 'data-here': at.open || null, 'data-asks': asks, title: m.name,
      about: { ...at.props.about, ...(shareable(m) && { source: { kind: 'machine', id: m.id, name: m.name } }), dragOnly: true },
      onclick: () => pick(m.id),
    }, h('span', { class: 'lamp', 'data-state': m.state }, icon(m.state)),
    h('span', { class: 'unit-text' }, h('bdi', { class: 'name' }, m.name), h('small', {}, asks ? SEES[asks] : [WORDS[m.state], whose(m)].filter(Boolean).join(' · ')))));
  }), !found.length && h('li', { key: 'none', class: 'quiet' }, 'No machine by that name.')),
  (add || many) && h('div', { class: 'strip-side' },
    add && button({ class: 'unit add', 'aria-current': page.adding ? 'true' : null, onclick: beginAdding }, h('span', { class: 'lamp' }, icon('add')), h('span', { class: 'unit-text' }, 'Add machine')),
    many && h('label', { class: 'find' }, icon('search'), h('span', { class: 'unseen' }, 'Find a machine'),
      h('input', { type: 'search', placeholder: 'Find machine', autocomplete: 'off', oninput: e => { page.find = e.target.value; paint(); } }))));
}
// The chosen machine is in sight in its row, also when it was chosen elsewhere.
let revealed = '';
function reveal() {
  const now = document.querySelector('.units [aria-current]'), what = `${now?.dataset.machine} ${page.find}`;
  if (!now || what === revealed) return;
  revealed = what;
  const row = now.closest('.units'), a = now.getBoundingClientRect(), b = row.getBoundingClientRect();
  if (a.top < b.top || a.bottom > b.bottom) row.scrollTop += a.top - b.top - (b.height - a.height) / 2;
  if (a.left < b.left || a.right > b.right) row.scrollLeft += a.left - b.left - (b.width - a.width) / 2;
}

const seen = m => Date.parse(m.seen) > 0; // a time nobody knows is null, or the year one
function facts(m) {
  return [
    m.mine === true ? 'Yours' : m.owner ? ['Belongs to ', name(m.owner)] : null,
    m.chip && String(m.chip).replace(/^Apple /, ''),
    m.memory && `${Math.round(m.memory)} GB`,
    m.system,
    !m.capabilities && seen(m) && `Last in touch ${when(new Date(m.seen), new Date(lives.machines.readAt))}`,
  ].filter(Boolean).map((f, i) => h('li', { key: i }, f));
}

function slab(m) {
  const leaving = ways.get(`remove:${m.id}`), renaming = page.renaming?.id === m.id;
  const more = [may(m, 'fleetRemove.remove') && { text: 'Remove machine', detail: `Ends its access.${passkey(offers.get(m.id).get('fleetRemove.remove'))}`, run: () => remove(m) }].filter(Boolean);
  return h('article', { key: m.id, class: 'slab', 'aria-label': m.name, 'data-slab': m.id },
    h('header', { class: 'slab-top' },
      h('div', { class: 'who' },
        renaming ? nameField(m) : h('h2', { key: 'name', dir: 'auto' }, m.name, may(m, 'fleetRename.rename') && iconButton('edit', 'Rename', { id: 'rename', onclick: () => { page.renaming = { id: m.id, was: m.name }; paint(); }, disabled: !!ways.get(`rename:${m.id}`) })),
        h('ul', { class: 'facts' }, facts(m))),
      more.length > 0 && iconButton('more', 'More for this machine', { 'aria-haspopup': 'menu', onclick: e => openMenu(e.currentTarget, { label: 'More for this machine', items: more }) })),
    h('div', { class: 'fittings' },
      h('section', { key: 'display', class: 'display', 'data-state': leaving ? 'leaving-now' : m.state, 'aria-label': `How ${m.name} stands`, 'data-home': true, tabindex: -1 },
        leaving ? [h('p', { class: 'word' }, 'Remove'), card(leaving, todo)] : [
          h('p', { class: 'word' }, icon(m.state), h('span', {}, WORDS[m.state])),
          h('p', { class: 'means' }, means(m),
            m.capabilities && seen(m) && m.state === 'offline' && ` Last in touch ${when(new Date(m.seen), new Date(lives.machines.readAt))}.`),
          switches(m)]),
      slots(m).map(c => bay(m, c)),
      sockets(m)),
    onlyYou(m));
}

function switches(m) {
  if (!offers.has(m.id) && m.mine !== false) return unlearnt.has(m.id) ? h('p', { key: 'unlearnt', class: 'row unlearnt' }, 'What you can do with it could not be read. This page asks again by itself.')
    : h('p', { key: 'learning', class: 'row learning' }, 'Reading what you can do with it');
  const task = ['fleetPause.pause', 'fleetPause.resume'].find(t => may(m, t));
  if (!task) return null;
  const resume = task === 'fleetPause.resume', going = ways.get(`pause:${m.id}`);
  return h('div', { class: 'row' }, button({
    key: 'pause', class: resume ? 'main' : '', disabled: !!going, title: offers.get(m.id).get(task).says, onclick: () => pause(m, !resume),
  }, icon(resume ? 'resume' : 'pause'), going ? (going.with.paused ? 'Pausing' : 'Resuming') : resume ? 'Resume' : 'Pause'),
  // Where there is room for it, what the button does, in the app's words.
  plainly() && machines.length === 1 && h('p', { key: 'does', class: 'does' }, offers.get(m.id).get(task).says));
}

// A name for a machine: not too long for where it is kept, which counts bytes.
const tidy = text => text.replace(/\p{Cc}/gu, ' ').trim();
const wrongName = text => (new TextEncoder().encode(text).length > 120 ? 'This name is too long.' : '');

function nameField(m) {
  const r = page.renaming;
  const save = el => {
    const to = tidy(el.value);
    if ((r.wrong = wrongName(to))) { el.focus(); return paint(); }
    page.renaming = null;
    if (to && to !== m.name) rename(m, to);
    paint();
  };
  const field = e => e.currentTarget.closest('.name-field').querySelector('input');
  return h('div', { key: 'field', class: 'name-field', 'data-back': '#rename' },
    h('input', {
      id: 'machine-name', value: r.draft ?? m.name, maxlength: 100, 'aria-label': 'Name of the machine', 'aria-invalid': !!r.wrong, dir: 'auto', autocomplete: 'off', made: el => { if (r.back && elsewhere(el)) return; el.focus(); el.select(); },
      oninput: e => { r.draft = e.target.value; if (r.wrong) { r.wrong = ''; paint(); } },
      onkeydown: onKeys(e => save(e.target), () => { page.renaming = null; paint(); }),
    }),
    button({ class: 'main', onclick: e => save(field(e)) }, 'Save'),
    button({ class: 'plain', onclick: () => { page.renaming = null; paint(); } }, 'Cancel'),
    r.wrong && h('p', { class: 'wrong', role: 'alert' }, r.wrong),
    // Somebody else may have named it meanwhile, and is not overruled unawares.
    m.name !== r.was && h('p', { role: 'status' }, 'It is called ', name(m.name), ' now.'));
}

// Whether a machine can be lent to a group here. Until the list is read it is as if it can.
const withGroups = () => !lives.recipients.rows || lives.recipients.rows.some(r => r.fields.kind === 'group');

// A share outlives whom it was for, and can still be ended.
const leftover = s => ({ everyone: 'everyone', group: 'a group that is gone' }[s.kind] ?? 'somebody who left');

// What a capability is lent for, in a few words: to whoever can lend it, to
// others who see with whom it is shared, and to whom it was lent. The connector
// can add a note, so these say what it is for and not what happens already.
const LENT = {
  inference: ['Lend it for AI requests.', 'For AI requests.', 'Lent to you for AI requests.'],
  workbench: ['Lend it for a workspace.', 'For workspaces.', 'Lent to you for a workspace.'],
};

function bay(m, c) {
  const at = offerPlace(hand, { takes: item => (item.kind === 'machine' ? null : takes(m, c, item)), drop: item => share(m, c, item) });
  const top = h('h3', {}, c.name), [lend, others, yours] = LENT[c.id] ?? ['', '', 'You can use this.'], theirs = shareable(m) ? lend : others;
  if (!c.exists) return h('section', { key: c.id, class: 'bay shut', ...at.props, 'aria-label': c.name }, top, h('p', { class: 'quiet' }, at.why || 'Not available yet'));
  const means = own => h('p', { key: 'means', class: 'quiet' }, [own, c.note].filter(Boolean).join(' '));
  if (!Array.isArray(c.shares)) return h('section', { key: c.id, class: 'bay', 'aria-label': c.name }, top, means(yours));
  const waiting = ways.all().filter(x => x.kind === 'share' && x.record === m.id && x.with.capability.id === c.id && !c.shares.some(s => same(s, x.with.who)));
  const canStop = may(m, 'fleetUnlend.unshare');
  const hint = m.mine ? (shareable(m) ? 'Drag somebody here, or choose them and then this slot.' : 'Only you use it.') : ['Only ', name(m.owner ?? 'its owner'), ' can share it.'];
  return h('section', { key: c.id, class: 'bay', ...at.props, 'aria-label': `${c.name} on ${m.name}`, 'data-home': true, tabindex: -1 }, top,
    (theirs || c.note) && means(theirs),
    (c.shares.length > 0 || waiting.length > 0) && h('ul', { key: 'in' },
      c.shares.map(s => {
        const whom = { ...s, gone: !s.name && s.kind !== 'everyone', name: s.name || leftover(s) }, ending = ways.get(`unshare:${m.id}:${c.id}:${s.kind}.${s.id}`);
        return token({ ...whom, name: title(whom.name) }, {
          state: ending ? (needsPerson(ending) ? standing(ending) : 'leaving') : null, note: s.note || (s.kind === 'everyone' && 'in the company'), more: needsPerson(ending) && card(ending, todo),
          remove: canStop && !needsPerson(ending) && { label: `Stop sharing with ${whom.name}`, run: () => unshare(m, c, whom) },
        });
      }),
      waiting.map(x => token(x.with.who, { state: standing(x), more: card(x, todo) }))),
    foot(at, at.open && ['Let ', name(hand.item.name), ' use it'], !c.shares.length && !waiting.length ? hint : shareable(m) && `Drag more people${withGroups() ? ' or groups' : ''} here.`));
}

// Which model answers which size of work. It is one choice for the company, so
// the menu says so.
function sockets(m) {
  if (!m.models) return null;
  const rows = lives.models.rows ?? ['small', 'medium', 'large'].map(size => ({ id: size, fields: { size, models: [], offered: [] } }));
  const known = !!lives.models.rows, canChoose = acts('fleet', 'fleetModelUse.use') && known;
  const has = m.models.map(nameOf);
  return h('section', { key: 'models', class: 'sockets', 'aria-label': 'Models' }, h('h3', { key: 'head' }, 'Models by size of work'),
    !known && lives.models.trouble && h('p', { key: 'trouble', class: 'quiet trouble' }, unread('The chosen models', lives.models)), rows.map(r => {
    const size = sizeOf(r), chosen = names(r.fields.models);
    const here = m.models.filter(x => (known ? chosen.includes(nameOf(x)) : x.sizes?.includes(size))).map(nameOf);
    const words = here[0] ?? (chosen.length ? 'Not on this machine' : known ? 'No model chosen' : 'None of its models');
    const inner = [
      h('small', {}, title(size)),
      h('span', { class: 'socket-text' }, h('bdi', {}, words), here.length > 1 && h('small', {}, `+${here.length - 1}`)),
    ];
    const props = { key: size, class: 'socket', 'data-filled': here.length > 0, title: here.join(', ') || null };
    if (!canChoose) return h('div', props, inner);
    // A model does one size of work, so choosing it here takes it from there.
    const all = [...new Set([...chosen, ...names(r.fields.offered)])], some = [...all.filter(x => has.includes(x)), ...all.filter(x => !has.includes(x))];
    const elsewhere = model => rows.map(sizeOf).find(s => s !== size && names(rows.find(x => sizeOf(x) === s).fields.models).includes(model));
    const about = model => [has.includes(model) ? 'on this machine' : machines.some(x => names(x.models).includes(model)) ? 'on another machine' : '', elsewhere(model) && `now for ${elsewhere(model)} work`].filter(Boolean).join(', ');
    return button({ ...props, 'aria-haspopup': 'menu', onclick: e => openMenu(e.currentTarget, {
      label: `Models for ${size} work`, note: some.length ? `For ${size} work on every machine of the company` : 'No machine of the company has an AI model it can use yet.',
      items: some.map(model => ({
        text: model, checked: chosen.includes(model), detail: about(model), off: !!ways.get(`model:${size}:${model}`),
        run: () => useModel(size, model, !chosen.includes(model), elsewhere(model)),
      })),
    }) }, inner, icon('down'));
  }));
}

// What never leaves the owner's hands has no slot, only a line.
function onlyYou(m) {
  const some = (m.capabilities ?? []).filter(c => !SHARED.includes(c.id));
  if (!some.length || !m.mine && !m.capabilities.some(c => Array.isArray(c.shares))) return null;
  return h('p', { class: 'only' }, icon('lock'), h('span', {}, m.mine ? 'Only you: ' : ['Only ', name(m.owner ?? 'its owner'), ': '], list(some.map(lower)), '.',
    some.every(c => !c.exists) && h('span', { class: 'quiet' }, ' Not available yet.')));
}

// ── Adding a machine ──

const status = () => expectation(lives.expected.rows?.[0]?.fields);
// Tells one press of "Add machine" from another.
const pressed = s => (s?.open ? JSON.stringify([s.until, s.name]) : '');
const saveAdding = () => memory.set('adding', page.adding);

function beginAdding() {
  page.adding = { step: 'name', name: '' };
  tune();
  paint();
}
function endAdding() {
  page.adding = null;
  saveAdding();
  tune();
  paint();
}
// The machine that was waited for is the first new one of the viewer's own.
function arrived() {
  const a = page.adding;
  if (a?.step !== 'run' || !machines) return;
  a.found ??= machines.find(m => m.mine && !a.known.includes(m.id))?.id;
  saveAdding();
}
// That no machine is expected any more can also mean that it has just joined.
// So the time is over only once the machines were read after that.
function expectedRead() {
  otherRead();
  const a = page.adding;
  if (a?.step !== 'run' || a.found || a.over || status()?.open !== false) return;
  lives.machines.read().then(read => {
    if (!read || page.adding !== a || a.found) return;
    a.over = true;
    paint();
  });
}

function adding() {
  const a = page.adding, first = !machines.length, asking = ways.get('expect');
  const now = status(), none = now && !now.command;
  const m = a.found && machineOf(a.found);
  const until = new Date(now?.until ?? NaN), over = a.over && !m, called = now?.open ? now.name : a.name;
  const step = (key, state, head, ...body) => h('li', { key, class: 'step', 'data-step': state }, h('span', { class: 'step-sign', 'aria-hidden': 'true' }, state === 'done' ? icon('ready') : null), h('div', {}, h('h3', {}, head), ...body));
  const next = () => {
    if (asking && ways.busy('expect')) return;
    a.wrong = wrongName(a.name);
    if (a.wrong) return paint();
    saveAdding();
    ways.run({ key: 'expect', kind: 'expect', app: 'fleet', task: 'fleetExpect.add', inputs: expected(a.name), request: a.name ? `Add a machine named ${a.name}` : 'Add a machine', with: { before: pressed(now) } });
  };
  const named = a.step === 'name';
  return h('article', { key: 'new', class: 'slab new', 'aria-label': 'Add a machine' },
    h('header', { class: 'slab-top' }, h('div', { class: 'who' }, h('h2', {}, first ? 'Add your first machine' : 'Add a machine')), !(first && named) && iconButton('close', 'Close', { onclick: endAdding })),
    none ? h('p', { key: 'none', class: 'plainly', dir: 'auto' }, now.why || 'No machine can be added from here yet. Ask whoever looks after your company’s apps.')
      : h('ol', { key: 'steps', class: 'steps' },
        step('name', named ? 'now' : 'done', named ? 'Name it' : called ? ['Name: ', name(called)] : 'It names itself',
          named && [
            h('input', { id: 'new-name', value: a.name, maxlength: 100, placeholder: 'Studio Mac', 'aria-label': 'Name of the new machine', 'aria-invalid': !!a.wrong, dir: 'auto', autocomplete: 'off', made: el => { if (byKeys()) el.focus(); }, oninput: e => { a.name = tidy(e.target.value); a.wrong = ''; saveAdding(); paint(); }, onkeydown: onKeys(next) }),
            a.wrong && h('p', { class: 'wrong', role: 'alert' }, a.wrong),
            now ? now.needs.length > 0 && h('p', { class: 'quiet' }, `It needs ${list(now.needs)}.`) : lives.expected.trouble && h('p', { class: 'quiet' }, unread('What a new machine needs', lives.expected)),
            h('div', { class: 'row' }, button({ class: 'main', 'data-back': '#copy', disabled: !now || !!asking, onclick: next }, 'Next')),
            needsPerson(asking) && h('div', { class: 'bay' }, card(asking, todo)),
          ]),
        step('run', named ? 'later' : m ? 'done' : 'now', 'Run one command on it',
          !named && !m && (over ? [h('p', {}, 'The time is over, and no machine was added.'), h('div', { class: 'row' }, button({ class: 'main', 'data-back': '#copy', disabled: !!asking, onclick: next }, 'Start again')), needsPerson(asking) && h('div', { class: 'bay' }, card(asking, todo))] : [
            h('p', { class: 'quiet' }, 'Open Terminal on the new machine, paste this and press Return.'),
            h('div', { class: 'command' }, h('code', { tabindex: 0 }, now?.command ?? ''), button({ id: 'copy', onclick: () => copy(now.command) }, icon(page.copied ? 'ready' : 'copy'), page.copied ? 'Copied' : 'Copy')),
            !isNaN(until) && h('p', { class: 'quiet' }, `Your company expects a machine from you until ${clock(until)}.`),
          ])),
        step('approve', named || over ? 'later' : m ? 'done' : 'now', 'Approve it there',
          !named && !m && !over && h('p', { class: 'quiet' }, 'Your browser opens there. Type the six digits that the Mac shows, then touch your passkey.')),
        step('checks', m ? 'now' : 'later', m ? [name(m.name), ' is here'] : 'Checks',
          m && [h('ul', { class: 'checks' }, checks(m)), h('div', { class: 'row' }, button({ class: 'main', onclick: () => pick(m.id) }, 'Open it'))],
          !named && !m && !over && h('p', { class: 'quiet busy' }, 'Waiting for the machine'))));
}

function checks(m) {
  const connected = m.state !== 'offline', enough = !m.memory || m.memory >= 16, model = ['ready', 'working', 'paused'].includes(m.state);
  return [
    [connected, connected ? 'Connected' : 'Not in touch yet. It has to be plugged in, with Ollama open.'],
    m.memory && [enough, enough ? `Enough memory: ${Math.round(m.memory)} GB` : `It has ${Math.round(m.memory)} GB of memory and needs 16 GB. It stays without work.`],
    [model, model ? 'Its AI model is ready' : m.models?.length ? `It has an AI model. ${acts('fleet', 'fleetModelUse.use') ? 'Open it and choose what the model is used for.' : 'Whoever manages the machines chooses what it is used for.'}` : 'No AI model it can use yet. Install one in Ollama, the program that runs AI models on that machine.'],
  ].filter(Boolean).map(([good, text], i) => h('li', { key: i, 'data-good': String(good) }, icon(good ? 'ready' : 'alert'), text));
}

async function copy(text) {
  try {
    await navigator.clipboard.writeText(text);
    page.copied = true;
    setTimeout(() => { page.copied = false; paint(); }, 2500);
  } catch { // The frame may not allow it: then the command is marked, ready to be copied.
    const code = document.querySelector('.command code');
    getSelection().selectAllChildren(code);
    say(['The command is marked. Copy it with your keyboard.']);
  }
  paint();
}

// ── The page as a whole ──

function machinesView() {
  const nobody = !machines.length;
  const add = acts('fleet', 'fleetExpect.add');
  if (nobody && !add) return notice({ title: 'No machine yet', text: `A machine appears here by itself as soon as it was added or shared with you.${listsOnly() ? ' Machines cannot be added on this page yet.' : ''}` });
  if (plainly()) {
    const slabs = h('div', { key: 'slabs', class: 'slabs' }, machines.map(slab));
    return h('div', { key: 'plain', class: 'view plain', 'data-one': machines.length === 1 }, others('fleet'), slabs, notes());
  }
  const m = machineOf(page.picked);
  const items = (lives.recipients.rows ?? []).map(r => {
    const [kind, ...rest] = r.id.split('.');
    return { kind: r.fields.kind ?? kind, id: rest.join('.'), name: r.fields.name, detail: r.fields.detail };
  });
  // Whom to share with is only of use to somebody who can share.
  const whom = withGroups() ? 'People and groups' : 'People';
  const withRoster = !page.adding && reads(lives.recipients) && machines.some(shareable);
  const stage = page.adding ? adding() : slab(m); // before the others, so that they know which have their place in it
  return h('div', { key: 'machines', class: 'view machines', 'data-roster': withRoster },
    strip(),
    h('div', { class: 'stage', role: 'group', 'aria-label': 'The chosen machine', 'data-home': true, tabindex: -1 }, others('fleet'), stage, notes()),
    withRoster && h('aside', { class: 'rail', 'aria-label': whom, 'data-keephand': true, 'data-scrolls': true },
      roster({
        items, hand, wanted: page.wanted, onWanted: w => { page.wanted = w; paint(); }, empty: lives.recipients.rows ? 'There is nobody else here yet.' : lives.recipients.trouble ? unread(whom, lives.recipients) : '', place: placeOnSomebody,
        has: !m ? null : who => { const some = slots(m).filter(c => c.shares?.some(s => same(s, who))); return some.length ? `Has ${list(some.map(lower))} on ${m.name}` : ''; },
      })));
}

// What a touch is needed for, where nobody can be asked for one.
const CLOSED = { 'fleetLend.share': 'sharing a machine', 'fleetRemove.remove': 'removing a machine' };
function notes() {
  const no = Object.keys(CLOSED).filter(task => machines.some(m => closed.get(m.id)?.includes(task)));
  const some = [
    no.length > 0 && `${NOT_HERE}: ${list(no.map(task => CLOSED[task]))}.`,
    plainly() && apps.fleet && `Not available here yet: adding, sharing, renaming and removing machines, ${apps.people ? 'and choosing their models' : 'choosing their models, and people and groups'}.`,
    gone > 0 && `${count(gone, 'machine')} whose access was taken away ${gone === 1 ? 'is' : 'are'} not shown.`,
    lives.machines.cut && `These are the first ${count(machines.length, 'machine')}. There are more than fit into one answer.`,
  ].filter(Boolean);
  return some.length > 0 && h('p', { key: 'notes', class: 'notes quiet' }, some.join(' '));
}

const notice = ({ title, text, button: words, busy }) => h('section', { key: 'notice', class: 'notice', 'aria-live': 'polite', hidden: !title },
  h('h2', { class: busy ? 'busy' : '' }, title), text && h('p', {}, text),
  words && button({ class: 'main', onclick: async e => { const b = e.currentTarget; b.disabled = true; await begin(); b.disabled = false; } }, words));

// How fresh the view is that is open. The oldest of what it shows counts, but
// for what is read every few minutes only, because it hardly ever changes.
function fresh() {
  const some = SHOWN[page.view].filter(key => running.has(key)).map(key => lives[key]);
  const oldest = of => clock(new Date(Math.min(...of.map(l => l.readAt))));
  const troubled = some.filter(l => l.trouble), late = troubled.filter(l => l.rows), read = some.filter(l => l.rows);
  if (!machines || !some.length) return '';
  if (late.length) return `Last read ${oldest(late)}. Trying again`;
  if (troubled.length) return 'Not everything was read. Trying again';
  const often = read.filter(l => l.every <= 60);
  return read.length ? `Updated ${oldest(often.length ? often : read)}` : '';
}

function top() {
  const mark = brand.mark(), line = fresh();
  const tab = (id, app, text) => {
    const asks = page.view !== id && sees(c => c.app === app);
    return h('a', { key: id, href: `#${id}`, 'aria-current': page.view === id ? 'page' : null }, text, asks && [h('span', { class: 'dot', 'aria-hidden': 'true' }), h('span', { class: 'unseen' }, `, ${SEES[asks].toLowerCase()}`)]);
  };
  return [
    mark && h('img', { key: 'mark', class: 'mark', src: mark, alt: '', onerror: e => { e.target.hidden = true; } }),
    h('h1', { key: 'name' }, h('bdi', {}, brand.name || '\u00a0'), !apps.people && h('span', { class: 'unseen' }, ' machines')),
    apps.people && h('nav', { key: 'views', class: 'tabs', 'aria-label': 'Views' }, tab('machines', 'fleet', 'Machines'), tab('people', 'people', 'People')),
    h('p', { key: 'fresh', class: 'fresh quiet', 'data-trouble': /Trying/.test(line) }, line),
  ];
}

function show() {
  document.title = 'Fleet machines';
  placed.clear();
  draw($('main'), page.told && !(page.told.only && page.view === 'people') ? notice(page.told) : page.view === 'people' ? people.show(others) : machinesView());
  const inHand = hand.by === 'pick' && hand.item, line = voice.line;
  draw($('say'),
    inHand ? h('div', { key: 'hand', class: 'line' }, h('span', {}, name(hand.item.name), ' is picked up. Choose a place that lights up.'), button({ class: 'plain', onclick: () => hand.putDown(true) }, 'Put back'))
      : line && h('div', { key: line.n, class: 'line' }, h('span', {}, line.words),
        line.act && button({ class: 'plain', onclick: () => { const { run } = line.act; voice.clear(); run(); } }, line.act.text),
        line.stays && iconButton('close', 'Close', { onclick: voice.clear })));
  draw($('top'), top());
  reveal();
  keepFocus();
  findViewer();
}

wear(null);
show();
begin();
