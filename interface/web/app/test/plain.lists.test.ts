// How the plain way to draw shows what a flow hands it: facts, a choice's
// options and a list of items, each item with its preview and its actions.
import { test, ok, same } from "./harness";
import {
  COLLECTIONS, drawAt, drawnAs, itemsOf, noSideways, own, parts, primaries, role, stage, stateAt, starterName, supplied, targets, unstage, viewOf,
} from "./fixtures";
import type { FlowState, Item } from "../src/state";
import type { View } from "../src/view";
import { plain } from "../src/draw/plain/plain";
import { show, type Flow } from "../src/flow/flow";

/** The starter of the screen with the name. */
function named(screen: string, name: string): number {
  for (let i = 0; i < 8; i++) {
    if (starterName(screen, i) === name) return i;
  }
  throw new Error(`${screen} has no starter named ${name}`);
}

/** The Screens page in its first starter, quiet and neutral. */
function screens(starter = 0): View {
  return viewOf("os/screens", starter, "quiet", "neutral");
}

/**
 * The state of the Screens page at manage, with what a flow supplies and more.
 * Its look has three options here, so these tests meet it as radio buttons;
 * the measurement of looks draws it with all sixteen, as a person meets it.
 */
function manage(view: View, more: Partial<FlowState> = {}): FlowState {
  const given = supplied(view, "manage");
  const look = [{ id: "first", label: "First" }, { id: "second", label: "Second" }, { id: "third", label: "Third" }];
  return { ...stateAt("manage"), ...given, options: { ...given.options, look }, ...more };
}

/** The item's element. */
function card(host: HTMLElement, id: string): HTMLElement {
  const li = own(host, `li[data-item="${id}"]`)[0];
  ok(li, `no item ${id}`);
  return li;
}

/** The item's button for the action, or null. */
function button(host: HTMLElement, item: string, action: string): HTMLButtonElement | null {
  return card(host, item).querySelector<HTMLButtonElement>(`button[data-item-action="${action}"]`);
}

/** n items, each with a preview of sign-in's starter at start, light. */
function withPreviews(view: View, n: number, label?: (i: number) => string): Item[] {
  const preview = viewOf("sign-in", 0, "quiet", "neutral");
  return itemsOf(view.contents.steps.find((s) => s.id === "manage")!.collection!, n, label).map((item) => ({
    ...item,
    preview: { view: preview, state: stateAt("start"), mode: "light" as const },
  }));
}

test("plain draws facts as a list of labelled values, and leaves out a fact with no value", () => {
  try {
    const view = viewOf("os/home", 0, "quiet", "neutral");
    const { host, drawing } = drawAt(view, { ...stateAt("home"), facts: { name: "A person", account: "self" } }, 1280);
    const facts = role(host, "facts");
    ok(facts, "no facts role");
    same(facts.tagName, "DL", "the facts' element");
    ok(facts.classList.contains("mi-facts"), "the facts have no class mi-facts");
    same([...facts.querySelectorAll("dt")].map((e) => e.textContent), ["Name", "Account"], "the labels");
    same([...facts.querySelectorAll("dd")].map((e) => e.textContent), ["A person", "self"], "the values");
    const order = [...facts.querySelectorAll("dt, dd")].map((e) => e.tagName);
    same(order, ["DT", "DD", "DT", "DD"], "each label before its value");
    drawing.update(stateAt("home"));
    same(role(host, "facts"), null, "a facts role with no value at all");
  } finally {
    unstage();
  }
});

test("plain draws a choice as a labelled group of radio buttons, with the state's pick checked", () => {
  try {
    const view = screens();
    const { host } = drawAt(view, manage(view, { values: { mode: "dark", look: "second" } }), 1280);
    const sets = [...role(host, "fields")!.querySelectorAll("fieldset")];
    same(sets.length, 4, "choices");
    for (const set of sets) ok(set.classList.contains("mi-choice"), "a choice has no class mi-choice");
    same(sets.map((s) => s.querySelector("legend")?.textContent), ["Screen", "Look", "Room", "Preview in"], "the legends");
    same([...sets[2]!.querySelectorAll<HTMLInputElement>("input")].map((r) => [r.value, r.closest("label")?.textContent]),
      [["compact", "Tight"], ["normal", "Balanced"], ["roomy", "Airy"]], "the options of room");
    const mode = [...sets[3]!.querySelectorAll<HTMLInputElement>("input")];
    same(mode.map((r) => [r.type, r.name, r.value, r.closest("label")?.textContent]),
      [["radio", "mode", "light", "Light"], ["radio", "mode", "dark", "Dark"]], "the options of mode");
    same(mode.map((r) => r.checked), [false, true], "the pick of mode");
    same([...sets[1]!.querySelectorAll<HTMLInputElement>("input")].map((r) => r.checked), [false, true, false], "the pick of look");
    same([...sets[0]!.querySelectorAll<HTMLInputElement>("input")].map((r) => r.checked), [false, false, false], "the pick of screen");
  } finally {
    unstage();
  }
});

