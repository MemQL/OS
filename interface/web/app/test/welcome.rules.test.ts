// The welcome's rules: which step comes next, what the answers add up to,
// when it offers to stop, the count and the deck.
import { test, ok, same } from "./harness";
import {
  answer,
  begin,
  beginLater,
  card,
  count,
  deck,
  expectedWay,
  next,
  numberOf,
  offer,
  result,
  LATER_PICKS,
  LATER_STEPS,
  type Option,
  type Step,
  type Visit,
} from "../src/welcome/rules";
import type { WelcomeDoc } from "../src/welcome/types";
import { chance, familyOf, four, KITS, oneKind, oneKit, small, ten, twoKinds } from "./welcome.fixtures";
import { served as instance } from "./welcome.stage";

type Policy = (s: Step, v: Visit) => string | null;

/** Answers every step by the policy until none is left; at most 60 steps. */
function play(v: Visit, policy: Policy, stop: (v: Visit) => boolean = () => false): Visit {
  for (let guard = 0; guard < 60; guard++) {
    const s = next(v);
    if (!s) return v;
    v = answer(v, policy(s, v));
    if (stop(v)) return v;
  }
  throw new Error("a visit did not end");
}

const first: Policy = (s) => s.options[0]!.id;
const random = (seed: number): Policy => {
  const r = chance(seed);
  return (s) => (r() < 0.15 ? null : s.options[Math.floor(r() * s.options.length)]!.id);
};

/** The number of picks: answered steps with something chosen. */
const picks = (v: Visit): number => v.answers.filter((a) => a !== null).length;

/** An object's entries sorted by key, numbers rounded to two places, to compare. */
function sorted(o: Record<string, number>): [string, number][] {
  return Object.entries(o)
    .map(([k, n]): [string, number] => [k, Math.round(n * 100) / 100])
    .sort((a, b) => (a[0] < b[0] ? -1 : 1));
}

/** Where a step that was not forced shows a kind again within the window, if anywhere. */
function windowHolds(v: Visit, size: number): string | null {
  for (let i = 0; i < v.steps.length; i++) {
    if (v.steps[i]!.forced) continue;
    const before = v.steps.slice(Math.max(0, i - size), i).map((s) => s.kind);
    if (before.includes(v.steps[i]!.kind)) return `step ${i + 1} on ${v.steps[i]!.kind} after ${before.join(", ")}`;
  }
  return null;
}

/** A visit made by hand: the steps given, answered as given. */
function handMade(doc: WelcomeDoc, steps: Step[], answers: (string | null)[]): Visit {
  return { doc, known: null, steps, answers, offers: answers.map(() => null), rng: 1 };
}

function option(id: string, o: Partial<Option>): Option {
  return { id, label: id, kit: "k1", look: "a1", density: "normal", way: "panel", ...o };
}

function styleStep(n: number, kind: string, looks: string[]): Step {
  return {
    number: n,
    kind,
    what: "style",
    mode: "explore",
    options: looks.map((l) => option(l, { look: l })),
    expected: null,
  };
}

function layoutStep(n: number, doc: WelcomeDoc, kind: string, ways: string[]): Step {
  const k = doc.kinds.find((x) => x.id === kind)!;
  return {
    number: n,
    kind,
    what: "layout",
    mode: "layout",
    options: ways.map((w) => option(w, { way: w, label: k.ways.find((x) => x.id === w)!.label })),
    expected: null,
  };
}

// ---------- the first steps ----------

test("welcome: a visit opens with the colour when there are several kits", () => {
  const doc = four();
  const v = begin(doc, 7);
  const s = next(v)!;
  same(s.number, 1, "number");
  same(s.what, "colour", "what");
  same(s.kind, "signin", "kind");
  same(s.options.map((o) => o.id), KITS, "the kits in order");
  same(s.options.map((o) => o.kit), KITS, "each drawn in its kit");
  same(s.options.map((o) => o.label), KITS.map((k) => "Kit " + k), "labels");
  ok(s.options.every((o) => o.way === "panel" && o.look === s.options[0]!.look && o.density === "normal"), "one way, one look");
});

