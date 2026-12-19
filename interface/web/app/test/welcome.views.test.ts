// The welcome's three views, driven as a person would: the opening and its
// deck, the steps of picking with their words at each count, the keyboard,
// the examples, the tint, the result, and a later visit. The document is the
// one the test server serves, or a copy of it of another size.
import { test, ok, same } from "./harness";
import { settled } from "./fakes";
import { hex, parseColour } from "./measure.colour";
import {
  NUMBER_WORDS, button, choices, chosen, heading, key, knownIn, listening, pick, press, primaries, run, said, served, until, withKits, withLooks, words,
  type Mounted,
} from "./welcome.stage";
import { NEED, answer, begin, card, count, next, result, type Known, type Step } from "../src/welcome/rules";
import { viewOf } from "../src/welcome/example";
import type { Applied, WelcomeDoc } from "../src/welcome/types";
import type { WelcomeDeps } from "../src/welcome/main";
import { wearSkin } from "../src/draw/plain/skin";
import { piecesSettled } from "./fixtures";

const grouped = (n: number) => n.toLocaleString("en-US");
const ways = (doc: WelcomeDoc) => doc.kinds.reduce((n, k) => n + k.ways.length, 0);
const tally = (host: HTMLElement) => [...host.querySelectorAll(".mw-tally li")].map(words);
const pips = (host: HTMLElement) => [...host.querySelectorAll<HTMLElement>(".mw-pips i")].map((i) => i.dataset.state ?? "");
const ids = (host: HTMLElement) => choices(host).map((c) => c.dataset.id ?? "");
const closers = (host: HTMLElement) => [...host.querySelectorAll("button")].filter((b) => words(b) === "Look closer");
/** The line a card of the deck is described by: its style, its colour and its layout. */
function lineOf(doc: WelcomeDoc, index: number): string {
  const c = card(doc, 7, index);
  const look = doc.looks.find((l) => l.id === c.look)!;
  const kit = doc.kits.find((k) => k.id === c.kit)!;
  const way = doc.kinds.find((k) => k.id === c.kind)!.ways.find((w) => w.id === c.way)!;
  return `${look.name} · ${kit.label} · ${way.label}`;
}
const combination = (doc: WelcomeDoc, index: number) => `Combination ${grouped(card(doc, 7, index).number)} of ${grouped(count(doc))}`;

test("welcome: the opening says what the brief says, and counts what the document holds", async () => {
  const doc = await served();
  const w = run(doc);
  try {
    same(words(heading(w.host)), "Start with a look you like.", "the title");
    same(words(heading(w.host)?.querySelector("em")), "you like", "the words the title leans on");
    same(said(w.host, ".mw-greeting"), "Looks like your first time here.", "the greeting");
    same(
      said(w.host, ".mw-lead"),
      `Among other things, ${doc.brand} builds its own screens, automatically and a little differently for each person. Show it what you like and it takes it from there.`,
      "the lead",
    );
    same(tally(w.host), [`${doc.kits.length} colours`, `${doc.looks.length} styles`, `${ways(doc)} layouts`], "the tally");
    ok(button(w.host, "Start"), "no Start");
    same(said(w.host, ".mw-note"), "Three picks, about a minute. Then you sign in.", "the note beside Start");
    ok(button(w.host, "I already have an account"), "no way on for someone with an account");
    same(primaries(w.host).length, 1, "primary actions");
    same(said(w.host, ".mw-brand"), doc.brand, "the brand's name");
    same(w.titles, [`Start with a look you like. · ${doc.brand}`], "the page's title");
    ok(document.activeElement !== heading(w.host), "the first view took the focus");
  } finally {
    w.stop();
  }
});

test("welcome: the deck is four whole combinations, a decoration, and Another brings the next", async () => {
  const doc = await served();
  const mounts: Mounted[] = [];
  const w = run(doc, { way: listening(mounts) });
  try {
    await settled();
    const deck = w.host.querySelector<HTMLElement>(".mw-deck");
    ok(deck, "no deck");
    same(deck.getAttribute("aria-hidden"), "true", "the deck's aria-hidden");
    ok(deck.inert, "the deck is not inert");
    same(deck.querySelectorAll(".mw-card").length, 4, "cards");
    same(mounts.length, 4, "screens drawn");
    [...deck.querySelectorAll(".mw-card")].forEach((drawn, i) => {
      const c = card(doc, 7, i);
      const kind = doc.kinds.find((k) => k.id === c.kind)!;
      const m = mounts.find((x) => drawn.contains(x.host));
      ok(m, `card ${i + 1} holds no screen`);
      same([m.view.look.id, m.view.brand.kit, m.view.density, m.view.screen], [c.look, c.kit, c.density, kind.contents.screen], `card ${i + 1}`);
      same(m.view.arrangement, kind.ways.find((x) => x.id === c.way)!.arrangement, `card ${i + 1}'s layout`);
      same(m.step, kind.state.step, `card ${i + 1}'s step`);
      same([m.inert, m.mode], [true, "light"], `card ${i + 1} is drawn inert, in the mode`);
    });
    same(said(w.host, ".mw-combo"), combination(doc, 0), "the front card's number");
    same(said(w.host, ".mw-card-line"), lineOf(doc, 0), "the front card's line");
    press(w.host, "Another");
    await settled();
    same(said(w.host, ".mw-combo"), combination(doc, 1), "the next card's number");
    same(said(w.host, ".mw-card-line"), lineOf(doc, 1), "the next card's line");
    same(deck.querySelectorAll(".mw-card").length, 4, "cards after Another");
    same(mounts.length, 5, "screens drawn after Another");
    same(w.outcomes, [], "ends called");
  } finally {
    w.stop();
  }
});

test("welcome: the deck turns by itself, and never when motion is to be reduced", async () => {
  const doc = await served();
  const calm = run(doc, { reducedMotion: () => true });
  try {
    calm.clock.advance(60_000);
    same(said(calm.host, ".mw-combo"), combination(doc, 0), "the front card after a minute with reduced motion");
  } finally {
    calm.stop();
  }
  const moving = run(doc, { reducedMotion: () => false });
  try {
    same(said(moving.host, ".mw-combo"), combination(doc, 0), "the front card at the start");
    moving.clock.advance(5_000);
    same(said(moving.host, ".mw-combo"), combination(doc, 1), "the front card after five seconds");
    moving.clock.advance(5_000);
    same(said(moving.host, ".mw-combo"), combination(doc, 2), "the front card after ten seconds");
    same(moving.host.querySelectorAll(".mw-deck .mw-card:not([data-place='gone'])").length, 4, "cards in the deck");
    press(moving.host, "Start");
    moving.clock.advance(60_000);
    press(moving.host, "← Back");
    same(said(moving.host, ".mw-combo"), combination(doc, 2), "the deck turned while a step was shown");
  } finally {
    moving.stop();
  }
  moving.clock.advance(60_000);
});

test("welcome: the opening counts what the document holds, whatever its size", async () => {
  const doc = await served();
  const two = withKits(doc, [doc.kits[2]!.id, doc.kits[0]!.id]);
  const sixteen = withLooks(doc, 16);
  const one = withKits(doc, [doc.kits[3]!.id]);
  const cases: [string, WelcomeDoc, string[]][] = [
    ["two kits", two, ["2 colours", `${doc.looks.length} styles`, `${ways(doc)} layouts`]],
    ["sixteen looks", sixteen, [`${doc.kits.length} colours`, "16 styles", `${ways(doc)} layouts`]],
    ["one kit", one, [`${doc.looks.length} styles`, `${ways(doc)} layouts`]],
  ];
  const totals = new Set<number>();
  for (const [name, d, want] of cases) {
    const w = run(d);
    try {
      same(tally(w.host), want, `${name}: the tally`);
      same(said(w.host, ".mw-combo"), combination(d, 0), `${name}: the front card's number`);
      totals.add(count(d));
    } finally {
      w.stop();
    }
  }
  same(totals.size, 3, "the documents have different numbers of combinations");
});

