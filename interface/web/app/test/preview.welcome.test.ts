// The gallery's page for the welcome: where its address says the welcome
// begins, the document it is shown with, and what it does when the welcome
// ends. The welcome's own side of beginning anywhere is in welcome.views.
import { test, same, ok } from "./harness";
import { stage, unstage } from "./fixtures";
import { ENTRY_KEY, TAB_KEY } from "../src/firstvisit";
import { asked, show, wearing } from "../src/preview/welcome";
import { button, frameOf, heading, press, served, until, words } from "./welcome.stage";

test("the gallery's welcome: its address says where the welcome begins", () => {
  same(asked(""), { seed: 1, mode: "auto", from: {}, kit: "", kits: 0, later: false }, "nothing asked");
  same(
    asked("?seed=7&answers=2,1,-,3&view=closer&option=2&select=3&mode=dark&kit=ocean&kits=4&later=1"),
    { seed: 7, mode: "dark", from: { answers: [2, 1, null, 3], view: "closer", option: 2, select: 3 }, kit: "ocean", kits: 4, later: true },
    "everything asked",
  );
  for (const view of ["opening", "pick", "closer", "result"]) {
    same(asked(`?view=${view}`).from, { view }, `the view ${view}`);
  }
  same(asked("?mode=light").mode, "light", "the mode light");
  // What is not on its list is as if not asked; an answer that is no number is none.
  same(
    asked("?seed=x&answers=0,a,,2&view=home&option=-1&select=1.5&mode=night&kits=0&later=yes"),
    { seed: 1, mode: "auto", from: { answers: [null, null, null, 2] }, kit: "", kits: 0, later: false },
    "values that are not on their lists",
  );
});

test("the gallery's welcome: a kit named is the brand's own, the first of as many as asked", async () => {
  const doc = await served();
  ok(doc.kits.length >= 3, "the served document has fewer than three kits");
  const third = doc.kits[2]!;
  const worn = wearing(doc, third.id, 0);
  same(worn.kits.map((k) => k.id), [third.id, ...doc.kits.filter((k) => k !== third).map((k) => k.id)], "the kit named comes first, the others keep their order");
  same(worn.brand, third.name, "the brand is named by its kit");
  same(wearing(doc, third.id, 2).kits.map((k) => k.id), [third.id, doc.kits[0]!.id], "two kits asked");
  same(wearing(doc, "", 1).kits.map((k) => k.id), [doc.kits[0]!.id], "one kit asked, none named");
  same(wearing(doc, "no such kit", 0), doc, "a kit that is not offered changes nothing");
  same(wearing(doc, "", 99).kits.length, doc.kits.length, "more kits asked than there are");
});

test("the gallery's welcome: a kit the gallery offers without a label is called by its name in the gallery", async () => {
  const doc = await served();
  const bare = { ...doc, kits: doc.kits.map((k, i) => (i === 1 ? { ...k, label: "" } : k)) };
  const worn = wearing(bare, "", 0);
  same(worn.kits.map((k) => k.label), [doc.kits[0]!.label, doc.kits[1]!.id, ...doc.kits.slice(2).map((k) => k.label)], "the labels");
  same(worn.colours, doc.colours, "the colours");
});

test("the gallery's welcome: it shows the view asked for, and when the welcome ends it says what the page would keep and keeps nothing", async () => {
  const kept = () => [window.localStorage.getItem(ENTRY_KEY), window.sessionStorage.getItem(TAB_KEY)];
  const before = kept();
  const doc = await served();
  const host = stage(1280);
  try {
    const shown = await show(host, `?seed=3&answers=1,1,1&view=result&mode=dark&kit=${doc.kits[1]!.id}`);
    ok(shown, "the welcome did not load");
    const frame = frameOf(host);
    same(frame.dataset.mode, "dark", "the mode asked for");
    same(words(heading(host)), "That’s enough to start.", "the view asked for: the result after three picks");
    same(words(frame.querySelector(".mw-name")), doc.kits[1]!.name, "the brand wears the kit named");
    press(host, "Continue");
    await until("the page says how the welcome ended", () => host.querySelector("pre") !== null);
    ok(words(host).includes("finished"), `the page does not say the welcome was finished: ${words(host)}`);
    const entry = JSON.parse(host.querySelector("pre")!.textContent ?? "") as Record<string, unknown>;
    same(Object.keys(entry), ["v", "state", "look", "kit", "density", "mode", "way", "taste", "picks", "at", "saved"], "the entry the page would keep");
    same([entry.state, entry.kit, entry.saved], ["done", doc.kits[1]!.id, false], "its state, kit and whether it is saved");
    ok(host.querySelector<HTMLAnchorElement>("a[href]"), "no link to begin again");
    same(kept(), before, "the browser's storage after the welcome ended");
    shown.stop();
  } finally {
    unstage();
  }
});

test("the gallery's welcome: a later visit is asked for in the address", async () => {
  const host = stage(1280);
  try {
    const shown = await show(host, "?later=1&seed=5");
    ok(shown, "the welcome did not load");
    same(words(host.querySelector(".mw-count")), "Check-in: pick 1 of 3", "the progress of a later visit");
    ok(button(host, "Not now"), "a later visit offers Not now");
    press(host, "Not now");
    await until("the page says how the welcome ended", () => words(host).includes("put off"));
    same(host.querySelector("pre"), null, "an entry shown for a visit put off");
    shown.stop();
  } finally {
    unstage();
  }
});