test("welcome: then a style step with one look from each family, then a layout step", () => {
  for (const seed of [1, 2, 3, 4, 5]) {
    let v = answer(begin(four(), seed), "k2");
    const s = next(v)!;
    same(s.number, 2, "number");
    same(s.what, "style", "what");
    same(s.mode, "explore", "mode");
    same(new Set(s.options.map((o) => familyOf(o.look))).size, 4, "four families");
    same(new Set(s.options.map((o) => o.id)).size, 4, "four looks");
    ok(s.options.every((o) => o.kit === "k2" && o.way === s.options[0]!.way), "in the kit picked, one way");
    ok(s.kind !== "signin", "not the kind just shown");
    const look = s.options[2]!.look;
    v = answer(v, s.options[2]!.id);
    const l = next(v)!;
    same(l.what, "layout", "third step");
    const kind = v.doc.kinds.find((k) => k.id === l.kind)!;
    same([...l.options.map((o) => o.way)].sort(), kind.ways.map((w) => w.id).sort(), "every way of the kind");
    ok(l.options.every((o) => o.look === look && o.kit === "k2"), "in the style picked");
  }
});

test("welcome: with one kit there is never a colour step", () => {
  for (const seed of [1, 2, 3]) {
    const v = play(begin(oneKit(), seed), random(seed));
    same(next(begin(oneKit(), seed))!.what, "style", "the first step");
    ok(v.steps.every((s) => s.what !== "colour"), "a colour step");
    same(result(v).kit, "k1", "the kit");
  }
});

// ---------- scores ----------

test("welcome: a style pick adds one to the look and takes a third from each passed over", () => {
  const doc = four();
  const t = result(handMade(doc, [styleStep(1, "form", ["a1", "b1", "c1", "d1"])], ["b1"])).taste;
  same(sorted(t.looks), [["a1", -0.33], ["b1", 1], ["c1", -0.33], ["d1", -0.33]], "looks");
  same(sorted(t.traits), [], "traits");
});

test("welcome: none of these takes a half from each look shown", () => {
  const t = result(handMade(four(), [styleStep(1, "form", ["a1", "b1", "c1", "d1"])], [null])).taste;
  same(sorted(t.looks), [["a1", -0.5], ["b1", -0.5], ["c1", -0.5], ["d1", -0.5]], "looks");
});

test("welcome: a layout pick scores the traits that tell the ways apart", () => {
  const doc = four();
  const t = result(handMade(doc, [layoutStep(1, doc, "form", ["panel", "bare", "brand"])], ["bare"])).taste;
  same(
    sorted(t.traits),
    [["frame=center", 1], ["frame=split", -0.33], ["surface=panel", -0.33], ["surface=plain", 1]],
    "traits",
  );
  same(t.ways, { form: "bare" }, "the way picked");
  same(sorted(t.looks), [], "looks");
});

test("welcome: a trait every way shown shares is not scored", () => {
  const doc = four();
  const t = result(handMade(doc, [layoutStep(1, doc, "list", ["cards", "tiles", "rows"])], ["rows"])).taste;
  same(sorted(t.traits), [["collection=cards", -0.33], ["collection=rows", 1], ["collection=tiles", -0.33]], "traits");
});

test("welcome: a passed-over trait loses a third for each way that has it", () => {
  const doc = four();
  const t = result(handMade(doc, [layoutStep(1, doc, "form", ["bare", "brand", "bar"])], ["bare"])).taste;
  same(sorted(t.traits), [["frame=bar", -0.33], ["frame=center", 1], ["frame=split", -0.33]], "traits");
  const two = result(handMade(doc, [layoutStep(1, doc, "signin", ["panel", "split", "backdrop"])], ["split"])).taste;
  same(
    sorted(two.traits),
    [
      ["align=center", -0.67],
      ["align=start", 1],
      ["frame=center", -0.33],
      ["frame=full", -0.33],
      ["frame=split", 1],
      ["surface=panel", -0.67],
      ["surface=plain", 1],
    ],
    "two passed-over ways sharing a trait",
  );
});

