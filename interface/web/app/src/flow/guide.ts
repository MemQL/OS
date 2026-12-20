// Only the server can offer this optional comparison. Neither the model nor
// the request supplies action labels, component names, bindings or routes.
import type { ApiPort } from "../ports";
import type { Choice, Description, Page } from "./destinations";

const goals = new Map([
  ["explore", "Explore the app"],
  ["prepare", "Start new work"],
  ["setup", "Check settings"],
]);
type Offer = { documented?: boolean; revision: string; goals: string[]; candidates: Record<string, string[]> };
type Group = { subject: string; group: string; explanation: string };
type Presentation = { heading: string; component: "notes" | "facts"; groups: Group[] };
export type Selection = { revision: string } & ({ subject: string } | { presentation: Presentation });
export type Panel = {
  controls: [string, string][];
  facts?: [string, string][];
  choose: (id: string) => void;
};

function valid(value: unknown): value is Offer {
  const o = value as Offer;
  return (
    !!o &&
    typeof o.revision === "string" &&
    /^[0-9a-f]{64}$/.test(o.revision) &&
    Array.isArray(o.goals) &&
    o.goals.length > 0 &&
    o.goals.length <= goals.size &&
    new Set(o.goals).size === o.goals.length &&
    o.goals.every(
      (g) =>
        goals.has(g) &&
        Array.isArray(o.candidates?.[g]) &&
        o.candidates[g]!.length > 0 &&
        o.candidates[g]!.length <= 16 &&
        o.candidates[g]!.every((s) => typeof s === "string" && /^[a-z ]{1,48}$/.test(s)),
    )
  );
}

// A proposal moves one whole subject to the first ordinary group slot.
// Special entries stay pinned. Reuse the original choice objects unchanged.
function ordered(items: Choice[], subject: string, offer: Offer) {
  const movable = new Set(offer.goals.flatMap((goal) => offer.candidates[goal]!));
  const groups = items.filter(
    (c) => movable.has(c.target.subject ?? "") && c.key.startsWith("group:") && c.key === "group:" + c.target.subject,
  );
  const matches = groups.filter((c) => c.target.subject === subject);
  if (matches.length !== 1 || groups.length < 2) return;
  const queue = [matches[0]!, ...groups.filter((c) => c !== matches[0])];
  return items.map((c) => (groups.includes(c) ? queue.shift()! : c));
}

