// An example screen: a view built from the document for one kind, way, look,
// kit and room, drawn by the way to draw handed in, inert, in a box the
// stylesheet scales it down to. A look's skin is worn before a screen in it
// is drawn, and the pieces' bundle has come before a screen with a piece (a
// chart) is drawn, so a step is drawn whole; a skin or a bundle that does not
// come within three seconds never holds a step: the screen is then drawn in
// the look's values alone, and its piece as the way to draw shows one whose
// bundle has not come.
import type { Drawing, Mode, WayToDraw } from "../draw/way";
import type { FlowState } from "../state";
import type { Brand, PieceRole, View } from "../view";
import type { Density, WelcomeDoc, WelcomeKind } from "./types";

/** Exactly what to draw. */
export interface Spec {
  kind: string;
  way: string;
  look: string;
  kit: string;
  density: Density;
}

/** The longest a screen waits for its look's skin, and for the pieces' bundle, in milliseconds. */
export const SKIN_WAIT_MS = 3_000;

/**
 * The width a screen is laid out at before it is scaled down, in pixels:
 * wider for a kind that shows a list or a piece, so a chart is drawn at a
 * size it reads at; narrower for a kind whose every way is narrow, so it
 * fills its box, though no narrower than the plain way needs to keep a
 * screen split in two side by side. A screen with a piece is then laid out
 * wider still, as far as its piece needs to be shown whole (fit, below); a
 * list keeps its width, and its fade.
 */
const CANVAS = { narrow: 720, plain: 960, list: 1200 };

/** A frame's height for its width: 10 by 16, as welcome.css shapes it. */
const SHAPE = 0.625;
/** The share of a frame's height above the fade at its foot: the first stop of the screen's mask in welcome.css. */
const CLEAR = 0.88;
/** The room kept under a piece's foot, above the fade, in the screen's own pixels. */
const ROOM = 24;
/** The widest a screen with a piece is laid out at, so a piece that grew with the width would not widen it for ever. */
const WIDEST = 2 * CANVAS.list;

/**
 * The roles of the pieces a step may have. This bundle imports nothing but
 * types, so the list is written here; its type holds it to the page's own,
 * every role and no other.
 */
const PIECES: Record<PieceRole, true> = { figures: true, shares: true, calendar: true, links: true, process: true, groups: true };

/** Whether a step of the kind's contents has a piece, which the pieces' bundle draws. */
export function hasPiece(kind: WelcomeKind): boolean {
  const roles = Object.keys(PIECES) as PieceRole[];
  return kind.contents.steps.some((s) => roles.some((role) => s[role] !== undefined));
}

/**
 * The view and the state of an example: the kind's contents, the way's
 * arrangement, the look's values, the colours of the kit in that look and
 * the brand of that kit; the state is the kind's sample laid over a flow at
 * rest; piece says whether the pieces' bundle draws a part of it. null when
 * the document lacks a part of it.
 */
export function viewOf(doc: WelcomeDoc, spec: Spec): { view: View; state: FlowState; canvas: number; piece: boolean } | null {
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
    canvas: kind.contents.steps.some((s) => s.collection) || hasPiece(kind)
      ? CANVAS.list
      : kind.ways.every((w) => w.arrangement.options.width === "narrow")
        ? CANVAS.narrow
        : CANVAS.plain,
    piece: hasPiece(kind),
  };
}

/** The example screens of the welcome: made, drawn when their skin is worn, and taken down. */
export interface Shots {
  /**
   * A box for the example, to put in the page: hidden from assistive
   * technology, holding the screen once its look's skin is worn and, for a
   * screen with a piece, the pieces' bundle has come; at once when they
   * were before. canvas is the width to lay the screen out at, when the
   * kind's own does not suit.
   */
  shot(spec: Spec, canvas?: number): HTMLElement;
  /** Takes down the screen in the box, or stops it from being drawn. */
  drop(box: HTMLElement): void;
  /** Takes down every screen. */
  clear(): void;
  /**
   * Asks for the skin of every look, so a later step finds it worn, and for
   * the pieces' bundle when a kind of the document has a piece.
   */
  wearAll(): void;
}

/**
 * Lays a screen with a piece out wider, never narrower, until the foot of
 * its lowest piece is above the fade at its frame's foot: the frame then
 * shows the piece whole, and the screen's own background still fills the
 * frame, as a wider window would show it. It looks again a frame after the
 * screen or a piece changes size (put in the page, its skin worn, a chart
 * drawn), and gives what stops it looking.
 */