test("welcome: colour and room are not scored; the last one picked is kept", () => {
  const doc = four();
  const colour = (n: number): Step => ({
    number: n,
    kind: "signin",
    what: "colour",
    mode: "colour",
    options: KITS.map((k) => option(k, { kit: k })),
    expected: null,
  });
  const room = (n: number): Step => ({
    number: n,
    kind: "list",
    what: "room",
    mode: "room",
    options: (["compact", "normal", "roomy"] as const).map((d) => option(d, { density: d, way: "rows" })),
    expected: null,
  });
  const r = result(handMade(doc, [colour(1), room(2), colour(3), room(4)], ["k2", "compact", "k3", "roomy"]));
  same(r.kit, "k3", "kit");
  same(r.density, "roomy", "density");
  same(sorted(r.taste.looks), [], "looks");
  same(sorted(r.taste.traits), [], "traits");
  const none = result(handMade(doc, [colour(1), room(2)], [null, null]));
  same([none.kit, none.density], ["k1", "normal"], "no preference keeps the defaults");
});

test("welcome: the expected way has the highest trait score, the first on a tie, sure only when it scores above every other", () => {
  const doc = four();
  const blank = begin(doc, 3);
  same(expectedWay(blank, "detail"), { way: "centred", sure: false }, "nothing picked");
  const v = handMade(doc, [layoutStep(1, doc, "form", ["panel", "bare", "brand"])], ["brand"]);
  same(expectedWay(v, "detail"), { way: "brand", sure: true }, "detail after a split form");
  same(expectedWay(v, "list"), { way: "cards", sure: false }, "list: nothing bears on it");
  const r = result(v);
  same(r.ways, { signin: "split", form: "brand", detail: "brand", list: "cards" }, "the way of every kind");
});

test("welcome: a trait every way of a kind shares never makes the rules sure of its way", async () => {
  // Every list way here is under a bar: a form picked under a bar scores
  // frame=bar, which tells the list's ways nothing.
  const doc = four();
  const bar = handMade(doc, [layoutStep(1, doc, "form", ["panel", "bare", "bar"])], ["bar"]);
  same(expectedWay(bar, "list"), { way: "cards", sure: false }, "list after a form under a bar");
  same(expectedWay(bar, "detail"), { way: "bar", sure: true }, "detail after a form under a bar");
  // In the instance's document every way of the sign-in, the form and the
  // thing says collection=cards, as the list's Cards does: one pick of a
  // list's layout scores it, and tells none of their ways apart.
  const served = await instance();
  for (const picked of ["cards", "tiles", "rows"]) {
    const v = handMade(served, [layoutStep(1, served, "list", ["cards", "tiles", "rows"])], [picked]);
    for (const kind of ["signin", "form", "detail"]) {
      same(expectedWay(v, kind), { way: served.kinds.find((k) => k.id === kind)!.ways[0]!.id, sure: false }, `${kind} after the list as ${picked}`);
    }
  }
  // Two ways that tie ahead of the rest: still not sure.
  const tied = handMade(served, [layoutStep(1, served, "form", ["panel", "bare", "split", "bar"])], ["bar"]);
  same(expectedWay(tied, "signin"), { way: "split", sure: false }, "sign-in after a form under a bar: split and backdrop tie");
  const clear = handMade(served, [layoutStep(1, served, "form", ["panel", "bare", "split", "bar"])], ["split"]);
  same(expectedWay(clear, "signin"), { way: "split", sure: true }, "sign-in after a form beside the brand");
  same(expectedWay(clear, "detail"), { way: "split", sure: true }, "detail after a form beside the brand");
  // A kind with one way has nothing to tell apart.
  const one = ten();
  const n = handMade(one, [layoutStep(1, one, "form", ["panel", "bare", "brand"])], ["brand"]);
  same(expectedWay(n, "notice").sure, false, "a kind of one way");
});

// ---------- the steps that follow ----------

test("welcome: none of these deals four looks not in the step before", () => {
  for (const seed of [1, 2, 3, 4]) {
    let v = begin(oneKit(), seed);
    const s = next(v)!;
    v = answer(v, null);
    const r = next(v)!;
    same(r.what, "style", "what");
    same(r.mode, "redeal", "mode");
    same(r.options.length, 4, "four");
    ok(r.options.every((o) => !s.options.some((p) => p.look === o.look)), "a look from the step before");
  }
});

