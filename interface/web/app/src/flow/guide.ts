// Only the server can offer this optional comparison. Neither the model nor
// the request supplies action labels, component names, bindings or routes.
import type { ApiPort } from "../ports";
import type { Choice, Description, Page } from "./destinations";

const goals = new Map([
  ["explore", "Explore the app"],
  ["prepare", "Start new work"],
  ["setup", "Check settings"],
]);
type Offer = { revision: string; goals: string[]; candidates: Record<string, string[]> };
type Selection = { revision: string; subject: string };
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
  const layout = selected?.revision === offer.revision && ordered(items, selected.subject, offer);
  if (layout) page.choices = layout;
  else saved.delete(app.id);
  page.panel = {
    controls: [["compare", "Compare layouts"]],
    choose: (id) => {
      if (id === "compare") controls.compare();
      if (id === "original" && layout) {
        saved.delete(app.id);
        controls.restore();
      }
    },
  };
  if (layout) page.panel.controls.push(["original", "Restore original order"]);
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
        const completed = row.state === "suggested" && typeof row.subject === "string" && Object.keys(row).length === 2;
        ticket = "";
        return completed && !stop.signal.aborted ? (row.subject as string) : undefined;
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
  items: Choice[],
  offer: Offer,
  signal: AbortSignal,
  draw: (page: Page) => void,
  back: () => void,
  fresh: () => Promise<boolean>,
  saved: Map<string, Selection>,
) {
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
    show(
      "Choose a goal. When several groups fit, your Fleet machine compares their names and action types. A single match needs no model. Your settings stay the same.",
      {
        controls: offer.goals.map((g) => [g, goals.get(g)!]),
        facts: [["Current order", order(items)]],
        choose: (id) => {
          if (!busy && offer.goals.includes(id)) {
            busy = true;
            void run(id).catch(fallback);
          }
        },
      },
    );
  }
  async function run(goal: string) {
    const options = offer.candidates[goal]!;
    const only = options.length === 1;
    show(only ? "Checking your current access…" : "Asking Fleet. Go back at any time to keep working.", {
      controls: [],
      choose: () => {},
    });
    const subject = only ? options[0] : await request(api, { app: app.id, revision: offer.revision, goal }, signal);
    if (signal.aborted) return;
    const proposed = subject && offer.candidates[goal]?.includes(subject) && ordered(items, subject, offer);
    if (!subject || !proposed) return fallback();
    if (!(await fresh()) || signal.aborted) return;
    if (proposed.every((c, i) => c === items[i]))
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
        ". All actions and checks stay the same.",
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
