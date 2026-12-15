// The result: a headline for why the welcome stops here, three screens drawn
// from the picks, with under each its layout and where that came from, what
// is clear enough to name, and the number of the person's combination. For a
// signed-in person the headline, and the line that says which combination
// is theirs, wait until the page has saved the result, and a save that did
// not go through puts the page's notice in the headline's place.
import { count, expectedWay, next, result, type Reason, type Visit } from "./rules";
import type { Shots } from "./example";
import type { WelcomeKind } from "./types";
import { action, el, unseen } from "./dom";
import { layOut } from "./pick";
import { words } from "./words";

/** How many screens the result shows. */
const SCREENS = 3;

/**
 * The kinds the result shows, at most three. A first visit: the sign-in
 * screen, then one kind of each other group, then any kind left; among them a
 * kind whose layout was not asked comes before one that was. A later visit:
 * the kinds picked in it come first, since those are what changed.
 */
export function kindsShown(v: Visit): WelcomeKind[] {
  const { kinds } = v.doc;
  const asked = new Set(v.known?.asked ?? []);
  const mine: WelcomeKind[] = [];
  v.answers.forEach((chosen, i) => {
    const s = v.steps[i]!;
    if (s.what !== "layout") return;
    asked.add(s.kind);
    const kind = kinds.find((k) => k.id === s.kind);
    if (v.known && chosen !== null && kind && !mine.includes(kind)) mine.push(kind);
  });
  const out = mine.slice(0, SCREENS);
  const first = kinds.find((k) => k.id === "signin") ?? kinds[0]!;
  if (!out.length) out.push(first);
  const rest = [...kinds.filter((k) => !asked.has(k.id)), ...kinds.filter((k) => asked.has(k.id))].filter((k) => !out.includes(k));
  const groups = new Set(out.map((k) => k.group));
  for (const k of rest) {
    if (out.length < SCREENS && !groups.has(k.group)) {
      out.push(k);
      groups.add(k.group);
    }
  }
  for (const k of rest) if (out.length < SCREENS && !out.includes(k)) out.push(k);
  return out;
}

/** The result, drawn. */
export interface OutcomeView {
  node: HTMLElement;
  /** Takes down its screens. */
  drop(): void;
  /**
   * Signed in, while the page saves the result: the headline and its line,
   * and the combination's line, wait unseen in their place, and every action
   * is held, the one that waits on the save shown busy. After a save that
   * did not go through, the notice stays, and Try again is the one busy.
   */
  saving(): void;
  /** Saved: the headline and its line, the combination's line, and the way on. */
  saved(): void;
  /** Not saved: the notice in the headline's place, with Try again, and the way back beside it; the combination's line stays unseen. */
  failed(notice: string): void;
}

export function outcomeView(o: {
  visit: Visit;
  shots: Shots;
  /** Why the welcome stops here. */
  reason: Reason | "later";
  /** Signed in: the words of the way back, which the page names. */
  back?: string;
}): OutcomeView {
  const { visit, shots } = o;
  const { doc } = visit;
  const w = words.result;
  const r = result(visit);
  const [headline, said] = w.head(o.reason, doc.brand);
  const title = el("h1", "", headline);
  title.tabIndex = -1;
  const line = el("p", "mw-line", said);
  const question = el("div", "mw-question", title, line);

  const boxes: HTMLElement[] = [];
  const kinds = kindsShown(visit);
  const figures = kinds.map((kind) => {
    const id = r.ways[kind.id] ?? kind.ways[0]!.id;
    const way = kind.ways.find((x) => x.id === id) ?? kind.ways[0]!;
    const source = r.taste.ways[kind.id] === way.id ? w.picked : expectedWay(visit, kind.id).sure ? w.worked : w.styled;
    const box = shots.shot({ kind: kind.id, way: way.id, look: r.look, kit: r.kit, density: r.density });
    boxes.push(box);
    return el("figure", "", box, el("figcaption", "", unseen(`${kind.name}: `), el("span", "mw-way", way.label), " ", el("span", "mw-source", source)));
  });
  const screens = el("div", "mw-tiles mw-screens mw-room", ...figures);
  screens.dataset.n = String(figures.length);
  // On a phone one above two, which keeps the result short.
  layOut(screens, figures.length, 2);

  const later = o.reason === "later";
  const more = !later && next(visit) !== null;
  const on = o.back ?? (later ? w.home : w.go);
  const bar = el("div", "mw-bar mw-pair");
  /** Yours is combination N: kept in its place but unseen while a save waits or after it failed. */
  const yours = el("p", "mw-yours", w.yours(r.number, count(doc)));
  /** The bar: Keep going when there is more to ask, and the way on; or, not saved, the way back beside Try again. */
  const fill = (unsaved: boolean) =>
    bar.replaceChildren(
      ...(unsaved
        ? [action("go", "secondary", on), action("again", "primary", w.again)]
        : [...(more ? [action("more", "secondary", w.more)] : []), action("go", "primary", on)]),
    );
  fill(false);
  const controls = el(
    "div",
    "mw-controls",
    r.chips.length > 0 && el("ul", "mw-chips", ...r.chips.map((c) => el("li", "", c.label))),
    bar,
    el("div", "mw-under", action("rback", "quiet", words.back), yours),
  );
  const node = el("main", "mw-main mw-result", question, screens, controls);

  /** Holds every action while busy waits on the save, or lets them go when it is null. */
  const hold = (busy: HTMLElement | null) => {
    if (busy) node.setAttribute("aria-busy", "true");
    else node.removeAttribute("aria-busy");
    for (const b of controls.querySelectorAll<HTMLButtonElement>("button[data-act]")) {
      if (busy) b.setAttribute("aria-disabled", "true");
      else b.removeAttribute("aria-disabled");
      b.removeAttribute("aria-busy");
    }
    busy?.setAttribute("aria-busy", "true");
  };
  let unsaved = false;
  return {
    node,
    drop() {
      for (const box of boxes) shots.drop(box);
    },
    saving() {
      if (!unsaved) question.toggleAttribute("data-waiting", true);
      yours.toggleAttribute("data-unsaved", true);
      hold(bar.querySelector<HTMLElement>(unsaved ? '[data-act="again"]' : '[data-act="go"]'));
    },
    saved() {
      unsaved = false;
      title.textContent = headline;
      line.hidden = false;
      question.removeAttribute("data-waiting");
      yours.removeAttribute("data-unsaved");
      fill(false);
      hold(null);
    },
    failed(notice) {
      unsaved = true;
      title.textContent = notice;
      line.hidden = true;
      question.removeAttribute("data-waiting");
      yours.toggleAttribute("data-unsaved", true);
      fill(true);
      hold(null);
    },
  };
}
