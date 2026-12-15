// What the page and a kind of piece hand each other: types only, so the
// first bundle can name them and carry none of the pieces.
import type { Piece, PieceRole } from "../view";

/**
 * What the page hands a kind's drawing. The piece's heading, which the page
 * draws above the kind's element, has the id idPrefix + "heading": a kind
 * labels its picture by it and writes no id "heading" of its own.
 */
export interface PieceInput {
  role: PieceRole;
  /** The step's declaration: id, label (the heading), empty, does. */
  piece: Piece;
  /** The contents' words; the kind's own are there (Contents.Check holds it). */
  words: Record<string, string>;
  /** The arrangement's option for this role: how to draw it. */
  option: string;
  /** state.pieces?.[role], not yet read: the kind reads it, defensively. */
  data: unknown;
  /** Put before every id the drawing writes. */
  idPrefix: string;
  /** Whether the drawing is an inert preview. */
  inert: boolean;
  /** Reports an action to the flow: for groups, a move. */
  act(does: string, values: Record<string, string>, item?: string): void;
}

/** A kind's drawing of one piece, kept from one state to the next. */
export interface PieceDrawing {
  /**
   * What goes in the piece's box, under its heading. Once it is there the
   * page sends it the event "mi-placed" (PLACED in fit.ts), at once: its
   * width can be read from then on.
   */
  element: HTMLElement;
  /** New data for the same step: drawn in place, the focus kept on what had it. */
  update(data: unknown): void;
  destroy(): void;
}

export type DrawPiece = (input: PieceInput) => PieceDrawing;
