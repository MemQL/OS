// The state of a screen's flow, as a way to draw is told it: the step, whether
// the step is busy, the notice to show, whether the step's actions are held,
// what the person typed, and what the flow hands the drawing to show: the
// values of facts, the options of a choice, the items of a list, the data of
// each piece, the fields held while they save and the step's actions it does
// not offer.
import type { PieceRole, View } from "./view";
import type { Shell } from "./draw/way";

/** Where a screen's flow is. */
export interface FlowState {
  /** A step id of the screen's contents. */
  step: string;
  busy: boolean;
  /** A notice id of that step, and a reference to quote with it. */
  notice?: { id: string; reference?: string };
  /** The step's actions are held for a pause. */
  held: boolean;
  /** What the person typed, by field id. */
  values: Record<string, string>;
  /** The values of facts, by fact id. A fact with no value is not drawn. */
  facts?: Record<string, string>;
  /** The options of a choice field that has none of its own, by field id. */
  options?: Record<string, { id: string; label: string }[]>;
  /** The items of the step's collection. */
  items?: Item[];
  /** Each piece's data, by role, not yet read: the kind's own drawing reads it, defensively. */
  pieces?: Partial<Record<PieceRole, unknown>>;
  /**
   * The ids of the fields held while what was picked in them is saved: each
   * keeps the focus, says it is held, and a change to it is put back.
   */
  heldFields?: string[];
  /** Ids of the step's actions this state does not offer, such as one that needs what has not loaded. */
  off?: string[];
}

/** One item of a step's collection, as the flow hands it to the drawing. */
export interface Item {
  id: string;
  label: string;
  note?: string;
  /** Short words shown beside the label, such as "Default". */
  marks?: string[];
  /** A small, inert drawing of a screen; inside the shell given, as the workspace draws it. */
  preview?: { view: View; state: FlowState; mode: "light" | "dark"; shell?: Shell };
  /** Ids of the collection's toggle actions that are on for this item. */
  on?: string[];
  /** Ids of the collection's actions this item does not offer. */
  off?: string[];
  /** What an action of this item reads instead of its own label, by action id, such as "Stop using for me". */
  says?: Record<string, string>;
  /** Places the item leads to, each by its words and address, such as an app's kinds. */
  links?: readonly import("./draw/way").Link[];
}
