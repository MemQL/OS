// A screen's view, read over HTTP from the address that serves the page. The
// page draws its built-in view when the read fails, so a read that takes long
// ends sooner than a call to the sign-in node does.
import type { Result } from "../ports";

/**
 * What a view is asked to be drawn in, over what the instance would choose:
 * a look, a kit, a room and, for the sign-in screen, a way. The instance
 * takes each only when it is on its own list, and ignores it otherwise.
 */
export interface Wear {
  look?: string;
  kit?: string;
  density?: string;
  way?: string;
}

/** Reads the view of a screen, by its name, as JSON not yet checked; in what wear says, when it is given. */
export interface ViewPort {
  read(screen: string, wear?: Wear): Promise<Result<unknown>>;
}

/** How long a read may take before it is unreachable, in milliseconds. */
export const VIEW_TIMEOUT_MS = 5_000;

/** The views at GET <base>/_interface/view?screen=<name>, then look, kit, density and way, each when it is given. */
export function httpViews(base: string): ViewPort {
  return {
    async read(screen, wear = {}) {
      const controller = new AbortController();
      const timer = setTimeout(() => controller.abort(), VIEW_TIMEOUT_MS);
      const query = new URLSearchParams({ screen });
      for (const name of ["look", "kit", "density", "way"] as const) {
        const value = wear[name];
        if (value) query.set(name, value);
      }
      try {
        const response = await fetch(`${base}/_interface/view?${query}`, {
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