test("plain takes a choice's options from the state when the field has none", () => {
  try {
    const view = screens();
    const options = { screen: [{ id: "identity/sign-in", label: "Sign in" }, { id: "os/home", label: "Home" }] };
    const { host, drawing } = drawAt(view, manage(view, { options }), 1280);
    same([...role(host, "fields")!.querySelectorAll("legend")].map((l) => l.textContent), ["Screen", "Room", "Preview in"], "the choices drawn");
    same([...host.querySelectorAll<HTMLInputElement>('input[name="screen"]')].map((r) => r.value), ["identity/sign-in", "os/home"], "the options of screen");
    // A field's own options win over the state's.
    drawing.update(manage(view, { options: { ...options, mode: [{ id: "x", label: "X" }, { id: "y", label: "Y" }] } }));
    same([...host.querySelectorAll<HTMLInputElement>('input[name="mode"]')].map((r) => r.value), ["light", "dark"], "the options of mode");
  } finally {
    unstage();
  }
});

test("plain reports a new pick once, with what it does", () => {
  try {
    const view = screens();
    const { host, acts } = drawAt(view, manage(view, { values: { screen: "first", mode: "light" } }), 1280);
    const second = host.querySelector<HTMLInputElement>('input[name="look"][value="second"]')!;
    second.closest("label")!.click();
    same(acts, [{ does: "pickLook", values: { screen: "first", look: "second", mode: "light" } }], "calls of act");
    second.closest("label")!.click();
    same(acts.length, 1, "calls of act after picking the same again");

    const quiet = screens();
    delete quiet.contents.steps.find((s) => s.id === "manage")!.fields!.find((f) => f.id === "mode")!.does;
    const other = drawAt(quiet, manage(quiet), 1280);
    other.host.querySelector<HTMLInputElement>('input[name="mode"][value="dark"]')!.click();
    same(other.acts, [], "calls of act for a choice that does nothing");
  } finally {
    unstage();
  }
});

test("plain draws one card for each item, in order, with its label, marks and note", () => {
  try {
    const view = screens();
    const items: Item[] = [
      { id: "b", label: "Second", marks: ["Default", "Generated"], note: "Liked by 2" },
      { id: "a", label: "First" },
    ];
    const { host } = drawAt(view, manage(view, { items }), 1280);
    const list = role(host, "collection");
    ok(list, "no collection role");
    same(list.tagName, "SECTION", "the collection's element");
    ok(list.classList.contains("mi-collection"), "the collection has no class mi-collection");
    same(list.getAttribute("aria-label"), "Versions", "the collection's name");
    const lis = [...list.querySelectorAll<HTMLElement>("ul > li[data-item]")];
    same(lis.map((li) => li.dataset.item), ["b", "a"], "the items");
    const first = lis[0]!;
    const texts = [...first.children].map((e) => e.textContent);
    same(texts.slice(0, 3), ["Second", "DefaultGenerated", "Liked by 2"], "label, marks and note, in order");
    ok(first.children[3]!.querySelector("button"), "the actions come after the note");
    same(lis[1]!.children[0]!.textContent, "First", "an item with no marks or note starts with its label");
    same(lis[1]!.children.length, 2, "an item with no marks or note: its label and its actions");
  } finally {
    unstage();
  }
});

test("plain names an item's action by the action and the item", () => {
  try {
    const view = screens();
    const { host } = drawAt(view, manage(view), 1280);
    const like = button(host, "v1", "like")!;
    same(like.getAttribute("aria-label"), "Like: Version 1", "the name of like");
    same(like.textContent, "Like", "the text of like");
    same(like.type, "button", "the type");
    same(button(host, "v2", "make-default")!.getAttribute("aria-label"), "Make default: Version 2", "the name of make default");
    ok(!like.hasAttribute("data-action"), "an item's action is taken for a step's action");
  } finally {
    unstage();
  }
});

test("plain marks a toggle action as pressed when the item says it is on", () => {
  try {
    const view = screens();
    const { host } = drawAt(view, manage(view), 1280);
    same(button(host, "v2", "like")!.getAttribute("aria-pressed"), "true", "like of v2, on");
    same(button(host, "v2", "dislike")!.getAttribute("aria-pressed"), "false", "dislike of v2");
    same(button(host, "v1", "like")!.getAttribute("aria-pressed"), "false", "like of v1");
    ok(!button(host, "v1", "make-default")!.hasAttribute("aria-pressed"), "make default is not a toggle");
  } finally {
    unstage();
  }
});

test("plain leaves out an action the item does not offer", () => {
  try {
    const view = screens();
    const { host } = drawAt(view, manage(view), 1280);
    same(button(host, "v3", "make-default"), null, "make default of v3");
    same([...card(host, "v3").querySelectorAll<HTMLElement>("button")].map((b) => b.dataset.itemAction), ["like", "dislike", "use-mine"], "the actions of v3");
    same([...card(host, "v1").querySelectorAll<HTMLElement>("button")].map((b) => b.dataset.itemAction), ["like", "dislike", "use-mine", "make-default"], "the actions of v1");
  } finally {
    unstage();
  }
});

