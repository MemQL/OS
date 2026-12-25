// Every change goes through here, and is made at most once for each time a
// person asked for it.
//
// Most changes are made at once. One that gives somebody access or cannot be
// undone comes back as a request: a sentence the instance wrote, and the
// address of its own page, where the person reads the same sentence and
// touches their passkey. This page only links to it, asks whether it happened,
// and then has the change made. It cannot approve anything. Which changes need
// a touch is for the connector to say, and any of them can.
import { h, button, icon, clock, memory } from './ui.js';
import { because } from './connector.js';
import { ASSISTANT } from '../instance.js';
import { byKeys, wasPut } from './focus.js';

const SAVED = 'waiting';
const safe = url => { try { return new URL(url).protocol === 'https:'; } catch { return false; } };

// The connector takes some thirty changes a minute of one person, and holds
// only a few calls for them that wait. All tabs share that, and questions
// whether something is approved count as changes. So two at a time ask, in
// turns, however many requests are open, and beside them only the one whose
// page the person has just opened. That leaves the rest for real changes.
const LANES = 2;
const REST = 8000;      // between two questions, when the first was not held
const LOST = 60e3;      // after which a call that is held brings nothing any more

const busy = c => ['sending', 'waiting', 'finishing'].includes(c?.state);
// 'before': kept from before the page was loaded anew, and nobody on this page
// can say whose it is. The connector can: an approval is good for the one person
// who was asked. So it is asked about like one that waits, and the page shows
// nothing of it until the connector says that it waits, or has made the change.
const asks = c => c.state === 'waiting' || c.state === 'before';
const known = c => (c?.state === 'before' ? undefined : c);
// Whether the person has to do something about it, or has to read how it ended.
export const needsPerson = c => !!c && (c.touch || !!c.approval);

