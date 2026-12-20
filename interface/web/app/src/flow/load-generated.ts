// The authenticated shell owns the shared functions and the screen contract.
// A later module receives those functions when the person opens an app.
import type { Clock } from "../ports";
import { systemClock } from "../http/clock";
import { VIEW_TIMEOUT_MS } from "../http/views";
import { makeFlow, type Flow } from "./flow";
import { actionValues, textProblem } from "./forms";
import { searchCursor } from "../search";
import { accountIdOf } from "./home";

export const generatedRuntime = { makeFlow, actionValues, textProblem, searchCursor, accountIdOf, systemClock };
export const GENERATED_STEPS = ["loading", "inventory", "repository", "details", "section", "edit", "form", "value", "review", "statistics", "audience", "report", "reportdetail", "reportbuyers", "trend", "problem"];

type Module = typeof import("./generated");
export type LoadGenerated = (address: string) => Promise<Module>;

const read: LoadGenerated = address => import(address);

/** Only code is shared across app visits. A failed import can stay in the
 * browser's module map, so an explicit retry needs a fresh same-origin URL. */
export function generatedLoader(clock: Clock, load: LoadGenerated = read) {
  let attempt = 0;
  return (ready: (module: Module) => void, home: () => void): Flow =>
    makeFlow(clock, "loading", ["loading"], async (core, does) => {
      if (does === "home") return home();
      if (does !== "load") return;
      await core.run(async ({ live }) => {
        core.go("loading");
        const url = attempt ? "/generated.js?retry=" + attempt : "/generated.js";
        attempt++;
        let cancel = () => {};
        const timeout = new Promise<undefined>(resolve => {
          cancel = clock.after(VIEW_TIMEOUT_MS, () => resolve(undefined));
        });
        const module = await Promise.race([timeout, load(url)]).catch(() => undefined).finally(cancel);
        if (!live()) return;
        if (typeof module?.generatedFlow !== "function") return core.go("problem", { id: "unreachable" });
        ready(module);
      });
    }, "load");
}
