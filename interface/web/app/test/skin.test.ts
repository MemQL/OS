// A look's skin: one stylesheet, added to the page once, that a screen waits
// for a moment at most. The skins of the looks the drawing tests walk are
// worn here first, so every test after this file draws them in their skins.
import { test, ok, same } from "./harness";
import { LOOKS, drawAt, lookOf, stateAt, unstage, viewOf } from "./fixtures";
import { SKIN_WAIT_MS, wearSkin } from "../src/draw/plain/skin";

/** The page's stylesheet links to the address. */
function links(href: string): HTMLLinkElement[] {
  return [...document.head.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]')].filter((l) => l.getAttribute("href") === href);
}

test("wearSkin resolves at once for a look with no skin", async () => {
  const before = document.head.querySelectorAll("link").length;
  for (const id of ["quiet", "paper"] as const) {
    const look = lookOf(id);
    same(look.skin, false, `${id} has no skin`);
    let done = false;
    const wearing = wearSkin(look).then(() => (done = true));
    await Promise.resolve();
    ok(done, `${id}: wearSkin did not resolve at once`);
    await wearing;
  }
  same(document.head.querySelectorAll("link").length, before, "links added for looks with no skin");
});

test("wearSkin adds one link for two calls and resolves when it has loaded", async () => {
  const tidy = lookOf("tidy");
  same(tidy.skin, true, "tidy has a skin");
  await Promise.all([wearSkin(tidy), wearSkin(tidy)]);
  const added = links("/skin/tidy.css");
  same(added.length, 1, "links to /skin/tidy.css");
  ok(added[0]!.sheet && added[0]!.sheet.cssRules.length > 0, "the skin resolved before its stylesheet loaded");
  await wearSkin(tidy);
  same(links("/skin/tidy.css").length, 1, "links to /skin/tidy.css after a third call");
});

test("every look the drawing tests walk wears its skin before they draw", async () => {
  for (const id of LOOKS) {
    const look = lookOf(id);
    await wearSkin(look);
    if (look.skin) ok(links(`/skin/${id}.css`)[0]?.sheet?.cssRules.length, `${id}: its skin did not load`);
  }
});

test("a view in tidy wears its skin, and a view in quiet does not", () => {
  try {
    for (const mode of ["light", "dark"] as const) {
      const tidy = drawAt(viewOf("sign-in", 0, "tidy", "neutral"), stateAt("start"), 1280, { mode }).host;
      const worn = getComputedStyle(tidy).backgroundColor;
      const quiet = drawAt(viewOf("sign-in", 0, "quiet", "neutral"), stateAt("start"), 1280, { mode }).host;
      ok(worn !== getComputedStyle(quiet).backgroundColor, `${mode}: tidy's page is quiet's colour, ${worn}`);
    }
  } finally {
    unstage();
  }
});

test("every look's skin is worn, and square and grouped are each unlike quiet", async () => {
  await Promise.all(LOOKS.map((id) => wearSkin(lookOf(id))));
  try {
    for (const mode of ["light", "dark"] as const) {
      const quiet = drawAt(viewOf("sign-in", 0, "quiet", "neutral"), stateAt("start"), 1280, { mode }).host;
      const radius = getComputedStyle(quiet.querySelector(".mi-action")!).borderRadius;
      const square = drawAt(viewOf("sign-in", 0, "square", "neutral"), stateAt("start"), 1280, { mode }).host;
      same(getComputedStyle(square.querySelector(".mi-action")!).borderRadius, "0px", `${mode}: square's action is rounded`);
      const grouped = drawAt(viewOf("sign-in", 0, "grouped", "neutral"), stateAt("start"), 1280, { mode }).host;
      const page = getComputedStyle(grouped).backgroundColor;
      ok(page !== getComputedStyle(quiet).backgroundColor, `${mode}: grouped's page is quiet's colour, ${page}`);
      ok(radius !== "0px", `${mode}: quiet's action is square`);
    }
  } finally {
    unstage();
  }
});

test("wearSkin resolves after its wait when the address never answers", async () => {
  const href = "/_slow/skin/tidy.css";
  const start = performance.now();
  try {
    await wearSkin(lookOf("tidy"), { at: "/_slow/skin/" });
    const took = performance.now() - start;
    ok(took >= SKIN_WAIT_MS - 50 && took < SKIN_WAIT_MS + 1000, `wearSkin took ${Math.round(took)} ms, want about ${SKIN_WAIT_MS}`);
    same(SKIN_WAIT_MS, 1500, "the wait");
    same(links(href).length, 1, "links to the address that never answers");
  } finally {
    for (const l of links(href)) l.remove();
  }
});

test("wearSkin resolves when the skin fails to load", async () => {
  const href = "/nowhere/tidy.css";
  const start = performance.now();
  try {
    await wearSkin(lookOf("tidy"), { at: "/nowhere/" });
    ok(performance.now() - start < SKIN_WAIT_MS, "wearSkin waited out a skin that had failed");
    same(links(href).length, 1, "links to the address that fails");
  } finally {
    for (const l of links(href)) l.remove();
  }
});

test("the host carries data-look while drawn, and destroy takes it off", () => {
  try {
    for (const look of ["quiet", "tidy", "square", "grouped", "paper", "tonal", "soft", "glass", "bold", "playful", "raised", "swiss", "terminal", "editorial", "blueprint", "sketch"] as const) {
      const { host, drawing } = drawAt(viewOf("sign-in", 0, look, "neutral"), stateAt("start"), 1280);
      same(host.dataset.look, look, `${look}: data-look`);
      drawing.destroy();
      ok(!host.hasAttribute("data-look"), `${look}: data-look stays after destroy`);
    }
  } finally {
    unstage();
  }
});

test("the skin of every look the drawing tests walk is worn, and has loaded", async () => {
  for (const id of LOOKS) {
    const look = lookOf(id);
    if (!look.skin) continue;
    await wearSkin(look);
    const worn = links(`/skin/${id}.css`);
    same(worn.length, 1, `${id}: links to /skin/${id}.css`);
    ok(worn[0]?.sheet !== null, `${id}: the skin has not loaded`);
  }
});
