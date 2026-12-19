// The welcome a first visit opens with: a person picks, among real example
// screens, a colour, a style and a layout, and the page then draws its
// screens that way. Three views, one at a time, in a frame of the welcome's
// own that wears the document's first look and the kit in force: the opening,
// a step of picking (and one of its versions looked at closer), the result.
//
// This is a bundle of its own. It imports nothing but types from the rest of
// the page: the page hands it the way to draw, the skins, the pieces' bundle
// and how a host is dressed, and for a signed-in person how to save the
// result and the words of the way back. It keeps nothing in the browser and
// reads nothing from the network but skins and the pieces' bundle, through
// wearSkin and pieces; the page is told how it ended, once.
import "./welcome.css";
import { editor, type Suggest } from "./editor";
import type { Mode, WayToDraw } from "../draw/way";
import type { LookValues, Palette } from "../view";
import { deck as makeDeck, type Deck } from "./deck";
import { el, action } from "./dom";
import { shots as makeShots } from "./example";
import { opening } from "./opening";
import { outcomeView, type OutcomeView } from "./outcome";
import { closerView, pickView, type CloserView, type PickView } from "./pick";
import { LATER_PICKS, NEED, answer, begin, beginLater, next, offer, result, type Known, type Reason, type Result, type Step, type Visit } from "./rules";
import type { Applied, WelcomeDoc, WelcomeKit } from "./types";
import { words } from "./words";

export { parseWelcome } from "./parse";
// For a signed-in page, which counts a person's combination with these rules.
export { beginLater, count, result } from "./rules";

/** A kit's colours in one look: the palette for light and the one for dark. */
export type Colours = { light: Palette; dark: Palette };

/**
 * Where a welcome begins, when not at its start. Only the developer gallery
 * passes it, to show a view without clicking to it; the page never does.
 */
export interface From {
  /** The answers already given, in order: an option's number from 1, or null for none. */
  answers?: (number | null)[];
  /** The view to show: the opening, the step waiting, one of its options looked at closer, or the result. */
  view?: "opening" | "pick" | "closer" | "result";
  /** The number of the option looked at closer, from 1. */
  option?: number;
  /** The number of the option chosen on the step waiting, and not answered yet. */
  select?: number;
}

/**
 * What a signed-in page hands the welcome: how to save what the visit ends
 * with, the words of the result's way back, and the look, kit and room the
 * person has, which a result is drawn and counted in where the visit picked
 * none, as the save keeps them.
 */
export interface SignedIn {
  /** The words of the way back, such as "Back to home". */
  back: string;
  /** The person's look, kit and room as they apply now; without it, the account's the document names. */
  applied?: Applied;
  /** Existing layouts for a direct edit, even on a new guided visit. */
  current?: Known;
  /**
   * Saves the result. It gives nothing once saved, else the words of the
   * notice to show in the headline's place; it never rejects.
   */
  save(result: Result): Promise<string | undefined>;
}

/** What the page hands the welcome. */
export interface WelcomeDeps {
  /** The welcome's document, read. */
  doc: WelcomeDoc;
  /** The way to draw the example screens: the plain way. */
  way: WayToDraw;
  /** Wears the skin of the look with this id; it never rejects. */
  wearSkin(look: string): Promise<void>;
  /**
   * Asks for the pieces' bundle, which draws an example's piece (a chart),
   * and resolves when it has come, or when the load gave up; it never
   * rejects. The page hands it the plain way's own loader.
   */
  pieces(): Promise<void>;
  /** Sets a host's look properties and colours, as the plain way does for a screen. */
  dress(host: HTMLElement, look: LookValues, colours: Colours, mode: Mode): void;
  /** What the steps are dealt from: the same seed and the same answers give the same steps. */
  seed: number;
  /** Set for a check-in: three layouts, from what is known of the person. */
  later?: Known;
  /**
   * Set when a signed-in person picks: the visit takes the place of a screen,
   * with no opening, and Not now in place of I already have an account; its
   * result is saved by the page before it says so, and ends with the page's
   * way back. Without later, the first visit's steps; with it, a check-in.
   */
  signedIn?: SignedIn;
  /** A return from sign-in. Only the invoking browser keeps the choice. */
  revisit?: { applied?: Applied; way?: string };
  /** Absent by default. The editor calls this only after an explicit request. */
  suggest?: Suggest;
  validateRequest?: (value: string) => string;
  /** Whether the person asks for less motion. */
  reducedMotion(): boolean;
  /** Called once, when the welcome ends. */
  done(outcome: Outcome): void;
  /** The mode the frame and the examples are drawn in; as the system says when left out. */
  mode?: Mode;
  /** Runs something after a while and gives what calls it off; the browser's timer when left out. */
  after?(ms: number, run: () => void): () => void;
  /** Told the page's title at each view. */
  title?(text: string): void;
  /** See From. */
  from?: From;
}