// kinds: for each kind of change { holds(change), done(change, looked), alone }:
// whether what was asked for is so by now, and what to say once it is; looked
// is true when that was found out by reading, and no answer said it. Both go by
// what is in the change, because one can outlive the page that began it. alone:
// that it holds says nothing of a request that still waits, or that the
// connector refused, because somebody else can have brought it about. there is
// what can be said of one whose approval is over, when it holds: only that.
// mend(change, why, pressed) opens again what the inputs were typed into, with
// what is wrong with them, and answers whether it did. typed: the person typed
// a name, so it is kept, and mend opens its input also where they are not at it
// when they have pressed for it. moved(change) is whether what they gave the
// name to is called something else by now than when they typed it.
// refresh(change, tasks) reads again and answers for each reading whether it
// came. lost(error) is told when the connection ended, and refused() when
// what may be done is no longer what it was. shown(change) is whether its card
// is drawn, and way(change) leads to where it is. barred(app, task) says why
// nobody can do it here, of what the connector does not offer.
export function changes(con, { kinds, changed, refresh, say, lost, refused, shown, way, barred }) {
  const open = new Map();
  let left = memory.get(SAVED) ?? []; // from before the page was loaded anew, until it is known whose they are
  let asking = 0, paused = false, timer;
  const going = c => open.get(c.key) === c;

  // now: what only this page knows of a change, and does not outlive it.
  const begin = (c, more) => Object.assign(c, { now: { next: 0, asked: 0, quick: 0, call: null, ...more } });
  const keep = () => {
    // Nor stamp: it can hold whom else something is shared with, and only says
    // whether what may be done is known already.
    const waiting = [...left, ...[...open.values()].filter(asks).map(({ now, stamp, ...c }) => c)];
    memory.set(SAVED, waiting.length ? waiting : null);
  };
  const tell = () => { keep(); changed(); };

  const ask = (c, approval, signal) => con.ask('run_action', {
    app: c.app, task: c.task,
    ...(c.record && { record: c.record }), ...(c.record && c.recordType && { recordType: c.recordType }),
    ...(c.inputs && { inputs: c.inputs }), ...(c.revision && { revision: c.revision }),
    request: c.request, surface: 'page', ...(approval && { approval }),
  }, { cache: false, ...(signal && { signal }) });

  // c: { key, kind, app, task, record, recordType, stamp, inputs, request, with }.
  // Of two with one key, the second does nothing while the first is on its way.
  async function run(before) {
    if (busy(open.get(before.key))) return;
    const c = begin({ ...before, state: 'sending', touch: false, note: '', unfit: '', approval: null, opened: 0, unsure: false }, { keys: byKeys(), from: document.activeElement });
    let sent = false;
    open.set(c.key, c);
    tell();
    try {
      const app = await con.describe(c.app, c.record, c.recordType, c.stamp), offer = app?.actions.get(c.task);
      if (!offer) throw { from: 'app', code: 'not_allowed', says: barred(app, c.task) };
      Object.assign(c, { touch: !!offer.touch, revision: offer.revision, changes: offer.changes });
      sent = true;
      const value = await ask(c);
      if (value.done) return await finish(c, value);
      if (!value.approval?.id) throw { from: 'assistant', code: 'upstream_error', unsure: true };
      if (!safe(value.approval.url)) return settle(c, null, 'This request came without a safe address, so it cannot be approved from here. Nothing was changed.');
      Object.assign(c, { state: 'waiting', touch: true, approval: value.approval });
      tell();
      turns();
    } catch (e) { await missed(c, e, sent); }
  }

  // ── Waiting ──

  const waiting = () => [...open.values()].filter(asks);
  // Gives a turn to whoever has waited for one the longest. The request that
  // the person opened last goes before all others, and waits for no lane.
  function turns() {
    clearTimeout(timer);
    if (paused) return;
    const at = Date.now(), some = waiting();
    const first = some.filter(c => c.opened).sort((a, b) => b.opened - a.opened)[0];
    let soonest = Infinity;
    for (const c of some.filter(c => !c.now.call).sort((a, b) => (b === first) - (a === first) || a.now.asked - b.now.asked)) {
      if (asking >= (c === first ? LANES + 1 : LANES)) break;
      if (c.now.next > at) soonest = Math.min(soonest, c.now.next);
      else turn(c);
    }
    if (soonest < Infinity) timer = setTimeout(turns, soonest - at);
  }
  // One question whether it is approved. The connector holds the call until the
  // person has decided, or for some seconds. One that got lost, such as while a
  // phone slept, is given up when the person comes back.
  async function turn(c) {
    const began = Date.now(), end = new AbortController();
    asking++;
    c.now.asked = began;
    c.now.call = { stop: () => end.abort(), look: null };
    const call = ask(c, c.approval.id, end.signal).then(value => ({ value }), e => ({ e }));
    const nothing = new Promise(go => { c.now.call.look = () => { if (Date.now() - began > 25e3) go({}); }; setTimeout(go, LOST, {}); });
    const { value, e } = await Promise.race([call, nothing]);
    c.now.call = null;
    // The lane rests with it, so that many short answers are no more questions.
    const took = Date.now() - began;
    c.now.quick = took < 5000 ? c.now.quick + 1 : 0;
    const rest = Math.max(e?.wait ? e.wait * 1000 : 0, REST * Math.min(4, 2 ** Math.max(0, c.now.quick - 1)) - took, 0);
    c.now.next = Date.now() + rest;
    let free = false;
    const leave = () => { if (!free) { free = true; clearTimeout(resting); resters.delete(leave); asking--; turns(); } };
    const resting = setTimeout(leave, rest);
    resters.add(leave);
    if (!going(c) || !asks(c)) return leave();
    if (value?.done) return finish(c, value).then(leave);
    if (!value && !e) {
      c.unsure = true;
      call.then(late => { if (late.value?.done && going(c)) finish(c, late.value); });
    } else if (e?.ended) return pause(e);
    else if (e?.unsure) c.unsure = true;
    else if (e?.code === 'waiting') { if (c.state === 'before') { c.state = 'waiting'; tell(); } }
    else if (e && e.code !== 'try_again' && e.code !== 'rate_limited') return missed(c, e, true).then(leave);
    if (Date.now() > Date.parse(c.approval.expires) + 60e3) return missed(c, { from: 'app', code: 'approval_ended' }, true).then(leave);
  }
  const resters = new Set();
  // Whoever comes back has probably decided.
  function back() {
    if (document.hidden) return;
    for (const c of waiting()) {
      c.now.call?.look();
      c.now.next = Math.min(c.now.next, c.now.asked + 2000);
    }
    for (const leave of [...resters]) leave();
    turns();
  }
  for (const event of ['focus', 'pageshow']) addEventListener(event, back);
  document.addEventListener('visibilitychange', back);

  // The connection ended. What waits goes on with resume(), once it is back.
  function pause(e) {
    paused = true;
    clearTimeout(timer);
    lost(e);
  }

  // ── How it ends ──

  async function finish(c, value) {
    if (c.state === 'finishing' || !going(c)) return;
    c.state = 'finishing';
    tell();
    if (c.record) con.forget(c.app, c.record);
    await refresh(c, value.changed ?? []);
    over(c, false);
  }
  function over(c, looked) {
    if (!going(c)) return;
    open.delete(c.key);
    tell();
    kinds[c.kind].done(c, looked);
  }

  // Whether a change was made is not always known: an answer can get lost on
  // its way, an approval can have been used by a call of before, and a second
  // try is refused when the first one took the record away. How things stand
  // says it. sent: whether the change was asked for at all.
  async function missed(c, e, sent) {
    if (c.record) con.forget(c.app, c.record);
    if (c.state === 'before') {
      // It may be another person's, so not a word on what it was.
      await refresh(c, c.changes ?? []);
      if (!going(c)) return;
      open.delete(c.key);
      tell();
      return say(['A request from before this page was loaded again is over. See how things stand before you ask again.'], { stays: true });
    }
    if (sent && e.unsure) c.unsure = true;
    if (e.ended) {
      paused = true;
      lost(e);
      // Another person's page has nothing of it.
      return settle(c, e, c.unsure ? `The connection ended. ${PERHAPS}` : 'The connection ended first, so nothing was changed.');
    }
    if (['not_allowed', 'not_offered', 'stale_offer'].includes(e.code)) refused();
    const look = e.code !== 'declined' && (c.unsure || e.from === 'app');
    const read = look ? await refresh(c, c.changes ?? []) : [];
    if (!going(c)) return;
    const { holds, alone, there } = kinds[c.kind], so = look && holds(c), ended = e.code === 'approval_ended';
    if (so && (!alone || (c.unsure && !ended))) return over(c, true);
    if (e.code === 'invalid_input' && !c.unsure && !c.approval) {
      const { mend, typed } = kinds[c.kind], why = because(e);
      if (mend?.(c, why)) {
        open.delete(c.key);
        return tell();
      }
      if (typed) c.unfit = why;
    }
    settle(c, e, words(c, e, { sent, looked: read.length > 0 && read.every(Boolean), seen: so && there }));
  }

  function settle(c, e, note) {
    if (!going(c)) return;
    Object.assign(c, { state: e?.code === 'declined' ? 'declined' : e?.code === 'approval_ended' ? 'ended' : 'failed', note });
    if (!needsPerson(c) || e?.ended) {
      open.delete(c.key);
      tell();
      // What somebody typed is not lost with it, unless they may not do it at all.
      if (kinds[c.kind].typed && !e?.ended && !['not_allowed', 'not_offered'].includes(e?.code)) return say([h('bdi', {}, c.request), `: ${note}`], { stays: true, act: { text: anew(c), run: () => again(c) } });
      return say([note], { stays: true });
    }
    tell();
    // Where its card is not drawn, the line says how it ended, and leads there.
    setTimeout(() => {
      if (going(c) && !busy(c) && !shown(c)) say([h('bdi', {}, c.request), `: ${note}`], { stays: true, act: { text: 'Show', run: () => way(c) } });
    });
  }

  // Once more, because the person pressed for it. A name that was not accepted is typed
  // anew, and so is one for what has another name by now: sent as it was, it would take
  // that one away without a word.
  function again(c) {
    const { typed, moved, mend } = kinds[c.kind];
    if (busy(open.get(c.key))) return;
    if (!typed || !(c.unfit || moved?.(c)) || !mend(c, c.unfit, true)) return void run(c);
    if (going(c)) open.delete(c.key);
    tell();
  }

  // The call that is held open ends with it: an approval that comes a moment
  // later is not for something the person has called off here.
  function drop(c) {
    if (!going(c)) return;
    open.delete(c.key);
    c.now.call?.stop();
    tell();
  }

  return {
    run, again, drop,
    get: key => known(open.get(key)),
    all: () => [...open.values()].filter(known),
    busy: key => busy(open.get(key)),
    // The person went to the page of this one.
    opened(c) { c.opened = Date.now(); c.now.next = 0; tell(); turns(); },
    // Called with every new reading. What was asked for can have been done in
    // another tab, or by a call whose answer was lost.
    look() {
      for (const c of waiting().filter(known)) {
        if (kinds[c.kind].alone || !kinds[c.kind].holds(c)) continue;
        c.now.call?.stop();
        over(c, true);
      }
    },
    // Goes on with it when it is this person's (true), drops it when it is
    // another's (false), and lets the connector say it when nobody else can
    // (null). One that has run out meanwhile is asked about too: whoever has
    // approved it hears how it ended.
    resume(theirs) {
      paused = false;
      for (const c of left) {
        if (!open.has(c.key) && kinds[c.kind] && safe(c.approval?.url) && !isNaN(Date.parse(c.approval.expires))) open.set(c.key, begin({ ...c, state: 'before', unsure: true }));
      }
      left = [];
      // unsure: the page went while its call was held, and that may have made it.
      for (const c of waiting()) {
        if (c.state !== 'before' || theirs === null) continue;
        if (theirs) c.state = 'waiting';
        else { c.now.call?.stop(); open.delete(c.key); }
      }
      tell();
      turns();
    },
    // The connection is back.
    goOn() { paused = false; back(); },
    // Another person's page does not go on with it.
    clear() { left = []; for (const c of open.values()) c.now.call?.stop(); open.clear(); tell(); },
  };
}

