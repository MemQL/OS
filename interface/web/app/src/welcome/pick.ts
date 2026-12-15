// A step of picking: one prompt, a line for what is on screen, the versions
// to pick from as a radio group of real example screens, and the actions
// under them. And one version looked at closer, large, with the others a
// step away.
import type { Option, Step } from "./rules";
import { viewOf, type Shots, type Spec } from "./example";
import type { WelcomeDoc } from "./types";
import { LARGER, TICK, action, drawing, el, freshId, unseen } from "./dom";
import { words } from "./words";

const specOf = (step: Step, o: Option): Spec => ({ kind: step.kind, way: o.way, look: o.look, kit: o.kit, density: o.density });

/**
 * How many tiles sit side by side, by the width of the welcome: below 560
 * pixels no more than narrow; from there two; three when there are three;
 * with more than four, as many as make two rows where the welcome is wide,
 * and three or four where it is not.
 */
export function across(n: number, narrow: number): Record<"s" | "m" | "l" | "x", number> {
  const few = n === 3 ? 3 : Math.min(n, 2);
  const two = Math.ceil(n / 2);
  return { s: Math.min(n, narrow), m: n > 4 ? 3 : few, l: n > 4 ? Math.min(two, 4) : few, x: n > 4 ? two : few };
}

/**
 * Tells the stylesheet how many of n tiles go side by side, and in how many
 * rows, at each width; below 560 pixels, narrow side by side.
 */
export function layOut(tiles: HTMLElement, n: number, narrow: number): void {
  for (const [band, cols] of Object.entries(across(Math.max(1, n), narrow))) {
    tiles.style.setProperty(`--mw-c${band}`, String(cols));
    tiles.style.setProperty(`--mw-r${band}`, String(Math.ceil(n / cols)));
  }
}

/**
 * The step with only the options whose example the document can draw. Each
 * one left out is reported: its picture would be another's, or none, under
 * its name.
 */
function drawable(doc: WelcomeDoc, step: Step): Step {
  const options = step.options.filter((option) => {
    if (viewOf(doc, specOf(step, option))) return true;
    reportError(new Error(`welcome: no example of ${step.kind} as ${option.way} in ${option.look} and ${option.kit}; the option ${option.id} is left out`));
    return false;
  });
  return options.length === step.options.length ? step : { ...step, options };
}

/** A step, drawn. */
export interface PickView {
  node: HTMLElement;
  /** The step as shown: its options are the ones that can be drawn, in order. */
  step: Step;
  /** The radio button of each option, in order. */
  radios: HTMLButtonElement[];
  /** The "Look closer" button of each option, in order. */
  closers: HTMLButtonElement[];
  /**
   * Shows which option is chosen, if any, how many picks are left, and which
   * option the Tab key reaches: the one chosen, else the one at `reach`.
   */
  mark(chosen: string | null, reach: number): void;
  /** Takes down the step's screens. */
  drop(): void;
}

