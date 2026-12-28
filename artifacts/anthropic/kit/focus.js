// Where the keyboard is. A page is drawn anew all the time, and what somebody
// has just pressed can be gone with the next drawing: a name that was taken
// out, a field that was saved, a card that was closed. The keyboard then goes
// on from the place that this was in, and not from the top of the page.
//
//   data-back="#id"  on what goes away: where to go back to
//   data-home        on a place that takes the focus when nothing else is left
//                    of what was in it; it needs tabindex="-1" and a label
//   data-aside       on what lies over the page: what had the focus before it

let keys = false;  // whether the last thing used was a key
let last = null;   // what had the focus last, and where to go when it is gone
let put = null;    // where this file has put the focus, and nobody else

export const byKeys = () => keys;
export const wasPut = el => el === put;
// Whether somebody is at something else than el. An input that opens again by itself
// leaves them there. In Safari a press gives the focus to the place around the button.
export const elsewhere = el => { const at = document.activeElement; return !at.contains(el) && !wasPut(at); };

addEventListener('keydown', e => { if (!e.metaKey && !e.ctrlKey && !e.altKey) keys = true; }, true);
addEventListener('pointerdown', () => { keys = false; }, true);

document.addEventListener('focusin', ({ target: el }) => {
  const ways = [];
  for (let at = el; at && at !== document.body; at = at.parentElement) {
    if (at.dataset?.back) ways.push(at.dataset.back);
    if (at !== el && at.hasAttribute('data-home')) ways.push(at);
  }
  const aside = !!el.closest('[data-aside]');
  last = { el, ways, aside, before: aside ? (last?.aside ? last.before : last) : null };
});
// Whoever leaves the page with Tab, or puts the focus down, is not fetched back.
document.addEventListener('focusout', ({ target: el, relatedTarget }) => {
  if (!relatedTarget) setTimeout(() => { if (last?.el === el && el.isConnected && !el.matches(':disabled') && document.activeElement === document.body && document.hasFocus()) last = null; });
});

// Called after each drawing.
export function keepFocus() {
  if (!keys || !last || document.activeElement !== document.body || !document.hasFocus()) return;
  for (let from = last; from; from = from.before) {
    for (const way of [from.el, ...from.ways]) {
      const el = typeof way === 'string' ? document.querySelector(way) : way;
      if (!el?.isConnected) continue;
      if (el.matches(':disabled')) return; // it is busy, and takes the focus when it is not
      el.focus({ preventScroll: el.hasAttribute('data-home') });
      if (document.activeElement === el) return void (put = el);
    }
  }
}
