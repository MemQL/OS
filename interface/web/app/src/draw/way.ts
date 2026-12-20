// A way to draw: what turns a view and the state of its flow into a screen.
// The plain way draws with web elements; the canvas way comes later.
import type { FlowState } from "../state";
import type { View } from "../view";

/** Light, dark, or as the person's system says. */
export type Mode = "auto" | "light" | "dark";

/** A screen drawn in a host element. */
export interface Drawing {
  /** Draws the screen at the state. */
  update(state: FlowState): void;
  /** Present the form's validation messages without resetting the draft. */
  /** Current values for a flow leaving a safe editor through browser Back. */
  values?(): Record<string,string>;
  fieldErrors?(issues: ReadonlyMap<string,string>): void;
  /** Empties the host and gives back what mount took from it. */
  destroy(): void;
}

export interface WayToDraw {
  readonly id: string;
  /** The roles it draws. */
  readonly roles: readonly string[];
  /** The frames it lays out. */
  readonly frames: readonly string[];
  /** Whether this browser can run it. */
  canRun(): boolean;
  /**
   * Draws the view at the state in the host. act is called once for each
   * press of an action, with what it does and what was typed, and for an
   * action of an item, the item's id. inert draws a preview nobody can use.
   * A drawing that takes the place of another in the same host moves the
   * focus to its title, unless keepFocus; the first drawing in a host does
   * not move it.
   */
  mount(
    host: HTMLElement,
    view: View,
    state: FlowState,
    act: (does: string, values: Record<string, string>, item?: string) => void,
    options?: { mode?: Mode; inert?: boolean; keepFocus?: boolean },
  ): Drawing;
}