test("welcome: each step says which pick it is and what is left", async () => {
  const doc = await served();
  const w = run(doc);
  try {
    press(w.host, "Start");
    same(words(heading(w.host)), "Pick the one you like best.", "the prompt");
    same(said(w.host, ".mw-what"), "The same screen, in each colour.", "the colour step's line");
    same(said(w.host, ".mw-count"), "Pick 1 of 3", "the progress at the first step");
    same(pips(w.host), ["current", "", ""], "the marks at the first step");
    same(said(w.host, ".mw-optional"), "", "Optional at the first step");
    same(said(w.host, ".mw-status"), "Pick 3 to continue.", "the status at the first step");
    same(ids(w.host), doc.kits.map((k) => k.id), "the colours offered");
    same(choices(w.host).map((c) => words(c.querySelector(".mw-label"))), doc.kits.map((k) => k.label), "the colours' labels");
    same(choices(w.host).map((c) => words(c.querySelector(".mw-number"))), doc.kits.map((_, i) => String(i + 1)), "the options' numbers");
    ok(button(w.host, "Next →")?.disabled, "Next can be pressed with nothing chosen");
    ok(button(w.host, "No preference"), "no way to pass a colour step");
    ok(!button(w.host, "None of these"), "None of these on a colour step");
    ok(!button(w.host, "Done"), "Done before three picks");
    ok(button(w.host, "I already have an account"), "no way on for someone with an account");
    same(primaries(w.host).length, 1, "primary actions on a step");
    same(w.titles.at(-1), `Pick 1 of 3 · ${doc.brand}`, "the page's title at the first step");

    choices(w.host)[2]!.click();
    same(chosen(w.host), doc.kits[2]!.id, "the option chosen");
    same(said(w.host, ".mw-status"), "2 more to continue.", "the status with the first chosen");
    same(pips(w.host), ["filled", "", ""], "the marks with the first chosen");
    ok(!button(w.host, "Next →")?.disabled, "Next is held with an option chosen");
    press(w.host, "Next →");

    const styles = Math.min(4, doc.looks.length);
    same(said(w.host, ".mw-what"), `The same screen, in ${NUMBER_WORDS[styles]} styles.`, "the first style step's line");
    same(choices(w.host).length, styles, "the styles offered");
    same(said(w.host, ".mw-count"), "Pick 2 of 3", "the progress at the second step");
    same(pips(w.host), ["filled", "current", ""], "the marks at the second step");
    same(said(w.host, ".mw-status"), "2 more to continue.", "the status at the second step");
    ok(button(w.host, "None of these"), "no None of these on a style step");
    ok(!button(w.host, "No preference"), "No preference on a style step");
    choices(w.host)[0]!.click();
    same(said(w.host, ".mw-status"), "1 more to continue.", "the status with the second chosen");
    press(w.host, "Next →");

    same(said(w.host, ".mw-what"), `Your style so far, in ${NUMBER_WORDS[choices(w.host).length]} layouts.`, "the layout step's line");
    same(said(w.host, ".mw-count"), "Pick 3 of 3", "the progress at the third step");
    same(said(w.host, ".mw-status"), "1 more to continue.", "the status at the third step");
    ok(button(w.host, "No preference"), "no way to pass a layout step");
    ok(!button(w.host, "Done"), "Done at the third step");
    choices(w.host)[1]!.click();
    same(said(w.host, ".mw-status"), "That makes three.", "the status with the third chosen");
    same(pips(w.host), ["filled", "filled", "filled"], "the marks with the third chosen");
    press(w.host, "Next →");

    same(words(heading(w.host)), "That’s enough to start.", "the result came by itself after the third pick");
    same(said(w.host, ".mw-line"), `${doc.brand} will draw your screens like this. Keep going if you want it sharper.`, "the result's line");
    same(primaries(w.host).length, 1, "primary actions on the result");
    ok(!button(w.host, "I already have an account"), "the result still offers the way on for someone with an account");
    same(w.titles.at(-1), `That’s enough to start. · ${doc.brand}`, "the page's title at the result");

    press(w.host, "Keep going");
    same(words(heading(w.host)), "Pick the one you like best.", "Keep going goes back to picking");
    same(said(w.host, ".mw-count"), "Pick 4", "the progress at the fourth step");
    same(said(w.host, ".mw-optional"), "Optional", "Optional at the fourth step");
    same(said(w.host, ".mw-status"), "Optional from here. Press Done whenever you like.", "the status at the fourth step");
    ok(button(w.host, "Done"), "no Done at the fourth step");
    ok(!button(w.host, "I already have an account"), "the way on for someone with an account, after three picks");
    choices(w.host)[0]!.click();
    press(w.host, "Done");

    same(words(heading(w.host)), "All set.", "Done goes to the result");
    same(said(w.host, ".mw-line"), `This is how ${doc.brand} will draw your screens.`, "the line after Done");
    same(w.outcomes, [], "ends called before Continue");
    press(w.host, "Continue");
    same(w.outcomes.length, 1, "ends called by Continue");
    const outcome = w.outcomes[0]!;
    ok(outcome.kind === "finished", `the end is ${outcome.kind}`);
    same(outcome.result.picks.map((p) => p.step).slice(0, 3), ["colour", "style", "layout"], "the first three picks");
    same(outcome.result.picks.filter((p) => p.chosen !== null).length, 4, "picks made, Done's choice among them");
    same(outcome.result.kit, doc.kits[2]!.id, "the kit picked");
    button(w.host, "Continue")?.click();
    button(w.host, "← Back")?.click();
    same(w.outcomes.length, 1, "the end is called once");
    same(words(heading(w.host)), "All set.", "nothing moves after the end");
  } finally {
    w.stop();
  }
});

test("welcome: Done with nothing chosen shows what there is so far", async () => {
  const doc = await served();
  const w = run(doc);
  try {
    press(w.host, "Start");
    pick(w.host, 1);
    pick(w.host, 0);
    pick(w.host, 0);
    press(w.host, "Keep going");
    press(w.host, "Done");
    same(words(heading(w.host)), "All set.", "the headline");
    press(w.host, "Continue");
    const outcome = w.outcomes[0]!;
    ok(outcome.kind === "finished", `the end is ${outcome.kind}`);
    same(outcome.result.picks.length, 3, "steps answered");
  } finally {
    w.stop();
  }
});

test("welcome: No preference passes a step, and None of these deals four other looks", async () => {
  const doc = withLooks(await served(), 16);
  const w = run(doc);
  try {
    press(w.host, "Start");
    press(w.host, "No preference");
    same(said(w.host, ".mw-count"), "Pick 1 of 3", "the progress after a pass");
    same(said(w.host, ".mw-status"), "Pick 3 to continue.", "the status after a pass");
    same(said(w.host, ".mw-what"), "The same screen, in four styles.", "the first style step's line");
    const first = ids(w.host);
    same(first.length, 4, "the first deal");
    same(new Set(first).size, 4, "the first deal's looks differ");
    choices(w.host).forEach((c, i) => {
      const look = doc.looks.find((l) => l.id === c.dataset.id)!;
      same(words(c.querySelector(".mw-label")), look.label, `option ${i + 1}'s label`);
      const name = c.getAttribute("aria-label") ?? "";
      ok(name.includes(look.name) && name.includes(look.label), `option ${i + 1} is named "${name}", without the look's name and label`);
    });
    press(w.host, "None of these");
    same(said(w.host, ".mw-what"), "Four different ones.", "the line after None of these");
    const second = ids(w.host);
    same(second.length, 4, "the second deal");
    ok(second.every((id) => !first.includes(id)), `a look came back: ${first} then ${second}`);
    same(said(w.host, ".mw-count"), "Pick 1 of 3", "the progress after None of these");
    pick(w.host, 0);
    same(said(w.host, ".mw-count"), "Pick 2 of 3", "the progress after the first pick");
    same(w.outcomes, [], "ends called");
  } finally {
    w.stop();
  }
});