test("welcome: a kind is not shown again within the window, four kinds and ten", () => {
  for (const [make, size] of [[four, 2], [ten, 3]] as const) {
    for (let seed = 1; seed <= 40; seed++) {
      const v = play(begin(make(), seed), random(seed * 3));
      const bad = windowHolds(v, size);
      ok(!bad, `seed ${seed}: ${bad}`);
    }
  }
});

test("welcome: a visit ends below the limits only when no layout and no room step is owed", () => {
  const docs: [string, () => WelcomeDoc, number][] = [
    ["four kinds", four, 0.1],
    ["ten kinds", ten, 0],
    ["one kit", oneKit, 0.1],
    ["two kinds", twoKinds, 1],
    ["one kind", oneKind, 1],
  ];
  for (const [name, make, most] of docs) {
    let forced = 0;
    const runs = 500;
    for (let seed = 1; seed <= runs; seed++) {
      const v = play(begin(make(), seed), random(seed * 7 + 1));
      const d = v.doc;
      const bad = windowHolds(v, Math.max(1, Math.min(3, d.kinds.length - 2)));
      ok(!bad, `${name}, seed ${seed}: ${bad}`);
      v.steps.forEach((s, i) => {
        if (i > 0 && d.kinds.length > 1) ok(s.kind !== v.steps[i - 1]!.kind, `${name}, seed ${seed}: ${s.kind} twice in a row`);
      });
      if (v.steps.some((s) => s.forced)) forced++;
      same(offer(v), "end", `${name}, seed ${seed}: the last offer`);
      if (picks(v) >= 15 || v.steps.length >= 22) continue;
      const layouts = new Set(v.steps.filter((s) => s.what === "layout").map((s) => s.kind));
      d.kinds.filter((k) => k.ways.length > 1).forEach((k) => ok(layouts.has(k.id), `${name}, seed ${seed}: ended with ${k.id}'s layout not asked`));
      if (d.kinds.some((k) => k.room)) ok(v.steps.some((s) => s.what === "room"), `${name}, seed ${seed}: ended with the room not asked`);
    }
    ok(forced <= most * runs, `${name}: ${forced} of ${runs} visits needed the window to give way`);
  }
});

