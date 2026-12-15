// The plain way to draw paints with the look and the colours of the mode.
import { test, ok, same } from "./harness";
import { DENSITIES, LOOKS, drawAt, everyView, lookOf, own, primaries, role, stateAt, starterName, stepsOf, unstage, viewOf } from "./fixtures";
import type { Palette } from "../src/view";

/** A colour as "#RRGGBB", from a computed "rgb(r, g, b)". */
function hex(computed: string): string {
  const m = /^rgba?\((\d+),\s*(\d+),\s*(\d+)/.exec(computed);
  ok(m, `not an rgb colour: ${computed}`);
  return "#" + [m[1], m[2], m[3]].map((n) => Number(n).toString(16).padStart(2, "0").toUpperCase()).join("");
}

/** A colour "#RRGGBB" as the browser writes it computed, "rgb(r, g, b)". */
function rgb(colour: string): string {
  const n = (i: number) => parseInt(colour.slice(i, i + 2), 16);
  return `rgb(${n(1)}, ${n(3)}, ${n(5)})`;
}

/** The index of the starter of sign-in with the name, looked up by its name, not its place. */
function starterNamed(name: string): number {
  for (let i = 0; i < 8; i++) {
    if (starterName("sign-in", i) === name) return i;
  }
  throw new Error(`sign-in has no starter named ${name}`);
}

test("plain applies the look", () => {
  try {
    for (const look of LOOKS) {
      const values = lookOf(look);
      for (let i = 0; i < 8; i++) {
        for (const density of DENSITIES) {
          const view = viewOf("sign-in", i, look, "neutral", density);
          const { host } = drawAt(view, stateAt("start"), 1280);
          const title = getComputedStyle(role(host, "title")!);
          const first = values.type.display.split(",")[0]!.trim();
          ok(title.fontFamily.startsWith(first), `${look} ${i}: title font ${title.fontFamily}, want it to start with ${first}`);
          same(parseFloat(title.fontSize), values.type.size.title, `${look} ${i}: title size`);
          const button = primaries(host)[0]!;
          same(button.getBoundingClientRect().height, values.control.height[density], `${look} ${i} ${density}: primary height`);
        }
      }
    }
  } finally {
    unstage();
  }
});

test("plain applies the colours of the mode", () => {
  try {
    for (const mode of ["light", "dark"] as const) {
      const view = viewOf("sign-in", starterNamed("split-brand"), "quiet", "marked");
      same(view.arrangement.frame, "split", "frame of split-brand");
      const p: Palette = view.colours[mode];
      const { host } = drawAt(view, stateAt("start"), 1280, { mode });
      same(host.dataset.mode, mode, "data-mode");
      same(hex(getComputedStyle(host).backgroundColor), p.background, `${mode}: host background`);
      same(hex(getComputedStyle(host).color), p.text, `${mode}: host text`);
      const button = getComputedStyle(primaries(host)[0]!);
      same(hex(button.backgroundColor), p.accent, `${mode}: primary fill`);
      same(hex(button.color), p.onAccent, `${mode}: primary text`);
      const aside = host.querySelector<HTMLElement>('[data-region="aside"]')!;
      same(hex(getComputedStyle(aside).backgroundColor), p.accent, `${mode}: aside fill`);
      same(hex(getComputedStyle(role(host, "brand")!).color), p.onAccent, `${mode}: brand text`);
    }
  } finally {
    unstage();
  }
});

test("plain sets the sunken, wash, accentText and shade of each mode on the host", () => {
  try {
    const view = viewOf("sign-in", 0, "quiet", "marked");
    for (const mode of ["light", "dark"] as const) {
      const p: Palette = view.colours[mode];
      const { host } = drawAt(view, stateAt("start"), 1280, { mode });
      for (const name of ["sunken", "wash", "accentText", "shade"] as const) {
        same(host.style.getPropertyValue(`--mi-l-${name}`), view.colours.light[name], `${mode}: --mi-l-${name}`);
        same(host.style.getPropertyValue(`--mi-d-${name}`), view.colours.dark[name], `${mode}: --mi-d-${name}`);
        same(getComputedStyle(host).getPropertyValue(`--mi-c-${name}`).trim(), p[name], `${mode}: --mi-c-${name}`);
      }
    }
  } finally {
    unstage();
  }
});

test("plain shows focus", () => {
  try {
    const view = viewOf("sign-in", 0, "quiet", "marked");
    const { host } = drawAt(view, stateAt("start"), 1280, { mode: "light" });
    const button = primaries(host)[0]!;
    button.focus();
    ok(document.activeElement === button, "the primary button did not take focus");
    const s = getComputedStyle(button);
    same(s.outlineStyle, "solid", "outline style");
    same(s.outlineWidth, "2px", "outline width");
    same(hex(s.outlineColor), view.colours.light.focus, "outline colour");
  } finally {
    unstage();
  }
});

test("plain follows the system's light or dark setting in mode auto", () => {
  try {
    const dark = matchMedia("(prefers-color-scheme: dark)").matches;
    const view = viewOf("sign-in", starterNamed("split-brand"), "quiet", "marked");
    const p: Palette = view.colours[dark ? "dark" : "light"];
    const { host } = drawAt(view, stateAt("start"), 1280, { mode: "auto" });
    same(host.dataset.mode, "auto", "data-mode");
    same(hex(getComputedStyle(host).backgroundColor), p.background, `auto, system ${dark ? "dark" : "light"}: host background`);
    same(hex(getComputedStyle(primaries(host)[0]!).backgroundColor), p.accent, "auto: primary fill");
    // The other setting, read from the style sheet: under prefers-color-scheme
    // dark, mode auto takes each colour of the dark palette.
    const rules: CSSStyleRule[] = [];
    const walk = (list: CSSRuleList, inDark: boolean) => {
      for (const r of list) {
        if (r instanceof CSSMediaRule) walk(r.cssRules, inDark || r.conditionText.includes("prefers-color-scheme: dark"));
        else if (r instanceof CSSStyleRule) {
          if (inDark && r.selectorText.includes('[data-mode="auto"]')) rules.push(r);
          walk(r.cssRules, inDark);
        } else if (r instanceof CSSGroupingRule) walk(r.cssRules, inDark);
      }
    };
    for (const sheet of document.styleSheets) walk(sheet.cssRules, false);
    ok(rules.length > 0, "no rule for mode auto under prefers-color-scheme dark");
    for (const name of Object.keys(p)) {
      ok(rules.some((r) => r.style.getPropertyValue(`--mi-c-${name}`).trim() === `var(--mi-d-${name})`), `auto in dark does not take --mi-d-${name}`);
    }
  } finally {
    unstage();
  }
});

test("plain shows the mark of the mode in force", () => {
  try {
    const shown = (host: HTMLElement): string[] =>
      [...role(host, "brand")!.querySelectorAll<HTMLImageElement>("img")]
        .filter((i) => getComputedStyle(i).display !== "none")
        .map((i) => i.dataset.for ?? "both");
    for (const brand of ["mark", "mark-and-name"] as const) {
      const view = viewOf("sign-in", 0, "quiet", "duo");
      view.arrangement.options.brand = brand;
      for (const mode of ["light", "dark"] as const) {
        same(shown(drawAt(view, stateAt("start"), 1280, { mode }).host), [mode], `${brand}, ${mode}: the marks shown`);
      }
      const dark = matchMedia("(prefers-color-scheme: dark)").matches;
      same(shown(drawAt(view, stateAt("start"), 1280, { mode: "auto" }).host), [dark ? "dark" : "light"], `${brand}, auto with the system ${dark ? "dark" : "light"}: the marks shown`);
    }
    // The other system setting, read from the style sheet: under
    // prefers-color-scheme dark, mode auto hides the light mark and shows the
    // dark one; with no such setting, it shows the light one.
    const rules: { rule: CSSStyleRule; inDark: boolean }[] = [];
    const walk = (list: CSSRuleList, inDark: boolean) => {
      for (const r of list) {
        if (r instanceof CSSMediaRule) walk(r.cssRules, inDark || r.conditionText.includes("prefers-color-scheme: dark"));
        else if (r instanceof CSSStyleRule) {
          rules.push({ rule: r, inDark });
          walk(r.cssRules, inDark);
        } else if (r instanceof CSSGroupingRule) walk(r.cssRules, inDark);
      }
    };
    for (const sheet of document.styleSheets) walk(sheet.cssRules, false);
    const display = (inDark: boolean, selector: (s: string) => boolean): string[] =>
      rules.filter((r) => r.inDark === inDark && selector(r.rule.selectorText)).map((r) => r.rule.style.getPropertyValue("display"));
    const auto = (s: string) => s.includes('[data-mode="auto"]');
    same(display(true, (s) => auto(s) && s.includes('[data-for="light"]')), ["none"], "auto in dark: the light mark");
    same(display(true, (s) => auto(s) && s.includes('[data-for="dark"]')), ["block"], "auto in dark: the dark mark");
    same(display(false, (s) => s.includes('[data-for="dark"]') && !s.includes("data-mode")), ["none"], "outside dark: the dark mark");
    // One mark shows in every mode.
    const one = viewOf("sign-in", 0, "quiet", "marked");
    for (const mode of ["light", "dark", "auto"] as const) {
      same(shown(drawAt(one, stateAt("start"), 1280, { mode }).host), ["both"], `one mark, ${mode}: shown`);
    }
  } finally {
    unstage();
  }
});

test("plain cuts a brand name after two lines", () => {
  try {
    const view = viewOf("sign-in", starterNamed("centered-plain"), "quiet", "hard");
    view.arrangement.options.brand = "name";
    view.brand.name = "Name ".repeat(40).trim();
    for (const width of [320, 1280]) {
      const { host } = drawAt(view, stateAt("start"), width);
      const name = role(host, "brand")!.querySelector<HTMLElement>(".mi-name");
      ok(name, "no name");
      const line = parseFloat(getComputedStyle(name).lineHeight);
      ok(line > 0, `line height ${getComputedStyle(name).lineHeight}`);
      const height = name.getBoundingClientRect().height;
      ok(height <= 2 * line + 1, `${width}: the name is ${height} pixels high, more than two lines of ${line}`);
      ok(height >= 2 * line - 1, `${width}: the name is ${height} pixels high, less than two lines of ${line}`);
      ok(name.scrollHeight > name.clientHeight, `${width}: the name was not cut`);
      same(name.textContent, view.brand.name, `${width}: the name's text`);
    }
  } finally {
    unstage();
  }
});

test("plain draws a choice's radio buttons in the look's colours, in light and in dark", () => {
  try {
    let checked = 0;
    for (const { name, view } of everyView()) {
      for (const base of stepsOf(view)) {
        const step = view.contents.steps.find((s) => s.id === base.step)!;
        const choices = (step.fields ?? []).filter((f) => f.kind === "choice");
        if (!choices.length) continue;
        // The first option of each choice picked; the others not.
        const values: Record<string, string> = {};
        for (const f of choices) values[f.id] = (f.options ?? base.options?.[f.id] ?? [])[0]!.id;
        for (const mode of ["light", "dark"] as const) {
          const p: Palette = view.colours[mode];
          const { host } = drawAt(view, { ...base, values }, 1280, { mode });
          const radios = own<HTMLInputElement>(host, "input[type=radio]");
          ok(radios.length > 0, `${name} at ${step.id}: no radio buttons`);
          for (const r of radios) {
            const s = getComputedStyle(r);
            const n = `${name} at ${step.id}, ${mode}, ${r.name} ${r.value}`;
            ok(parseFloat(s.borderTopWidth) >= 1, `${n}: no ring`);
            if (r.checked) {
              checked++;
              same(hex(s.borderTopColor), p.accentEdge, `${n}: the ring when checked`);
              ok(s.boxShadow.includes(rgb(p.accent)) || hex(s.backgroundColor) === p.accent, `${n}: the checked one does not show the accent: ${s.boxShadow} ${s.backgroundColor}`);
            } else {
              same(hex(s.borderTopColor), p.lineStrong, `${n}: the ring when not checked`);
            }
          }
        }
      }
    }
    ok(checked > 0, "no checked radio button was seen");
  } finally {
    unstage();
  }
});

test("plain shows focus on a radio button as on its other controls", () => {
  try {
    const view = viewOf("os/screens", 0, "quiet", "neutral");
    const state = stepsOf(view).find((s) => s.step === "manage")!;
    const { host } = drawAt(view, state, 1280, { mode: "light" });
    const radio = own<HTMLInputElement>(host, 'input[name="mode"]')[0]!;
    radio.focus();
    // Focus from a script counts as from the keyboard when no pointer was used.
    ok(radio.matches(":focus-visible"), "the radio button's focus is not visible");
    const s = getComputedStyle(radio);
    same(s.outlineStyle, "solid", "outline style");
    same(s.outlineWidth, "2px", "outline width");
    same(hex(s.outlineColor), view.colours.light.focus, "outline colour");
  } finally {
    unstage();
  }
});