test("welcome: three passes in a row still end, simply", async () => {
  const doc = withKits(await served(), ["evergreen"]);
  const w = run(doc);
  try {
    press(w.host, "Start");
    same(said(w.host, ".mw-what"), `The same screen, in ${NUMBER_WORDS[Math.min(4, doc.looks.length)]} styles.`, "one kit: the first step is a style");
    for (let i = 0; i < 40 && words(heading(w.host)) === "Pick the one you like best."; i++) {
      press(w.host, button(w.host, "None of these") ? "None of these" : "No preference");
    }
    same(words(heading(w.host)), "A simple start.", "the headline after passing everything");
    same(said(w.host, ".mw-line"), `You can teach ${doc.brand} more any time.`, "the line after passing everything");
    same(w.host.querySelectorAll(".mw-chips li").length, 0, "chips with nothing picked");
    press(w.host, "Continue");
    same(w.outcomes.map((o) => o.kind), ["finished"], "the end");
  } finally {
    w.stop();
  }
});

test("welcome: Back returns to the step before with what was chosen, and the same answer keeps what came after", async () => {
  const doc = await served();
  const w = run(doc);
  try {
    press(w.host, "Start");
    pick(w.host, 3);
    const style = ids(w.host);
    pick(w.host, 1);
    const layout = ids(w.host);
    ok(!button(w.host, "Next →") || button(w.host, "Next →")!.disabled, "a new step starts with an option chosen");

    press(w.host, "← Back");
    same(ids(w.host), style, "the style step again");
    same(chosen(w.host), style[1], "the style chosen before");
    same(said(w.host, ".mw-count"), "Pick 2 of 3", "the progress back at the second step");
    same(said(w.host, ".mw-status"), "1 more to continue.", "the status back at the second step");
    ok(!button(w.host, "Next →")?.disabled, "Next is held though the choice is kept");

    press(w.host, "← Back");
    same(chosen(w.host), doc.kits[3]!.id, "the colour chosen before");
    press(w.host, "Next →");
    same(ids(w.host), style, "the same style step after the same answer");
    same(chosen(w.host), style[1], "its choice still kept");
    press(w.host, "Next →");
    same(ids(w.host), layout, "the same layout step after the same answer");

    press(w.host, "← Back");
    press(w.host, "← Back");
    press(w.host, "← Back");
    same(words(heading(w.host)), "Start with a look you like.", "Back at the first step shows the opening");
    press(w.host, "Start");
    same(ids(w.host), layout, "Start goes on where the person was");

    pick(w.host, 0);
    same(words(heading(w.host)), "That’s enough to start.", "the result");
    press(w.host, "← Back");
    same(ids(w.host), layout, "the result's Back shows the last step");
    same(chosen(w.host), layout[0], "the last step's choice kept");
    same(w.outcomes, [], "ends called");
  } finally {
    w.stop();
  }
});

test("welcome: every step can be answered from the keyboard, and each new view takes the focus to its heading", async () => {
  const doc = await served();
  const w = run(doc);
  try {
    press(w.host, "Start");
    ok(document.activeElement === heading(w.host), "the focus is not on the first step's heading");
    const count = w.host.querySelector(".mw-count")?.closest('[role="status"], [aria-live="polite"]');
    ok(count, "the progress is not announced politely");

    const kits = doc.kits.map((k) => k.id);
    const first = choices(w.host)[0]!;
    first.focus();
    same(chosen(w.host), null, "focus alone chose an option");
    ok(!key(first, "ArrowRight"), "the arrow was left to the page");
    same(chosen(w.host), kits[1], "the option after ArrowRight");
    ok(document.activeElement === choices(w.host)[1], "the focus did not follow ArrowRight");
    key(document.activeElement!, "ArrowDown");
    same(chosen(w.host), kits[2], "the option after ArrowDown");
    key(document.activeElement!, "ArrowLeft");
    key(document.activeElement!, "ArrowUp");
    same(chosen(w.host), kits[0], "the option after ArrowLeft and ArrowUp");
    key(document.activeElement!, "ArrowLeft");
    same(chosen(w.host), kits.at(-1), "ArrowLeft at the first option goes round to the last");
    key(document.activeElement!, "ArrowRight");
    same(chosen(w.host), kits[0], "ArrowRight at the last option goes round to the first");
    same(choices(w.host).filter((c) => c.tabIndex === 0).length, 1, "options in the tab order");

    key(document.activeElement!, "3");
    same(chosen(w.host), kits[2], "the option after the digit 3");
    ok(document.activeElement === choices(w.host)[2], "the focus did not follow the digit");
    key(document.activeElement!, "9");
    same(chosen(w.host), kits[2], "a digit past the last option chose something");
    key(document.activeElement!, "Enter");
    same(said(w.host, ".mw-count"), "Pick 2 of 3", "Enter on the chosen option is Next");
    ok(document.activeElement === heading(w.host), "the focus is not on the second step's heading");

    const second = choices(w.host)[1]!;
    second.focus();
    key(second, "Enter");
    same(chosen(w.host), second.dataset.id, "Enter on an option not chosen chooses it");
    same(said(w.host, ".mw-count"), "Pick 2 of 3", "Enter on an option not chosen moved on");
    key(document.activeElement!, "Enter");
    same(said(w.host, ".mw-count"), "Pick 3 of 3", "Enter again is Next");

    key(heading(w.host)!, "2");
    key(document.activeElement!, "Enter");
    same(words(heading(w.host)), "That’s enough to start.", "the result by keys alone");
    ok(document.activeElement === heading(w.host), "the focus is not on the result's heading");
    press(w.host, "← Back");
    ok(document.activeElement === heading(w.host), "the focus is not on the heading after Back");
  } finally {
    w.stop();
  }
});

test("welcome: Look closer shows one option large, and Escape leaves it", async () => {
  const doc = await served();
  const w = run(doc);
  try {
    press(w.host, "Start");
    const n = doc.kits.length;
    same(closers(w.host).length, n, "Look closer buttons");
    same(closers(w.host).filter((b) => b.tabIndex === 0).length, 1, "Look closer buttons in the tab order");
    closers(w.host)[1]!.click();
    await settled();
    same(said(w.host, ".mw-place"), `2 of ${n}`, "which option is shown");
    same(said(w.host, ".mw-closer-label"), doc.kits[1]!.label, "the option's label");
    ok(document.activeElement === w.host.querySelector(".mw-closer-label"), "the focus is not on the option looked at");
    same(choices(w.host).length, 0, "the options are still shown beside it");
    ok(button(w.host, "See them side by side") && button(w.host, "Pick this one"), "the closer view's two actions");
    ok(!button(w.host, "Next →"), "Next while looking closer");
    same(primaries(w.host).length, 1, "primary actions while looking closer");
    same(w.host.querySelectorAll(".mw-closer .mw-screen[data-look]").length, 1, "screens shown large");

    press(w.host, "›");
    same(said(w.host, ".mw-place"), `3 of ${n}`, "after ›");
    key(document.activeElement!, "ArrowLeft");
    same(said(w.host, ".mw-place"), `2 of ${n}`, "after ArrowLeft");
    press(w.host, "‹");
    press(w.host, "‹");
    same(said(w.host, ".mw-place"), `${n} of ${n}`, "‹ at the first goes round to the last");
    key(document.activeElement!, "ArrowRight");
    same(said(w.host, ".mw-place"), `1 of ${n}`, "ArrowRight at the last goes round to the first");

    key(document.activeElement!, "Escape");
    same(choices(w.host).length, n, "Escape shows the options again");
    same(chosen(w.host), null, "Escape chose an option");
    ok(document.activeElement === closers(w.host)[0], "the focus is not back on the option's Look closer");

    closers(w.host)[4]!.click();
    press(w.host, "See them side by side");
    same(choices(w.host).length, n, "See them side by side shows the options again");
    same(chosen(w.host), null, "See them side by side chose an option");

    closers(w.host)[4]!.click();
    press(w.host, "Pick this one");
    same(chosen(w.host), doc.kits[4]!.id, "Pick this one chooses it");
    ok(document.activeElement === choices(w.host)[4], "the focus is not on the option picked");
    same(said(w.host, ".mw-status"), "2 more to continue.", "the status after Pick this one");
    ok(!button(w.host, "Next →")?.disabled, "Next is held after Pick this one");
  } finally {
    w.stop();
  }
});

