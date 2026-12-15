// The house rules, held by the plain way to draw for every version it draws.
import { test, ok, same } from "./harness";
import {
  COLLECTIONS, DENSITIES, LOOKS, SCREENS, contentsOf, drawAt, drawnAs, everyExample, everyRoomAndWay, everyView, exampleState, itemsOf, noSideways,
  parts, primaries, stateAt, stepsOf, supplied, targets, unstage, viewOf, viewWith, type ViewAt,
} from "./fixtures";
import type { Arrangement, Contents, View } from "../src/view";
import type { FlowState } from "../src/state";
import sampleJSON from "./data/sample.json";

const sample = sampleJSON as unknown as Record<string, Arrangement[]>;

/** Every starter in both looks, and in every room and every way to draw a list. */
function everyDrawing(): { name: string; view: View }[] {
  return [...everyView(), ...everyRoomAndWay()];
}

/** Every view of everyDrawing() at every step, then every example in every way at its own state. */
function everyState(): ViewAt[] {
  const out: ViewAt[] = [];
  for (const { name, view } of everyDrawing()) {
    for (const state of stepsOf(view)) out.push({ name, view, state });
  }
  return [...out, ...everyExample()];
}

/** Calls check for every view of everyState(), at 320 and at 1280 pixels. */
function overEvery(check: (name: string, host: HTMLElement, view: View, state: FlowState, width: number) => void): void {
  try {
    for (const { name, view, state } of everyState()) {
      for (const width of [320, 1280]) {
        const { host } = drawAt(view, state, width);
        check(`${name} at ${state.step}, ${width} pixels`, host, view, state, width);
      }
    }
  } finally {
    unstage();
  }
}

/**
 * Fails if any role element clips what it holds. A pixel is allowed for
 * rounding: the browser rounds scrollHeight and clientHeight separately.
 */
function nothingClipped(name: string, host: HTMLElement): void {
  for (const el of host.querySelectorAll<HTMLElement>("[data-role]")) {
    ok(el.scrollHeight <= el.clientHeight + 1, `${name}: ${el.dataset.role} clips: ${el.scrollHeight} > ${el.clientHeight}`);
    ok(el.scrollWidth <= el.clientWidth + 1, `${name}: ${el.dataset.role} clips sideways: ${el.scrollWidth} > ${el.clientWidth}`);
  }
}

test("plain has at most one primary action per step", () => {
  overEvery((name, host) => {
    ok(primaries(host).length <= 1, `${name}: ${primaries(host).length} primary actions`);
  });
});

test("plain labels every field", () => {
  overEvery((name, host, view, state) => {
    const all = view.contents.steps.find((s) => s.id === state.step)?.fields ?? [];
    const fields = all.filter((f) => f.kind !== "choice");
    same(host.querySelectorAll("input:not([type=radio])").length, fields.length, `${name}: text boxes`);
    const offered = all.filter((f) => f.kind === "choice" && (f.options ?? state.options?.[f.id] ?? []).length > 0);
    // A choice of more than eight options is a select, labelled as a text box is.
    const long = offered.filter((f) => (f.options ?? state.options![f.id]!).length > 8);
    const choices = offered.filter((f) => !long.includes(f));
    same(host.querySelectorAll("select").length, long.length, `${name}: selects`);
    for (const f of long) {
      const options = f.options ?? state.options![f.id]!;
      const select = host.querySelector<HTMLSelectElement>(`select#${CSS.escape(f.id)}`);
      ok(select, `${name}: no select ${f.id}`);
      same([...select.options].map((o) => [o.value, o.text]), options.map((o) => [o.id, o.label]), `${name}: the options of ${f.id}`);
      const label = host.querySelector<HTMLLabelElement>(`label[for="${CSS.escape(f.id)}"]`);
      same(label?.textContent, f.label, `${name}: the label of ${f.id}`);
      ok(label!.getBoundingClientRect().height > 0, `${name}: the label of ${f.id} has no height`);
    }
    same(host.querySelectorAll("fieldset").length, choices.length, `${name}: choices`);
    for (const f of choices) {
      const options = f.options ?? state.options![f.id]!;
      const radios = [...host.querySelectorAll<HTMLInputElement>(`input[type=radio][name="${CSS.escape(f.id)}"]`)];
      same(radios.length, options.length, `${name}: radio buttons of ${f.id}`);
      const set = radios[0]!.closest("fieldset")!;
      same(set.querySelector("legend")?.textContent, f.label, `${name}: the legend of ${f.id}`);
      ok(set.querySelector("legend")!.getBoundingClientRect().height > 0, `${name}: the legend of ${f.id} has no height`);
      radios.forEach((r, i) => same(r.closest("label")?.textContent, options[i]!.label, `${name}: the label of ${f.id} ${r.value}`));
    }
    for (const f of fields) {
      const input = host.querySelector<HTMLInputElement>(`input#${CSS.escape(f.id)}`);
      ok(input, `${name}: no input ${f.id}`);
      const label = host.querySelector<HTMLLabelElement>(`label[for="${CSS.escape(f.id)}"]`);
      ok(label, `${name}: no label for ${f.id}`);
      same(label.textContent, f.label, `${name}: the label of ${f.id}`);
      ok(label.getBoundingClientRect().height > 0, `${name}: the label of ${f.id} has no height`);
    }
  });
});

