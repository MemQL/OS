// The house rules, held by the welcome's own frame on each of its views: it
// fits 320 pixels, its targets are 44 pixels, it stays usable at twice the
// text size, and its words and edges keep the contrast floors in every kit,
// light and dark. The example screens are the product's own, measured
// elsewhere; here they are taken out and their boxes left. Then documents of
// other sizes: one kit, twelve kits, sixteen looks.
import { test, ok, same } from "./harness";
import { settled } from "./fakes";
import { noSideways, targets } from "./fixtures";
import { contrastFindings, fitFindings } from "./measure";
import {
  bare, blank, button, choices, frameOf, heading, pick, press, primaries, run, said, served, withKits, withLooks, withMoreKits, words, type Running,
} from "./welcome.stage";

const VIEWS = ["opening", "colours", "chosen", "styles", "closer", "result"] as const;
type Name = (typeof VIEWS)[number];

/** Brings a welcome just started on the served document to the view. */
function bring(w: Running, view: Name): void {
  if (view === "opening") return;
  press(w.host, "Start");
  if (view === "colours") return;
  if (view === "chosen") {
    choices(w.host)[0]!.click();
    return;
  }
  pick(w.host, 0);
  if (view === "styles") return;
  if (view === "closer") {
    [...w.host.querySelectorAll("button")].find((b) => words(b) === "Look closer")!.click();
    return;
  }
  pick(w.host, 0);
  pick(w.host, 0);
}

/** Fails unless the frame, at the width, scrolls no way sideways, clips nothing, and holds no small target or text. */
function fits(name: string, frame: HTMLElement, width: number): void {
  bare(frame);
  noSideways(name, frame, width);
  targets(name, frame);
  same(fitFindings(frame).map((f) => f.message), [], name);
  ok(primaries(frame).length <= 1, `${name}: more than one primary action`);
}

test("welcome: every view fits 320 pixels and a wide window, with targets of 44 pixels", async () => {
  const doc = await served();
  for (const width of [320, 390, 1280]) {
    for (const view of VIEWS) {
      const w = run(doc, { width });
      try {
        bring(w, view);
        await settled();
        fits(`${view} at ${width} pixels`, frameOf(w.host), width);
      } finally {
        w.stop();
      }
    }
  }
});

test("welcome: every view stays usable at twice the text size", async () => {
  const doc = await served();
  const root = document.documentElement;
  const before = root.style.getPropertyValue("font-size");
  root.style.setProperty("font-size", "200%");
  try {
    for (const view of VIEWS) {
      const w = run(doc, { width: 320 });
      try {
        bring(w, view);
        await settled();
        fits(`${view} at twice the text size`, frameOf(w.host), 320);
      } finally {
        w.stop();
      }
    }
  } finally {
    if (before) root.style.setProperty("font-size", before);
    else root.style.removeProperty("font-size");
  }
});

test("welcome: on a phone the options are one to a row, as wide as the phone, and the step's bar stays on screen", async () => {
  // As wide as a phone held upright; the window's height is the test browser's.
  const doc = await served();
  const scroller = document.scrollingElement!;
  const w = run(doc, { width: 390 });
  try {
    press(w.host, "Start");
    await settled();
    const options = [...w.host.querySelectorAll<HTMLElement>(".mw-option")];
    same(options.length, doc.kits.length, "the colours");
    same(new Set(options.map((o) => Math.round(o.getBoundingClientRect().top))).size, options.length, "options in a row");
    options.forEach((o, i) => {
      const width = o.querySelector(".mw-shot")!.getBoundingClientRect().width;
      ok(width >= 300, `option ${i + 1}'s picture is ${width} pixels wide`);
    });
    ok(scroller.scrollHeight > innerHeight, `the step fits the window of ${innerHeight} pixels: nothing scrolls under the bar`);
    for (const [where, top] of [["the top", 0], ["the middle", scroller.scrollHeight / 3], ["the end", scroller.scrollHeight]] as const) {
      scroller.scrollTop = top;
      for (const control of [button(w.host, "← Back"), w.host.querySelector(".mw-status"), button(w.host, "No preference"), button(w.host, "Next →")]) {
        ok(control, `${where}: a control of the bar is missing`);
        const r = control.getBoundingClientRect();
        ok(r.top >= 0 && r.bottom <= innerHeight, `${where}: "${words(control)}" is at ${Math.round(r.top)} to ${Math.round(r.bottom)}, in a window of ${innerHeight}`);
      }
    }
  } finally {
    scroller.scrollTop = 0;
    w.stop();
  }
  // A phone turned sideways: the header keeps to one row.
  const wide = run(doc, { width: 844 });
  try {
    press(wide.host, "Start");
    const middle = (el: Element | null) => {
      ok(el, "a part of the header is missing");
      const r = el.getBoundingClientRect();
      return r.top + r.height / 2;
    };
    const brand = middle(wide.host.querySelector(".mw-brand"));
    for (const part of [".mw-progress", ".mw-aside"]) {
      ok(Math.abs(middle(wide.host.querySelector(part)) - brand) < 8, `at 844 pixels ${part} is not on the brand's row`);
    }
  } finally {
    wide.stop();
  }
});