test("welcome: every option is a real screen, drawn by the way handed in, that nobody can use", async () => {
  const doc = await served();
  const mounts: Mounted[] = [];
  const w = run(doc, { way: listening(mounts) });
  /** Checks the step's options against the screens mounted for them, and gives each option's screen. */
  const check = (what: string): Mounted[] => {
    const options = choices(w.host);
    ok(options.length >= 2, `${what}: ${options.length} options`);
    same(mounts.length, options.length, `${what}: screens mounted`);
    return options.map((o, i) => {
      const name = `${what}, option ${i + 1}`;
      const picture = o.closest(".mw-option")?.querySelector<HTMLElement>(".mw-shot");
      ok(picture, `${name}: no picture`);
      same(picture.getAttribute("aria-hidden"), "true", `${name}: the picture's aria-hidden`);
      const m = mounts.find((x) => picture.contains(x.host));
      ok(m, `${name}: no screen was mounted in its picture`);
      same([m.inert, m.mode], [true, "light"], `${name}: drawn inert, in the mode`);
      ok(m.host.inert, `${name}: its host is not inert`);
      same(m.host.dataset.look, m.view.look.id, `${name}: the look its host carries`);
      ok(m.host.querySelector("[data-role]"), `${name}: nothing is drawn in it`);
      for (const el of m.host.querySelectorAll<HTMLElement>("a[href], button, input, select, textarea, [tabindex]")) {
        el.focus();
        ok(document.activeElement !== el, `${name}: ${el.tagName} in it took the focus`);
      }
      ok((o.getAttribute("aria-label") ?? words(o.querySelector(".mw-label"))).length > 0, `${name}: the option has no name`);
      ok(!o.contains(m.host), `${name}: the screen is inside the control`);
      return m;
    });
  };
  try {
    await settled();
    mounts.length = 0;
    press(w.host, "Start");
    await settled();
    const signin = doc.kinds.find((k) => k.id === "signin")!;
    check("colour").forEach((m, i) => {
      same([m.view.brand.kit, m.view.look.id, m.view.density], [doc.kits[i]!.id, doc.looks[0]!.id, "normal"], `colour ${i + 1}`);
      same(m.view.colours, doc.colours[doc.looks[0]!.id]![doc.kits[i]!.id], `colour ${i + 1}'s colours`);
      same(m.view.brand, { name: doc.kits[i]!.name, kit: doc.kits[i]!.id, label: doc.kits[i]!.label, mark: doc.kits[i]!.mark, markDark: doc.kits[i]!.markDark }, `colour ${i + 1}'s brand`);
      same(m.view.arrangement, signin.ways[0]!.arrangement, `colour ${i + 1}'s layout`);
      same(m.view.contents, signin.contents, `colour ${i + 1}'s contents`);
    });

    mounts.length = 0;
    pick(w.host, 5);
    await settled();
    const looks = ids(w.host);
    check("style").forEach((m, i) => {
      same([m.view.look.id, m.view.brand.kit], [looks[i], doc.kits[5]!.id], `style ${i + 1}`);
      same(m.view.look, doc.looks.find((l) => l.id === looks[i])!.values, `style ${i + 1}'s values`);
    });
    same(new Set(w.skins).size, doc.looks.length, "looks whose skin was asked for");

    mounts.length = 0;
    pick(w.host, 0);
    await settled();
    const offered = ids(w.host);
    const drawn = check("layout");
    const kind = doc.kinds.find((k) => k.contents.screen === drawn[0]!.view.screen)!;
    drawn.forEach((m, i) => {
      same(m.view.arrangement, kind.ways.find((x) => x.id === offered[i])!.arrangement, `layout ${i + 1}`);
      same([m.view.look.id, m.view.brand.kit, m.step], [looks[0], doc.kits[5]!.id, kind.state.step], `layout ${i + 1}'s look, kit and step`);
    });
  } finally {
    w.stop();
  }
});

test("welcome: an example waits for its look's skin, and three seconds at most", async () => {
  const doc = await served();
  const mounts: Mounted[] = [];
  const waiting: (() => void)[] = [];
  const w = run(doc, {
    way: listening(mounts),
    wearSkin: () => new Promise<void>((resolve) => waiting.push(resolve)),
  });
  try {
    await settled();
    same(mounts.length, 0, "screens drawn before any skin is worn");
    ok(button(w.host, "Start"), "the opening waits for the skins");
    waiting.forEach((worn) => worn());
    await settled();
    same(mounts.length, 4, "the deck's screens once the skins are worn");
    mounts.length = 0;
    waiting.length = 0;
    press(w.host, "Start");
    await settled();
    same(choices(w.host).length, doc.kits.length, "the step is held for its skins");
    w.clock.advance(2_999);
    await settled();
    same(mounts.length, doc.kits.length, "a look whose skin was worn before is drawn at once");
  } finally {
    w.stop();
  }
  const slow: Mounted[] = [];
  const never = run(doc, { way: listening(slow), wearSkin: () => new Promise<void>(() => {}) });
  try {
    await settled();
    never.clock.advance(2_999);
    await settled();
    same(slow.length, 0, "screens drawn before three seconds, with no skin worn");
    never.clock.advance(1);
    await settled();
    same(slow.length, 4, "screens drawn at three seconds, skin or no skin");
  } finally {
    never.stop();
  }
});

test("welcome: choosing a colour tints the frame at once, and the brand's mark follows the mode", async () => {
  const doc = await served();
  const first = doc.looks[0]!.id;
  for (const mode of ["light", "dark"] as const) {
    const w = run(doc, { mode });
    try {
      const frame = w.host.firstElementChild as HTMLElement;
      const fill = (text: string) => hex(parseColour(getComputedStyle(button(w.host, text)!).backgroundColor)!);
      const marks = () =>
        [...w.host.querySelectorAll<HTMLImageElement>("header img")].filter((i) => i.checkVisibility()).map((i) => i.getAttribute("src"));
      const markOf = (kit: number) => (mode === "dark" ? doc.kits[kit]!.markDark : doc.kits[kit]!.mark);
      const accentOf = (kit: number) => doc.colours[first]![doc.kits[kit]!.id]![mode].accent.toUpperCase();
      same(frame.dataset.mode, mode, `${mode}: the frame's mode`);
      same(fill("Start"), accentOf(0), `${mode}: the accent at the start`);
      same(marks(), [markOf(0)], `${mode}: the mark at the start`);
      press(w.host, "Start");
      choices(w.host)[5]!.click();
      same(fill("Next →"), accentOf(5), `${mode}: the accent with a colour chosen`);
      same(marks(), [markOf(5)], `${mode}: the mark with a colour chosen`);
      choices(w.host)[1]!.click();
      same(fill("Next →"), accentOf(1), `${mode}: the accent with another colour chosen`);
      press(w.host, "Next →");
      same(fill("Next →") !== "", true, `${mode}: Next on the next step`);
      choices(w.host)[0]!.click();
      same(fill("Next →"), accentOf(1), `${mode}: the accent after the colour is picked`);
      same(marks(), [markOf(1)], `${mode}: the mark after the colour is picked`);
      press(w.host, "← Back");
      press(w.host, "← Back");
      same(fill("Start"), accentOf(1), `${mode}: the accent back at the opening`);
    } finally {
      w.stop();
    }
  }
});