test("plain reports a press of an item's action once, with the item", () => {
  try {
    const view = screens();
    const { host, acts } = drawAt(view, manage(view, { values: { mode: "dark" } }), 1280);
    button(host, "v2", "dislike")!.click();
    same(acts, [{ does: "dislike", values: { mode: "dark" }, item: "v2" }], "calls of act");
  } finally {
    unstage();
  }
});

test("plain holds an item's actions while the step is busy or held", () => {
  try {
    const view = screens();
    const { host, acts, drawing } = drawAt(view, manage(view, { held: true }), 1280);
    same(button(host, "v1", "like")!.getAttribute("aria-disabled"), "true", "aria-disabled when held");
    button(host, "v1", "like")!.click();
    same(acts.length, 0, "calls of act when held");
    drawing.update(manage(view, { busy: true }));
    same(button(host, "v1", "make-default")!.getAttribute("aria-disabled"), "true", "aria-disabled when busy");
    button(host, "v1", "make-default")!.click();
    same(acts.length, 0, "calls of act when busy");
    drawing.update(manage(view));
    ok(!button(host, "v1", "like")!.hasAttribute("aria-disabled"), "aria-disabled once released");
    button(host, "v1", "like")!.click();
    same(acts.length, 1, "calls of act once released");
  } finally {
    unstage();
  }
});

test("plain draws the empty sentence when there are no items", () => {
  try {
    const view = screens();
    const { host, drawing } = drawAt(view, manage(view, { items: [] }), 1280);
    const list = role(host, "collection");
    ok(list, "no collection role");
    same(list.textContent, "No versions yet.", "the collection's text");
    same(list.querySelectorAll("li").length, 0, "items");
    drawing.update(manage(view));
    same(role(host, "collection")!.querySelectorAll("li").length, 3, "items once there are some");
    drawing.update({ ...manage(view), items: undefined });
    same(role(host, "collection")!.textContent, "No versions yet.", "the collection's text with no items in the state");
  } finally {
    unstage();
  }
});

test("plain draws an item's preview inert, hidden from assistive technology, with no id the page already has", () => {
  const root = document.getElementById("stage")!;
  const page = document.createElement("div");
  root.append(page);
  const beside = plain.mount(page, viewOf("add-passkey", 0, "quiet", "neutral"), stateAt("start"), () => {});
  try {
    const view = screens();
    const preview = viewOf("add-passkey", 0, "quiet", "neutral");
    const items: Item[] = [
      { id: "a", label: "A", preview: { view: preview, state: stateAt("start"), mode: "dark" } },
      { id: "b", label: "B", preview: { view: screens(), state: manage(screens()), mode: "light" } },
    ];
    const { host } = drawAt(view, manage(view, { items, busy: true }), 1280);
    const boxes = [...host.querySelectorAll<HTMLElement>(".mi-preview")];
    same(boxes.length, 2, "previews");
    const box = boxes[0]!;
    same(card(host, "a").firstElementChild, box, "the preview comes first in its card");
    same(box.getAttribute("aria-hidden"), "true", "aria-hidden");
    same(getComputedStyle(box).pointerEvents, "none", "pointer events");
    const inner = box.querySelector<HTMLElement>(".mi")!;
    ok(inner.inert, "the preview is not inert");
    same(inner.dataset.mode, "dark", "the preview's mode");
    same(inner.dataset.step, "start", "the preview's step");
    // The page's state is busy; the preview's is not.
    ok(!inner.querySelector("[aria-disabled]"), "the page's state reached the preview");
    same(inner.querySelector("input")!.value, "", "the preview's field");
    // The box is 4 to 3, and the drawing in it is 1280 by 960, shown whole.
    const b = box.getBoundingClientRect();
    ok(Math.abs(b.width / b.height - 4 / 3) < 0.02, `the box is ${b.width} by ${b.height}`);
    same([inner.offsetWidth, inner.offsetHeight], [1280, 960], "the preview's own size");
    const r = inner.getBoundingClientRect();
    ok(Math.abs(r.width - b.width) < 1 && Math.abs(r.height - b.height) < 1, `the preview is drawn ${r.width} by ${r.height} in a box of ${b.width} by ${b.height}`);
    ok(inner.scrollHeight <= 960 && inner.scrollWidth <= 1280, `the preview scrolls: ${inner.scrollWidth} by ${inner.scrollHeight}`);
    const control = inner.querySelector<HTMLElement>("button")!;
    control.focus();
    ok(document.activeElement !== control, "a preview's button took focus");
    const ids = [...document.querySelectorAll("[id]")].map((e) => e.id);
    same(new Set(ids).size, ids.length, `ids ${ids.join(" ")} repeat`);
    ok(page.querySelector("#label") && !inner.querySelector("#label"), "the preview has the page's id label");
    const names = new Set(own<HTMLInputElement>(host, "input[type=radio]").map((e) => e.name));
    const inPreviews = [...host.querySelectorAll<HTMLInputElement>(".mi-preview input[type=radio]")];
    ok(names.size > 0 && inPreviews.length > 0, "no radio buttons to compare");
    for (const r of inPreviews) ok(!names.has(r.name), `the preview shares the radio group ${r.name} with the page`);
  } finally {
    unstage();
    beside.destroy();
    page.remove();
  }
});

