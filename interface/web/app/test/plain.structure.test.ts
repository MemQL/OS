// What the plain way to draw puts in the page: regions, roles and their order.
import { test, ok, same } from "./harness";
import { COLLECTIONS, DENSITIES, LOOKS, drawAt, drawnAs, everyView, own, parts, role, stateAt, stepsOf, supplied, unstage, viewOf } from "./fixtures";
import type { View } from "../src/view";
import type { FlowState } from "../src/state";
import { plain } from "../src/draw/plain/plain";

/** The roles the step of the state uses, in the arrangement's order, by region. */
function used(view: View, state: FlowState): { region: string; roles: string[] }[] {
  const step = view.contents.steps.find((s) => s.id === state.step);
  ok(step, `no step ${state.step}`);
  const uses = (r: string): boolean => {
    switch (r) {
      case "brand":
      case "title":
        return true;
      case "lead":
        return !!step.lead;
      case "notices":
        return !!state.notice && !!step.notices?.some((n) => n.id === state.notice?.id);
      case "fields":
        // A choice with no options of its own and none from the state is not drawn.
        return !!step.fields?.some((f) => f.kind !== "choice" || !!(f.options?.length || state.options?.[f.id]?.length));
      case "actions":
        return !!step.actions?.length;
      case "facts":
        return !!step.facts?.some((f) => !!state.facts?.[f.id]);
      case "figures":
        return !!step.figures;
      case "collection":
        return !!step.collection;
    }
    return false;
  };
  return Object.entries(view.arrangement.regions)
    .sort(([a], [b]) => (a === "main" ? 1 : 0) - (b === "main" ? 1 : 0))
    .map(([region, roles]) => ({ region, roles: (roles ?? []).filter(uses) }));
}

/** Calls check for every view of everyView() at every step, drawn at the width. */
function overEvery(width: number, check: (name: string, host: HTMLElement, view: View, state: FlowState) => void): void {
  try {
    for (const { name, view } of everyView()) {
      for (const state of stepsOf(view)) {
        const { host } = drawAt(view, state, width);
        check(`${name} at ${state.step}`, host, view, state);
      }
    }
  } finally {
    unstage();
  }
}

test("every starter version is drawn as itself, not as the built-in arrangement", () => {
  for (const { name, view } of everyView()) {
    const made = parts.versions[view.screen]?.find((m) => m.id === view.version);
    ok(made, `${name}: no starter with id ${view.version}`);
    same(view.arrangement, made.arrangement, name);
  }
});

test("plain marks the host with the view's room and each option, the way to draw a list among them", () => {
  try {
    const screens = viewOf("os/screens", 0, "quiet", "neutral");
    for (const density of DENSITIES) {
      for (const way of COLLECTIONS) {
        const view = drawnAs(viewOf("os/screens", 0, "quiet", "neutral", density), way);
        const { host, drawing } = drawAt(view, { ...stateAt("manage"), ...supplied(view, "manage") }, 1280);
        same(host.dataset.density, density, "data-density");
        same(host.dataset.collection, way, "data-collection");
        for (const [name, value] of Object.entries(view.arrangement.options)) {
          same(host.getAttribute(`data-${name.replace(/[A-Z]/g, (c) => "-" + c.toLowerCase())}`), value, `data- of ${name}`);
        }
        drawing.destroy();
        ok(!host.hasAttribute("data-density") && !host.hasAttribute("data-collection"), "destroy left data-density or data-collection");
      }
    }
    same(screens.arrangement.options.collection, "cards", "a starter's list");
  } finally {
    unstage();
  }
});

test("plain draws every role the step uses, once, in its region", () => {
  overEvery(1280, (name, host, view, state) => {
    const want = used(view, state);
    for (const { region, roles } of want) {
      const el = host.querySelector(`[data-region="${region}"]`);
      ok(el, `${name}: no region ${region}`);
      for (const r of roles) {
        const all = host.querySelectorAll(`[data-role="${r}"]`);
        same(all.length, 1, `${name}: elements of role ${r}`);
        ok(el.contains(all[0]!), `${name}: ${r} is not in ${region}`);
      }
    }
    const drawn = [...host.querySelectorAll<HTMLElement>("[data-role]")].map((e) => e.dataset.role).sort();
    same(drawn, want.flatMap((w) => w.roles).sort(), `${name}: roles drawn`);
    same(host.querySelectorAll("main").length, 1, `${name}: main elements`);
    ok(host.querySelector('main[data-region="main"]'), `${name}: main is not a <main>`);
  });
});

test("plain keeps the frame's order of regions and the arrangement's order of roles", () => {
  overEvery(1280, (name, host, view, state) => {
    const want = used(view, state);
    const regions = [...host.querySelectorAll<HTMLElement>("[data-region]")].map((e) => e.dataset.region);
    same(regions, want.map((w) => w.region), `${name}: regions in the document`);
    const roles = [...host.querySelectorAll<HTMLElement>("[data-role]")].map((e) => e.dataset.role);
    same(roles, want.flatMap((w) => w.roles), `${name}: roles in the document`);
    for (const { region, roles } of want) {
      let top = -Infinity;
      for (const r of roles) {
        const y = host.querySelector(`[data-role="${r}"]`)!.getBoundingClientRect().top;
        ok(y >= top - 0.5, `${name}: ${r} in ${region} sits above the role before it`);
        top = y;
      }
    }
  });
});