test("welcome: the result shows three screens, sign-in first, and says where each comes from", async () => {
  const doc = await served();
  const mounts: Mounted[] = [];
  const w = run(doc, { way: listening(mounts) });
  try {
    press(w.host, "Start");
    pick(w.host, 4);
    await settled();
    mounts.length = 0;
    pick(w.host, 0);
    await settled();
    const asked = doc.kinds.find((k) => k.contents.screen === mounts[0]!.view.screen)!;
    mounts.length = 0;
    pick(w.host, 1);
    await settled();

    const figures = [...w.host.querySelectorAll<HTMLElement>(".mw-screens figure")];
    same(figures.length, 3, "screens on the result");
    same(mounts.length, 3, "screens mounted on the result");
    const shown = figures.map((f) => {
      const m = mounts.find((x) => f.contains(x.host));
      ok(m, "a figure holds no screen");
      same(f.querySelector(".mw-shot")?.getAttribute("aria-hidden"), "true", "the screen's aria-hidden");
      ok(m.host.inert && m.inert, "a screen on the result can be used");
      return { kind: doc.kinds.find((k) => k.contents.screen === m.view.screen)!, m, way: words(f.querySelector(".mw-way")), source: words(f.querySelector(".mw-source")) };
    });
    same(shown[0]!.kind.id, "signin", "the first screen");
    same(new Set(shown.map((s) => s.kind.id)).size, 3, "kinds shown");
    ok(shown.slice(1).some((s) => s.kind.group !== shown[0]!.kind.group), "no screen of another group");

    const listed = [...w.host.querySelectorAll(".mw-chips li")].map(words);
    const yours = said(w.host, ".mw-yours");
    ok(button(w.host, "Keep going"), "no Keep going though a step is left");
    press(w.host, "Continue");
    const outcome = w.outcomes[0]!;
    ok(outcome.kind === "finished", `the end is ${outcome.kind}`);
    const r = outcome.result;
    same([r.kit, r.density], [doc.kits[4]!.id, "normal"], "the result's kit and room");
    for (const s of shown) {
      const way = s.kind.ways.find((x) => x.id === r.ways[s.kind.id])!;
      same(s.way, way.label, `${s.kind.id}: the layout's label`);
      same(s.m.view.arrangement, way.arrangement, `${s.kind.id}: the layout drawn`);
      same([s.m.view.look.id, s.m.view.brand.kit, s.m.view.density], [r.look, r.kit, r.density], `${s.kind.id}: the look, kit and room drawn`);
      ok(["Your pick", "From your picks", "In your style"].includes(s.source), `${s.kind.id}: the source reads "${s.source}"`);
      same(s.source === "Your pick", r.taste.ways[s.kind.id] !== undefined, `${s.kind.id}: Your pick only for a layout the person picked`);
    }
    if (shown.some((s) => s.kind === asked)) same(shown.find((s) => s.kind === asked)!.source, "Your pick", "the kind asked about");
    same(listed, r.chips.map((c) => c.label), "the chips");
    ok(listed.length >= 2, `chips: ${listed}`);
    same(yours, `Yours is combination ${grouped(r.number)} of ${grouped(count(doc))}. Change it any time.`, "the combination's number");
  } finally {
    w.stop();
  }
});

test("welcome: the result says From your picks only under a kind whose ways the picks tell apart", async () => {
  // Keep the seeded answer sequence on the original deck so its fifth
  // choice remains the same form layout as the catalogue grows.
  const original = await served();
  const doc = withLooks({...original, kits:original.kits.slice(0,7)},16);
  /** Each screen's kind and the words under it, on the result after these answers. */
  const sources = (answers: number[]): Record<string, string> => {
    const w = run(doc, { from: { answers, view: "result" } });
    try {
      return Object.fromEntries(
        [...w.host.querySelectorAll(".mw-screens figcaption")].map((f) => {
          const kind = doc.kinds.find((k) => words(f).startsWith(`${k.name}:`));
          ok(kind, `no kind for the caption "${words(f)}"`);
          return [kind.id, words(f.querySelector(".mw-source"))];
        }),
      );
    } finally {
      w.stop();
    }
  };
  // The result shows the sign-in, a kind of each other group, and so counters
  // and charts, the one kind of its group.
  // The third step is the list's layout: it tells how a collection is shown,
  // which every way of the sign-in, the thing and the counters shows alike.
  same(sources([3, 1, 1]), { signin: "In your style", detail: "In your style", figures: "In your style" }, "after the list's layout");
  // The fifth is the form's: beside the brand, it tells the sign-in's ways
  // and the thing's apart, and not the counters', which all sit under a bar
  // and differ only in how the figures are drawn.
  same(sources([3, 1, 1, 1, 2]), { signin: "From your picks", detail: "From your picks", figures: "In your style" }, "after the form's layout, beside the brand");
});

test("welcome: I already have an account ends it from the opening and from a step", async () => {
  const doc = await served();
  const opening = run(doc);
  try {
    press(opening.host, "I already have an account");
    same(opening.outcomes, [{ kind: "known" }], "the end from the opening");
  } finally {
    opening.stop();
  }
  const step = run(doc);
  try {
    press(step.host, "Start");
    choices(step.host)[1]!.click();
    press(step.host, "I already have an account");
    same(step.outcomes, [{ kind: "known" }], "the end from a step");
  } finally {
    step.stop();
  }
});

test("welcome: a later visit is a check-in of three picks, with no opening", async () => {
  const doc = await served();
  const known = knownIn(doc);
  const mounts: Mounted[] = [];
  const w = run(doc, { later: known, way: listening(mounts) });
  try {
    await settled();
    same(words(heading(w.host)), "Pick the one you like best.", "a later visit starts at a step");
    same(said(w.host, ".mw-count"), "Check-in: pick 1 of 3", "the progress");
    same(said(w.host, ".mw-status"), "3 more and it is done.", "the status");
    ok(button(w.host, "Not now"), "no Not now");
    ok(!button(w.host, "I already have an account"), "the way on for someone with an account, on a later visit");
    ok(!button(w.host, "Done"), "Done on a later visit");
    ok(!button(w.host, "← Back"), "Back at a later visit's first step");
    ok(mounts.length > 0 && mounts.every((m) => m.view.look.id === known.look && m.view.brand.kit === known.kit), "the examples are not in the look and kit known");
    const frame = w.host.firstElementChild as HTMLElement;
    same(frame.style.getPropertyValue("--mi-l-accent"), doc.colours[doc.looks[0]!.id]![known.kit]!.light.accent, "the frame's accent");

    choices(w.host)[0]!.click();
    same(said(w.host, ".mw-status"), "2 more and it is done.", "the status with the first chosen");
    press(w.host, "Next →");
    same(said(w.host, ".mw-count"), "Check-in: pick 2 of 3", "the progress at the second step");
    ok(button(w.host, "← Back"), "no Back at the second step");
    pick(w.host, 0);
    same(said(w.host, ".mw-count"), "Check-in: pick 3 of 3", "the progress at the third step");
    same(said(w.host, ".mw-status"), "1 more and it is done.", "the status at the third step");
    choices(w.host)[0]!.click();
    same(said(w.host, ".mw-status"), "That is the last one.", "the status with the third chosen");
    press(w.host, "Next →");

    same(words(heading(w.host)), "Updated.", "the headline");
    same(said(w.host, ".mw-line"), "From now on, your screens follow these picks.", "the line");
    ok(!button(w.host, "Keep going"), "Keep going on a later visit");
    ok(!button(w.host, "Continue"), "Continue on a later visit");
    press(w.host, "Back to home");
    const outcome = w.outcomes[0]!;
    ok(outcome.kind === "finished", `the end is ${outcome.kind}`);
    same([outcome.result.kit, outcome.result.look], [known.kit, known.look], "the kit and look stay the ones known");
    same(outcome.result.picks.map((p) => p.step), ["layout", "layout", "layout"], "the picks");
  } finally {
    w.stop();
  }
  const put = run(doc, { later: known });
  try {
    press(put.host, "Not now");
    same(put.outcomes, [{ kind: "notNow" }], "the end after Not now");
  } finally {
    put.stop();
  }
});