test("plain targets are at least 44 pixels", () => {
  overEvery((name, host) => targets(name, host));
});

test("plain can be used without a pointer", () => {
  overEvery((name, host, view, state) => {
    const step = view.contents.steps.find((s) => s.id === state.step)!;
    same(host.querySelectorAll("[data-action]").length, step.actions?.length ?? 0, `${name}: actions`);
    for (const el of host.querySelectorAll("[data-action]")) {
      ok(el instanceof HTMLButtonElement, `${name}: an action is a ${el.tagName}`);
    }
    for (const el of host.querySelectorAll("button, input, select")) {
      ok(!el.hasAttribute("disabled"), `${name}: ${el.tagName} has disabled`);
      ok(!el.hasAttribute("tabindex"), `${name}: ${el.tagName} has tabindex`);
    }
    const controls = [...host.querySelectorAll("button, input")].map((e) => e.tagName);
    const lastInput = controls.lastIndexOf("INPUT");
    const firstButton = controls.indexOf("BUTTON");
    ok(lastInput < 0 || firstButton < 0 || lastInput < firstButton, `${name}: a field after an action`);
  });
  try {
    const view = viewOf("sign-in", 0, "quiet", "neutral");
    const { host } = drawAt(view, { ...stateAt("start"), held: true }, 1280);
    const button = primaries(host)[0]!;
    button.focus();
    ok(document.activeElement === button, "a held primary action cannot take focus");
  } finally {
    unstage();
  }
});

test("plain never scrolls sideways at 320 pixels", () => {
  overEvery((name, host, _view, _state, width) => {
    if (width === 320) noSideways(name, host, 320);
  });
});

test("plain survives the longest words allowed", () => {
  try {
    const view = viewOf("sign-in", 0, "quiet", "neutral");
    const start = view.contents.steps[0]!;
    start.title = "W".repeat(80);
    start.actions![0]!.label = "W".repeat(40);
    for (const look of LOOKS) {
      for (let i = 0; i < 8; i++) {
        const v = viewOf("sign-in", i, look, "neutral");
        v.contents = view.contents;
        const { host } = drawAt(v, stateAt("start"), 320);
        noSideways(`${look} starter ${i}`, host, 320);
        nothingClipped(`${look} starter ${i}`, host);
      }
    }
  } finally {
    unstage();
  }
});

