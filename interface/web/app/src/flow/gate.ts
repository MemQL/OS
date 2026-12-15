// The gate in front of a flow's actions. It carries the three behaviours
// interface/action holds in Go: one run at a time, a pause between two
// starts, and a hold after a refusal for too many tries.
import type { Clock } from "../ports";

/** The least time between two starts. */
export const PAUSE_MS = 500;
/** The first hold after a refusal for too many tries. */
export const FIRST_HOLD_MS = 30000;
/** The longest hold. */
export const LONGEST_HOLD_MS = 300000;

export interface Gate {
  /** Runs the work unless a run is going, the pause has not passed, or a hold is on. */
  run(work: () => Promise<void>): Promise<"ran" | "blocked">;
  /** Starts a hold and returns its length: 30 s, then double each time, at most 5 minutes. */
  hold(): number;
  /** A success: the next hold is 30 s again. */
  settle(): void;
  held(): boolean;
  /**
   * Forgets the run going and the pause: the next run may start at once. A
   * run that was going ends without changing what the gate holds. A hold stays.
   */
  reset(): void;
}

/**
 * A gate on the clock. changed is called when a hold ends by itself; the
 * caller of hold() knows that one has started.
 */
export function createGate(clock: Clock, changed: () => void): Gate {
  let running = false;
  let lastStart = -Infinity;
  let nextHold = FIRST_HOLD_MS;
  let endHold: (() => void) | undefined;
  /** Counts resets: a run started before the last one leaves running alone. */
  let epoch = 0;

  return {
    async run(work) {
      if (running || endHold || clock.now() - lastStart < PAUSE_MS) return "blocked";
      running = true;
      lastStart = clock.now();
      const mine = epoch;
      try {
        await work();
      } finally {
        if (mine === epoch) running = false;
      }
      return "ran";
    },
    hold() {
      const length = nextHold;
      nextHold = Math.min(nextHold * 2, LONGEST_HOLD_MS);
      endHold?.();
      endHold = clock.after(length, () => {
        endHold = undefined;
        changed();
      });
      return length;
    },
    settle() {
      nextHold = FIRST_HOLD_MS;
    },
    held: () => endHold !== undefined,
    reset() {
      epoch++;
      running = false;
      lastStart = -Infinity;
    },
  };
}
