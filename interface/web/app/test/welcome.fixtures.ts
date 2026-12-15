// Welcome documents for the rules' tests: four kinds as the product has at
// first, ten kinds, and either with one kit. Sixteen looks in four families.
// Arrangements, contents and palettes are not read by the rules, so they are
// left loose.
import type { Arrangement, Contents, LookValues, Palette } from "../src/view";
import type { WelcomeDoc, WelcomeKind, WelcomeWay } from "../src/welcome/types";

export const FAMILIES = ["a", "b", "c", "d"];
/** a1 … d4: the look's family is its letter. */
export const LOOKS = FAMILIES.flatMap((f) => [1, 2, 3, 4].map((n) => f + n));
export const familyOf = (look: string): string => look.slice(0, 1);

const loose = <T>(v: unknown): T => v as T;

function way(id: string, traits: string[]): WelcomeWay {
  return { id, label: "Way " + id, arrangement: loose<Arrangement>({ screen: "x" }), traits };
}

function kind(id: string, group: string, ways: WelcomeWay[], room?: string): WelcomeKind {
  const k: WelcomeKind = {
    id,
    name: "A " + id,
    group,
    contents: loose<Contents>({ format: 1, screen: id, steps: [] }),
    state: { step: "one" },
    ways,
  };
  if (room) k.room = room;
  return k;
}

const FOUR: WelcomeKind[] = [
  kind("signin", "entry", [
    way("panel", ["frame=center", "surface=panel", "align=center"]),
    way("bare", ["frame=center", "surface=plain", "align=start"]),
    way("split", ["frame=split", "surface=plain", "align=start"]),
    way("backdrop", ["frame=full", "surface=panel", "align=center"]),
  ]),
  kind("form", "entry", [
    way("panel", ["frame=center", "surface=panel"]),
    way("bare", ["frame=center", "surface=plain"]),
    way("brand", ["frame=split", "surface=plain"]),
    way("bar", ["frame=bar", "surface=plain"]),
  ]),
  kind("detail", "browse", [
    way("centred", ["frame=center", "align=center"]),
    way("left", ["frame=center", "align=start"]),
    way("brand", ["frame=split", "align=start"]),
    way("bar", ["frame=bar", "align=start"]),
  ]),
  kind(
    "list",
    "browse",
    [
      way("cards", ["frame=bar", "collection=cards"]),
      way("tiles", ["frame=bar", "collection=tiles"]),
      way("rows", ["frame=bar", "collection=rows"]),
    ],
    "rows",
  ),
];

const SIX_MORE: WelcomeKind[] = [
  kind("home", "browse", [way("tiles", ["frame=bar", "collection=tiles"]), way("feed", ["frame=bar", "collection=feed"])]),
  kind("numbers", "figures", [
    way("tiles", ["frame=bar", "figures=tiles"]),
    way("table", ["frame=bar", "figures=table"]),
    way("hero", ["frame=bar", "figures=hero"]),
  ], "table"),
  kind("share", "figures", [way("pie", ["frame=bar", "share=pie"]), way("bars", ["frame=bar", "share=bars"])]),
  kind("calendar", "time", [way("month", ["frame=bar", "calendar=month"]), way("agenda", ["frame=bar", "calendar=agenda"])]),
  kind("notice", "time", [way("only", ["frame=center"])]),
  kind("groups", "people", [
    way("board", ["frame=bar", "groups=board"]),
    way("table", ["frame=bar", "groups=table", "collection=rows"]),
  ]),
];

function colours(kits: string[]): WelcomeDoc["colours"] {
  const p = loose<Palette>({ background: "#fff" });
  return Object.fromEntries(LOOKS.map((l) => [l, Object.fromEntries(kits.map((k) => [k, { light: p, dark: p }]))]));
}

function doc(kits: string[], kinds: WelcomeKind[]): WelcomeDoc {
  return {
    format: 1,
    brand: "Sample",
    kits: kits.map((id) => ({ id, name: "Kit " + id, label: "Kit " + id })),
    looks: LOOKS.map((id) => ({
      id,
      name: "Look " + id,
      label: "Look " + id,
      family: familyOf(id),
      values: loose<LookValues>({ id }),
    })),
    colours: colours(kits),
    kinds: JSON.parse(JSON.stringify(kinds)) as WelcomeKind[],
    draw: "plain",
  };
}

export const KITS = ["k1", "k2", "k3"];

/** Four kinds, three kits. */
export const four = (): WelcomeDoc => doc(KITS, FOUR);
/** Ten kinds, three kits. */
export const ten = (): WelcomeDoc => doc(KITS, [...FOUR, ...SIX_MORE]);
/** Four kinds, one kit. */
export const oneKit = (): WelcomeDoc => doc(["k1"], FOUR);
/** A small document whose combinations can all be counted: two kits, the first two looks, two kinds. */
export const small = (): WelcomeDoc => {
  const d = doc(["k1", "k2"], [FOUR[0]!, FOUR[3]!]);
  d.looks = d.looks.slice(0, 2);
  return d;
};

/** A small seeded generator for the tests' own choices. */
export function chance(seed: number): () => number {
  let s = seed >>> 0;
  return () => {
    s = (Math.imul(s, 1664525) + 1013904223) >>> 0;
    return s / 4294967296;
  };
}

/** Two kinds of two groups, three kits; the list has room. */
export const twoKinds = (): WelcomeDoc => doc(KITS, [FOUR[0]!, FOUR[3]!]);
/** One kind, the list with room, three kits. */
export const oneKind = (): WelcomeDoc => doc(KITS, [FOUR[3]!]);