test("welcome: the instance's document, counters and charts in it, keeps every rule and numbers every combination once", async () => {
  const doc = await instance();
  same(doc.kinds.map((k) => k.id), ["signin", "form", "detail", "list", "figures"], "the kinds the instance offers");
  same(doc.kinds.find((k) => k.id === "figures")!.group, "numbers", "the group of counters and charts");
  same(doc.kinds.reduce((n, k) => n + k.ways.length, 0), 19, "the layouts: fifteen, and figures' four");
  same(count(doc), doc.kits.length * doc.looks.length * 3 * 4 * 4 * 4 * 3 * 4, "the count: the four first kinds' combinations, times figures' four ways");
  const size = Math.max(1, Math.min(3, doc.kinds.length - 2));
  same(size, 3, "the window with five kinds");
  /** Each number given, with the combination it was given for. */
  const numbered = new Map<number, string>();
  const own = (c: { kit: string; look: string; density: string; ways: Record<string, string> }, n: number, what: string) => {
    ok(Number.isInteger(n) && n >= 1 && n <= count(doc), `${what}: number ${n} is not from 1 to ${count(doc)}`);
    const key = JSON.stringify([c.kit, c.look, c.density, ...doc.kinds.map((k) => c.ways[k.id] ?? k.ways[0]!.id)]);
    const before = numbered.get(n);
    ok(before === undefined || before === key, `${what}: ${key} and ${before} share the number ${n}`);
    numbered.set(n, key);
  };
  let forced = 0;
  const runs = 500;
  for (let seed = 1; seed <= runs; seed++) {
    const v = play(begin(doc, seed), random(seed * 7 + 1));
    const bad = windowHolds(v, size);
    ok(!bad, `seed ${seed}: ${bad}`);
    v.steps.forEach((s, i) => {
      if (i > 0) ok(s.kind !== v.steps[i - 1]!.kind, `seed ${seed}: ${s.kind} twice in a row`);
    });
    if (v.steps.some((s) => s.forced)) forced++;
    same(v.steps.flatMap((s, i) => (s.what === "colour" ? [i] : [])), [0], `seed ${seed}: the steps that ask the colour`);
    same(offer(v), "end", `seed ${seed}: the last offer`);
    if (picks(v) < 15 && v.steps.length < 22) {
      const layouts = new Set(v.steps.filter((s) => s.what === "layout").map((s) => s.kind));
      doc.kinds.filter((k) => k.ways.length > 1).forEach((k) => ok(layouts.has(k.id), `seed ${seed}: ended with ${k.id}'s layout not asked`));
      ok(v.steps.some((s) => s.what === "room"), `seed ${seed}: ended with the room not asked`);
    }
    const r = result(v);
    same(r.number, numberOf(doc, r), `seed ${seed}: the result's number`);
    own(r, r.number, `seed ${seed}`);
  }
  // With five kinds the window is three, so two kinds are left to choose
  // from at each step, the fewest of any number of kinds: the window gives
  // way in about one visit in six (86 of these 500), most often for the
  // list, which owes its layout and the room. With four kinds it is one in
  // fifty.
  ok(forced <= 0.2 * runs, `${forced} of ${runs} visits needed the window to give way`);
  // Combinations no visit ended at: the first, the last, and many at random.
  const densities = ["normal", "compact", "roomy"] as const;
  const firstOne = { kit: doc.kits[0]!.id, look: doc.looks[0]!.id, density: densities[0]!, ways: Object.fromEntries(doc.kinds.map((k) => [k.id, k.ways[0]!.id])) };
  same(numberOf(doc, firstOne), 1, "the first combination's number");
  const lastOne = { kit: doc.kits.at(-1)!.id, look: doc.looks.at(-1)!.id, density: densities[2]!, ways: Object.fromEntries(doc.kinds.map((k) => [k.id, k.ways.at(-1)!.id])) };
  same(numberOf(doc, lastOne), count(doc), "the last combination's number");
  const r = chance(20261215);
  const any = <T>(list: readonly T[]): T => list[Math.floor(r() * list.length)]!;
  for (let i = 0; i < 20_000; i++) {
    const c = { kit: any(doc.kits).id, look: any(doc.looks).id, density: any(densities), ways: Object.fromEntries(doc.kinds.map((k) => [k.id, any(k.ways).id])) };
    own(c, numberOf(doc, c), `combination ${i}`);
  }
});

test("welcome: a layout step uses only a kind with two ways or more, and asks it once", () => {
  for (let seed = 1; seed <= 30; seed++) {
    const v = play(begin(ten(), seed), random(seed));
    const asked = v.steps.filter((s) => s.what === "layout").map((s) => s.kind);
    ok(!asked.includes("notice"), "a layout step on a kind with one way");
    same(asked.length, new Set(asked).size, "a kind asked twice");
    v.steps.filter((s) => s.what === "room").forEach((s) => {
      const k = v.doc.kinds.find((x) => x.id === s.kind)!;
      ok(k.room !== undefined, "a room step on a kind without room");
      same(s.options.map((o) => [o.id, o.way]), [["compact", k.room], ["normal", k.room], ["roomy", k.room]], "room options");
    });
  }
});

// ---------- stopping ----------

test("welcome: it offers to stop with enough right after the third pick, once", () => {
  for (const seed of [1, 2, 3]) {
    const v = play(begin(four(), seed), first);
    const at = v.offers.map((o, i) => [o, i]).filter(([o]) => o === "enough");
    same(at.length, 1, "enough offered once");
    same(picks({ ...v, answers: v.answers.slice(0, (at[0]![1] as number) + 1) }), 3, "picks when it was offered");
  }
});

test("welcome: it offers end when nothing is left, and the visit ends", () => {
  for (const make of [four, ten, oneKit]) {
    const v = play(begin(make(), 9), first);
    same(next(v), null, "a step after the end");
    same(offer(v), "end", "the last offer");
    same(v.offers.filter((o) => o === "end").length, 1, "end once");
    ok(v.steps.length <= 22 && picks(v) <= 15, "the limits");
  }
});

