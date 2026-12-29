// What somebody reads who has signed in and has no place in the organization:
// that they are not on the team, whom to ask, and the way to sign out. The
// instance refuses them everything else (no_place).
import type { Clock } from "./ports";
import { makeFlow, type Flow } from "./flow/flow";

/** The steps of os/home it needs: Loading, and what they read. */
export const NO_PLACE_STEPS: readonly string[] = ["loading", "no-place"];

/** The step that says it. A sign-out that fails gives its notice there. */
export function noPlaceFlow(clock: Clock, signOut: () => unknown): Flow {
  return makeFlow(clock, "no-place", [], async (core, does) => {
    if (does === "signOut") return core.leave(signOut, "no-place");
  });
}
