// The welcome's result shows what the person will get: a part the visit
// picked nothing for (not asked, or passed with No preference or None of
// these) is drawn and counted in what applies after the save. Signed out,
// that is the account's look, kit and room, which the document names;
// signed in, the person's, as the page hands them. A document without them
// draws as before.
import { test, ok, same } from "./harness";
import { settled } from "./fakes";
import { listening, pick, press, run, said, served, type Mounted, type Running } from "./welcome.stage";
import { answer, begin, count, next, numberOf, type Result, type Visit } from "../src/welcome/rules";
import type { Applied, WelcomeDoc } from "../src/welcome/types";

const grouped = (n: number) => n.toLocaleString("en-US");

/**
 * Walks a visit to its result, the rules dealing the same steps beside it:
 * a style step is passed, with None of these, when passStyle says so; any
 * other step is answered with its first option. Signed out it starts with
 * the opening's Start.
 */
async function walk(w: Running, doc: WelcomeDoc, applied: Applied | undefined, o: { passStyle: boolean; opening: boolean }): Promise<Visit> {
  let v = begin(doc, 7, applied);
  if (o.opening) press(w.host, "Start");
  for (let i = 0; i < 16 && !w.host.querySelector(".mw-screens"); i++) {
    const s = next(v);
    ok(s, "no step left, and no result");
    if (o.passStyle && s.what === "style") {
      press(w.host, "None of these");
      v = answer(v, null);
    } else {
      ok(s.what !== "room", "a room step was dealt");
      pick(w.host, 0);
      v = answer(v, s.options[0]!.id);
    }
    await settled();
  }
  ok(w.host.querySelector(".mw-screens"), "the result is not shown");
  return v;
}

/** The look, kit and room each screen on the result is drawn in. */
const drawn = (mounts: Mounted[]) => mounts.map((m) => [m.view.look.id, m.view.brand.kit, m.view.density]);

/** What the visit ended with, once Continue is pressed. */
function ended(w: Running): Result {
  press(w.host, "Continue");
  const outcome = w.outcomes[0];
  ok(outcome?.kind === "finished", `the end is ${outcome?.kind}`);
  return outcome.result;
}

test("welcome: a first visit draws and counts the room it did not ask in the account's, which the document names; a document without it draws as before", async () => {
  const base = await served();
  const doc: WelcomeDoc = { ...base, account: { look: base.looks[2]!.id, kit: base.kits[0]!.id, density: "roomy" } };
  for (const [d, room] of [[doc, "roomy"], [base, "normal"]] as const) {
    const mounts: Mounted[] = [];
    const w = run(d, { way: listening(mounts) });
    try {
      const v = await walk(w, d, undefined, { passStyle: false, opening: true });
      await settled();
      same(v.steps[0]!.what, "colour", "the first step");
      const kit = v.steps[0]!.options.find((x) => x.id === v.answers[0])?.kit;
      const shown = drawn(mounts.slice(-3));
      const yours = said(w.host, ".mw-yours");
      const r = ended(w);
      same(r.density, room, `the result's room, with ${d.account ? "the account's" : "no account's"} named`);
      same(r.kit, kit, "the kit picked");
      ok(r.picks.some((p) => p.step === "style" && p.chosen !== null), "no style picked");
      same(shown, [0, 1, 2].map(() => [r.look, r.kit, room]), "the look, kit and room the result's screens are drawn in");
      same(r.number, numberOf(d, { kit: r.kit, look: r.look, density: room, ways: r.ways }), "the number counts that room");
      same(yours, `Yours is combination ${grouped(r.number)} of ${grouped(count(d))}. Change it any time.`, "the combination shown");
    } finally {
      w.stop();
    }
  }
});

test("welcome: style steps passed, no style chosen, draw and count the result in the account's look", async () => {
  const base = await served();
  const account = { look: base.looks[5]!.id, kit: base.kits[0]!.id, density: "normal" };
  const doc: WelcomeDoc = { ...base, account };
  const mounts: Mounted[] = [];
  const w = run(doc, { way: listening(mounts) });
  try {
    await walk(w, doc, undefined, { passStyle: true, opening: true });
    await settled();
    const shown = drawn(mounts.slice(-3));
    const yours = said(w.host, ".mw-yours");
    const r = ended(w);
    ok(r.picks.some((p) => p.step === "style"), "no style step was dealt");
    ok(r.picks.every((p) => p.step !== "style" || p.chosen === null), "a style was picked");
    same(r.look, account.look, "the result's look: the account's");
    same(shown.map(([look]) => look), [account.look, account.look, account.look], "the look the result's screens are drawn in");
    same(r.chips.some((c) => c.what === "style"), false, "a chip for a style");
    same(yours, `Yours is combination ${grouped(numberOf(doc, { kit: r.kit, look: account.look, density: r.density, ways: r.ways }))} of ${grouped(count(doc))}. Change it any time.`, "the combination shown");
  } finally {
    w.stop();
  }
});

test("welcome signed in: the result is drawn and counted in the person's look, kit and room where the visit picked none", async () => {
  const base = await served();
  // The account's, which the person's own replace.
  const doc: WelcomeDoc = { ...base, account: { look: base.looks[0]!.id, kit: base.kits[0]!.id, density: "normal" } };
  const applied = { look: base.looks[4]!.id, kit: base.kits[3]!.id, density: "compact" };
  const mounts: Mounted[] = [];
  const saved: Result[] = [];
  const w = run(doc, {
    way: listening(mounts),
    signedIn: {
      back: "Back to Your look",
      applied,
      save: (r) => (saved.push(r), Promise.resolve(undefined)),
    },
  });
  try {
    await walk(w, doc, applied, { passStyle: true, opening: false });
    await settled();
    same(saved.length, 1, "the saves");
    const r = saved[0]!;
    ok(r.picks.some((p) => p.step === "colour" && p.chosen !== null), "no colour picked");
    same([r.look, r.density], [applied.look, "compact"], "the result's look and room: the person's");
    same(drawn(mounts.slice(-3)), [0, 1, 2].map(() => [applied.look, r.kit, "compact"]), "the look, kit and room the result's screens are drawn in");
    same(said(w.host, ".mw-yours"), `Yours is combination ${grouped(numberOf(doc, { kit: r.kit, look: applied.look, density: "compact", ways: r.ways }))} of ${grouped(count(doc))}. Change it any time.`, "the combination shown");
  } finally {
    w.stop();
  }
});