test("welcome: it can begin at any step, as the developer gallery asks", async () => {
  const doc = await served();
  const step = run(doc, { from: { answers: [3, 1], view: "pick", select: 2 } });
  try {
    same(said(step.host, ".mw-count"), "Pick 3 of 3", "the step it begins at");
    same(chosen(step.host), ids(step.host)[1], "the option chosen");
    press(step.host, "← Back");
    press(step.host, "← Back");
    same(chosen(step.host), doc.kits[2]!.id, "the first answer");
  } finally {
    step.stop();
  }
  const passed = run(doc, { from: { answers: [null, 1], view: "pick" } });
  try {
    same(said(passed.host, ".mw-count"), "Pick 2 of 3", "the step after a pass and a pick");
  } finally {
    passed.stop();
  }
  const closer = run(doc, { from: { answers: [3], view: "closer", option: 2 } });
  try {
    same(said(closer.host, ".mw-place"), `2 of ${Math.min(4, doc.looks.length)}`, "the option looked at closer");
  } finally {
    closer.stop();
  }
  const result = run(doc, { from: { answers: [3, 1, 1], view: "result" } });
  try {
    same(words(heading(result.host)), "That’s enough to start.", "the result");
  } finally {
    result.stop();
  }
  const early = run(doc, { from: { answers: [3, 1, 1], view: "opening" } });
  try {
    same(words(heading(early.host)), "Start with a look you like.", "the opening");
  } finally {
    early.stop();
  }
});

test("welcome: the deck's front card is a screen with much on it, not the sign-in: counters and charts, drawn whole", async () => {
  const doc = await served();
  // Counters and charts' sample holds the most: three periods of counters
  // and series. (Before they joined, the list's six projects did.)
  const figures = doc.kinds.find((k) => k.id === "figures")!;
  for (let seed = 1; seed <= 12; seed++) same(card(doc, seed, 0).kind, figures.id, `seed ${seed}: the front card's kind`);
  same(new Set([0, 1, 2, 3].map((i) => card(doc, 7, i).kind)).size, 4, "kinds in the first four cards");
  const mounts: Mounted[] = [];
  const w = run(doc, { way: listening(mounts) });
  try {
    await settled();
    const front = w.host.querySelector<HTMLElement>('.mw-card[data-place="0"]');
    ok(front, "no front card");
    const m = mounts.find((x) => front.contains(x.host));
    same(m?.view.screen, figures.contents.screen, "the front card's screen");
    await piecesSettled(front);
    ok(front.querySelector(".mi-piece:not([aria-busy]) .mi-figures .mi-chart"), "the front card's counters and charts are not drawn");
    // At the list's width, or wider as far as its piece needs to be shown whole.
    const laid = parseFloat(front.querySelector<HTMLElement>(".mw-shot")?.style.getPropertyValue("--mw-canvas") ?? "");
    ok(laid >= 1200, `the front card is laid out at ${laid} pixels, under the list's width`);
  } finally {
    w.stop();
  }
});

test("welcome: a narrow screen is laid out narrower, every example fades at its foot, and a box has its size before its screen", async () => {
  const doc = await served();
  const narrow = (id: string) => doc.kinds.find((k) => k.id === id)!.ways.every((x) => x.traits.includes("width=narrow"));
  same(["signin", "form", "detail", "list", "figures"].map(narrow), [true, true, false, false, false], "the kinds whose ways are narrow");
  // A list, or a piece such as a chart, is laid out at the list's width, so it is drawn at a size it reads at.
  const canvas: Record<string, number> = { signin: 720, form: 720, detail: 960, list: 1200, figures: 1200 };
  const mounts: Mounted[] = [];
  const w = run(doc, { way: listening(mounts), wearSkin: () => new Promise<void>(() => {}), from: { answers: [3, 1, 1], view: "result" } });
  try {
    const boxes = [...w.host.querySelectorAll<HTMLElement>(".mw-screens .mw-shot")];
    same(boxes.length, 3, "boxes on the result");
    await settled();
    same(mounts.length, 0, "screens drawn before their skin");
    const before = boxes.map((b) => b.getBoundingClientRect());
    for (const r of before) ok(r.width > 0 && Math.abs(r.height - (r.width * 10) / 16) < 1, `a box of ${r.width} by ${r.height} before its screen`);
    w.clock.advance(3_000);
    await settled();
    same(mounts.length, 3, "screens drawn at three seconds");
    same(boxes.map((b) => b.getBoundingClientRect().height), before.map((r) => r.height), "the boxes' heights once their screens are in");
    for (const m of mounts) {
      const kind = doc.kinds.find((k) => k.contents.screen === m.view.screen)!;
      const box = m.host.closest<HTMLElement>(".mw-shot")!;
      const laid = parseFloat(box.style.getPropertyValue("--mw-canvas"));
      // A screen with a piece starts at the list's width, and is laid out wider as far as its piece needs.
      if (m.host.querySelector(".mi-piece")) ok(laid >= canvas[kind.id]!, `${kind.id}: laid out at ${laid} pixels, under ${canvas[kind.id]}`);
      else same(laid, canvas[kind.id], `${kind.id}: the width it is laid out at`);
      same(m.host.offsetWidth, laid, `${kind.id}: the screen's width`);
      ok(getComputedStyle(m.host).maskImage.includes("linear-gradient"), `${kind.id}: its foot does not fade: ${getComputedStyle(m.host).maskImage}`);
    }
  } finally {
    w.stop();
  }
  const listed: Mounted[] = [];
  const layouts = run(doc, { way: listening(listed), from: { answers: [3, 1], view: "pick" } });
  try {
    await settled();
    ok(listed.length > 0 && listed.every((m) => m.view.screen === "example/list" && m.host.offsetWidth === 1200), "a list is not laid out at 1,200 pixels");
  } finally {
    layouts.stop();
  }
});

test("welcome: choosing an option dims none of the others", async () => {
  const doc = await served();
  const w = run(doc);
  try {
    press(w.host, "Start");
    choices(w.host)[1]!.click();
    await settled();
    const pictures = [...w.host.querySelectorAll<HTMLElement>(".mw-option .mw-shot")];
    same(pictures.length, doc.kits.length, "pictures");
    same(pictures.map((p) => getComputedStyle(p).opacity), pictures.map(() => "1"), "the pictures' opacity with one chosen");
  } finally {
    w.stop();
  }
});