test("welcome: a long brand name and long labels wrap", async () => {
  const doc = await served();
  const long = structuredClone(doc);
  long.brand = "W".repeat(60);
  long.kits[0]!.name = "W".repeat(60);
  long.kits[0]!.label = "W".repeat(40);
  for (const l of long.looks) l.label = `${"W".repeat(30)} ${l.label}`;
  for (const k of long.kinds) for (const way of k.ways) way.label = `${"W".repeat(30)} ${way.label}`;
  for (const view of VIEWS) {
    const w = run(long, { width: 320 });
    try {
      bring(w, view);
      await settled();
      fits(`${view} with long words`, frameOf(w.host), 320);
    } finally {
      w.stop();
    }
  }
});

test("welcome: its own frame keeps the contrast floors in every kit, light and dark", async () => {
  const doc = await served();
  const problems: string[] = [];
  let measured = 0;
  for (const kit of doc.kits) {
    const first = withKits(doc, [kit.id, ...doc.kits.filter((k) => k !== kit).map((k) => k.id)]);
    for (const mode of ["light", "dark"] as const) {
      for (const view of VIEWS) {
        const w = run(first, { mode, way: blank });
        try {
          bring(w, view);
          const frame = frameOf(w.host);
          same(frame.style.getPropertyValue("--mi-l-accent"), doc.colours[doc.looks[0]!.id]![kit.id]!.light.accent, `${kit.id} ${view}: the kit worn`);
          const { findings } = contrastFindings(frame);
          for (const f of findings) problems.push(`${kit.id}, ${mode}, ${view}: ${f.message}`);
          measured++;
        } finally {
          w.stop();
        }
      }
    }
  }
  same(measured, doc.kits.length * 2 * VIEWS.length, "views measured");
  same(problems, [], "contrast");
});

test("welcome: with one kit there is no colour step, and a visit still ends after three picks", async () => {
  const doc = withKits(await served(), ["lagoon"]);
  const w = run(doc);
  try {
    same([...w.host.querySelectorAll(".mw-tally li")].map(words).some((t) => t.includes("colour")), false, "the tally names colours");
    press(w.host, "Start");
    ok(said(w.host, ".mw-what") !== "The same screen, in each colour.", "a colour step with one kit");
    same(said(w.host, ".mw-count"), "Pick 1 of 3", "the progress");
    pick(w.host, 0);
    pick(w.host, 0);
    pick(w.host, 0);
    same(words(heading(w.host)), "That’s enough to start.", "the result after three picks");
    press(w.host, "Continue");
    const outcome = w.outcomes[0]!;
    ok(outcome.kind === "finished", `the end is ${outcome.kind}`);
    same(outcome.result.kit, "lagoon", "the kit");
    ok(!outcome.result.picks.some((p) => p.step === "colour"), "a colour was asked");
  } finally {
    w.stop();
  }
});

test("welcome: twelve kits are offered on one step that still fits", async () => {
  const doc = withMoreKits(await served(), 12);
  for (const width of [320, 1280]) {
    const w = run(doc, { width });
    try {
      press(w.host, "Start");
      same(choices(w.host).length, 12, "the colours offered");
      await settled();
      fits(`twelve colours at ${width} pixels`, frameOf(w.host), width);
      pick(w.host, 11);
      same(said(w.host, ".mw-count"), "Pick 2 of 3", "the twelfth colour can be picked");
    } finally {
      w.stop();
    }
  }
});

test("welcome: with sixteen looks a visit runs to its end, every step with two to eight options", async () => {
  const doc = withLooks(await served(), 16);
  const w = run(doc, { way: blank });
  try {
    press(w.host, "Start");
    let steps = 0;
    const lines = new Set<string>();
    for (; steps < 40; steps++) {
      if (words(heading(w.host)) !== "Pick the one you like best.") {
        if (!button(w.host, "Keep going")) break;
        press(w.host, "Keep going");
      }
      const n = choices(w.host).length;
      ok(n >= 2 && n <= 8, `step ${steps + 1} has ${n} options`);
      lines.add(said(w.host, ".mw-what").replace(/\b(two|three|four)\b/g, "n"));
      fits(`step ${steps + 1} with sixteen looks`, frameOf(w.host), 1280);
      pick(w.host, steps % n);
    }
    ok(steps >= 6 && steps <= 22, `the visit took ${steps} steps`);
    same(words(heading(w.host)), "All set.", "the headline at the end");
    ok(!button(w.host, "Keep going"), "Keep going with no step left");
    ok(lines.has("The same screen, in n styles.") && lines.has("Your style so far, in n layouts.") && lines.has("The same list: tight, balanced, airy."), `the steps' lines: ${[...lines].join(" | ")}`);
    press(w.host, "Continue");
    same(w.outcomes.map((o) => o.kind), ["finished"], "the end");
  } finally {
    w.stop();
  }
});
