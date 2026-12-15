// The welcome's rules over a few hundred made-up people, each with a
// favourite look, favourite traits, a colour and an amount of room, who answer
// by their favourites with a little noise. Every visit must keep the limits,
// ask the colour once and first, keep kinds apart, end, and keep the colour
// picked; and a person who makes four picks or more ends in their own family
// of looks nearly always.
import { test, ok } from "./harness";
import { answer, begin, beginLater, next, result, MOST_PICKS, MOST_STEPS, LATER_PICKS, LATER_STEPS, type Step, type Visit } from "../src/welcome/rules";
import type { Density, WelcomeDoc } from "../src/welcome/types";
import { chance, familyOf, four, LOOKS, oneKit, ten } from "./welcome.fixtures";

interface Person {
  look: string;
  traits: string[];
  kit: string;
  density: Density;
}

const NOISE = 0.05;

function answerAs(doc: WelcomeDoc, p: Person, s: Step, r: () => number): string | null {
  const any = () => s.options[Math.floor(r() * s.options.length)]!.id;
  if (r() < NOISE) return any();
  switch (s.what) {
    case "colour":
      return s.options.find((o) => o.kit === p.kit)?.id ?? null;
    case "room":
      return s.options.find((o) => o.density === p.density)?.id ?? null;
    case "style": {
      const fav = s.options.find((o) => o.look === p.look);
      if (fav) return fav.id;
      const kin = s.options.filter((o) => familyOf(o.look) === familyOf(p.look));
      if (kin.length) return kin[Math.floor(r() * kin.length)]!.id;
      return r() < 0.5 ? null : any();
    }
    case "layout": {
      return s.options
        .map((o, i) => {
          const way = doc.kinds.find((k) => k.id === s.kind)!.ways.find((w) => w.id === o.way)!;
          return { id: o.id, n: way.traits.filter((t) => p.traits.includes(t)).length + r() * 0.5, i };
        })
        .sort((a, b) => b.n - a.n)[0]!.id;
    }
  }
}

function windowOf(d: WelcomeDoc): number {
  return Math.max(1, Math.min(3, d.kinds.length - 2));
}

function person(d: WelcomeDoc, r: () => number): Person {
  const traits = [...new Set(d.kinds.flatMap((k) => k.ways.flatMap((w) => w.traits)))];
  const two = [0, 1].map(() => traits[Math.floor(r() * traits.length)]!);
  return {
    look: LOOKS[Math.floor(r() * LOOKS.length)]!,
    traits: two,
    kit: d.kits[Math.floor(r() * d.kits.length)]!.id,
    density: (["compact", "normal", "roomy"] as const)[Math.floor(r() * 3)]!,
  };
}

/** One visit, answered by the person; it stops after `stopAt` picks when given. */
function visit(d: WelcomeDoc, seed: number, p: Person, r: () => number, stopAt = 0): { v: Visit; problems: string[] } {
  const problems: string[] = [];
  let v = begin(d, seed);
  let guard = 0;
  for (; guard < 40; guard++) {
    const s = next(v);
    if (!s) break;
    v = answer(v, answerAs(d, p, s, r));
    if (stopAt && v.answers.filter((a) => a !== null).length >= stopAt) break;
  }
  if (guard >= 40) problems.push("did not end");
  const picks = v.answers.filter((a) => a !== null).length;
  if (picks > MOST_PICKS) problems.push(`${picks} picks`);
  if (v.steps.length > MOST_STEPS) problems.push(`${v.steps.length} steps`);
  const colours = v.steps.map((s, i) => [s, i] as const).filter(([s]) => s.what === "colour");
  if (d.kits.length > 1 && (colours.length !== 1 || colours[0]![1] !== 0)) problems.push("the colour was not asked once and first");
  if (d.kits.length === 1 && colours.length) problems.push("a colour step with one kit");
  const size = windowOf(d);
  v.steps.forEach((s, i) => {
    if (!s.forced && v.steps.slice(Math.max(0, i - size), i).some((b) => b.kind === s.kind)) problems.push(`${s.kind} again at step ${i + 1}`);
  });
  const res = result(v);
  const chosen = colours.length ? v.answers[0] : null;
  if (res.kit !== (chosen ?? d.kits[0]!.id)) problems.push(`the colour kept is ${res.kit}, picked ${chosen}`);
  return { v, problems };
}

function laterVisit(d: WelcomeDoc, seed: number, before: Visit, p: Person, r: () => number): string[] {
  const res = result(before);
  const asked = [...new Set(before.steps.filter((s, i) => s.what === "layout" && i < before.answers.length).map((s) => s.kind))];
  let v = beginLater(d, seed, { kit: res.kit, look: res.look, density: res.density, taste: res.taste, asked });
  for (let guard = 0; guard < 10; guard++) {
    const s = next(v);
    if (!s) break;
    v = answer(v, answerAs(d, p, s, r));
  }
  const problems: string[] = [];
  if (next(v)) problems.push("a later visit that did not end");
  if (v.steps.length > LATER_STEPS) problems.push(`a later visit of ${v.steps.length} steps`);
  if (v.answers.filter((a) => a !== null).length > LATER_PICKS) problems.push("a later visit of more than three picks");
  if (v.steps.some((s) => s.what !== "layout")) problems.push("a later visit that asks something other than a layout");
  if (v.steps.some((s) => s.options.some((o) => o.look !== res.look))) problems.push("a later visit in another look");
  const left = d.kinds.filter((k) => k.ways.length > 1 && !asked.includes(k.id)).map((k) => k.id);
  v.steps.forEach((s, i) => {
    const unaskedLeft = left.filter((k) => !v.steps.slice(0, i).some((b) => b.kind === k));
    if (asked.includes(s.kind) && unaskedLeft.length > 0) problems.push("a later visit asked an old kind while new ones were left");
  });
  return problems;
}

test("welcome: the simulation keeps every rule, and finds the family of looks", () => {
  const started = performance.now();
  const problems: string[] = [];
  let long = 0;
  let inFamily = 0;
  let visits = 0;
  for (const make of [four, ten, oneKit]) {
    const doc = make();
    for (let n = 1; n <= 100; n++) {
      const r = chance(n * 7919 + doc.kinds.length);
      const p = person(doc, r);
      for (const stopAt of [0, 4]) {
        const { v, problems: found } = visit(doc, n * 31 + stopAt, p, r, stopAt);
        visits++;
        problems.push(...found.map((f) => `${doc.kinds.length} kinds, person ${n}: ${f}`));
        if (v.answers.filter((a) => a !== null).length >= 4) {
          long++;
          if (familyOf(result(v).look) === familyOf(p.look)) inFamily++;
        }
        if (!stopAt) problems.push(...laterVisit(doc, n, v, p, r).map((f) => `${doc.kinds.length} kinds, person ${n}: ${f}`));
      }
    }
  }
  const took = performance.now() - started;
  ok(problems.length === 0, `${problems.length} problems, first: ${problems.slice(0, 5).join("; ")}`);
  ok(long > visits / 2, `only ${long} of ${visits} visits made four picks`);
  ok(inFamily >= 0.9 * long, `the look was in the favourite's family in ${inFamily} of ${long} visits`);
  ok(took < 5000, `the simulation took ${Math.round(took)} ms`);
});