// Decorate ordinary group links only. Keep every count, destination and
// accessible action label. Workflow links stay in their original slots.
function explain(items: Choice[], offer: Offer, value: unknown) {
  const p = value as Presentation;
  const text = (v: unknown) => typeof v === "string" && /^[A-Za-z][A-Za-z ,.’'-]{0,119}$/.test(v);
  if (
    offer.documented !== true ||
    !p ||
    Object.keys(p).length !== 3 ||
    !text(p.heading) ||
    (p.component !== "notes" && p.component !== "facts") ||
    !Array.isArray(p.groups) ||
    p.groups.length < 2 ||
    p.groups.length > 8
  )
    return;
  const entries = new Map<string, Group>();
  const eligible = new Set(offer.goals.flatMap((g) => offer.candidates[g]!));
  for (const g of p.groups) {
    if (
      !g ||
      Object.keys(g).length !== 3 ||
      !eligible.has(g.subject) ||
      entries.has(g.subject) ||
      !text(g.group) ||
      !text(g.explanation)
    )
      return;
    entries.set(g.subject, g);
  }
  const slots = items.filter((c) => c.key === "group:" + c.target.subject && entries.has(c.target.subject!));
  if (slots.length !== entries.size || new Set(slots.map((c) => c.key)).size !== slots.length) return;
  const entry = (c: Choice) => entries.get(c.target.subject!)!;
  const labels = [...new Set(slots.map((c) => entry(c).group))];
  const sorted = labels.flatMap((label) => slots.filter((c) => entry(c).group === label));
  const facts: [string, string][] = [];
  const details: [string, string][] = [];
  let i = 0;
  const choices = items.map((c) => {
    if (!slots.includes(c)) return c;
    const link = sorted[i++]!;
    const { group, explanation } = entry(link);
    details.push([group + " · " + link.label, explanation]);
    if (p.component === "facts") facts.push([link.label, explanation]);
    return {
      ...link,
      mark: group,
      note: p.component === "notes" ? [link.note, explanation].filter(Boolean).join(" · ") : link.note,
    };
  });
  return { choices, facts, details, p };
}

// Each step is disposable. Never place the offer, choice or ticket in history.
export function arrange(
  page: Page,
  app: Description,
  saved: Map<string, Selection>,
  controls: {
    compare: () => void;
    restore: () => void;
  },
) {
  const offer = app.guide;
  const items = page.choices;
  const selected = saved.get(app.id);
  if (!valid(offer) || !items || items.length > 32) {
    saved.delete(app.id);
    return;
  }
  const current = selected?.revision === offer.revision ? selected : undefined;
  const reading = current && "presentation" in current ? explain(items, offer, current.presentation) : undefined;
  const layout = current && "subject" in current ? ordered(items, current.subject, offer) : undefined;
  if (reading) {
    page.title += " · " + reading.p.heading;
    page.choices = reading.choices;
  } else if (layout) page.choices = layout;
  else saved.delete(app.id);
  page.panel = {
    controls: [["compare", "Compare layouts"]],
    facts: reading?.facts,
    choose: (id) => {
      if (id === "compare") controls.compare();
      if (id === "original" && (layout || reading)) {
        saved.delete(app.id);
        controls.restore();
      }
    },
  };
  if (layout || reading)
    page.panel.controls.push(["original", reading ? "Restore original layout" : "Restore original order"]);
  return offer;
}

type Request = { app: string; goal: string; revision: string };
async function request(api: ApiPort, input: Request, signal: AbortSignal) {
  let ticket = "";
  const stop = new AbortController();
  const ended = new Promise<undefined>((resolve) =>
    stop.signal.addEventListener("abort", () => resolve(undefined), { once: true }),
  );
  const validTicket = (id: unknown): id is string => typeof id === "string" && /^[1-9][0-9]{0,19}$/.test(id);
  const discard = (id: string) =>
    void api.call("interfaceGuide", { ...input, action: "cancel", ticket: id }).catch(() => {});
  const cancel = () => {
    stop.abort();
    if (ticket) {
      discard(ticket);
      ticket = "";
    }
  };
  const timeout = window.setTimeout(cancel, 30000);
  signal.addEventListener("abort", cancel, { once: true });
  try {
    for (let i = 0; i < 32 && !stop.signal.aborted; i++) {
      if (i > 1) {
        let delay = 0;
        await Promise.race([
          ended,
          new Promise<void>((resolve) => {
            delay = window.setTimeout(resolve, Math.min(1500, 250 * i));
          }),
        ]);
        clearTimeout(delay);
      }
      if (stop.signal.aborted) return;
      const asking = !ticket;
      const reply = api.call(
        "interfaceGuide",
        { ...input, ...(ticket ? { action: "poll", ticket } : { action: "ask" }) },
        stop.signal,
      );
      const result = await Promise.race([ended, reply]);
      if (!result || stop.signal.aborted) {
        // A late ask may have allocated a ticket before cancellation reached it.
        if (asking)
          void reply
            .then((r) => {
              const row = r.kind === "rows" ? r.rows[0] : undefined;
              if (row?.state === "waiting" && validTicket(row.ticket)) discard(row.ticket);
            })
            .catch(() => {});
        return;
      }
      if (result.kind !== "rows" || result.rows.length !== 1) return;
      const row = result.rows[0]!;
      if (!ticket) {
        if (row.state !== "waiting" || !validTicket(row.ticket)) return;
        ticket = row.ticket;
      } else if (row.state !== "waiting") {
        const completed = row.state === "suggested" && Object.keys(row).length === 2;
        ticket = "";
        if (completed && !stop.signal.aborted) return row;
        return;
      }
    }
  } finally {
    clearTimeout(timeout);
    signal.removeEventListener("abort", cancel);
    if (ticket && !stop.signal.aborted) cancel();
  }
}

export function compare(
  api: ApiPort,
  app: Description,
  original: Choice[],
  current: Page,
  offer: Offer,
  signal: AbortSignal,
  draw: (page: Page) => void,
  back: () => void,
  fresh: () => Promise<boolean>,
  saved: Map<string, Selection>,
) {
  const items = current.choices!;
  const show = (lead: string, panel: Panel) => {
    if (!signal.aborted)
      draw({ step: "comparison", title: "Compare layouts", path: "Home / " + app.name, lead, panel });
  };
  const order = (list: Choice[]) => list.map((c) => c.label).join(" → ");
  const fallback = () =>
    show("No suggestion is available. Your current layout is unchanged.", {
      controls: [["again", "Try again"]],
      choose: (id) => {
        if (id === "again") start();
      },
    });
  function start() {
    let busy = false;
    const controls: [string, string][] = offer.goals.map((g) => [g, goals.get(g)!]);
    if (offer.documented === true) controls.push(["explain", "Explain and group actions"]);
    show(
      offer.documented === true
        ? "Choose a goal to change the order, or ask your Fleet machine to use reviewed documentation to suggest headings, explanations, groups and display components. Your settings stay the same."
        : "Choose a goal. When several groups fit, your Fleet machine compares their names and action types. A single match needs no model. Your settings stay the same.",
      {
        controls,
        facts: [["Current order", order(items)]],
        choose: (id) => {
          if (!busy && controls.some(([key]) => id === key)) {
            busy = true;
            void run(id).catch(fallback);
          }
        },
      },
    );
  }
  async function run(goal: string) {
    const docs = goal === "explain";
    const options = docs ? [] : offer.candidates[goal]!;
    const only = options.length === 1;
    show(only ? "Checking your current access…" : "Asking Fleet. Go back at any time to keep working.", {
      controls: [],
      choose: () => {},
    });
    const result = only
      ? { subject: options[0] }
      : await request(api, { app: app.id, revision: offer.revision, goal }, signal);
    if (signal.aborted) return;
    if (docs) {
      const proposal = explain(original, offer, result && "presentation" in result ? result.presentation : undefined);
      if (!proposal) return fallback();
      if (!(await fresh()) || signal.aborted) return;
      const { p, details } = proposal;
      return show(
        "Fleet suggests this layout from the documented actions. This replaces any preview for this app. Your actions, checks and saved settings stay the same.",
        {
          facts: [
            ["Current heading", current.title],
            ["Current order", order(items)],
            ["Suggested heading", app.name + " · " + p.heading],
            ["Display", p.component === "notes" ? "Inline notes" : "Reference list"],
            ...details,
          ],
          controls: [
            ["accept", "Use for this visit"],
            ["keep", "Keep current layout"],
          ],
          choose: (id) => {
            if (id === "accept") saved.set(app.id, { revision: offer.revision, presentation: p });
            if (id === "accept" || id === "keep") back();
          },
        },
      );
    }
    const subject = result?.subject;
    const proposed = typeof subject === "string" && options.includes(subject) && ordered(original, subject, offer);
    if (typeof subject !== "string" || !proposed) return fallback();
    if (!(await fresh()) || signal.aborted) return;
    if (proposed.every((c, i) => c.key === items[i]?.key))
      return show("Your current layout already starts with the suggested group.", {
        controls: [["keep", "Keep current layout"]],
        choose: back,
      });
    const group = items.find((c) => c.key === "group:" + subject)!;
    show(
      (only ? "Only one group matches. " : "Fleet suggests this order. ") +
        "For “" +
        goals.get(goal) +
        "”, start with " +
        group.label +
        ". This replaces any preview for this app. All actions and checks stay the same.",
      {
        facts: [
          ["Current order", order(items)],
          ["Suggested order", order(proposed)],
        ],
        controls: [
          ["accept", "Use for this visit"],
          ["keep", "Keep current layout"],
        ],
        choose: (id) => {
          if (id === "accept") saved.set(app.id, { revision: offer.revision, subject });
          if (id === "accept" || id === "keep") back();
        },
      },
    );
  }
  start();
}