const PERHAPS = 'It may have been done all the same: see how things stand before you try again.';
// How a change ended that was not made, as far as this page knows. It says that
// nothing was changed only where the connector said so, or where it has looked.
function words(c, e, { sent, looked, seen }) {
  if (e.code === 'declined') return 'You declined it. Nothing was changed.';
  if (e.code === 'approval_ended') {
    const late = !c.approval || Date.now() >= Date.parse(c.approval.expires);
    if (late) return `The request ran out. ${looked ? seen || 'Nothing was changed.' : PERHAPS}`;
    // The connector knows more than one reason, and says which.
    return `${e.says || 'This request is over.'} ${looked ? seen || 'This page has read again, and it is not done.' : 'This page could not see how things stand just now.'}`;
  }
  if (e.code === 'approval_required' || e.code === 'consent_required') return `You did not allow it in ${ASSISTANT}, so nothing was changed.`;
  const known = !c.unsure || (looked && !e.unsure);
  if (!sent && e.from !== 'app') return `${because(e)} ${known ? 'Nothing was changed yet.' : PERHAPS}`;
  if (e.unsure || !known) return `${because(e)} ${PERHAPS}`;
  if (e.from === 'assistant') return `${ASSISTANT} does not let this page do that, so nothing was changed.`;
  if (e.code === 'stale_offer') return `${because(e)} Nothing was changed.${looked ? ' This is how it stands now.' : ''}`;
  const why = because(e);
  return /nothing was (changed|done)|nobody was invited|not certain/i.test(why) ? why : `Nothing was changed. ${why}`;
}