test("plain draws only the notice the state names", () => {
  try {
    const view = viewOf("sign-in", 0, "quiet", "neutral");
    const { host } = drawAt(view, stateAt("problem", "rejected"), 1280);
    const notices = role(host, "notices");
    ok(notices, "no notices role");
    const shown = notices.querySelectorAll('[role="alert"], [role="status"]');
    same(shown.length, 1, "notices shown");
    same(shown[0]!.getAttribute("role"), "alert", "role of a problem");
    const text = view.contents.steps.find((s) => s.id === "problem")!.notices!.find((n) => n.id === "rejected")!.text;
    same(shown[0]!.textContent, text, "text of the notice");

    const plainState = drawAt(view, stateAt("problem"), 1280);
    same(role(plainState.host, "notices"), null, "a notices role with no notice named");

    const quoted = drawAt(view, { ...stateAt("problem", "server"), notice: { id: "server", reference: "AB12" } }, 1280);
    const lines = [...role(quoted.host, "notices")!.querySelectorAll("p")].map((p) => p.textContent);
    same(lines[1], "Reference: AB12", "the reference line");

    const worded = viewOf("sign-in", 0, "quiet", "neutral");
    worded.contents.words = { reference: "Ref." };
    const reworded = drawAt(worded, { ...stateAt("problem", "server"), notice: { id: "server", reference: "AB12" } }, 1280);
    same([...role(reworded.host, "notices")!.querySelectorAll("p")][1]!.textContent, "Ref.: AB12", "the reference line in the contents' word");
  } finally {
    unstage();
  }
});

test("plain draws the mark, the name or both, as the option says", () => {
  try {
    const withBrand = (kit: "marked" | "neutral", brand: "mark" | "name" | "mark-and-name"): HTMLElement => {
      const view = viewOf("sign-in", 0, "quiet", kit);
      view.arrangement.options.brand = brand;
      const { host } = drawAt(view, stateAt("start"), 1280);
      const el = role(host, "brand");
      ok(el, "no brand");
      return el;
    };
    let b = withBrand("marked", "mark");
    same(b.querySelectorAll("img").length, 1, "mark: images");
    same(b.querySelector("img")!.getAttribute("alt"), "Example", "mark: alt");
    same(b.textContent, "", "mark: the name as text");

    b = withBrand("marked", "name");
    same(b.querySelectorAll("img").length, 0, "name: images");
    same(b.textContent, "Example", "name: the name as text");

    b = withBrand("marked", "mark-and-name");
    same(b.querySelectorAll("img").length, 1, "mark-and-name: images");
    same(b.querySelector("img")!.getAttribute("alt"), "", "mark-and-name: alt");
    same(b.textContent, "Example", "mark-and-name: the name as text");

    b = withBrand("neutral", "mark");
    same(b.querySelectorAll("img").length, 0, "no mark: images");
    same(b.textContent, "Example", "no mark: the name as text");
  } finally {
    unstage();
  }
});

test("plain draws a mark for light and one for dark, with one text alternative", () => {
  try {
    const withBrand = (brand: "mark" | "name" | "mark-and-name"): HTMLElement => {
      const view = viewOf("sign-in", 0, "quiet", "duo");
      view.arrangement.options.brand = brand;
      const { host } = drawAt(view, stateAt("start"), 1280);
      const el = role(host, "brand");
      ok(el, "no brand");
      return el;
    };
    const duo = parts.kits.duo.brand;
    ok(!!duo.mark && !!duo.markDark && duo.mark !== duo.markDark, "the duo kit has no two marks");
    /** The elements of the brand that carry a text alternative. */
    const named = (b: HTMLElement): Element[] => [...b.querySelectorAll('img:not([alt=""]), [aria-label]')];

    let b = withBrand("mark");
    let imgs = [...b.querySelectorAll("img")];
    same(imgs.map((i) => [i.dataset.for, i.getAttribute("src")]), [["light", duo.mark], ["dark", duo.markDark]], "mark: the two images");
    same(named(b).length, 1, "mark: text alternatives");
    same(named(b)[0]!.getAttribute("role"), "img", "mark: the marks are one image");
    same(named(b)[0]!.getAttribute("aria-label"), "Example", "mark: the name as the marks' text alternative");
    ok(imgs.every((i) => i.getAttribute("alt") === ""), "mark: an image has its own text alternative");
    same(b.textContent, "", "mark: the name as text");

    b = withBrand("mark-and-name");
    imgs = [...b.querySelectorAll("img")];
    same(imgs.length, 2, "mark-and-name: images");
    same(named(b).length, 0, "mark-and-name: text alternatives");
    ok(!b.querySelector("[role]"), "mark-and-name: the marks have a role");
    same(b.textContent, "Example", "mark-and-name: the name as text");

    b = withBrand("name");
    same(b.querySelectorAll("img").length, 0, "name: images");
    same(b.textContent, "Example", "name: the name as text");

    // One mark: one image, as before, with no mode of its own.
    const view = viewOf("sign-in", 0, "quiet", "marked");
    view.arrangement.options.brand = "mark";
    const one = role(drawAt(view, stateAt("start"), 1280).host, "brand")!;
    same(one.querySelectorAll("img").length, 1, "one mark: images");
    same(one.querySelector("img")!.dataset.for, undefined, "one mark: its mode");
    same(named(one).length, 1, "one mark: text alternatives");
  } finally {
    unstage();
  }
});

