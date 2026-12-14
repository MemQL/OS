// The plain way to draw paints with the look and the colours of the mode.
import { test, ok, same } from "./harness";
import { drawAt, lookOf, primaries, role, stateAt, unstage, viewOf } from "./fixtures";
import type { Palette } from "../src/view";

/** A colour as "#RRGGBB", from a computed "rgb(r, g, b)". */
function hex(computed: string): string {
  const m = /^rgba?\((\d+),\s*(\d+),\s*(\d+)/.exec(computed);
  ok(m, `not an rgb colour: ${computed}`);
  return "#" + [m[1], m[2], m[3]].map((n) => Number(n).toString(16).padStart(2, "0").toUpperCase()).join("");
}

/** The index of the split-brand starter. */
const SPLIT_BRAND = 2;

test("plain applies the look", () => {
  try {
    for (const look of ["quiet", "paper"] as const) {
      const values = lookOf(look);
      for (let i = 0; i < 8; i++) {
        const view = viewOf("sign-in", i, look, "neutral");
        const { host } = drawAt(view, stateAt("start"), 1280);
        const title = getComputedStyle(role(host, "title")!);
        const first = values.type.display.split(",")[0]!.trim();
        ok(title.fontFamily.startsWith(first), `${look} ${i}: title font ${title.fontFamily}, want it to start with ${first}`);
        same(parseFloat(title.fontSize), values.type.size.title, `${look} ${i}: title size`);
        const button = primaries(host)[0]!;
        same(button.getBoundingClientRect().height, values.control.height[view.arrangement.options.density], `${look} ${i}: primary height`);
      }
    }
  } finally {
    unstage();
  }
});

test("plain applies the colours of the mode", () => {
  try {
    for (const mode of ["light", "dark"] as const) {
      const view = viewOf("sign-in", SPLIT_BRAND, "quiet", "marked");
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
