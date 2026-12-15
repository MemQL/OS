// An example screen: a view built from the document for one kind, way, look,
// kit and room, drawn by the way to draw handed in, inert, in a box the
// stylesheet scales it down to. A look's skin is worn before a screen in it
// is drawn; a skin that does not come within three seconds never holds a
// step: the screen is then drawn in the look's values alone.
import type { Drawing, Mode, WayToDraw } from "../draw/way";
import type { FlowState } from "../state";
import type { Brand, View } from "../view";
import type { Density, WelcomeDoc } from "./types";

/** Exactly what to draw. */
export interface Spec {
  kind: string;
  way: string;
  look: string;
  kit: string;
  density: Density;
}

/** The longest a screen waits for its look's skin, in milliseconds. */
export const SKIN_WAIT_MS = 3_000;

/**
 * The width a screen is laid out at before it is scaled down, in pixels:
 * wider for a kind that shows a list; narrower for a kind whose every way is
 * narrow, so it fills its box, though no narrower than the plain way needs to
 * keep a screen split in two side by side.
 */
const CANVAS = { narrow: 720, plain: 960, list: 1200 };

/**
 * The view and the state of an example: the kind's contents, the way's
 * arrangement, the look's values, the colours of the kit in that look and
 * the brand of that kit; the state is the kind's sample laid over a flow at
 * rest. null when the document lacks a part of it.
 */
export function viewOf(doc: WelcomeDoc, spec: Spec): { view: View; state: FlowState; canvas: number } | null {
  const kind = doc.kinds.find((k) => k.id === spec.kind);
  const way = kind?.ways.find((w) => w.id === spec.way);
  const look = doc.looks.find((l) => l.id === spec.look);
  const kit = doc.kits.find((k) => k.id === spec.kit);
  const colours = look && kit ? doc.colours[look.id]?.[kit.id] : undefined;
  if (!kind || !way || !look || !kit || !colours) return null;
  const brand: Brand = { name: kit.name, kit: kit.id, label: kit.label };
  if (kit.mark !== undefined) brand.mark = kit.mark;
  if (kit.markDark !== undefined) brand.markDark = kit.markDark;
  return {
    view: {
      format: 1,
      screen: kind.contents.screen,
      version: "",
      contents: kind.contents,
      arrangement: way.arrangement,
      look: look.values,
      density: spec.density,
      brand,
      colours,
      draw: doc.draw,
    },
    state: { busy: false, held: false, values: {}, ...kind.state },
    canvas: kind.contents.steps.some((s) => s.collection)
      ? CANVAS.list
      : kind.ways.every((w) => w.arrangement.options.width === "narrow")
        ? CANVAS.narrow
        : CANVAS.plain,
  };
}

/** The example screens of the welcome: made, drawn when their skin is worn, and taken down. */
export interface Shots {
  /**
   * A box for the example, to put in the page: hidden from assistive
   * technology, holding the screen once its look's skin is worn, at once when
   * it was worn before. canvas is the width to lay the screen out at, when
   * the kind's own does not suit.
   */
  shot(spec: Spec, canvas?: number): HTMLElement;
  /** Takes down the screen in the box, or stops it from being drawn. */
  drop(box: HTMLElement): void;
  /** Takes down every screen. */
  clear(): void;
  /** Asks for the skin of every look, so a later step finds it worn. */
  wearAll(): void;
}

export function shots(deps: {
  doc: WelcomeDoc;
  way: WayToDraw;
  mode: Mode;
  wearSkin(look: string): Promise<void>;
  after(ms: number, run: () => void): () => void;
}): Shots {
  const { doc } = deps;
  /** Each look asked for, with when its skin is worn or has been waited for long enough. */
  const asked = new Map<string, Promise<void>>();
  /** The looks that can be drawn at once. */
  const worn = new Set<string>();
  /** Each box that holds, or waits for, a screen. */
  const live = new Map<HTMLElement, Drawing | null>();

  const wear = (look: string): Promise<void> => {
    let waiting = asked.get(look);
    if (!waiting) {
      waiting = new Promise<void>((resolve) => {
        const cancel = deps.after(SKIN_WAIT_MS, resolve);
        const settle = () => {
          cancel();
          resolve();
        };
        deps.wearSkin(look).then(settle, settle);
      }).then(() => {
        worn.add(look);
      });
      asked.set(look, waiting);
    }
    return waiting;
  };

  return {
    shot(spec, canvas) {
      const box = document.createElement("div");
      box.className = "mw-shot";
      box.setAttribute("aria-hidden", "true");
      const made = viewOf(doc, spec);
      if (!made) return box;
      box.style.setProperty("--mw-canvas", `${canvas ?? made.canvas}px`);
      live.set(box, null);
      const draw = () => {
        if (live.get(box) !== null) return; // dropped meanwhile, or drawn
        const host = document.createElement("div");
        host.className = "mw-screen";
        box.append(host);
        live.set(box, deps.way.mount(host, made.view, made.state, () => {}, { mode: deps.mode, inert: true }));
      };
      if (worn.has(spec.look)) draw();
      else void wear(spec.look).then(draw);
      return box;
    },
    drop(box) {
      live.get(box)?.destroy();
      live.delete(box);
    },
    clear() {
      for (const drawing of live.values()) drawing?.destroy();
      live.clear();
    },
    wearAll() {
      for (const look of doc.looks) void wear(look.id);
    },
  };
}
