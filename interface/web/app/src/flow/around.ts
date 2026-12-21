// What surrounds each screen of the workspace, for the way to draw around
// it: the person's apps, the open one with its kinds and pages; the
// breadcrumbs, from Home down to the screen shown; and the person's menu.
// Each entry is a link with its screen's address, which a plain click opens
// in this visit.
import type { Link, Shell } from "../draw/way";
import type { Item } from "../state";
import type { App, Choice, Description, Target } from "./destinations";

/** Whether the screen of the target is inside its kind, page or app rather than that screen itself. */
const deeper = (t: Target) => !!(t.record || t.task || t.sensitive || t.protected || t.explain || t.compare);

export function surroundings(o: {
  /** The screen above the target's; none above an app's. */
  parentOf(t: Target): Target | undefined;
  /**
   * A link to the target's screen, opened here; Home's without one. With
   * opened, the app's answer says where the target is, as for an address.
   */
  to(label: string, t?: Target, opened?: boolean): Link;
  /** A link to the app's page of its own, when it has one. */
  own(app: { id: string; name: string }): Link | undefined;
  menu: readonly Link[];
}) {
  const home = () => o.to("Home");
  return {
    /** An app on Home: its name, its purpose, and each of its kinds as a link to the kind's screen. */
    item: (a: App): Item => ({
      id: a.id,
      label: a.name,
      note: a.purpose,
      links: a.kinds?.map((k) => o.to(k.plural.charAt(0).toUpperCase() + k.plural.slice(1), { app: a.id, place: k.id }, true)),
    }),
    /**
     * The shell of the screen of here, headed title, in the account named;
     * Home's without here. The app last seen, with the record selected in
     * it, when it is here's, names each screen above here by its title, a
     * level of the breadcrumbs; and its places are the choices of its own
     * screen that lead to a kind, a page or Ownership.
     */
    shell(
      account: string | undefined,
      apps: readonly App[],
      title: string,
      here?: Target,
      seen?: { app: Description; selected?: Description },
      destination?: typeof import("./actions").destination,
    ): Shell {
      const described = seen?.app.id === here?.app ? seen : undefined;
      const levels: Link[] = [];
      let places: readonly Choice[] = [];
      if (described && destination) {
        for (let t = here && o.parentOf(here); t; t = o.parentOf(t)) {
          const words = destination(described.app, t, t.record && described.selected)?.title;
          if (words) levels.unshift(o.to(words, t));
        }
        places = destination(described.app, { app: described.app.id })?.choices ?? [];
      }
      // The one entry that holds the screen shown: its place, else its app, else Home.
      const holds = (t: Target): Link["current"] =>
        here?.app === t.app && (here.place ?? here.ownership) === (t.place ?? t.ownership) ? (deeper(here) ? "true" : "page") : undefined;
      const nested = places
        .filter((c) => c.target.place || c.target.ownership)
        .map((c): Link => ({ ...o.to(c.label, c.target), current: holds(c.target) }));
      const within = nested.some((l) => l.current);
      return {
        account,
        places: [
          { ...home(), current: here ? undefined : "page" },
          ...apps.map((a): Link => {
            const link = o.own(a) ?? o.to(a.name, { app: a.id });
            return a.id === here?.app ? { ...link, current: within ? undefined : (holds({ app: a.id }) ?? "true"), links: nested } : link;
          }),
        ],
        crumbs: here ? [home(), ...levels, { label: title }] : [{ label: "Home" }],
        menu: o.menu,
      };
    },
  };
}