test("two inert drawings on one page share no id", () => {
  const root = document.getElementById("stage");
  ok(root, "the page has no #stage");
  const hosts = [document.createElement("div"), document.createElement("div")];
  const drawings = hosts.map((host) => {
    root.append(host);
    return plain.mount(host, viewOf("add-passkey", 0, "quiet", "neutral"), stateAt("start"), () => {}, { inert: true });
  });
  try {
    const ids = [...root.querySelectorAll("[id]")].map((e) => e.id);
    ok(ids.length >= 4, `${ids.length} ids, want a field and its hint in each drawing`);
    same(new Set(ids).size, ids.length, `ids ${ids.join(" ")} repeat`);
    for (const host of hosts) {
      const input = host.querySelector("input");
      ok(input, "no text box");
      same(input.name, "label", "the text box's name");
      same(host.querySelector("label")?.htmlFor, input.id, "the label names its text box");
      const hint = input.getAttribute("aria-describedby");
      ok(hint && host.querySelector(`[id="${hint}"]`), `the hint ${hint} is not in the same drawing`);
    }
  } finally {
    for (const d of drawings) d.destroy();
    for (const h of hosts) h.remove();
  }
});

test("plain draws every starter of the four signed-in screens as itself, in every look", () => {
  try {
    for (const screen of ["os/home", "os/screens", "os/sandbox", "os/look"]) {
      for (let i = 0; i < 8; i++) {
        for (const look of LOOKS) {
          const view = viewOf(screen, i, look, "neutral");
          const made = parts.versions[screen]![i]!;
          same(view.arrangement, made.arrangement, `${screen} ${i} ${look}: the arrangement`);
          for (const s of view.contents.steps) {
            const state = { ...stateAt(s.id), ...supplied(view, s.id) };
            const name = `${screen} ${made.origin.choices.name} ${look} at ${s.id}`;
            const { host } = drawAt(view, state, 1280);
            const want = used(view, state);
            const roles = own(host, "[data-role]").map((e) => e.dataset.role);
            same(roles, want.flatMap((w) => w.roles), `${name}: roles in the document`);
            for (const { region, roles } of want) {
              const el = host.querySelector(`[data-region="${region}"]`)!;
              for (const r of roles) ok(el.contains(role(host, r)), `${name}: ${r} is not in ${region}`);
            }
          }
        }
      }
    }
  } finally {
    unstage();
  }
});

// A column taller than the room it has starts at its top, and the screen
// scrolls: it is never centred so far that it goes above the host, or under
// another region such as the brand's band.
test("plain starts a column taller than its room at its top, under no other region, and the host scrolls to its last action", () => {
  try {
    for (let starter = 0; starter < parts.versions["os/screens"]!.length; starter++) {
      const view = viewOf("os/screens", starter, "quiet", "neutral");
      const name = `${view.arrangement.frame}, ${view.arrangement.options.surface} (${view.version.slice(0, 8)})`;
      const { host } = drawAt(view, { ...stateAt("manage"), ...supplied(view, "manage") }, 320);
      host.style.setProperty("block-size", "480px");
      host.style.setProperty("overflow-y", "auto");
      host.scrollTop = 0;
      const box = host.getBoundingClientRect();
      ok(host.scrollHeight > host.clientHeight, `${name}: the form is not taller than 480 pixels`);
      const title = role(host, "title")!.getBoundingClientRect();
      ok(title.top >= box.top - 0.5, `${name}: the title's top is ${box.top - title.top} pixels above the host`);
      const main = own(host, "main")[0]!.getBoundingClientRect();
      ok(title.top >= main.top - 0.5, `${name}: the title's top is above its column`);
      for (const region of own(host, "[data-region]:not(main)")) {
        const r = region.getBoundingClientRect();
        if (r.width === 0 || r.height === 0) continue;
        const under = title.top < r.bottom - 0.5 && title.bottom > r.top + 0.5 && title.left < r.right - 0.5 && title.right > r.left + 0.5;
        ok(!under, `${name}: the title is under the ${region.dataset.region}`);
      }
      host.scrollTop = host.scrollHeight;
      const buttons = own<HTMLElement>(host, "main button, main a");
      const last = buttons[buttons.length - 1]!.getBoundingClientRect();
      const now = host.getBoundingClientRect();
      ok(last.bottom <= now.bottom + 0.5 && last.top >= now.top - 0.5, `${name}: the last action is not in view at the end of the scroll`);
    }
  } finally {
    unstage();
  }
});
