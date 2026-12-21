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
  /** Draws what surrounds the screen anew, for a drawing mounted with a shell. */
  surround?(shell: Shell): void;
  /** Whether it must stay as it stands: a sign-out it asked for is out, or it tells that one failed. */
  held?(): boolean;
  /** Empties the host and gives back what mount took from it. */
  destroy(): void;
}

/**
 * A place a link leads to: its words and its address. A plain click opens it
 * here with open, when there is one; any other click is the browser's.
 */
export interface Link {
  label: string;
  /** Its address; an entry with none is an action, or the screen shown. */
  href?: string;
  open?(): void;
  /** page when it is the screen shown; true when the screen shown is inside it. */
  current?: "page" | "true";
  /** The places inside it: the open app's kinds and pages. */
  links?: readonly Link[];
}

/** What surrounds a screen of the workspace: who and where the person is, and where they may go. */
export interface Shell {
  /** The name of the account the session works in, shown as words. */
  account?: string;
  /** Home, then the person's apps, the open one with its kinds and pages. */
  places: readonly Link[];
  /** Home, then each screen above the one shown, which comes last. */
  crumbs: readonly Link[];
  /** The person's menu. */
  menu: readonly Link[];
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
   * not move it. With shell, the screen is drawn inside it.
   */
  mount(
    host: HTMLElement,
    view: View,
    state: FlowState,
    act: (does: string, values: Record<string, string>, item?: string) => void,
    options?: { mode?: Mode; inert?: boolean; keepFocus?: boolean; shell?: Shell },
  ): Drawing;
}