test("welcome: it offers sure once, at five picks or more, after two expected layouts in a row", () => {
  let seen = 0;
  for (let seed = 1; seed <= 30; seed++) {
    const v = play(begin(ten(), seed), (s) => {
      if (s.what === "layout" && s.expected) return s.expected;
      if (s.what === "style") return (s.options.find((o) => o.look === "c2") ?? s.options.find((o) => familyOf(o.look) === "c") ?? s.options[0]!).id;
      return s.options[0]!.id;
    });
    const at = v.offers.map((o, i) => [o, i] as const).filter(([o]) => o === "sure");
    ok(at.length <= 1, "sure offered twice");
    if (!at.length) continue;
    seen++;
    const i = at[0]![1];
    ok(picks({ ...v, answers: v.answers.slice(0, i + 1) }) >= 5, "sure before five picks");
    const guessed = v.steps.slice(0, i + 1).map((s, j) => [s, v.answers[j]] as const).filter(([s, a]) => s.what === "layout" && s.expected && a !== null);
    ok(guessed.length >= 2 && guessed.slice(-2).every(([s, a]) => s.expected === a), "the last two expected layouts were not both right");
  }
  ok(seen > 0, "sure was never offered");
});

test("welcome: it offers few when every look was shown and none was liked", () => {
  const v = play(begin(oneKit(), 4), () => null);
  same(v.offers.filter((o) => o === "few").length, 1, "few once");
  const at = v.offers.indexOf("few");
  const shown = new Set(v.steps.slice(0, at + 1).flatMap((s) => (s.what === "style" ? s.options.map((o) => o.look) : [])));
  same(shown.size, 16, "looks shown when few was offered");
  ok(!v.offers.includes("enough"), "enough with no picks");
});

// ---------- the same answers, the same steps ----------

test("welcome: the same seed and answers give the same steps; another seed another order", () => {
  const a = play(begin(ten(), 42), random(5));
  const b = play(begin(ten(), 42), random(5));
  same(b.steps, a.steps, "replayed");
  const others = [43, 44, 45].map((s) => play(begin(ten(), s), random(5)));
  ok(others.some((o) => JSON.stringify(o.steps) !== JSON.stringify(a.steps)), "another seed gave the same steps");
});

// ---------- the result ----------

test("welcome: the result names the chips that are clear", () => {
  const doc = four();
  const steps: Step[] = [
    { number: 1, kind: "signin", what: "colour", mode: "colour", options: KITS.map((k) => option(k, { kit: k })), expected: null },
    styleStep(2, "form", ["a1", "b1", "c1", "d1"]),
    layoutStep(3, doc, "list", ["cards", "tiles", "rows"]),
    {
      number: 4,
      kind: "list",
      what: "room",
      mode: "room",
      options: (["compact", "normal", "roomy"] as const).map((d) => option(d, { density: d })),
      expected: null,
    },
  ];
  const r = result(handMade(doc, steps, ["k2", "b1", "rows", "roomy"]));
  same(
    r.chips.map((c) => [c.what, c.id]),
    [["colour", "k2"], ["style", "b1"], ["room", "roomy"], ["layout", "rows"]],
    "chips",
  );
  same(r.chips[3]!.kind, "list", "the layout chip's kind");
  same(r.picks, [
    { kind: "signin", step: "colour", shown: KITS, chosen: "k2" },
    { kind: "form", step: "style", shown: ["a1", "b1", "c1", "d1"], chosen: "b1" },
    { kind: "list", step: "layout", shown: ["cards", "tiles", "rows"], chosen: "rows" },
    { kind: "list", step: "room", shown: ["compact", "normal", "roomy"], chosen: "roomy" },
  ], "picks");
  same([r.kit, r.look, r.density], ["k2", "b1", "roomy"], "kit, look, density");
  same(r.number, numberOf(doc, r), "the number");
  same(result(handMade(doc, steps.slice(0, 2), ["k2", "b1"])).chips, [], "chips before three picks");
});

