// The plain way to draw paints with the look and the colours of the mode.
import { test, ok, same } from "./harness";
import { DENSITIES, LOOKS, drawAt, everyView, lookOf, own, primaries, role, stateAt, starterName, stepsOf, unstage, viewOf } from "./fixtures";
import type { Palette, View } from "../src/view";
import { brandArea } from "../src/draw/plain/tokens";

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

/** The index of the screen's starter with the name, sign-in's unless named, looked up by its name, not its place. */
function starterNamed(name: string, screen = "sign-in"): number {
  for (let i = 0; i < 8; i++) {
    if (starterName(screen, i) === name) return i;
  }
  throw new Error(`${screen} has no starter named ${name}`);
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
      same(hex(getComputedStyle(aside).backgroundColor), p.brand, `${mode}: aside fill`);
      same(hex(getComputedStyle(role(host, "brand")!).color), p.onBrand, `${mode}: brand text`);
    }
  } finally {
    unstage();
  }
});

test("plain sets the sunken, wash, accentText, shade, brand and onBrand of each mode on the host", () => {
  try {
    const view = viewOf("sign-in", 0, "quiet", "marked");
    for (const mode of ["light", "dark"] as const) {
      const p: Palette = view.colours[mode];
      const { host } = drawAt(view, stateAt("start"), 1280, { mode });
      for (const name of ["sunken", "wash", "accentText", "shade", "brand", "onBrand"] as const) {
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
    // The rules for the brand's large area are their own: see the test of the mark on it.
    const auto = (s: string) => s.includes('[data-mode="auto"]') && !s.includes("data-area");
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

/** The rules of every style sheet on the page, each with whether it is under prefers-color-scheme dark. */
function styleRules(): { rule: CSSStyleRule; inDark: boolean }[] {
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
  return rules;
}

/** The view with one palette's brand area made light: a pale brand with a dark ink. */
function withLightArea(view: View, mode: "light" | "dark" = "light"): View {
  const v: View = JSON.parse(JSON.stringify(view));
  v.colours[mode].brand = "#C6F432";
  v.colours[mode].onBrand = "#171717";
  return v;
}

test("the brand's large areas are painted brand with onBrand, and actions keep the accent", () => {
  try {
    for (const starter of ["split-brand", "split-brand-end", "full-backdrop"]) {
      const view = viewOf("sign-in", starterNamed(starter), "quiet", "marked");
      const region = view.arrangement.frame === "split" ? "aside" : "backdrop";
      for (const mode of ["light", "dark"] as const) {
        const p: Palette = view.colours[mode];
        ok(p.brand !== p.accent || mode === "light", `${starter}: the dark brand is the accent ${p.accent}`);
        const { host } = drawAt(view, stateAt("start"), 1280, { mode });
        const area = getComputedStyle(host.querySelector<HTMLElement>(`[data-region="${region}"]`)!);
        same(hex(area.backgroundColor), p.brand, `${starter}, ${mode}: the ${region}'s fill`);
        same(hex(area.color), p.onBrand, `${starter}, ${mode}: the ${region}'s text`);
        same(hex(getComputedStyle(role(host, "brand")!).color), p.onBrand, `${starter}, ${mode}: the brand's text`);
        const button = getComputedStyle(primaries(host)[0]!);
        same(hex(button.backgroundColor), p.accent, `${starter}, ${mode}: primary fill`);
        same(hex(button.color), p.onAccent, `${starter}, ${mode}: primary text`);
      }
    }
  } finally {
    unstage();
  }
});

test("the page says on the host whether the brand's area is dark or light in each mode", () => {
  try {
    const view = viewOf("sign-in", starterNamed("split-brand"), "quiet", "duo");
    const { host, drawing } = drawAt(view, stateAt("start"), 1280, { mode: "light" });
    same([host.dataset.areaL, host.dataset.areaD], ["dark", "dark"], "the neutral kit: a dark accent with white ink, and dark");
    drawing.destroy();
    same([host.hasAttribute("data-area-l"), host.hasAttribute("data-area-d")], [false, false], "taken off when the drawing goes");
    const pale = drawAt(withLightArea(view), stateAt("start"), 1280, { mode: "light" }).host;
    same([pale.dataset.areaL, pale.dataset.areaD], ["light", "dark"], "a pale accent with a dark ink");
    const paleInDark = drawAt(withLightArea(view, "dark"), stateAt("start"), 1280, { mode: "light" }).host;
    same([paleInDark.dataset.areaL, paleInDark.dataset.areaD], ["dark", "light"], "a pale brand in the dark palette");
  } finally {
    unstage();
  }
});

test("a brand colour that is not #RRGGBB counts as a light area", () => {
  const p: Palette = { ...viewOf("sign-in", 0, "quiet", "neutral").colours.light };
  same(brandArea(p), "dark", "the neutral kit's dark accent with white ink");
  for (const bad of ["nope", "", "#12", "#GGGGGG", "rgb(0, 0, 0)"]) {
    same(brandArea({ ...p, brand: bad }), "light", `brand ${JSON.stringify(bad)}`);
    same(brandArea({ ...p, onBrand: bad }), "light", `onBrand ${JSON.stringify(bad)}`);
  }
});

/** The WCAG relative luminance of a colour "#RRGGBB". */
function luminanceOf(colour: string): number {
  const linear = (i: number) => {
    const c = parseInt(colour.slice(i, i + 2), 16) / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * linear(1) + 0.7152 * linear(3) + 0.0722 * linear(5);
}

/** The WCAG contrast of two colours "#RRGGBB". */
function contrastOf(a: string, b: string): number {
  const [x, y] = [luminanceOf(a), luminanceOf(b)];
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
}

test("a focus ring on the brand's large area is drawn in onBrand", async () => {
  try {
    // The colours of the built-in kits, as the instance works them out for the welcome.
    const res = await fetch("/_interface/welcome");
    same(res.status, 200, "the welcome's status");
    const doc = (await res.json()) as { colours: Record<string, Record<string, View["colours"]>> };
    for (const kit of ["evergreen", "chartreuse"]) {
      for (const starter of ["split-brand", "full-backdrop"]) {
        const view = viewOf("sign-in", starterNamed(starter), "quiet", "marked");
        view.colours = doc.colours.quiet![kit]!;
        const region = view.arrangement.frame === "split" ? "aside" : "backdrop";
        for (const mode of ["light", "dark"] as const) {
          const p: Palette = view.colours[mode];
          const { host } = drawAt(view, stateAt("start"), 1280, { mode });
          // A fixture: nothing focusable is drawn on the area today.
          const button = document.createElement("button");
          button.type = "button";
          button.textContent = "On the area";
          host.querySelector(`[data-region="${region}"]`)!.append(button);
          button.focus();
          const where = `${kit}, ${starter}, ${mode}`;
          // Focus from a script counts as from the keyboard when no pointer was used.
          ok(button.matches(":focus-visible"), `${where}: the focus is not visible`);
          const s = getComputedStyle(button);
          same(s.outlineStyle, "solid", `${where}: outline style`);
          same(hex(s.outlineColor), p.onBrand, `${where}: the ring's colour`);
          const c = contrastOf(hex(s.outlineColor), p.brand);
          ok(c >= 3, `${where}: the ring on ${p.brand} is ${c.toFixed(2)}, under 3`);
        }
      }
    }
  } finally {
    unstage();
  }
});

test("on the brand's large area the mark that reads on the area shows", () => {
  try {
    const shown = (host: HTMLElement): string[] =>
      [...role(host, "brand")!.querySelectorAll<HTMLImageElement>("img")]
        .filter((i) => getComputedStyle(i).display !== "none")
        .map((i) => i.dataset.for ?? "both");
    const system = matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
    for (const starter of ["split-brand", "full-backdrop"]) {
      const view = viewOf("sign-in", starterNamed(starter), "quiet", "duo");
      view.arrangement.options.brand = "mark-and-name";
      // Each case is one where the area's mark is not the mode's, so it
      // shows only by the rule for the area it names.
      // Light mode, a dark area (the neutral kit's accent with white ink): the dark mark.
      same(shown(drawAt(view, stateAt("start"), 1280, { mode: "light" }).host), ["dark"], `${starter}, a dark area in light`);
      // Dark mode, a light area (a pale brand with a dark ink in the dark palette): the light mark.
      const paleInDark = withLightArea(view, "dark");
      same(shown(drawAt(paleInDark, stateAt("start"), 1280, { mode: "dark" }).host), ["light"], `${starter}, a light area in dark`);
      // Auto: an area dark in light and light in dark shows the mark opposite to the system's setting.
      const inverse = withLightArea(view, "dark");
      same(shown(drawAt(inverse, stateAt("start"), 1280, { mode: "auto" }).host), [system === "dark" ? "light" : "dark"], `${starter}, auto with the system ${system}, an area against the mode`);
      // The light-mode rule for a light area, distinguished from the area's
      // dark rule: dark in light, light in light.
      const pale = withLightArea(view, "light");
      same(shown(drawAt(pale, stateAt("start"), 1280, { mode: "light" }).host), ["light"], `${starter}, a light area in light`);
      // At 320, where the area is a band above main, the same.
      same(shown(drawAt(view, stateAt("start"), 320, { mode: "light" }).host), ["dark"], `${starter} at 320, a dark area in light`);
      same(shown(drawAt(paleInDark, stateAt("start"), 320, { mode: "dark" }).host), ["light"], `${starter} at 320, a light area in dark`);
      // One mark shows everywhere.
      const one = viewOf("sign-in", starterNamed(starter), "quiet", "marked");
      for (const mode of ["light", "dark", "auto"] as const) {
        same(shown(drawAt(one, stateAt("start"), 1280, { mode }).host), ["both"], `${starter}, one mark, ${mode}`);
      }
    }
    // The other system setting, read from the style sheet: under
    // prefers-color-scheme dark, mode auto shows on the area the mark of the
    // dark palette's area.
    const rules = styleRules();
    const display = (inDark: boolean, selector: (s: string) => boolean): string[] =>
      rules.filter((r) => r.inDark === inDark && selector(r.rule.selectorText)).map((r) => r.rule.style.getPropertyValue("display"));
    /** The selectors of a list, split at the commas outside parentheses. */
    const selectors = (list: string): string[] => {
      const out: string[] = [];
      let depth = 0, start = 0;
      for (let i = 0; i < list.length; i++) {
        if (list[i] === "(") depth++;
        else if (list[i] === ")") depth--;
        else if (list[i] === "," && depth === 0) {
          out.push(list.slice(start, i));
          start = i + 1;
        }
      }
      return [...out, list.slice(start)];
    };
    const auto = (area: string, mark: string) => (s: string) =>
      selectors(s).some((one) => one.includes('[data-mode="auto"]') && one.includes(`[data-area-d="${area}"]`) && one.includes(`[data-for="${mark}"]`));
    same(display(true, auto("dark", "light")), ["none"], "auto in dark, a dark area: the light mark");
    same(display(true, auto("dark", "dark")), ["block"], "auto in dark, a dark area: the dark mark");
    same(display(true, auto("light", "light")), ["block"], "auto in dark, a light area: the light mark");
    same(display(true, auto("light", "dark")), ["none"], "auto in dark, a light area: the dark mark");
  } finally {
    unstage();
  }
});

test("the brand alone in the aside of split is drawn a step larger, its arrangement unchanged", () => {
  try {
    const split = viewOf("sign-in", starterNamed("split-brand"), "quiet", "marked");
    // The id of split-brand in the sample data: an arrangement's normal form,
    // and so its id, does not change for the larger brand. (It changed once
    // since, on purpose, when the six pieces' options joined the options.)
    same(split.version, "1321f2100cb2140bdcd9c3c7f27820815b4a991c0417f6fd948f67cbc6b43f2e", "split-brand's id");
    const top = viewOf("sign-in", starterNamed("top-bar"), "quiet", "marked");
    const sizeOf = (host: HTMLElement) => {
      const brand = role(host, "brand")!;
      return {
        mark: brand.querySelector("img")!.getBoundingClientRect().height,
        name: parseFloat(getComputedStyle(brand.querySelector(".mi-name")!).fontSize),
      };
    };
    const look = lookOf("quiet");
    for (const size of ["small", "medium", "large"] as const) {
      for (const view of [split, top]) {
        view.arrangement.options.brandSize = size;
        view.arrangement.options.brand = "mark-and-name";
      }
      const header = sizeOf(drawAt(top, stateAt("start"), 1280).host);
      same(header.mark, look.brandSizes.mark[size], `${size}: the mark in a header`);
      const aside = sizeOf(drawAt(split, stateAt("start"), 1280).host);
      ok(aside.mark > header.mark, `${size}: the mark in the aside is ${aside.mark}, not larger than ${header.mark} in a header`);
      ok(aside.name > header.name, `${size}: the name in the aside is ${aside.name}, not larger than ${header.name} in a header`);
      const next = { small: "medium", medium: "large" } as const;
      if (size !== "large") {
        same(aside.mark, look.brandSizes.mark[next[size]], `${size}: the mark in the aside`);
      } else {
        same(aside.mark, 2 * look.brandSizes.mark.large - look.brandSizes.mark.medium, "large: the mark in the aside");
      }
      // Where the frame stacks, the brand keeps its size.
      same(sizeOf(drawAt(split, stateAt("start"), 320).host).mark, look.brandSizes.mark[size], `${size}: the mark in the band at 320`);
    }
  } finally {
    unstage();
  }
});

test("a link action under full-width actions stands where the column's text does", () => {
  try {
    for (const align of ["start", "center"] as const) {
      const view = viewOf("os/screens", starterNamed("centered-plain", "os/screens"), "quiet", "neutral");
      view.arrangement.options.align = align;
      same(view.arrangement.options.actions, "full", "centered-plain's actions");
      const state = stepsOf(view).find((s) => s.step === "manage")!;
      const { host } = drawAt(view, state, 1280);
      const actions = role(host, "actions")!;
      const box = actions.getBoundingClientRect();
      const links = [...actions.querySelectorAll<HTMLElement>('.mi-action[data-weight="quiet"]')];
      ok(links.length > 0, `${align}: no link action`);
      for (const link of links) {
        const r = link.getBoundingClientRect();
        const where = `${align}, ${link.textContent}`;
        ok(r.width < box.width / 2, `${where}: the link is ${r.width} wide, across the actions' ${box.width}`);
        if (align === "start") {
          // Its words, not only its box, start where the column's text
          // does: past the button's own edge, of the look's line, only.
          const words = document.createRange();
          words.selectNodeContents(link);
          const left = words.getBoundingClientRect().left;
          const edge = parseFloat(getComputedStyle(link).borderInlineStartWidth);
          ok(Math.abs(left - box.left - edge) < 1, `${where}: the words start at ${left}, not at the actions' start ${box.left} and the edge ${edge}`);
        }
        else ok(Math.abs(r.left + r.width / 2 - (box.left + box.width / 2)) < 1, `${where}: not centred`);
        ok(r.height >= 44 && r.width >= 44, `${where}: ${r.width} by ${r.height}, under 44`);
      }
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