test("plain draws a preview as its own version, untouched by the page around it", () => {
  try {
    const view = screens(named("os/screens", "split-brand"));
    same(view.arrangement.frame, "split", "the page's frame");
    const preview = viewOf("sign-in", named("sign-in", "centered-panel"), "paper", "neutral");
    const items: Item[] = [{ id: "a", label: "A", preview: { view: preview, state: stateAt("start"), mode: "light" } }];
    const { host } = drawAt(view, manage(view, { items }), 1280, { mode: "dark" });
    const inner = host.querySelector<HTMLElement>(".mi-preview .mi")!;
    same(inner.dataset.frame, "center", "the preview's frame");
    const columns = getComputedStyle(inner.querySelector(".mi-frame")!).gridTemplateColumns.split(" ");
    same(columns.length, 1, `the preview's columns ${columns.join(" ")}`);
    const bg = getComputedStyle(inner).backgroundColor;
    ok(bg !== getComputedStyle(host).backgroundColor, "the preview took the page's dark background");
    const column = getComputedStyle(inner.querySelector(".mi-column")!);
    same(column.borderTopStyle, "solid", "the preview's panel");
  } finally {
    unstage();
  }
});

test("plain takes an item's preview down with its item", () => {
  try {
    const view = screens();
    const items = withPreviews(view, 48);
    const { host, drawing } = drawAt(view, manage(view, { items }), 1280);
    same(host.querySelectorAll("[inert]").length, 48, "inert hosts with 48 items");
    const kept = card(host, "v2").querySelector(".mi-preview .mi-frame");
    const gone = card(host, "v10").querySelector<HTMLElement>(".mi-preview .mi")!;
    const changed = card(host, "v1").querySelector(".mi-preview .mi-frame");
    const next = items.slice(0, 4).map((item) => ({ ...item }));
    next[0] = { ...next[0]!, preview: { ...next[0]!.preview!, mode: "dark" } };
    drawing.update(manage(view, { items: next }));
    ok(host.querySelectorAll("[inert]").length <= 4, `${host.querySelectorAll("[inert]").length} inert hosts with 4 items`);
    same(card(host, "v2").querySelector(".mi-preview .mi-frame"), kept, "a preview that did not change was drawn again");
    ok(card(host, "v1").querySelector(".mi-preview .mi-frame") !== changed, "a preview whose mode changed was kept");
    same(card(host, "v1").querySelector<HTMLElement>(".mi-preview .mi")!.dataset.mode, "dark", "the new mode");
    ok(!gone.isConnected, "a removed preview is still in the page");
    same(gone.childNodes.length, 0, "a removed preview was not taken down");
    ok(!gone.classList.contains("mi") && !gone.inert, "a removed preview kept what mount gave it");
  } finally {
    unstage();
  }
});

test("plain mounts 48 items with a preview each in less than a second", async () => {
  try {
    const view = screens();
    const items = withPreviews(view, 48);
    const start = performance.now();
    const { host } = drawAt(view, manage(view, { items }), 1280);
    void host.getBoundingClientRect().height;
    // Until the frame after the list's is painted.
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    const took = performance.now() - start;
    same(own(host, "li[data-item]").length, 48, "items");
    ok(took < 1000, `mounting 48 previews took ${Math.round(took)} ms`);
  } finally {
    unstage();
  }
});

test("plain keeps focus on an item's button when the items change", () => {
  try {
    const view = screens();
    const { host, drawing } = drawAt(view, manage(view), 1280);
    button(host, "v2", "dislike")!.focus();
    const items = manage(view).items!;
    const next: Item[] = [{ id: "v0", label: "New" }, ...items.map((i) => (i.id === "v2" ? { ...i, on: ["dislike"] } : i))];
    drawing.update(manage(view, { items: next }));
    const now = button(host, "v2", "dislike")!;
    same(now.getAttribute("aria-pressed"), "true", "the new state of dislike");
    ok(document.activeElement === now, `focus is on ${document.activeElement?.outerHTML.slice(0, 80)}`);
    same(own(host, "li[data-item]").map((li) => li.dataset.item), ["v0", "v1", "v2", "v3"], "the items");
  } finally {
    unstage();
  }
});