test("welcome: an option the document cannot draw is reported and left out, never drawn as another", async () => {
  const doc = await served();
  // The rules deal every kit on the colour step; this one has no colours in the first look.
  const first = doc.looks[0]!.id;
  const missing = doc.kits[3]!;
  delete doc.colours[first]![missing.id];
  const shown = doc.kits.filter((k) => k !== missing);
  const errors: string[] = [];
  const seen = (e: ErrorEvent) => {
    errors.push(e.message);
    e.preventDefault();
  };
  window.addEventListener("error", seen);
  const mounts: Mounted[] = [];
  const w = run(doc, { way: listening(mounts), from: { view: "pick" } });
  try {
    await settled();
    same(ids(w.host), shown.map((k) => k.id), "the colours offered");
    same(mounts.map((m) => m.view.brand.kit), shown.map((k) => k.id), "the screens drawn");
    same(errors.length, 1, `errors reported: ${errors}`);
    ok(errors[0]!.includes(missing.id), `the report does not name the kit: ${errors[0]}`);
    same(said(w.host, ".mw-what"), "The same screen, in each colour.", "the line");
    key(w.host.querySelector(".mw-options")!, "4");
    same(chosen(w.host), shown[3]!.id, "the colour the key 4 chooses");
    press(w.host, "Next →");
    same(said(w.host, ".mw-count"), "Pick 2 of 3", "the step after");
  } finally {
    window.removeEventListener("error", seen);
    w.stop();
  }
  // A way the document lacks has no example: never the kind's first way.
  same(viewOf(doc, { kind: "list", way: "gone", look: first, kit: doc.kits[0]!.id, density: "normal" }), null, "the example of a way the document lacks");
  ok(viewOf(doc, { kind: "list", way: "rows", look: first, kit: doc.kits[0]!.id, density: "normal" }), "the example of a way it has");
});

/**
 * A first visit that comes to a step of the kind asking what: the seed and
 * the answers, each the first option, that bring it there; null when no seed
 * of the first hundred does.
 */
function reach(doc: WelcomeDoc, kind: string, what: Step["what"]): { seed: number; answers: number[] } | null {
  for (let seed = 7; seed < 107; seed++) {
    let v = begin(doc, seed);
    const answers: number[] = [];
    for (let s = next(v); s; s = next(v)) {
      if (s.kind === kind && s.what === what) return { seed, answers };
      answers.push(1);
      v = answer(v, s.options[0]!.id);
    }
  }
  return null;
}

/** The screens drawn in the host whose pieces are all drawn: none waits for the bundle, none is busy. */
const whole = (host: HTMLElement) => [...host.querySelectorAll<HTMLElement>(".mw-screen")].filter((s) => s.querySelector(".mi-piece") && !s.querySelector(".mi-piece[aria-busy]") && !s.matches("[data-pieces]"));

test("welcome: a layout step shows counters and charts in their four ways, each drawn whole, at the list's width or wider", async () => {
  const doc = await served();
  const figures = doc.kinds.find((k) => k.id === "figures")!;
  const to = reach(doc, "figures", "layout");
  ok(to, "no first visit comes to the layout of counters and charts");
  const mounts: Mounted[] = [];
  const w = run(doc, { seed: to.seed, way: listening(mounts), from: { answers: to.answers, view: "pick" } });
  try {
    await settled();
    same(said(w.host, ".mw-what"), `Your style so far, in ${NUMBER_WORDS[4]} layouts.`, "the line");
    same([...ids(w.host)].sort(), figures.ways.map((x) => x.id).sort(), "the options: the four ways of counters and charts");
    same(mounts.length, 4, "screens drawn");
    const options = [...w.host.querySelectorAll<HTMLElement>(".mw-option")];
    options.forEach((o, i) => {
      const id = choices(w.host)[i]!.dataset.id;
      const m = mounts.find((x) => o.contains(x.host));
      ok(m, `the option ${id} holds no screen`);
      same(m.view.screen, figures.contents.screen, `${id}: the screen`);
      same(m.view.arrangement, figures.ways.find((x) => x.id === id)!.arrangement, `${id}: the way drawn`);
      ok(m.host.offsetWidth >= 1200, `${id}: laid out at ${m.host.offsetWidth} pixels, under the list's width`);
    });
    await piecesSettled(w.host);
    same(whole(w.host).length, 4, "screens whose counters and charts are drawn");
  } finally {
    w.stop();
  }
});

test("welcome: a style step can show counters and charts, in four styles", async () => {
  const doc = await served();
  const to = reach(doc, "figures", "style");
  ok(to, "no first visit comes to a style step on counters and charts");
  const mounts: Mounted[] = [];
  const w = run(doc, { seed: to.seed, way: listening(mounts), from: { answers: to.answers, view: "pick" } });
  try {
    await settled();
    same(choices(w.host).length, 4, "styles offered");
    same(mounts.map((m) => m.view.screen), mounts.map(() => "example/figures"), "the screens drawn");
    same(new Set(mounts.map((m) => m.view.look.id)).size, 4, "looks drawn");
    await piecesSettled(w.host);
    same(whole(w.host).length, 4, "screens whose counters and charts are drawn");
  } finally {
    w.stop();
  }
});

test("welcome: an example with a piece waits for the pieces' bundle as for its skin, three seconds at most, and nothing waits for ever", async () => {
  const doc = await served();
  const to = reach(doc, "figures", "layout");
  ok(to, "no first visit comes to the layout of counters and charts");
  // The bundle comes after a while.
  let asked = 0;
  let come = () => {};
  const mounts: Mounted[] = [];
  const w = run(doc, {
    seed: to.seed,
    way: listening(mounts),
    pieces: () => {
      asked++;
      return new Promise<void>((resolve) => (come = resolve));
    },
    from: { answers: to.answers, view: "pick" },
  });
  try {
    await settled();
    same(asked, 1, "the pieces' bundle asked for with the skins, once");
    same(choices(w.host).length, 4, "the step's options, before the bundle came");
    same(w.host.querySelectorAll(".mw-option .mw-shot").length, 4, "the step's boxes, before the bundle came");
    same(mounts.length, 0, "screens with a piece drawn before the bundle came");
    w.clock.advance(2_000);
    await settled();
    same(mounts.length, 0, "screens with a piece drawn two seconds on, the bundle not come");
    come();
    await settled();
    same(mounts.length, 4, "screens drawn once the bundle came");
  } finally {
    w.stop();
  }
  // The bundle never comes: at three seconds the screens are drawn anyway.
  const late: Mounted[] = [];
  const never = run(doc, { seed: to.seed, way: listening(late), pieces: () => new Promise<void>(() => {}), from: { answers: to.answers, view: "pick" } });
  try {
    await settled();
    never.clock.advance(2_999);
    await settled();
    same(late.length, 0, "screens drawn before three seconds, with no bundle");
    never.clock.advance(1);
    await settled();
    same(late.length, 4, "screens drawn at three seconds, bundle or no bundle");
    await piecesSettled(never.host);
    same(never.host.querySelectorAll(".mi-piece[aria-busy], [data-pieces]").length, 0, "a piece still waiting");
  } finally {
    never.stop();
  }
  // On a view of several kinds, those with no piece are drawn at once; the one with a piece waits.
  const mixed: Mounted[] = [];
  const result = run(doc, { way: listening(mixed), pieces: () => new Promise<void>(() => {}), from: { answers: [3, 1, 1], view: "result" } });
  try {
    await settled();
    const shown = [...result.host.querySelectorAll(".mw-screens figcaption")].map((f) => doc.kinds.find((k) => words(f).startsWith(`${k.name}:`))?.id);
    ok(shown.includes("figures"), `the result shows ${shown}`);
    same(mixed.map((m) => m.view.screen).sort(), shown.filter((k) => k !== "figures").map((k) => `${k === "signin" ? "identity/sign-in" : `example/${k}`}`).sort(), "screens drawn at once");
    result.clock.advance(3_000);
    await settled();
    same(mixed.length, 3, "screens drawn at three seconds");
  } finally {
    result.stop();
  }
  // A document with no piece never asks for the bundle.
  let none = 0;
  const plain = { ...doc, kinds: doc.kinds.filter((k) => k.id !== "figures") };
  const bare = run(plain, { pieces: () => (none++, Promise.resolve()) });
  try {
    await settled();
    same(none, 0, "the pieces' bundle asked for by a document with no piece");
  } finally {
    bare.stop();
  }
});

