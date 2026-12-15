// A screen's view, read over HTTP from the address that serves the page. The
// page draws its built-in view when the read fails, so a read that takes long
// ends sooner than a call to the sign-in node does.
import type { Result } from "../ports";

/** Reads the view of a screen, by its name, as JSON not yet checked. */
export interface ViewPort {
  read(screen: string): Promise<Result<unknown>>;
}

/** How long a read may take before it is unreachable, in milliseconds. */
export const VIEW_TIMEOUT_MS = 5_000;

/** The views at GET <base>/_interface/view?screen=<name>. */
export function httpViews(base: string): ViewPort {
  return {
    async read(screen) {
      const controller = new AbortController();
      const timer = setTimeout(() => controller.abort(), VIEW_TIMEOUT_MS);
      try {
        const response = await fetch(`${base}/_interface/view?${new URLSearchParams({ screen })}`, {
          signal: controller.signal,
        });
        if (!response.ok) {
          return { ok: false, failure: { kind: "refused", status: response.status, code: "", reference: "" } };
        }
        return { ok: true, value: (await response.json()) as unknown };
      } catch {
        return { ok: false, failure: { kind: "unreachable" } };
      } finally {
        clearTimeout(timer);
      }
    },
  };
}