test("plain keeps focus on a control when only the notice changes", () => {
  try {
    const view = screens();
    const { host, drawing } = drawAt(view, manage(view), 1280);
    const generate = primaries(host)[0]!;
    generate.focus();
    drawing.update(manage(view, { notice: { id: "saved" } }));
    ok(role(host, "notices"), "the notice is not drawn");
    ok(document.activeElement === generate, `focus is on ${document.activeElement?.outerHTML.slice(0, 80)}`);
    const radio = host.querySelector<HTMLInputElement>('input[name="look"]')!;
    radio.focus();
    drawing.update(manage(view, { notice: { id: "made" } }));
    ok(document.activeElement === radio, "focus left a radio button when the notice changed");
    const like = button(host, "v1", "like")!;
    like.focus();
    drawing.update(manage(view));
    ok(document.activeElement === like, "focus left an item's button when the notice went");

    const home = viewOf("os/home", 0, "quiet", "neutral");
    const h = drawAt(home, { ...stateAt("home"), facts: { name: "A person" } }, 1280);
    const signOut = h.host.querySelector<HTMLButtonElement>('[data-action="sign-out"]')!;
    signOut.focus();
    h.drawing.update({ ...stateAt("home"), facts: { name: "A person", role: "Owner" } });
    same([...role(h.host, "facts")!.querySelectorAll("dd")].map((d) => d.textContent), ["A person", "Owner"], "the facts");
    ok(document.activeElement === signOut, "focus left a button when the facts changed");
  } finally {
    unstage();
  }
});

test("plain never scrolls sideways at 320 pixels with 48 items and the longest labels", () => {
  try {
    const view = screens();
    const manageStep = view.contents.steps.find((s) => s.id === "manage")!;
    manageStep.collection!.label = "W".repeat(80);
    for (const a of manageStep.collection!.actions!) a.label = "W".repeat(40);
    for (const a of manageStep.actions!) a.label = "W".repeat(40);
    for (const f of manageStep.fields!) {
      f.label = "W".repeat(60);
      for (const o of f.options ?? []) o.label = "W".repeat(40);
    }
    const items = withPreviews(view, 48, () => "W".repeat(80)).map((item) => ({
      ...item, marks: ["W".repeat(40), "W".repeat(40)], note: "W".repeat(240),
    }));
    const options = Object.fromEntries(manageStep.fields!.filter((f) => !f.options).map((f) => [f.id,
      Array.from({ length: 8 }, (_, i) => ({ id: `o${i}`, label: "W".repeat(40) }))]));
    for (let i = 0; i < 8; i++) {
      const v = screens(i);
      v.contents = view.contents;
      const { host } = drawAt(v, manage(v, { items, options }), 320);
      const name = `${starterName("os/screens", i)}`;
      noSideways(name, host, 320);
      const right = host.getBoundingClientRect().right;
      for (const el of own(host, "li[data-item], button, fieldset, label")) {
        ok(el.getBoundingClientRect().right <= right + 0.5, `${name}: ${el.tagName} runs past the host`);
      }
    }
  } finally {
    unstage();
  }
});

test("plain targets are at least 44 pixels in a choice and in an item", () => {
  try {
    for (let i = 0; i < 8; i++) {
      const view = screens(i);
      for (const width of [320, 1280]) {
        const { host } = drawAt(view, manage(view), width);
        const name = `${starterName("os/screens", i)} at ${width}`;
        same(own(host, "input[type=radio]").length, 11, `${name}: radio buttons`);
        same(own(host, "button[data-item-action]").length, 11, `${name}: items' buttons`);
        targets(name, host);
      }
    }
  } finally {
    unstage();
  }
});

test("plain lays a collection out in one column below 480 pixels, and in columns of at least 220 pixels above", () => {
  try {
    const view = screens();
    const columns = (host: HTMLElement): number[] => {
      const lefts = new Set(own(host, "li[data-item]").map((li) => Math.round(li.getBoundingClientRect().left)));
      return [...lefts];
    };
    let drawn = drawAt(view, manage(view, { items: withPreviews(view, 6) }), 470);
    same(columns(drawn.host).length, 1, "columns at 470 pixels");
    drawn = drawAt(view, manage(view, { items: withPreviews(view, 6) }), 1280);
    ok(columns(drawn.host).length >= 2, `${columns(drawn.host).length} columns at 1280 pixels`);
    for (const li of own(drawn.host, "li[data-item]")) {
      ok(li.getBoundingClientRect().width >= 220, `a card is ${li.getBoundingClientRect().width} pixels wide`);
    }
  } finally {
    unstage();
  }
});

/** What an item holds, element by element, in order: its preview's box, its label, marks, note and actions. */
function shapeOfItem(li: HTMLElement): string[] {
  return [...li.children].map((c) => {
    if (c.classList.contains("mi-preview")) return "preview";
    const buttons = [...c.querySelectorAll<HTMLElement>("button")].map((b) => `${b.dataset.itemAction}:${b.getAttribute("aria-pressed") ?? ""}`);
    return `${c.tagName.toLowerCase()}.${c.className} ${buttons.length ? buttons.join(",") : (c.textContent ?? "")}`;
  });
}

