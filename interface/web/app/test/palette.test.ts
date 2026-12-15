// The palette's names are listed twice in the page: in the view's parser and
// in the welcome's, which imports no value from outside its folder. The
// welcome's list is not exported, so it is read by what its parser accepts
// and refuses: both parsers want exactly the colours of PALETTE.
import { test, ok, same } from "./harness";
import { PALETTE, parseView } from "../src/view";
import { parseWelcome } from "../src/welcome/parse";
import golden from "./data/view.sign-in.json";

type Doc = Record<string, any>;

async function served(): Promise<Doc> {
  const res = await fetch("/_interface/welcome");
  same(res.status, 200, "the welcome's status");
  return (await res.json()) as Doc;
}

/** A palette of exactly the names given, each black. */
function paletteOf(names: readonly string[]): Record<string, string> {
  return Object.fromEntries(names.map((n) => [n, "#000000"]));
}

/** The document with every palette in it replaced by one of exactly the names given. */
function withPalettes(doc: Doc, names: readonly string[]): Doc {
  const d = structuredClone(doc);
  for (const byKit of Object.values(d.colours as Record<string, Record<string, Doc>>)) {
    for (const c of Object.values(byKit)) {
      c.light = paletteOf(names);
      c.dark = paletteOf(names);
    }
  }
  return d;
}

function reads(parse: (d: unknown) => unknown, doc: unknown): boolean {
  try {
    parse(doc);
    return true;
  } catch {
    return false;
  }
}

/** The golden view with both palettes of exactly the names given. */
function viewWith(names: readonly string[]): Doc {
  const v = structuredClone(golden) as Doc;
  v.colours = { light: paletteOf(names), dark: paletteOf(names) };
  return v;
}

test("the view's and the welcome's parsers want the same eighteen colours", async () => {
  same(PALETTE.length, 18, "the colours of a palette");
  const doc = await served();
  ok(reads(parseWelcome, withPalettes(doc, PALETTE)), "the welcome refused a document whose palettes have the eighteen");
  ok(reads(parseView, viewWith(PALETTE)), "the view refused a view whose palettes have the eighteen");
  const more = [...PALETTE, "nineteenth"];
  ok(reads(parseWelcome, withPalettes(doc, more)), "the welcome refused a nineteenth colour");
  ok(reads(parseView, viewWith(more)), "the view refused a nineteenth colour");
  for (const name of PALETTE) {
    const less = PALETTE.filter((n) => n !== name);
    ok(!reads(parseWelcome, withPalettes(doc, less)), `the welcome read palettes without ${name}`);
    ok(!reads(parseView, viewWith(less)), `the view read palettes without ${name}`);
  }
});

test("the colours come in PALETTE's order from the instance, to the view and to the welcome", async () => {
  const doc = await served();
  for (const byKit of Object.values(doc.colours as Record<string, Record<string, Doc>>)) {
    for (const c of Object.values(byKit)) {
      same(Object.keys(c.light), [...PALETTE], "a welcome palette's colours");
      same(Object.keys(c.dark), [...PALETTE], "a welcome palette's colours");
    }
  }
  same(Object.keys((golden as Doc).colours.light), [...PALETTE], "a view palette's colours");
});
