// Reading the welcome's document: the one the test server serves, made by the
// instance's own function from the built-in kits, every look and the
// examples; and documents that lack a part.
import { test, ok, same } from "./harness";
import { parseWelcome } from "../src/welcome/parse";

async function served(): Promise<unknown> {
  const res = await fetch("/_interface/welcome");
  same(res.status, 200, "the status");
  return res.json();
}

test("welcome doc: the document the instance serves is read", async () => {
  const doc = parseWelcome(await served());
  same(doc.format, 1, "the format");
  same(doc.draw, "plain", "the way to draw");
  same(doc.kits.length, 7, "the kits");
  same(doc.kits[0]?.id, "evergreen", "the first kit");
  same(doc.brand, doc.kits[0]?.name, "the brand");
  ok(doc.looks.length > 0, "no look");
  for (const l of doc.looks) {
    for (const k of doc.kits) {
      ok(doc.colours[l.id]?.[k.id]?.dark.background, `no colours for ${l.id} in ${k.id}`);
    }
  }
  same(doc.kinds.map((k) => k.id).slice(0, 4), ["signin", "form", "detail", "list"], "the kinds");
  ok(doc.kinds.every((k) => k.ways.every((w) => w.traits.length > 0)), "a way has no traits");
});

/** The served document with one change made to a copy of it. */
async function changed(change: (d: Record<string, any>) => void): Promise<unknown> {
  const d = structuredClone(await served()) as Record<string, any>;
  change(d);
  return d;
}

function refused(doc: unknown, why: string): void {
  let threw = false;
  try {
    parseWelcome(doc);
  } catch {
    threw = true;
  }
  ok(threw, `a document ${why} was read`);
}

test("welcome doc: a document that lacks a part is refused", async () => {
  refused(null, "that is null");
  refused(await changed((d) => (d.format = 2)), "of format 2");
  refused(await changed((d) => (d.kits = [])), "with no kit");
  refused(await changed((d) => delete d.kits[0].label), "with a kit with no label");
  refused(await changed((d) => (d.looks = [])), "with no look");
  refused(await changed((d) => delete d.looks[0].values), "with a look with no values");
  refused(await changed((d) => delete d.colours[d.looks[0].id][d.kits[1].id]), "lacking a kit's colours in a look");
  refused(await changed((d) => delete d.colours[d.looks[0].id][d.kits[0].id].light.accent), "lacking a colour");
  refused(await changed((d) => (d.kinds = [])), "with no kind");
  refused(await changed((d) => (d.kinds[0].ways = [])), "with a kind with no way");
  refused(await changed((d) => (d.kinds[0].ways[0].traits = "frame=center")), "with traits that are not a list");
  refused(await changed((d) => delete d.kinds[0].state.step), "with a state with no step");
  refused(await changed((d) => (d.kinds[3].room = "nosuch")), "with a room that is not a way");
});

test("welcome doc: a field the page does not know is let through", async () => {
  const doc = parseWelcome(await changed((d) => (d.later = { more: true })));
  same(doc.kits.length, 7, "the kits");
});