function fit(box: HTMLElement, host: HTMLElement, from: number): () => void {
  let width = from;
  let frame = 0;
  const look = () => {
    frame = 0;
    const drawn = host.getBoundingClientRect();
    if (!drawn.width) return; // not in the page, or not shown
    const scale = drawn.width / width;
    let foot = 0;
    for (const piece of host.querySelectorAll(".mi-piece")) foot = Math.max(foot, piece.getBoundingClientRect().bottom - drawn.top);
    const need = Math.min(WIDEST, Math.ceil((foot / scale + ROOM) / (SHAPE * CLEAR)));
    if (need <= width) return;
    width = need;
    box.style.setProperty("--mw-canvas", `${width}px`);
  };
  // A frame later, so a width set here is not a resize the observer is still telling of.
  const watch = new ResizeObserver(() => {
    frame ||= requestAnimationFrame(look);
  });
  watch.observe(host);
  for (const el of host.querySelectorAll(":scope > *, .mi-piece")) watch.observe(el);
  return () => {
    watch.disconnect();
    cancelAnimationFrame(frame);
  };
}

export function shots(deps: {
  doc: WelcomeDoc;
  way: WayToDraw;
  mode: Mode;
  wearSkin(look: string): Promise<void>;
  /** Resolves when the pieces' bundle has come; it never rejects. */
  pieces(): Promise<void>;
  after(ms: number, run: () => void): () => void;
}): Shots {
  const { doc } = deps;
  /** Each look asked for, with when its skin is worn or has been waited for long enough. */
  const asked = new Map<string, Promise<void>>();
  /** The looks that can be drawn at once. */
  const worn = new Set<string>();
  /** When the pieces' bundle has come or has been waited for long enough, once asked for. */
  let bundle: Promise<void> | undefined;
  /** Whether a screen with a piece can be drawn at once, as far as the bundle goes. */
  let came = false;
  /** Each box that holds, or waits for, a screen. */
  const live = new Map<HTMLElement, Drawing | null>();
  /** Each box whose screen has a piece, with what stops fitting it. */
  const fitted = new Map<HTMLElement, () => void>();

  /** Resolves when what is asked comes, or SKIN_WAIT_MS after it was asked, whichever is first. */
  const waited = (ask: () => Promise<void>): Promise<void> =>
    new Promise<void>((resolve) => {
      const cancel = deps.after(SKIN_WAIT_MS, resolve);
      const settle = () => {
        cancel();
        resolve();
      };
      ask().then(settle, settle);
    });

  const wear = (look: string): Promise<void> => {
    let waiting = asked.get(look);
    if (!waiting) {
      waiting = waited(() => deps.wearSkin(look)).then(() => {
        worn.add(look);
      });
      asked.set(look, waiting);
    }
    return waiting;
  };

  const pieces = (): Promise<void> =>
    (bundle ??= waited(() => deps.pieces()).then(() => {
      came = true;
    }));

  return {
    shot(spec, canvas) {
      const box = document.createElement("div");
      box.className = "mw-shot";
      box.setAttribute("aria-hidden", "true");
      const made = viewOf(doc, spec);
      if (!made) return box;
      const from = canvas ?? made.canvas;
      box.style.setProperty("--mw-canvas", `${from}px`);
      live.set(box, null);
      const draw = () => {
        if (live.get(box) !== null) return; // dropped meanwhile, or drawn
        const host = document.createElement("div");
        host.className = "mw-screen";
        box.append(host);
        live.set(box, deps.way.mount(host, made.view, made.state, () => {}, { mode: deps.mode, inert: true }));
        if (made.piece) fitted.set(box, fit(box, host, from));
      };
      if (worn.has(spec.look) && (came || !made.piece)) draw();
      else void Promise.all([wear(spec.look), made.piece ? pieces() : undefined]).then(draw);
      return box;
    },
    drop(box) {
      live.get(box)?.destroy();
      live.delete(box);
      fitted.get(box)?.();
      fitted.delete(box);
    },
    clear() {
      for (const drawing of live.values()) drawing?.destroy();
      live.clear();
      for (const stop of fitted.values()) stop();
      fitted.clear();
    },
    wearAll() {
      for (const look of doc.looks) void wear(look.id);
      if (doc.kinds.some(hasPiece)) void pieces();
    },
  };
}
