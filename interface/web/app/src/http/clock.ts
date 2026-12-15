// The clock of the page: the browser's own time and timers.
import type { Clock } from "../ports";

export const systemClock: Clock = {
  now: () => Date.now(),
  after(ms, run) {
    const timer = setTimeout(run, ms);
    return () => clearTimeout(timer);
  },
};