// ---------- the count and the numbers ----------

test("welcome: the count is kits × looks × 3 × the ways of each kind", () => {
  same(count(small()), 2 * 2 * 3 * 4 * 3, "small");
  same(count(four()), 3 * 16 * 3 * 4 * 4 * 4 * 3, "four kinds");
});

test("welcome: every combination has its own number, from 1 to the count", () => {
  const doc = small();
  const seen = new Set<number>();
  for (const kit of doc.kits)
    for (const look of doc.looks)
      for (const density of ["compact", "normal", "roomy"] as const)
        for (const s of doc.kinds[0]!.ways)
          for (const l of doc.kinds[1]!.ways) {
            const n = numberOf(doc, { kit: kit.id, look: look.id, density, ways: { signin: s.id, list: l.id } });
            ok(Number.isInteger(n) && n >= 1 && n <= count(doc), `number ${n}`);
            seen.add(n);
          }
  same(seen.size, count(doc), "different numbers");
});

// ---------- the deck ----------

test("welcome: the deck is whole combinations in a fixed order for a seed", () => {
  const doc = four();
  const d = deck(doc, 20261215, 12);
  same(d.length, 12, "length");
  same(deck(doc, 20261215, 12), d, "the same seed");
  same(card(doc, 20261215, 5), d[5], "one card");
  d.forEach((c, i) => {
    same(c.kit, KITS[i % KITS.length], "the kits in turn");
    same(Object.keys(c.ways).sort(), doc.kinds.map((k) => k.id).sort(), "a way for every kind");
    same(c.ways[c.kind], c.way, "the way shown");
    same(c.number, numberOf(doc, c), "its number");
  });
  same(new Set(d.slice(0, 4).map((c) => c.kind)).size, 4, "the first four show four kinds");
  same(new Set(d.slice(0, 4).map((c) => familyOf(c.look))).size, 4, "the first four in four families");
});

// ---------- a later visit ----------

test("welcome: a later visit asks layouts only, unasked kinds first, in the look known", () => {
  const known = {
    kit: "k2",
    look: "b2",
    density: "roomy" as const,
    taste: { v: 1 as const, looks: { b2: 2 }, traits: { "frame=split": 1 }, ways: { form: "brand" } },
    asked: ["signin", "form"],
  };
  for (let seed = 1; seed <= 20; seed++) {
    const v = play(beginLater(ten(), seed, known), random(seed));
    ok(v.steps.length >= 1 && v.steps.length <= LATER_STEPS, `steps: ${v.steps.length}`);
    ok(picks(v) <= LATER_PICKS, `picks: ${picks(v)}`);
    ok(v.steps.every((s) => s.what === "layout"), "a step that is not a layout");
    ok(v.steps.every((s) => s.options.every((o) => o.look === "b2" && o.kit === "k2" && o.density === "roomy")), "not in the look known");
    ok(v.steps.every((s) => !known.asked.includes(s.kind)), "an asked kind while others were left");
    ok(!v.offers.some((o) => o === "enough" || o === "sure" || o === "few"), "an offer other than end");
    const r = result(v);
    same([r.kit, r.look, r.density], ["k2", "b2", "roomy"], "what is known");
    same(r.taste.ways.form, "brand", "a known way");
    ok(r.taste.traits["frame=split"] !== undefined, "the known traits");
  }
  const all = { ...known, asked: ten().kinds.map((k) => k.id) };
  const v = play(beginLater(ten(), 1, all), () => null);
  ok(v.steps.length >= 1 && v.steps.length <= LATER_STEPS, "with every kind asked, it still asks");
});

test("welcome: a document with a kind of no ways is refused", () => {
  const d = four();
  d.kinds[2]!.ways = [];
  for (const start of [() => begin(d, 1), () => beginLater(d, 1, { kit: "k1", look: "a1", density: "normal", taste: { v: 1, looks: {}, traits: {}, ways: {} }, asked: [] })]) {
    let message = "";
    try {
      start();
    } catch (e) {
      message = e instanceof Error ? e.message : String(e);
    }
    ok(message.includes("detail") && message.includes("no ways"), `the error: ${message}`);
  }
});
