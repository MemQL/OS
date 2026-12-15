// The pieces' bundle, loaded when a screen first has a piece: its script by
// an address given at run time, so no bundle carries it, and its stylesheet,
// once each for the page's life.
import type { PieceRole } from "../../view";
import type { DrawPiece } from "../../pieces/types";

/** The pieces' bundle as the page uses it: how each kind is drawn. */
export interface PiecesModule {
  draw: Partial<Record<PieceRole, DrawPiece>>;
}

/** The two halves of the bundle, each asked for once a load. */
export interface PieceLoads {
  module(): Promise<unknown>;
  styles(): Promise<void>;
}

/** How long the page waits for both halves before it gives up, until a later screen tries again. */
export const PIECES_WAIT_MS = 3000;

/** An import of a module by an address given at run time: no bundle carries it. */
function load(address: string): Promise<unknown> {
  return import(address);
}

/**
 * Links the stylesheet, once, and resolves when it has loaded. A link that
 * failed is taken off, so a later call links it again.
 */
function linked(href: string): Promise<void> {
  if (document.head.querySelector(`link[href="${href}"]`)) return Promise.resolve();
  const link = document.createElement("link");
  link.rel = "stylesheet";
  link.href = href;
  const done = new Promise<void>((resolve, reject) => {
    link.onload = () => resolve();
    link.onerror = () => {
      link.remove();
      reject(href);
    };
  });
  document.head.append(link);
  return done;
}

/**
 * What the page holds of the pieces' bundle: how it loads each half, the
 * bundle once it came, the load under way, the failures it reported, and
 * the error it reported for each role the bundle draws no kind of. A test
 * puts its own loads in place of the page's and fresh state, and puts the
 * page's back after.
 */
export const pieces: {
  loads: PieceLoads;
  loaded?: PiecesModule;
  loading?: Promise<PiecesModule>;
  reported: WeakSet<object>;
  missing: Partial<Record<PieceRole, Error>>;
} = {
  loads: { module: () => load("/pieces.js"), styles: () => linked("/pieces.css") },
  reported: new WeakSet(),
  missing: {},
};

/**
 * The bundle: its script and its stylesheet, asked for once. It rejects when
 * either fails or both have not come within PIECES_WAIT_MS, with one error
 * for every piece that waited; a later call asks again.
 */
export function loadPieces(): Promise<PiecesModule> {
  const p = pieces;
  if (p.loaded) return Promise.resolve(p.loaded);
  if (p.loading) return p.loading;
  const from = p.loads;
  const attempt = new Promise<PiecesModule>((resolve, reject) => {
    // Once settled, a later call of either does nothing.
    const fail = (cause: unknown) => reject(new Error("the pieces did not load", { cause }));
    setTimeout(fail, PIECES_WAIT_MS, "they took too long");
    Promise.all([from.module(), from.styles()]).then(([m]) => {
      if (typeof (m as PiecesModule | null)?.draw == "object") resolve(m as PiecesModule);
      else fail("they have no draw");
    }, fail);
  });
  p.loading = attempt;
  attempt.then((m) => (p.loaded = m), () => {}).finally(() => {
    if (p.loading === attempt) p.loading = undefined;
  });
  return attempt;
}

/** Reports the failure once, however many pieces waited for it. */
export function reportOnce(e: unknown): void {
  if (pieces.reported.has(e as object)) return;
  if (e instanceof Object) pieces.reported.add(e);
  reportError(e);
}