test("welcome: the result draws counters and charts, whole, beside the sign-in", async () => {
  const doc = await served();
  const mounts: Mounted[] = [];
  const w = run(doc, { way: listening(mounts), from: { answers: [3, 1, 1], view: "result" } });
  try {
    await settled();
    const figure = [...w.host.querySelectorAll<HTMLElement>(".mw-screens figure")].find((f) => words(f.querySelector("figcaption")).startsWith("Counters and charts:"));
    ok(figure, "the result shows no counters and charts");
    const m = mounts.find((x) => figure.contains(x.host));
    ok(m, "the result's counters and charts hold no screen");
    same(m.view.screen, "example/figures", "the screen");
    await piecesSettled(figure);
    same(whole(figure).length, 1, "the result's counters and charts drawn whole");
    ok(figure.querySelector(".mi-figures .mi-chart"), "no chart on the result");
  } finally {
    w.stop();
  }
});

/** The looks every frame is checked in, one of each of three families: plain, soft and strong. */
const FRAMED = ["quiet", "paper", "swiss"];

/**
 * Plays first visits of seeds from 1, picking the look at a style step that
 * offers it and the first option at any other step, to the first step on
 * counters and charts with an example in the look: the seed, the answers and
 * that example's option, from 1; null when no seed of the first 300 comes
 * there.
 */
function figuresIn(doc: WelcomeDoc, look: string, applied?: Applied): { seed: number; answers: number[]; option: number } | null {
  for (let seed = 1; seed <= 300; seed++) {
    let v = begin(doc, seed, applied);
    const answers: number[] = [];
    for (let s = next(v); s; s = next(v)) {
      const at = s.options.findIndex((o) => o.look === look);
      if (s.kind === "figures" && at >= 0) return { seed, answers, option: at + 1 };
      const i = s.what === "style" && at >= 0 ? at : 0;
      answers.push(i + 1);
      v = answer(v, s.options[i]!.id);
    }
  }
  return null;
}

/** As figuresIn, to the first answers after which the result is in the look; null when no seed of the first 300 comes there. */
function resultIn(doc: WelcomeDoc, look: string): { seed: number; answers: number[] } | null {
  for (let seed = 1; seed <= 300; seed++) {
    let v = begin(doc, seed);
    const answers: number[] = [];
    for (let s = next(v); s; s = next(v)) {
      const at = s.options.findIndex((o) => o.look === look);
      const i = s.what === "style" && at >= 0 ? at : 0;
      answers.push(i + 1);
      v = answer(v, s.options[i]!.id);
      if (answers.length >= NEED && result(v).look === look) return { seed, answers };
    }
  }
  return null;
}

/**
 * Each example in the frames the selector finds that has a piece: the look
 * it is drawn in, the foot of its lowest piece, and how far down its frame
 * shows it clear of the fade at the frame's foot, both in pixels from the
 * frame's top.
 */
function feet(host: HTMLElement, selector: string): { look: string; foot: number; clear: number }[] {
  return [...host.querySelectorAll<HTMLElement>(selector)].flatMap((frame) => {
    const screen = frame.querySelector<HTMLElement>(":scope > .mw-screen");
    const pieces = [...(screen?.querySelectorAll<HTMLElement>(".mi-piece") ?? [])];
    if (!screen || !pieces.length) return [];
    const box = frame.getBoundingClientRect();
    const drawn = screen.getBoundingClientRect();
    // Where the fade starts: the first stop of the screen's mask, as the stylesheet sets it.
    const stop = Number(/(\d+(?:\.\d+)?)%/.exec(getComputedStyle(screen).maskImage)?.[1] ?? 100) / 100;
    return [{
      look: screen.dataset.look ?? "",
      foot: Math.max(...pieces.map((p) => p.getBoundingClientRect().bottom)) - box.top,
      clear: Math.min(drawn.top + drawn.height * stop, box.bottom) - box.top,
    }];
  });
}

/** Waits for the page to draw n times. */
async function painted(n: number): Promise<void> {
  for (let i = 0; i < n; i++) await new Promise((resolve) => requestAnimationFrame(resolve));
}

test("welcome: every frame shows a piece whole, its foot above the fade, in three looks, at 1280 and 390, light and dark", async () => {
  const doc = await served();
  const kit = doc.kits[1]!.id;
  const skins = (id: string) => wearSkin(doc.looks.find((l) => l.id === id)!.values);
  const missed: string[] = [];
  let checked = 0;
  for (const look of FRAMED) {
    // The deck's cards take their looks in turn, so Another brings counters and charts in the look to the front.
    let turns = 0;
    while (turns < 400 && !(card(doc, 7, turns).kind === "figures" && card(doc, 7, turns).look === look)) turns++;
    ok(turns < 400, `the deck never shows counters and charts in ${look} in front`);
    const applied: Applied = { look, kit, density: "normal" };
    const step = figuresIn(doc, look);
    const mine = figuresIn(doc, look, applied);
    const end = resultIn(doc, look);
    ok(step && mine && end, `no visit comes to counters and charts in ${look}`);
    const later: Known = { kit, look, density: "normal", taste: { v: 1, looks: {}, traits: {}, ways: {} }, asked: ["signin", "form", "detail", "list"] };
    const signedIn = { back: "Back to Your look", applied, save: () => Promise.resolve(undefined) };
    const frames: [string, Partial<WelcomeDeps>, string, number?][] = [
      ["the deck", {}, '.mw-card[data-place="0"] .mw-shot', turns],
      ["a pick card", { seed: step.seed, from: { answers: step.answers, view: "pick" } }, ".mw-option .mw-shot"],
      ["Look closer", { seed: step.seed, from: { answers: step.answers, view: "closer", option: step.option } }, ".mw-large .mw-shot"],
      ["the result", { seed: end.seed, from: { answers: end.answers, view: "result" } }, ".mw-screens .mw-shot"],
      ["the check-in", { later }, ".mw-option .mw-shot"],
      ["Pick from examples", { seed: mine.seed, signedIn, from: { answers: mine.answers, view: "pick" } }, ".mw-option .mw-shot"],
    ];
    for (const [frame, deps, selector, another = 0] of frames) {
      for (const width of [1280, 390]) {
        for (const mode of ["light", "dark"] as const) {
          const w = run(doc, { ...deps, width, mode, wearSkin: skins });
          try {
            for (let i = 0; i < another; i++) {
              press(w.host, "Another");
              await settled();
            }
            await until(`${frame} in ${look}: its examples drawn`, () => {
              const boxes = [...w.host.querySelectorAll(selector)];
              return boxes.length > 0 && boxes.every((b) => b.querySelector(".mw-screen"));
            });
            await piecesSettled(w.host);
            await painted(3);
            const got = feet(w.host, selector);
            ok(got.some((g) => g.look === look), `${frame} in ${look}, ${width}, ${mode}: no example with a piece in the look, only in ${got.map((g) => g.look).join(", ")}`);
            for (const g of got) {
              checked++;
              if (g.foot > g.clear + 0.5) missed.push(`${frame} in ${g.look}, ${width}, ${mode}: the piece's foot at ${g.foot.toFixed(1)} px, the frame clear to ${g.clear.toFixed(1)} px`);
            }
          } finally {
            w.stop();
          }
        }
      }
    }
  }
  ok(missed.length === 0, `${missed.length} of ${checked} pieces go under the fade or out of the frame:\n${missed.join("\n")}`);
});