export function pickView(o: {
  doc: WelcomeDoc;
  step: Step;
  shots: Shots;
  /** Picks made before this step. */
  before: number;
  /** How many picks are asked for. */
  need: number;
  /** A later visit: a check-in. */
  later: boolean;
  /** Whether there is somewhere to go back to. */
  back: boolean;
}): PickView {
  const { doc, shots } = o;
  const step = drawable(doc, o.step);
  const w = words.pick;
  const n = step.options.length;
  const style = step.what === "style";

  const title = el("h1", "", w.prompt);
  title.tabIndex = -1;
  title.id = freshId();

  const boxes: HTMLElement[] = [];
  const radios: HTMLButtonElement[] = [];
  const closers: HTMLButtonElement[] = [];
  const tiles = step.options.map((option, i) => {
    // The radio button is the whole card: the picture lies over its top and
    // lets a press through, and its own words are the card's foot.
    const radio = el("button", "mw-choose", el("span", "mw-number", String(i + 1)), el("span", "mw-label", option.label), drawing("mw-chosen-mark", TICK));
    radio.type = "button";
    radio.setAttribute("role", "radio");
    radio.dataset.act = "choose";
    radio.dataset.id = option.id;
    radio.querySelector(".mw-number")!.setAttribute("aria-hidden", "true");
    // A style is named by the look's name and what it is like; any other option by its label.
    const look = style ? doc.looks.find((l) => l.id === option.look) : undefined;
    const name = look ? w.style(look.name, look.label) : option.label;
    if (look) radio.setAttribute("aria-label", name);
    // "Look closer" sits at the end of the card's foot, beside the words, so the picture stays whole.
    const closer = el("button", "mw-peek", drawing("", LARGER), unseen(w.closer));
    closer.type = "button";
    closer.dataset.act = "closer";
    closer.dataset.i = String(i);
    closer.title = w.closer;
    closer.setAttribute("aria-label", w.closerOf(name));
    const box = shots.shot(specOf(step, option));
    boxes.push(box);
    radios.push(radio);
    closers.push(closer);
    return el("div", "mw-option", radio, el("div", "mw-picture", box), closer);
  });
  const group = el("div", "mw-tiles mw-options mw-room", ...tiles);
  group.setAttribute("role", "radiogroup");
  group.setAttribute("aria-labelledby", title.id);
  // On a phone a version is as wide as the phone, one to a row.
  layOut(group, n, 1);

  const next = action("next", "primary", w.next);
  const status = el("p", "mw-status");
  const past = !o.later && o.before >= o.need;
  const node = el(
    "main",
    "mw-main mw-pick",
    el("div", "mw-question", title, el("p", "mw-what", w.sub(step.mode, n))),
    group,
    el(
      "div",
      "mw-controls",
      el("div", "mw-under", o.back && action("back", "quiet", words.back), status),
      el("div", "mw-bar", action("pass", "quiet", style ? w.none : w.noPreference), past && action("finish", "secondary", w.done), next),
    ),
  );

  return {
    node,
    step,
    radios,
    closers,
    mark(chosen, reach) {
      const at = step.options.findIndex((x) => x.id === chosen);
      radios.forEach((radio, i) => {
        radio.setAttribute("aria-checked", String(i === at));
        const reached = i === (at < 0 ? reach : at);
        radio.tabIndex = reached ? 0 : -1;
        closers[i]!.tabIndex = reached ? 0 : -1;
        radio.parentElement!.toggleAttribute("data-chosen", i === at);
      });
      next.disabled = at < 0;
      status.textContent = w.status(o.need - o.before - (at < 0 ? 0 : 1), o.need, past, o.later);
    },
    drop() {
      for (const box of boxes) shots.drop(box);
    },
  };
}

/** One option of a step looked at closer. */
export interface CloserView {
  node: HTMLElement;
  /** What takes the focus when the view opens: the name of the option shown. */
  label: HTMLElement;
  /** Shows the option at the index; dir says which side it comes from: -1, 0 or 1. */
  show(index: number, dir: number): void;
  /** Takes down its screen. */
  drop(): void;
}

export function closerView(o: { step: Step; shots: Shots }): CloserView {
  const { step, shots } = o;
  const w = words.pick;
  const n = step.options.length;
  const large = el("div", "mw-large");
  const label = el("h1", "mw-closer-label");
  label.tabIndex = -1;
  const place = el("span", "mw-place");
  const where = el("div", "mw-where", label, place);
  where.setAttribute("aria-live", "polite");
  const before = action("before", "quiet", w.before);
  before.className = "mw-step";
  before.setAttribute("aria-label", w.beforeName);
  const after = action("after", "quiet", w.after);
  after.className = "mw-step";
  after.setAttribute("aria-label", w.afterName);
  let box: HTMLElement | null = null;
  const drop = () => {
    if (box) shots.drop(box);
    box = null;
  };
  return {
    node: el(
      "main",
      "mw-main mw-closer",
      el("div", "mw-showcase mw-room", large),
      el(
        "div",
        "mw-controls",
        el("div", "mw-turn", before, where, after),
        el("div", "mw-bar mw-pair", action("side", "secondary", w.side), action("take", "primary", w.take)),
      ),
    ),
    label,
    show(index, dir) {
      const option = step.options[index]!;
      drop();
      box = shots.shot(specOf(step, option));
      if (dir) box.dataset.enter = dir > 0 ? "after" : "before";
      large.replaceChildren(box);
      label.textContent = option.label;
      place.textContent = w.place(index + 1, n);
    },
    drop,
  };
}