test("plain draws a list as cards, tiles or rows with the same elements in the same order", () => {
  try {
    const view = screens();
    const items = withPreviews(view, 6);
    let first: string[][] | undefined;
    for (const way of COLLECTIONS) {
      const v = drawnAs(view, way);
      const { host } = drawAt(v, manage(v, { items }), 1280);
      const drawn = own(host, "li[data-item]").map(shapeOfItem);
      same(drawn.length, 6, `${way}: items`);
      same(own(host, ".mi-preview").length, 6, `${way}: previews`);
      if (first) same(drawn, first, `${way}: the items' elements`);
      first ??= drawn;
    }
  } finally {
    unstage();
  }
});

/** The distinct left edges of the items, rounded, in the host. */
function columnsOf(host: HTMLElement): number {
  return new Set(own(host, "li[data-item]").map((li) => Math.round(li.getBoundingClientRect().left))).size;
}

test("plain draws tiles denser than cards: more to a row, a smaller preview, a note of two lines at most", () => {
  try {
    const view = screens();
    const items = withPreviews(view, 9).map((item) => ({ ...item, note: "A note that goes on and on. ".repeat(12) }));
    const cards = drawAt(view, manage(view, { items }), 1280);
    const cardColumns = columnsOf(cards.host);
    const cardPreview = own(cards.host, ".mi-preview")[0]!.getBoundingClientRect();
    const tiles = drawAt(drawnAs(view, "tiles"), manage(view, { items }), 1280);
    ok(columnsOf(tiles.host) > cardColumns, `${columnsOf(tiles.host)} columns of tiles, ${cardColumns} of cards`);
    const tilePreview = own(tiles.host, ".mi-preview")[0]!.getBoundingClientRect();
    ok(tilePreview.width < cardPreview.width && tilePreview.height > 0, `a tile's preview is ${tilePreview.width} wide, a card's ${cardPreview.width}`);
    for (const note of own(tiles.host, ".mi-note")) {
      const line = parseFloat(getComputedStyle(note).lineHeight);
      ok(note.getBoundingClientRect().height <= 2 * line + 1, `a tile's note is ${note.getBoundingClientRect().height} high, lines of ${line}`);
    }
    for (const width of [320, 1280]) {
      const { host } = drawAt(drawnAs(view, "tiles"), manage(view, { items }), width);
      targets(`tiles at ${width}`, host);
      noSideways(`tiles at ${width}`, host, width);
      same(own(host, "button[data-item-action]").length, 9 * 4 - 3, `tiles at ${width}: items' buttons`);
    }
  } finally {
    unstage();
  }
});

// Rows put the marks beside the label from 480 pixels of the host's width up,
// and under it below, where there is no room beside it.
test("plain draws rows one item a row, full width, between lines, the preview small at the start, the actions at the end, the marks beside the label from 480 pixels and under it below", () => {
  try {
    const view = drawnAs(screens(), "rows");
    const items = withPreviews(view, 4);
    const { host } = drawAt(view, manage(view, { items }), 1280);
    const list = own(host, ".mi-items")[0]!.getBoundingClientRect();
    const lis = own(host, "li[data-item]");
    same(columnsOf(host), 1, "columns of rows");
    lis.forEach((li, i) => {
      const r = li.getBoundingClientRect();
      ok(Math.abs(r.width - list.width) < 1, `row ${i} is ${r.width} wide in a list of ${list.width}`);
      if (i > 0) ok(r.top >= lis[i - 1]!.getBoundingClientRect().bottom - 0.5, `row ${i} is not below row ${i - 1}`);
      const preview = li.querySelector(".mi-preview")!.getBoundingClientRect();
      const label = li.querySelector(".mi-item-label")!.getBoundingClientRect();
      const tags = li.querySelector(".mi-tags")?.getBoundingClientRect();
      const actions = li.querySelector(".mi-item-actions")!.getBoundingClientRect();
      ok(preview.width > 0 && preview.width <= 160, `row ${i}: a preview ${preview.width} wide`);
      ok(preview.right <= label.left + 0.5, `row ${i}: the preview is not before the label`);
      ok(actions.left >= label.right - 0.5 && actions.top < label.bottom, `row ${i}: the actions are not at the end of the row`);
      ok(Math.abs(actions.right - r.right) <= 32, `row ${i}: the actions end ${r.right - actions.right} pixels before the row`);
      if (tags) ok(tags.left >= label.left && tags.top < label.bottom, `row ${i}: the marks are not beside the label`);
    });
    const lines = lis.slice(0, -1).map((li) => parseFloat(getComputedStyle(li).borderBlockEndWidth));
    ok(lines.every((w) => w > 0), `rows not separated by lines: ${lines}`);

    const narrow = drawAt(view, manage(view, { items }), 470).host;
    for (const li of own(narrow, "li[data-item]")) {
      const actions = li.querySelector(".mi-item-actions")!.getBoundingClientRect();
      const text = [".mi-item-label", ".mi-note"].map((q) => li.querySelector(q)?.getBoundingClientRect().bottom ?? 0);
      ok(actions.top >= Math.max(...text) - 0.5, "below 480 pixels the actions are not under the text");
      const tags = li.querySelector(".mi-tags")?.getBoundingClientRect();
      if (tags) ok(tags.top >= li.querySelector(".mi-item-label")!.getBoundingClientRect().bottom - 0.5, "below 480 pixels the marks are not under the label");
    }
    for (const width of [320, 1280]) {
      const { host } = drawAt(view, manage(view, { items }), width);
      targets(`rows at ${width}`, host);
      noSideways(`rows at ${width}`, host, width);
    }
  } finally {
    unstage();
  }
});

