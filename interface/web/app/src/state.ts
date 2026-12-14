// The state of a screen's flow, as a way to draw is told it: the step, whether
// the step is busy, the notice to show, whether the step's actions are held,
// and what the person typed.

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
}