test("plain survives the longest words allowed in a list drawn as cards, tiles or rows", () => {
  try {
    const screens = viewOf("os/screens", 0, "quiet", "neutral");
    const manage = screens.contents.steps.find((s) => s.id === "manage")!;
    manage.title = "W".repeat(80);
    manage.collection!.label = "W".repeat(80);
    for (const a of manage.collection!.actions!) a.label = "W".repeat(40);
    const items = itemsOf(manage.collection!, 6, () => "W".repeat(80)).map((item) => ({
      ...item, marks: ["W".repeat(40), "W".repeat(40)], note: "W".repeat(240),
    }));
    for (const way of COLLECTIONS) {
      for (let i = 0; i < 8; i++) {
        const v = drawnAs(viewOf("os/screens", i, "quiet", "neutral"), way);
        v.contents = screens.contents;
        for (const width of [320, 1280]) {
          const { host } = drawAt(v, { ...stateAt("manage"), ...supplied(v, "manage"), items }, width);
          const n = `${way}, starter ${i} at ${width}`;
          noSideways(n, host, width);
          nothingClipped(n, host);
          targets(n, host);
          const right = host.getBoundingClientRect().right;
          for (const li of host.querySelectorAll("li[data-item]")) {
            ok(li.getBoundingClientRect().right <= right + 0.5, `${n}: an item runs past the host`);
          }
        }
      }
    }
  } finally {
    unstage();
  }
});

test("plain survives the longest words allowed in every example in every way", () => {
  const w = (n: number) => "W".repeat(n);
  try {
    same(parts.examples.map((k) => k.id), ["signin", "form", "detail", "list"], "kinds of example in parts.json");
    for (const kind of parts.examples) {
      const contents = JSON.parse(JSON.stringify(kind.contents)) as Contents;
      const step = contents.steps.find((s) => s.id === kind.state.step)!;
      step.title = w(80);
      if (step.lead) step.lead = w(240);
      for (const f of step.facts ?? []) f.label = w(60);
      for (const f of step.fields ?? []) {
        f.label = w(60);
        if (f.hint) f.hint = w(120);
        for (const o of f.options ?? []) o.label = w(40);
      }
      for (const a of step.actions ?? []) a.label = w(40);
      if (step.collection) {
        step.collection.label = w(80);
        for (const a of step.collection.actions ?? []) a.label = w(40);
      }
      const state = exampleState(kind);
      for (const id of Object.keys(state.facts ?? {})) state.facts![id] = w(60);
      for (const f of step.fields ?? []) if (f.kind !== "choice" && state.values[f.id]) state.values[f.id] = w(60);
      for (const options of Object.values(state.options ?? {})) for (const o of options) o.label = w(40);
      state.items = state.items?.map((item) => ({ ...item, label: w(80), note: w(240), marks: (item.marks ?? []).map(() => w(40)) }));
      for (const way of kind.ways) {
        const v = viewWith(way.arrangement, way.id, "quiet", "neutral", `example ${kind.id} ${way.id}`, "normal", contents);
        for (const width of [320, 1280]) {
          const { host } = drawAt(v, state, width);
          const n = `example ${kind.id} ${way.id} at ${width}`;
          noSideways(n, host, width);
          nothingClipped(n, host);
          targets(n, host);
        }
      }
    }
  } finally {
    unstage();
  }
});

test("plain stays usable at twice the text size", () => {
  const root = document.documentElement;
  const before = root.style.getPropertyValue("font-size");
  root.style.setProperty("font-size", "200%");
  try {
    for (const { name, view, state } of everyState()) {
      const { host } = drawAt(view, state, 320);
      const n = `${name} at ${state.step}`;
      noSideways(n, host, 320);
      nothingClipped(n, host);
      targets(n, host);
    }
  } finally {
    unstage();
    if (before) root.style.setProperty("font-size", before);
    else root.style.removeProperty("font-size");
  }
});

test("plain draws a long brand name and no mark without overflow", () => {
  try {
    for (let i = 0; i < 8; i++) {
      const view = viewOf("sign-in", i, "quiet", "hard");
      for (const width of [320, 1280]) {
        const { host } = drawAt(view, stateAt("start"), width);
        const n = `starter ${i} at ${width}`;
        noSideways(n, host, width);
        nothingClipped(n, host);
        const brand = host.querySelector<HTMLElement>('[data-role="brand"]')!;
        ok(brand.getBoundingClientRect().right <= host.getBoundingClientRect().right, `${n}: the brand runs past the host`);
        ok(brand.textContent === view.brand.name, `${n}: the brand's name is not drawn whole`);
      }
    }
  } finally {
    unstage();
  }
});