// What a button says that asks for it once more. A name that was not accepted would only
// be refused again.
const anew = c => (c.unfit ? 'Change the name' : 'Try again');

// Whether something is still being waited for, or it came to nothing.
export const standing = c => (busy(c) ? 'waiting' : 'stopped');

// How a change that needs the person stands, for the place it is about.
// todo: { again, drop, opened, placed } of the page; placed is where it notes
// what it has a card for. after: what else the person should know about the
// page that opens.
export function card(c, todo, after) {
  todo.placed.add(c.key);
  const as = { key: `card ${c.key}`, class: 'card', 'data-card': c.key };
  const again = button({ onclick: () => todo.again(c) }, anew(c));
  const close = text => button({ class: 'plain', onclick: () => todo.drop(c) }, text);
  if (c.state === 'sending' || c.state === 'finishing') return h('div', as, h('p', { class: 'quiet busy' }, c.state === 'sending' ? 'Asking' : 'Approved'));
  if (c.state !== 'waiting') return h('div', { ...as, role: 'status' }, h('p', {}, c.note), h('div', { class: 'row' }, again, close('Close')));
  const { says, details, url, expires } = c.approval;
  return h('div', { ...as, role: 'status' },
    h('p', { class: 'says', dir: 'auto' }, says),
    Array.isArray(details) && details.length > 0 && h('ul', {}, details.map(d => h('li', { dir: 'auto' }, d))),
    h('a', { class: 'button main', href: url, target: '_blank', rel: 'noopener', made: el => {
      el.closest('.card')?.scrollIntoView({ block: 'nearest' });
      // Whoever did it by keyboard goes on from here, unless they have gone on
      // to something else.
      const at = document.activeElement;
      if (c.now.keys && (at === document.body || at === c.now.from || wasPut(at))) el.focus({ preventScroll: true });
    }, onclick: () => setTimeout(() => todo.opened(c)) }, 'Approve with your passkey', icon('out')),
    h('p', { class: 'quiet' }, [c.opened ? 'Decide in the tab that opened. This page goes on by itself.' : 'Your company’s sign-in page opens in a new tab and shows you the same sentence.', after].filter(Boolean).join(' ')),
    h('div', { class: 'foot' }, h('span', { class: 'quiet' }, !isNaN(Date.parse(expires)) && `Waits until ${clock(new Date(expires))}`), close('Cancel')));
}