test("plain leaves no empty space in a row for marks or a note it does not have", () => {
  try {
    const view = drawnAs(screens(), "rows");
    // The first item has marks and a note; the other two have neither.
    for (const items of [itemsOf(view.contents.steps.find((s) => s.id === "manage")!.collection!, 3), withPreviews(view, 3)]) {
      const pictured = items[0]!.preview ? "with previews" : "without previews";
      const box = (li: Element, q: string) => li.querySelector(q)?.getBoundingClientRect();
      const narrow = own(drawAt(view, manage(view, { items }), 470).host, "li[data-item]");
      const gap = (li: Element) => box(li, ".mi-item-actions")!.top - Math.max(...[".mi-preview", ".mi-item-label", ".mi-tags", ".mi-note"].map((q) => box(li, q)?.bottom ?? 0));
      for (const li of narrow.slice(1)) {
        ok(Math.abs(gap(li) - gap(narrow[0]!)) < 1, `${pictured}, below 480 pixels: ${gap(li)} pixels above the actions of an item with no marks or note, ${gap(narrow[0]!)} with them`);
      }
      for (const li of own(drawAt(view, manage(view, { items }), 1280).host, "li[data-item]").slice(1)) {
        const style = getComputedStyle(li);
        const inner = li.getBoundingClientRect().height - parseFloat(style.paddingBlockStart) - parseFloat(style.paddingBlockEnd) - parseFloat(style.borderBlockEndWidth);
        const parts = [".mi-preview", ".mi-item-label", ".mi-item-actions"].map((q) => box(li, q)?.height ?? 0);
        ok(Math.abs(inner - Math.max(...parts)) < 1, `${pictured}, at 1280 pixels: a row with no marks or note is ${inner} high inside, its parts at most ${Math.max(...parts)}`);
      }
    }
  } finally {
    unstage();
  }
});

test("a flow is told which item's action was pressed", () => {
  const view = screens();
  const state = manage(view);
  const calls: [string, Record<string, string> | undefined, string | undefined][] = [];
  const flow: Flow = {
    state: () => state,
    act: async (does, values, item) => {
      calls.push([does, values, item]);
    },
    watch: () => () => {},
    reset: () => {},
  };
  const host = stage(1280);
  const drawing = show(plain, host, view, flow);
  try {
    button(host, "v3", "like")!.click();
    primaries(host)[0]!.click();
    same(calls, [["like", {}, "v3"], ["generateMore", {}, undefined]], "calls of the flow's act");
  } finally {
    drawing.destroy();
    unstage();
  }
});

test("plain shows a preview of every starter of every screen whole, with what the Screens page hands it", async () => {
  try {
    const page = screens();
    const items: Item[] = [];
    for (const c of parts.screens) {
      for (let i = 0; i < 8; i++) {
        const view = viewOf(c.screen, i, "quiet", "neutral");
        const step = view.contents.steps.find((s) => !s.busy)!;
        const state: FlowState = { ...stateAt(step.id) };
        if (step.facts?.length) state.facts = { name: "A person", account: "self", role: "Owner" };
        for (const f of step.fields ?? []) {
          if (f.kind === "choice" && !f.options?.length) {
            state.options = { ...state.options, [f.id]: [{ id: "a", label: "Sign in" }, { id: "b", label: "Home" }, { id: "c", label: "Screens" }] };
          }
        }
        if (step.collection) {
          state.items = [1, 2, 3].map((n) => ({ id: `i${n}`, label: `Version ${n}`, marks: ["Default"], note: "Liked by 2" }));
        }
        items.push({ id: `${c.screen} ${starterName(c.screen, i)}`, label: c.screen, preview: { view, state, mode: "light" } });
      }
    }
    const { host } = drawAt(page, manage(page, { items }), 1280);
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    for (const li of own(host, "li[data-item]")) {
      const name = li.dataset.item!;
      const box = li.querySelector<HTMLElement>(".mi-preview")!;
      const inner = box.querySelector<HTMLElement>(".mi")!;
      ok(inner.scrollHeight <= inner.offsetHeight && inner.scrollWidth <= inner.offsetWidth,
        `${name}: the drawing overflows its own host: ${inner.scrollWidth} by ${inner.scrollHeight}`);
      const b = box.getBoundingClientRect();
      const r = inner.getBoundingClientRect();
      ok(r.top >= b.top - 0.5 && r.bottom <= b.bottom + 0.5 && r.left >= b.left - 0.5 && r.right <= b.right + 0.5,
        `${name}: the drawing (${r.width} by ${r.height} at ${r.left - b.left}, ${r.top - b.top}) is cut off by its box of ${b.width} by ${b.height}`);
      ok(Math.abs(r.width - b.width) < 1 || Math.abs(r.height - b.height) < 1, `${name}: the drawing does not fill its box either way`);
      ok(Math.abs((r.left - b.left) - (b.right - r.right)) < 1, `${name}: the drawing is not centred`);
    }
    same(own(host, "li[data-item]").length, 72, "previews");
  } finally {
    unstage();
  }
});