/** Every style rule of the page's style sheets, inside media and container rules too, with the media text around it. */
function styleRules(): { rule: CSSStyleRule; media: string[] }[] {
  const out: { rule: CSSStyleRule; media: string[] }[] = [];
  const walk = (rules: CSSRuleList, media: string[]) => {
    for (const r of rules) {
      if (r instanceof CSSStyleRule) {
        out.push({ rule: r, media });
        walk(r.cssRules, media);
      } else if (r instanceof CSSMediaRule) {
        walk(r.cssRules, [...media, r.conditionText]);
      } else if (r instanceof CSSGroupingRule) {
        walk(r.cssRules, media);
      }
    }
  };
  for (const sheet of document.styleSheets) walk(sheet.cssRules, []);
  return out;
}

test("plain honours reduced motion", () => {
  const rules = styleRules();
  ok(rules.length > 0, "no style rules in the page");
  const reduced = rules.filter(
    ({ rule, media }) =>
      media.some((m) => m.includes("prefers-reduced-motion: reduce")) &&
      rule.style.getPropertyValue("--mi-fast").trim() === "0ms" &&
      rule.style.getPropertyValue("--mi-base").trim() === "0ms",
  );
  ok(reduced.length > 0, "no rule sets --mi-fast and --mi-base to 0ms under reduced motion");
  let timed = 0;
  for (const { rule } of rules) {
    for (const prop of ["transition", "transition-duration", "transition-delay", "animation", "animation-duration", "animation-delay"]) {
      const value = rule.style.getPropertyValue(prop);
      if (!value) continue;
      timed++;
      const bare = value.replace(/var\(--mi-(fast|base)\)/g, "").replace(/cubic-bezier\([^)]*\)/g, "");
      ok(!/\d(\.\d+)?m?s\b/.test(bare), `${rule.selectorText} { ${prop}: ${value} } holds a time of its own`);
      ok(/var\(--mi-(fast|base)\)/.test(value) || !/(duration|^transition$|^animation$)/.test(prop), `${rule.selectorText} { ${prop}: ${value} } uses no look time`);
    }
  }
  ok(timed > 0, "no rule moves anything, so nothing was checked");
});

test("plain keeps the house rules for 60 generated versions of each screen", () => {
  try {
    same(Object.keys(sample).sort(), parts.screens.map((c) => c.screen).sort(), "screens in sample.json");
    for (const name of ["identity/sign-in", "identity/add-passkey", "identity/signed-out"]) {
      ok(SCREENS.includes(name), `plain no longer draws ${name}`);
    }
    for (const screen of SCREENS) {
      const list = sample[screen]!;
      same(list.length, 60, `${screen}: versions`);
      const first = contentsOf(screen).steps[0]!.id;
      list.forEach((a, i) => {
        const name = `${screen}, generated version ${i}`;
        const view = viewWith(a, `sample-${i}`, "quiet", "neutral", name, DENSITIES[i % 3]!);
        const { host } = drawAt(view, stateAt(first), 320);
        noSideways(name, host, 320);
        targets(name, host);
        ok(primaries(host).length <= 1, `${name}: more than one primary action`);
      });
    }
  } finally {
    unstage();
  }
});

test("plain keeps the house rules for 60 generated versions of each signed-in screen", () => {
  try {
    for (const screen of ["os/home", "os/screens", "os/sandbox", "os/look"]) {
      ok(SCREENS.includes(screen), `plain does not draw ${screen}`);
      const list = sample[screen]!;
      same(list.length, 60, `${screen}: versions`);
      list.forEach((a, i) => {
        const view = viewWith(a, `sample-${i}`, "quiet", "neutral", `${screen}, generated version ${i}`, DENSITIES[i % 3]!);
        for (const s of view.contents.steps) {
          const name = `${screen}, generated version ${i} at ${s.id}`;
          const { host } = drawAt(view, { ...stateAt(s.id, s.notices?.[0]?.id), ...supplied(view, s.id) }, 320);
          noSideways(name, host, 320);
          targets(name, host);
          ok(primaries(host).length <= 1, `${name}: more than one primary action`);
        }
      });
    }
  } finally {
    unstage();
  }
});