/** How a welcome ended. */
export type Outcome =
  | { kind: "finished"; result: Result } // Continue, or Back to home
  | { kind: "known" } // "I already have an account"
  | { kind: "notNow" } // a signed-in visit, or a check-in, put off
  | { kind: "back" }; // signed in: the way back, the result saved or not

/**
 * Starts the welcome in the host. stop takes it down: its frame, its screens
 * and its timers.
 */
export function start(host: HTMLElement, deps: WelcomeDeps): { stop(): void } {
  const { doc } = deps;
  const mode = deps.mode ?? "auto";
  const later = deps.later !== undefined;
  const signedIn = deps.signedIn;
  /** A visit with no opening: a check-in, or any signed-in visit. */
  const bare = later || signedIn !== undefined || !!deps.revisit;
  const need = later ? LATER_PICKS : NEED;
  const after = deps.after ?? ((ms: number, run: () => void) => {
    const timer = setTimeout(run, ms);
    return () => clearTimeout(timer);
  });
  const shots = makeShots({ doc, way: deps.way, mode, wearSkin: (look) => deps.wearSkin(look), pieces: () => deps.pieces(), after });

  /**
   * The visit as it stood before each answer: trail[i] has i answers and
   * waits at step i, so going back loses nothing, and the same answer again
   * keeps the steps dealt after it.
   */
  const trail: Visit[] = [deps.later ? beginLater(doc, deps.seed, deps.later) : begin(doc, deps.seed, signedIn?.applied ?? deps.revisit?.applied)];
  /** The step shown, or shown last. */
  let at = 0;
  /** The option chosen on the step shown and not answered yet. */
  let chosen: string | null = null;
  /** The option the Tab key reaches while none is chosen. */
  let reach = 0;
  let ended = false;
  let stopped = false;
  let editing: ReturnType<typeof editor> | undefined;

  type Shown =
    | { view: "opening" }
    | { view: "pick"; step: Step; pick: PickView }
    | { view: "closer"; step: Step; pick: PickView; closer: CloserView; index: number }
    | { view: "result"; outcome: OutcomeView };
  let shown: Shown | undefined;

  const tip = () => trail[trail.length - 1]!;
  const picksBefore = (i: number) => trail[i]!.answers.filter((a) => a !== null).length;
  const kitOf = (id: string): WelcomeKit => doc.kits.find((k) => k.id === id) ?? doc.kits[0]!;

  // ---------- the frame: the brand, the progress, the way out, and one view ----------

  const marks = ["light", "dark"].map((surface) => {
    const img = el("img", `mw-mark mw-mark-${surface}`);
    img.alt = "";
    return img;
  });
  const name = el("span", "mw-name");
  const brand = el("div", "mw-brand", name);
  const count = el("span", "mw-count");
  const pips = el("span", "mw-pips", el("i"), el("i"), el("i"));
  pips.setAttribute("aria-hidden", "true");
  const progress = el("div", "mw-progress");
  progress.setAttribute("role", "status");
  const aside = el("div", "mw-aside");
  const frame = el("div", "mw", el("header", "mw-head", brand, progress, aside));
  if (deps.revisit) {
    frame.append(el("p", "mw-local-choice", "Sign-in on this browser only. Your account settings stay the same."));
  }
  let main: HTMLElement | undefined;
  let worn = "";

  /** The kit in force: the colour being tried on a colour step, else the one picked, else the default. */
  const kitInForce = (): string => {
    if (shown && shown.view !== "opening" && shown.view !== "result" && shown.step.what === "colour" && chosen !== null) {
      const option = shown.step.options.find((x) => x.id === chosen);
      if (option) return option.kit;
    }
    return result(tip()).kit;
  };

  /** Dresses the frame in the first look and the kit in force, its mark and name with it. */
  const tint = () => {
    const kit = kitOf(kitInForce());
    if (kit.id === worn) return;
    worn = kit.id;
    const look = doc.looks[0]!;
    deps.dress(frame, look.values, doc.colours[look.id]![kit.id]!, mode);
    const [light, dark] = [kit.mark, kit.markDark ?? kit.mark];
    marks.forEach((img, i) => {
      const src = i === 0 ? light : dark;
      if (src) img.src = src;
    });
    brand.replaceChildren(...marks.filter((_, i) => (i === 0 ? light : dark)), name);
    name.textContent = kit.name;
  };

  /** The header for a step: which pick it is, the marks, and the way out. */
  const edit = action("editLook","quiet","Edit look");
  const head = () => {
    if (!shown || shown.view === "opening" || shown.view === "result") {
      progress.replaceChildren();
      aside.replaceChildren(...(shown?.view === "opening" ? [action("known", "quiet", words.known)] : []));
      if (shown?.view==="opening") aside.append(edit);
      if (shown?.view === "result" && deps.revisit) aside.append(action("notNow", "quiet", "Back to sign-in"));
      return;
    }
    const b = picksBefore(at);
    const text = words.pick.progress(b + 1, need, later);
    if (count.textContent !== text) count.textContent = text;
    [...pips.children].forEach((pip, i) => {
      (pip as HTMLElement).dataset.state = i < b || (i === b && chosen !== null) ? "filled" : i === b ? "current" : "";
    });
    const past = !later && b >= need;
    if (!count.isConnected || progress.childElementCount !== (past ? 3 : 2)) {
      progress.replaceChildren(count, pips, ...(past ? [el("span", "mw-optional", words.pick.optional)] : []));
    }
    const out = later || deps.revisit ? "notNow" : b < need ? (signedIn ? "notNow" : "known") : "";
    if ((aside.firstElementChild as HTMLElement | null)?.dataset.act !== out) {
      aside.replaceChildren(...(out ? [action(out, "quiet", deps.revisit ? "Back to sign-in" : out === "known" ? words.known : words.notNow)] : []));
    }
    if (shown.view==="pick") aside.append(edit); else edit.remove();
  };

  /**
   * Tells the stylesheet how much height the view's examples may take: the
   * window's, less everything else in the frame. The stylesheet sizes them
   * from it and from the width.
   */
  const fit = () => {
    const room = frame.querySelector<HTMLElement>(".mw-room");
    if (!room) return;
    const others = frame.offsetHeight - room.offsetHeight;
    room.style.setProperty("--mw-room", `${Math.max(0, window.innerHeight - others)}px`);
  };
  // The frame is measured again on the frame after it changes size, never
  // while the browser is still telling of the change.
  let measuring = 0;
  const watcher = new ResizeObserver(() => {
    cancelAnimationFrame(measuring);
    measuring = requestAnimationFrame(fit);
  });
  watcher.observe(frame);

  /** Puts a view in the frame, in place of the one there, and says its name to the page, when it has one yet. */
  const put = (node: HTMLElement, title: string | undefined, focus: boolean) => {
    frame.toggleAttribute("data-still", deps.reducedMotion());
    if (main) main.replaceWith(node);
    else frame.append(node);
    main = node;
    tint();
    head();
    fit();
    if (title !== undefined) deps.title?.(words.title(title, doc.brand));
    if (focus) {
      frame.scrollIntoView();
      node.querySelector<HTMLElement>("h1")?.focus({ preventScroll: true });
    }
  };

  /** Takes down what the view shown holds, before another takes its place. */
  const leave = () => {
    if (!shown) return;
    if (shown.view === "opening") cards?.pause();
    if (shown.view === "pick" || shown.view === "closer") shown.pick.drop();
    if (shown.view === "closer") shown.closer.drop();
    if (shown.view === "result") shown.outcome.drop();
  };

  // ---------- the views ----------

  /** The opening and its deck, made when first shown: a check-in and a signed-in visit have neither. */
  let cards: Deck | undefined;
  let first: HTMLElement | undefined;

  const showOpening = (focus = true) => {
    leave();
    shown = { view: "opening" };
    cards ??= makeDeck({ doc, seed: deps.seed, shots, after, still: () => deps.reducedMotion() });
    first ??= opening(doc, cards.node);
    put(first, words.opening.title.join(""), focus);
    cards.play();
  };

  const mark = () => {
    if (shown?.view !== "pick") return;
    shown.pick.mark(chosen, reach);
    tint();
    head();
  };

  /** Shows the step at `at`, with the answer it was given before chosen again. */
  const showStep = (focus = true) => {
    const step = next(trail[at]!);
    if (!step) {
      showResult("end", focus);
      return;
    }
    leave();
    chosen = trail[at + 1]?.answers[at] ?? null;
    reach = 0;
    const pick = pickView({ doc, step, shots, before: picksBefore(at), need, later, back: at > 0 || !bare });
    shown = { view: "pick", step: pick.step, pick };
    pick.mark(chosen, reach);
    put(pick.node, words.pick.progress(picksBefore(at) + 1, need, later), focus);
  };

  /**
   * Shows the result of every answer so far; why is what the rules offered,
   * or the end. Signed in, the page saves it first (save).
   */
  const showResult = (why: Reason, focus = true) => {
    leave();
    const visit = tip();
    // Fewer than three picks with nothing left to ask, or all passed: a simple start.
    const reason = later ? "later" : picksBefore(trail.length - 1) < NEED ? "few" : why;
    const outcome = outcomeView({ visit, shots, reason, ...(signedIn ? { back: signedIn.back } : {}) });
    shown = { view: "result", outcome };
    if (!signedIn) {
      put(outcome.node, outcome.node.querySelector("h1")?.textContent ?? "", focus);
      return;
    }
    put(outcome.node, undefined, false);
    save(outcome, focus);
  };

  /** Counts the saves asked for: only the answer to the latest is shown. */
  let saves = 0;

  /**
   * Hands the result shown to the page to save, holding the result's actions
   * while it does: once saved, the headline is said; otherwise the page's
   * notice takes its place, with Try again. The focus waits on the busy
   * action, then goes to the headline, unless the person has moved it away.
   */
  const save = (outcome: OutcomeView, focus: boolean) => {
    if (!signedIn) return;
    const mine = ++saves;
    outcome.saving();
    if (focus) outcome.node.querySelector<HTMLElement>('button[aria-busy="true"]')?.focus({ preventScroll: true });
    let asked: Promise<string | undefined>;
    try {
      asked = signedIn.save(result(tip()));
    } catch (e) {
      asked = Promise.reject(e);
    }
    void asked
      .catch((e: unknown) => {
        reportError(e);
        return words.result.unsaved;
      })
      .then((notice) => {
        if (stopped || ended || mine !== saves || shown?.view !== "result" || shown.outcome !== outcome) return;
        const active = document.activeElement;
        const ours = !active || active === document.body || outcome.node.contains(active);
        if (notice === undefined) outcome.saved();
        else outcome.failed(notice);
        const h1 = outcome.node.querySelector<HTMLElement>("h1");
        deps.title?.(words.title(h1?.textContent ?? "", doc.brand));
        if (ours) h1?.focus({ preventScroll: true });
      });
  };

  /** Answers the step shown, unless it was answered so before: then the steps dealt after it are kept. */
  const commit = (answered: string | null) => {
    const kept = trail[at + 1];
    if (kept && kept.answers[at] === answered) return;
    trail.length = at + 1;
    trail.push(answer(trail[at]!, answered));
  };

  /** After an answer: the result when the rules offer to stop or nothing is left to ask, else the next step. */
  const answerWith = (answered: string | null) => {
    commit(answered);
    const visit = trail[at + 1]!;
    const why = offer(visit);
    if (why || !next(visit)) {
      showResult(why ?? "end");
      return;
    }
    at += 1;
    showStep();
  };

  const choose = (id: string, focus = false) => {
    if (shown?.view !== "pick" || !shown.step.options.some((x) => x.id === id)) return;
    chosen = id;
    mark();
    if (focus) shown.pick.radios[shown.step.options.findIndex((x) => x.id === id)]?.focus();
  };

  // ---------- one option looked at closer ----------

  const openCloser = (index: number, focus = true) => {
    if (shown?.view !== "pick") return;
    const { step, pick } = shown;
    const closer = closerView({ step, shots });
    shown = { view: "closer", step, pick, closer, index };
    closer.show(index, 0);
    frame.toggleAttribute("data-still", deps.reducedMotion());
    pick.node.replaceWith(closer.node);
    main = closer.node;
    fit();
    if (focus) closer.label.focus();
  };

  const lookAt = (index: number, dir: number) => {
    if (shown?.view !== "closer") return;
    const n = shown.step.options.length;
    shown.index = (index + n) % n;
    shown.closer.show(shown.index, dir);
  };

  /** Back to the options side by side; take chooses the option that was looked at. */
  const closeCloser = (take: boolean) => {
    if (shown?.view !== "closer") return;
    const { step, pick, closer, index } = shown;
    closer.drop();
    closer.node.replaceWith(pick.node);
    main = pick.node;
    shown = { view: "pick", step, pick };
    reach = index;
    if (take) chosen = step.options[index]!.id;
    mark();
    fit();
    (take ? pick.radios[index] : pick.closers[index])?.focus();
  };

  // ---------- the controls, the double press and the keys ----------

  const end = (outcome: Outcome) => {
    ended = true;
    cards?.pause();
    frame.inert = true;
    frame.setAttribute("aria-busy", "true");
    deps.done(outcome);
  };

  const act = (does: string, el: HTMLElement) => {
    if (ended || stopped) return;
    switch (does) {
      case "editLook": {
        if (shown?.view !== "pick" && shown?.view !== "opening") break;
        const v=trail[at] ?? tip();
        // Direct editing starts at the saved combination. Unconfirmed
        // answers on the guided path remain untouched if the editor closes.
        const base = signedIn?.current ? beginLater(doc, deps.seed, signedIn.current) : v;
        const current = result(base);
        const way = deps.revisit?.way;
        if (way && doc.kinds.find(k=>k.id==="signin")?.ways.some(w=>w.id===way)) current.ways["signin"] = way;
        editing=editor(doc, shots, current, async r=>{
          if(signedIn)return signedIn.save(r);
          end({kind:"finished",result:r});
          return undefined;
        },signedIn?.back ?? "Continue",()=>end({kind:"back"}),deps.suggest, deps.validateRequest);
        editing.open(frame);
        break;
      }
      case "start":
        // On where the person was: the first step not answered, or the last one.
        at = next(tip()) ? trail.length - 1 : Math.max(0, trail.length - 2);
        showStep();
        break;
      case "another":
        cards?.another();
        break;
      case "known":
        end({ kind: "known" });
        break;
      case "notNow":
        end({ kind: "notNow" });
        break;
      case "choose":
        choose(el.dataset.id ?? "");
        break;
      case "next":
        if (shown?.view === "pick" && chosen !== null) answerWith(chosen);
        break;
      case "pass":
        if (shown?.view === "pick") answerWith(null);
        break;
      case "finish":
        if (shown?.view !== "pick") break;
        if (chosen !== null) commit(chosen);
        showResult("end");
        break;
      case "back":
        if (at > 0) {
          at -= 1;
          showStep();
        } else if (!bare) showOpening();
        break;
      case "closer":
        openCloser(Number(el.dataset.i));
        break;
      case "before":
        if (shown?.view === "closer") lookAt(shown.index - 1, -1);
        break;
      case "after":
        if (shown?.view === "closer") lookAt(shown.index + 1, 1);
        break;
      case "side":
        closeCloser(false);
        break;
      case "take":
        closeCloser(true);
        break;
      case "more":
        at = trail.length - 1;
        showStep();
        break;
      case "rback":
        showStep();
        break;
      case "go":
        end(signedIn ? { kind: "back" } : { kind: "finished", result: result(tip()) });
        break;
      case "again":
        if (shown?.view === "result") save(shown.outcome, true);
        break;
    }
  };

  const onClick = (e: MouseEvent) => {
    const control = (e.target as Element).closest<HTMLButtonElement>("button[data-act]");
    if (control && !control.disabled && control.getAttribute("aria-disabled") !== "true") act(control.dataset.act!, control);
  };

  /** A double press on the version already chosen answers the step with it. */
  const onDouble = (e: MouseEvent) => {
    const radio = (e.target as Element).closest<HTMLElement>('[role="radio"]');
    if (radio && !ended && shown?.view === "pick" && chosen === radio.dataset.id) answerWith(chosen);
  };

  const onKey = (e: KeyboardEvent) => {
    if (frame.querySelector("dialog[open]") || ended || stopped || e.ctrlKey || e.metaKey || e.altKey) return;
    const key = e.key;
    if (shown?.view === "closer") {
      if (key === "Escape") closeCloser(false);
      else if (key === "ArrowLeft") lookAt(shown.index - 1, -1);
      else if (key === "ArrowRight") lookAt(shown.index + 1, 1);
      else return;
      e.preventDefault();
      return;
    }
    if (shown?.view !== "pick") return;
    const { step, pick } = shown;
    const n = step.options.length;
    if (/^[1-9]$/.test(key)) {
      // The digit of an option chooses it, wherever the focus is.
      if (Number(key) <= n) choose(step.options[Number(key) - 1]!.id, true);
      return;
    }
    const index = pick.radios.indexOf(e.target as HTMLButtonElement);
    if (index < 0) return;
    const move = key === "ArrowRight" || key === "ArrowDown" ? 1 : key === "ArrowLeft" || key === "ArrowUp" ? -1 : 0;
    if (move) {
      // As in any radio group: an arrow moves to the next option, round the ends, and chooses it.
      e.preventDefault();
      choose(step.options[(index + move + n) % n]!.id, true);
    } else if (key === "Enter") {
      // Enter chooses; on the option already chosen it is Next.
      e.preventDefault();
      if (chosen === step.options[index]!.id) answerWith(chosen);
      else choose(step.options[index]!.id);
    }
  };

  /** The Tab key comes back to the option last reached, while none is chosen. */
  const onFocus = (e: FocusEvent) => {
    if (shown?.view !== "pick" || chosen !== null) return;
    const index = shown.pick.radios.indexOf(e.target as HTMLButtonElement);
    if (index >= 0 && index !== reach) {
      reach = index;
      shown.pick.mark(chosen, reach);
    }
  };

  frame.addEventListener("click", onClick);
  frame.addEventListener("dblclick", onDouble);
  frame.addEventListener("keydown", onKey);
  frame.addEventListener("focusin", onFocus);

  // ---------- the start ----------

  shots.wearAll();
  host.append(frame);

  const from = deps.from ?? {};
  /** The option of the step with the number, from 1; a number past either end is the nearest. */
  const numbered = (step: Step, n: number) => step.options[Math.min(Math.max(1, Math.floor(n) || 1), step.options.length) - 1]!;
  for (const n of from.answers ?? []) {
    const step = next(tip());
    if (!step) break;
    trail.push(answer(tip(), n === null ? null : numbered(step, n).id));
  }
  at = next(tip()) ? trail.length - 1 : Math.max(0, trail.length - 2);
  // A signed-in visit or a check-in takes the place of a screen the person
  // was on, so its first view takes the focus; a first visit opens the page,
  // and does not.
  const view = from.view ?? (bare || from.answers?.length ? "pick" : "opening");
  if (view === "opening" && !bare) {
    showOpening(false);
  } else if (view === "result" || !next(tip())) {
    showResult(offer(tip()) ?? "end", bare);
  } else {
    showStep(bare);
    // The numbers are of the options shown.
    if (shown?.view === "pick" && shown.step.options.length) {
      const { step } = shown;
      if (from.select !== undefined) choose(numbered(step, from.select).id);
      if (view === "closer") openCloser(step.options.indexOf(numbered(step, from.option ?? 1)), false);
    }
  }

  return {
    stop() {
      if (stopped) return;
      stopped = true;
      watcher.disconnect();
      cancelAnimationFrame(measuring);
      cards?.pause();
      editing?.drop();
      shots.clear();
      frame.remove();
    },
  };
}
