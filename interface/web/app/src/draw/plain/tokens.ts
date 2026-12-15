// The look's values and the two palettes, as custom properties on the host.
// They reach the page only this way: plain.css reads them, and no element is
// given a style written as text.
import type { LookValues, Palette, View } from "../../view";
import type { Mode } from "../way";

/** The look's values as custom properties, by name without "--mi-". */
function lookProperties(look: LookValues): [string, string][] {
  const rem = (px: number) => `${px / 16}rem`;
  const out: [string, string][] = [
    ["font-text", look.type.text],
    ["font-display", look.type.display],
    ["weight-regular", String(look.type.weight.regular)],
    ["weight-strong", String(look.type.weight.strong)],
    ["leading-tight", String(look.type.leading.tight)],
    ["leading-body", String(look.type.leading.body)],
    ["tracking-title", `${look.type.tracking.title}em`],
    ["tracking-body", `${look.type.tracking.body}em`],
    ["radius-control", `${look.shape.control}px`],
    ["radius-panel", `${look.shape.panel}px`],
    ["line", `${look.shape.line}px`],
    ["control-pad", `${look.control.pad}px`],
    ["look-fast", `${look.motion.fast}ms`],
    ["look-base", `${look.motion.base}ms`],
    ["curve", look.motion.curve],
  ];
  for (const [name, px] of Object.entries(look.type.size)) out.push([`size-${name}`, rem(px)]);
  for (const [name, px] of Object.entries(look.control.height)) out.push([`control-${name}`, `${px}px`]);
  for (const [name, px] of Object.entries(look.brandSizes.mark)) out.push([`mark-${name}`, `${px}px`]);
  for (const [name, px] of Object.entries(look.brandSizes.name)) out.push([`name-${name}`, rem(px)]);
  look.space.forEach((px, i) => out.push([`space-${i}`, `${px}px`]));
  return out;
}

/** A palette's colours as custom properties, each name with the prefix. */
function paletteProperties(prefix: string, p: Palette): [string, string][] {
  return Object.entries(p).map(([name, colour]) => [`${prefix}-${name}`, colour]);
}

/** The WCAG relative luminance of a colour "#RRGGBB". */
function luminance(colour: string): number {
  const linear = (i: number) => {
    const c = parseInt(colour.slice(i, i + 2), 16) / 255;
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * linear(1) + 0.7152 * linear(3) + 0.0722 * linear(5);
}

/**
 * Whether the brand's large area is dark or light in the palette's mode: dark
 * when its ink, onBrand, is lighter than the area, brand. The mark for that
 * kind of surface is the one shown on it.
 */
export function brandArea(p: Palette): "dark" | "light" {
  return luminance(p.onBrand) > luminance(p.brand) ? "dark" : "light";
}

/** Sets a look and its light and dark palettes on the host, and returns the names it set. */
function setAll(host: HTMLElement, look: LookValues, colours: View["colours"]): string[] {
  const all = [...lookProperties(look), ...paletteProperties("l", colours.light), ...paletteProperties("d", colours.dark)];
  return all.map(([name, value]) => {
    const property = `--mi-${name}`;
    host.style.setProperty(property, value);
    return property;
  });
}

/**
 * Sets the view's look and its light and dark palettes on the host, as
 * --mi-<name>, --mi-l-<colour> and --mi-d-<colour>. It returns the names it
 * set, so they can be taken off again.
 */
export function setTokens(host: HTMLElement, view: View): string[] {
  return setAll(host, view.look, view.colours);
}

/**
 * Dresses a host that is not a drawing, such as the frame around the
 * welcome's examples, in a look and a kit's colours: the same properties
 * setTokens sets, all eighteen colours of each palette among them, the mode
 * as data-mode, and as data-area-l and data-area-d whether the brand's large
 * area is dark or light in each mode. A stylesheet of the host's own reads
 * them; dressing again in other colours changes them in place.
 */
export function dress(host: HTMLElement, look: LookValues, colours: View["colours"], mode: Mode): void {
  setAll(host, look, colours);
  host.dataset.mode = mode;
  host.dataset.areaL = brandArea(colours.light);
  host.dataset.areaD = brandArea(colours.dark);
}
