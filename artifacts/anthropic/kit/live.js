// Keeping what is shown current, without a refresh button: a read that repeats
// itself, and a call that is held open until something changed. Both rest
// while nobody looks at the page.
import { because } from './connector.js';

const pause = (ms, stop) => new Promise(go => { const t = setTimeout(go, ms); stop?.addEventListener('abort', () => { clearTimeout(t); go(); }, { once: true }); });

// One read of an app. changed is called with every new answer, failed with why
// one did not come; the rows of the last good answer stay.
export function live(con, app, task, { changed, failed }) {
  const input = { app, task };
  const self = { app, task, rows: null, readAt: NaN, every: 30, cut: false, trouble: null, start, read, stop };
  let end = null, turn = 0;

  async function take(first) {
    const mine = ++turn, rows = [...first.rows];
    let last = first;
    for (let page = 1; last.next && page < 20; page++) {
      last = await con.ask('read_data', { ...input, after: last.next }, { cache: false });
      if (mine !== turn) return true;
      rows.push(...last.rows);
    }
    if (mine !== turn) return true;
    Object.assign(self, { rows, readAt: Date.parse(first.readAt), cut: !!(last.cut || last.next), trouble: null });
    const seconds = Math.max(30, first.readAgainSeconds || 0);
    if (seconds !== self.every) {
      self.every = seconds;
      if (end) start();
    }
    changed(self);
    return true;
  }
  const miss = e => { self.trouble = e; failed(self, e); return false; };

  // The runtime repeats it, and rests while the page is hidden.
  function start() {
    end?.();
    end = con.watch(input, (value, e) => (value ? take(value).catch(miss) : miss(e)), self.every);
  }
  // Reads now. True when an answer came.
  function read() { return con.ask('read_data', input, { cache: { refresh: true } }).then(take).catch(miss); }
  function stop() { turn++; end?.(); end = null; }
  return self;
}

// Why a read has nothing to show, for the place where it would be shown.
export function unread(what, { trouble }) {
  if (trouble.from === 'app' && ['not_allowed', 'not_offered'].includes(trouble.code)) return `${what} are not open to you here.`;
  return `${what} could not be read. ${because(trouble)} This page asks again by itself.`;
}

// A read that is answered once something changed, or after a while. When it
// does not work, whether here or in the frame, the repeating reads are what is
// left, and it is tried again later.
const LATER = 600e3;
export function signal(con, { app, task, needsAfter }, onChange) {
  let mark = null, going = null, sleep;

  async function listen(stop) {
    for (let misses = 0, quick = 0; !stop.aborted;) {
      const began = Date.now();
      let bad = false;
      try {
        const inputs = mark || needsAfter ? { after: mark ?? '' } : {};
        const { rows } = await con.ask('read_data', { app, task, inputs }, { cache: false, signal: stop });
        if (stop.aborted) return;
        const next = rows[0]?.fields?.mark;
        if (typeof next !== 'string' || !next) throw new Error('no mark');
        const same = next === mark;
        // An answer that says nothing new belongs at the end of the wait.
        quick = same && Date.now() - began < 5000 ? quick + 1 : 0;
        if (mark !== null && !same) onChange();
        mark = next;
        misses = 0;
        bad = quick > 2;
      } catch (e) {
        if (stop.aborted) return;
        misses++;
        bad = misses > 2 || (e.from === 'app' && e.code !== 'try_again') || (e.from === 'assistant' && !e.unsure);
        if (!bad) await pause(4000 * misses + Math.random() * 3000, stop);
      }
      if (bad) return void (sleep = setTimeout(start, LATER));
      // However fast things change, some seconds lie between two calls.
      await pause(Math.max(0, 3000 - (Date.now() - began)), stop);
    }
  }
  function start() {
    stop();
    if (document.hidden) return;
    going = new AbortController();
    listen(going.signal);
  }
  function stop() { clearTimeout(sleep); going?.abort(); going = null; }
  const seen = () => (document.hidden ? stop() : start());
  return {
    start() { document.addEventListener('visibilitychange', seen); start(); },
    stop() { document.removeEventListener('visibilitychange', seen); stop(); },
  };
}