test("a short collection shrinks back to its viewport after a long list", () => {
  const view = viewOf("deployables/sites", 0, "blueprint", "neutral");
  const items: Item[] = [
    { id: "a", label: "Applications", note: "Open", off: ["choose", "older", "newest"] },
    { id: "b", label: "Site forms", note: "On", off: ["choose", "older", "newest"] },
    { id: "c", label: "From this website in the latest 51 visible submissions", note: "1", off: ["choose", "older", "newest"] },
    { id: "d", label: "Close wholesale intake", note: "Changes intake for the bound production store. Existing submissions and declared fields are preserved.", off: ["older", "newest"] },
  ];
  // Wholesale intake has neither application stages nor review search.
  const short = { ...stateAt("section"), items, off: ["field.stage","field.search","search","clear"], facts: { hostname: "public-store.example.test", category: "Wholesale intake" } };
  const long = { ...short, items: Array.from({length: 28}, (_, i) => ({ ...items[i % 4]!, id: String(i) })) };
  const frame = document.createElement("div");
  frame.style.cssText = "width:1512px;height:807px;overflow:auto";
  const host = document.createElement("div");
  frame.append(host);
  document.getElementById("stage")!.append(frame);
  const drawing = plain.mount(host, view, long, () => {}, { mode: "dark" });
  try {
    ok(frame.scrollHeight > frame.clientHeight, "long collection should scroll");
    frame.scrollTop = 460;
    drawing.update(stateAt("loading"));
    void host.offsetHeight;
    drawing.update(short);
    same(frame.scrollHeight, frame.clientHeight, "no stale height");
    const buttons = own(host, '[data-role="actions"] > button');
    same(buttons.map(b => b.dataset.action), ["parent", "reload", "home"], "section navigation");
    same(new Set(buttons.map(b => b.offsetTop)).size, 1, "wide navigation fits one row");
    frame.style.width = "390px";
    ok(frame.scrollWidth <= frame.clientWidth && frame.scrollHeight > frame.clientHeight, "phone scrolls vertically only");
    same(new Set(buttons.map(b => b.offsetTop)).size, 3, "phone keeps stacked controls");
    frame.style.width = "1512px";
    same(frame.scrollHeight, frame.clientHeight, "fits again after resize");
    drawing.update(long);
    frame.scrollTop = frame.scrollHeight;
    const last = own(host, "li[data-item]").at(-1)!;
    ok(last.getBoundingClientRect().bottom <= frame.getBoundingClientRect().bottom + 1, "last card reachable");
  } finally {
    drawing.destroy();
    frame.remove();
  }
});

test("a searchable section draws its optional search without spelling or autofill", () => {
  try {
    const view = viewOf("deployables/sites", 0, "blueprint", "neutral");
    const { host } = drawAt(view, { ...stateAt("section"), off:["field.stage"], values: { search: "Blue" } }, 390);
    const input = host.querySelector<HTMLInputElement>('input[name="search"]');
    ok(input, "missing list search");
    same(input.value, "Blue", "applied search");
    same(input.autocomplete, "off", "autocomplete");
    same(input.spellcheck, false, "spellcheck");
    same(input.getAttribute("autocorrect"), "off", "autocorrect");
    same(input.required, false, "optional");
    ok(host.querySelector('[data-action="search"]') && host.querySelector('[data-action="clear"]'), "missing actions");
    ok(host.scrollWidth <= host.clientWidth, "mobile fit");
  } finally {
    unstage();
  }
});

test("the generated application stage selector is usable at phone width and on a desk", () => {
  const view = viewOf("deployables/sites", 0, "blueprint", "neutral");
  for (const width of [375, 1280]) {
    try {
      const { host, acts } = drawAt(view, {
        ...stateAt("section"), off:["field.search","search","clear"], values:{stage:"all"},
        facts:{hostname:"store.example.test",category:"Wholesale applications"},
      }, width);
      const options = own<HTMLInputElement>(host, 'input[type="radio"]');
      same(options.map(o=>o.value), ["all","ready","approved","rejected","revoked"], "stages");
      same(options[0]!.checked, true, "selected stage");
      same(host.querySelector('input[name="search"]'), null, "no free-text search");
      ok(host.scrollWidth <= host.clientWidth, "stage selector fits");
      options[1]!.click();
      same(acts.map(a=>[a.does,a.values.stage]), [["selectStage","ready"]], "one read on choice");
    } finally {
      unstage();
    }
  }
});
