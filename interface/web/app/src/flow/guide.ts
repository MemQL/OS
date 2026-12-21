// Only the server can offer this optional comparison. Neither the model nor
// the request supplies action labels, component names, bindings or routes.
import type { ApiPort } from "../ports";
import type { Action, Step } from "../view";
import type { Choice, Description, Page, Target, Task } from "./destinations";

const goals = new Map([
  ["explore", "Explore the app"],
  ["prepare", "Start new work"],
  ["setup", "Check settings"],
]);
type Offer = { documented?: boolean; revision: string; goals: string[]; candidates: Record<string, string[]> };
type Group = { subject: string; group: string; explanation: string };
type Presentation = { heading: string; component: "notes" | "facts"; groups: Group[] };
type Meaning = { value: string; meaning: string };
type Explained = { field: string; label: string; explanation: string; values?: Meaning[] };
type Fields = { component: string; fields: Explained[] };
type View = { task: string; kind: string; revision: string };
export type Selection = { revision: string } & (
  | { subject: string }
  | { presentation: Presentation }
  | { fields: Fields }
);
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

// A proposal moves the kinds and pages that hold one subject's tasks to the
// first slots of those that can move. Every other entry stays pinned. Reuse
// the original choice objects unchanged.
function ordered(items: Choice[], subject: string, offer: Offer) {
  const movable = new Set(offer.goals.flatMap((goal) => offer.candidates[goal]!));
  const groups = items.filter((c) => c.subjects?.some((s) => movable.has(s)));
  const matches = groups.filter((c) => c.subjects!.includes(subject));
  if (!matches.length || groups.length < 2) return;
  const queue = [...matches, ...groups.filter((c) => !matches.includes(c))];
  return items.map((c) => (groups.includes(c) ? queue.shift()! : c));
}

// Decorate the kinds and pages that hold tasks only. An entry whose tasks
// span several documented subjects is grouped under the first of them and
// explained by all of them. Keep every count, destination and accessible
// action label. Pages of workflows alone stay in their original slots.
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
  const held = (c: Choice) => c.subjects?.filter((s) => entries.has(s)).map((s) => entries.get(s)!) ?? [];
  const slots = items.filter((c) => held(c).length);
  if (new Set(slots.flatMap(held)).size !== entries.size) return;
  const group = (c: Choice) => held(c)[0]!.group;
  const sorted = [...new Set(slots.map(group))].flatMap((label) => slots.filter((c) => group(c) === label));
  const facts: [string, string][] = [];
  const details: [string, string][] = [];
  let i = 0;
  const choices = items.map((c) => {
    if (!slots.includes(c)) return c;
    const link = sorted[i++]!;
    const said = held(link);
    const explanation = said.map((g) => g.explanation).join(" · ");
    for (const g of said) details.push([g.group + " · " + link.label, g.explanation]);
    if (p.component === "facts") facts.push([link.label, explanation]);
    return {
      ...link,
      mark: group(link),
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

async function request(api: ApiPort, input: Record<string, string>, signal: AbortSignal) {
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
    const group = items.filter((c) => c.subjects?.includes(subject)).map((c) => c.label);
    show(
      (only ? "Only one group matches. " : "Fleet suggests this order. ") +
        "For “" +
        goals.get(goal) +
        "”, start with " +
        group.join(" and ") +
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

// Field explanations. The server offers one view of a permitted table,
// record or form and writes every word. Only reviewed text that names a
// field this page draws is kept. Labels, values, options, order, checks
// and actions stay as they are, and nothing is saved past this visit.
const kinds = ["table", "record", "form"];
function viewOf(d: Description, task?: string) {
  const list = d.views as View[];
  if (
    !task ||
    !Array.isArray(list) ||
    list.length > 64 ||
    new Set(list.map((v) => v?.task)).size !== list.length ||
    !list.every(
      (v) =>
        v &&
        Object.keys(v).length === 3 &&
        kinds.includes(v.kind) &&
        /^[0-9a-f]{64}$/.test(v.revision) &&
        d.tasks.some((t) => t.id === v.task),
    )
  )
    return;
  return list.find((v) => v.task === task);
}
// A page's view is its task's, or a records page's list. One rule finds it
// for the offer, the request and the saved choice.
const viewId = (t: Target) => t.task ?? t.list;
// A view permits its task's outputs, or a form's person inputs with their
// choices. Of those a table draws each row's status, a record its
// projected outputs and a form every input.
function fieldsFor(kind: string, t: Task): [Map<string, string[] | undefined>, string[]] {
  const inputs = (t.inputs ?? []).filter((i) => i.source === "input");
  const outputs = t.outputs ?? [];
  return kind === "form"
    ? [new Map(inputs.map((i) => [i.name, i.choices ?? []])), inputs.map((i) => i.name)]
    : [new Map(outputs.map((n) => [n, undefined])), kind === "table" ? ["status"] : outputs.filter((n) => n !== "id")];
}
const sentence = (s: unknown, max: number) =>
  typeof s === "string" && s.length <= max && /^[A-Z][A-Za-z0-9 ,.;:'’()-]*$/.test(s);
function fieldsOf(
  value: unknown,
  kind: string,
  allowed: Map<string, string[] | undefined>,
  names: string[],
): Fields | undefined {
  const p = value as Fields & { kind: string };
  if (
    !p ||
    Object.keys(p).length !== 3 ||
    p.kind !== kind ||
    (p.component !== "notes" && p.component !== "facts") ||
    !Array.isArray(p.fields) ||
    !p.fields.length ||
    p.fields.length > 32 ||
    new Set(p.fields.map((e) => e?.field)).size !== p.fields.length ||
    !p.fields.every(
      (e) =>
        e &&
        Object.keys(e).length === (e.values ? 4 : 3) &&
        typeof e.field === "string" &&
        /^[a-z][A-Za-z0-9]{0,63}$/.test(e.field) &&
        allowed.has(e.field) &&
        sentence(e.label, 40) &&
        sentence(e.explanation, 240) &&
        (!e.values ||
          (Array.isArray(e.values) &&
            e.values.length > 0 &&
            e.values.length <= 8 &&
            e.values.every(
              (v) =>
                v &&
                Object.keys(v).length === 2 &&
                typeof v.value === "string" &&
                /^[a-z][a-z0-9_-]{0,31}$/.test(v.value) &&
                (allowed.get(e.field)?.includes(v.value) ?? true) &&
                sentence(v.meaning, 120),
            ))),
    )
  )
    return;
  const fields = p.fields.filter((e) => names.includes(e.field));
  return fields.length ? { component: p.component, fields } : undefined;
}
const upper = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);
const about = (e: Explained) =>
  [e.explanation, ...(e.values ?? []).map((v) => upper(v.value) + ": " + v.meaning + ".")].join(" ");
const beside = (e: Explained, value: string) => e.values?.find((v) => v.value === value)?.meaning ?? e.explanation;
const reference = (label: string) => "About " + label.charAt(0).toLowerCase() + label.slice(1);
const named = (field: string) => upper(field).replace(/[A-Z]/g, (c, i) => (i ? " " + c.toLowerCase() : c));
const keyOf = (d: Description, id: string | undefined, t: Target) => [d.id, id, t.record?.recordId ?? ""].join(" ");

function offered(
  kind: string,
  d: Description,
  target: Target,
  saved: Map<string, Selection>,
  enter: () => void,
  restore: () => void,
) {
  const id = viewId(target);
  const view = viewOf(d, id);
  if (view?.kind !== kind) return;
  const key = keyOf(d, id, target);
  const s = saved.get(key);
  const chosen = s?.revision === view.revision && "fields" in s ? s.fields : undefined;
  if (!chosen) saved.delete(key);
  const controls: [string, string][] = [["explain", "Explain fields"]];
  if (chosen) controls.push(["original", "Hide explanations"]);
  return {
    chosen,
    controls,
    choose(id: string) {
      if (id === "explain") enter();
      else if (id === "original" && chosen) {
        saved.delete(key);
        restore();
      } else return false;
      return true;
    },
  };
}

// A table's rows keep their labels and order. Only the status note grows.
export function explainRows(
  page: Page,
  d: Description,
  target: Target,
  saved: Map<string, Selection>,
  enter: () => void,
  restore: () => void,
) {
  const x = offered("table", d, target, saved, enter, restore);
  if (!x) return;
  page.panel = { controls: x.controls, choose: x.choose };
  const e = x.chosen?.fields.find((f) => f.field === "status");
  if (!e) return;
  if (x.chosen!.component === "facts") page.panel.facts = [[reference(e.label), about(e)]];
  else page.choices = page.choices?.map((c) => (c.note ? { ...c, note: c.note + " · " + beside(e, c.note) } : c));
}

// A record's facts keep their values first. A form keeps its declared hint
// first. A reference list follows the page's own facts.
export function explainStep(
  kind: string,
  step: Step,
  values: Record<string, string>,
  d: Description,
  target: Target,
  saved: Map<string, Selection>,
  enter: () => void,
  restore: () => void,
) {
  const x = offered(kind, d, target, saved, enter, restore);
  if (!x) return;
  const actions: Action[] = [
    ...(step.actions ?? []),
    ...x.controls.map(([id, label]): Action => ({ id, label, weight: "secondary", does: id })),
  ];
  const facts = [...(step.facts ?? [])];
  const out = { ...values };
  const notes = x.chosen?.component === "notes";
  const find = (name: string) => x.chosen?.fields.find((e) => e.field === name);
  const refer = (label: string, e: Explained) => {
    const id = "about" + facts.length;
    facts.push({ id, label: reference(label) });
    out[id] = about(e);
  };
  const fields = step.fields?.map((f) => {
    const e = kind === "form" && find(f.id);
    if (!e) return f;
    if (notes) return { ...f, hint: [f.hint, about(e)].filter(Boolean).join(" ") };
    refer(f.label, e);
    return f;
  });
  // A note is drawn after its value. The value stays exactly as read.
  if (kind === "record")
    step.facts?.forEach((f, i) => {
      const e = x.chosen?.fields.find((e) => named(e.field) === f.label);
      const value = values[f.id];
      if (!e || !value) return;
      if (notes) facts[i] = { ...f, note: beside(e, value) };
      else refer(f.label, e);
    });
  return { step: { ...step, actions, facts, fields }, values: out, choose: x.choose };
}

// Ask only when the person chooses to. Keep no proposal in history. Says
// false, and draws nothing, when the description offers no fields to explain
// for the target: what comes next is the caller's to decide.
export function explainFields(o: {
  api: ApiPort;
  d: Description;
  target: Target;
  signal: AbortSignal;
  saved: Map<string, Selection>;
  draw: (page: Page) => void;
  back: () => void;
  reread: () => Promise<Description | undefined>;
  reset: () => void;
}) {
  const { d, target, signal } = o;
  const id = viewId(target);
  const view = viewOf(d, id);
  const task = d.tasks.find((t) => t.id === id);
  if (!view || !task) return false;
  const show = (lead: string, panel: Panel) => {
    if (!signal.aborted) o.draw({ step: "fields", title: "Explain fields", path: "Home / " + d.name, lead, panel });
  };
  const again = (lead: string, label: string) =>
    show(lead, {
      controls: [["ask", label]],
      choose: (c) => {
        if (c === "ask") void run().catch(() => again(failed, "Try again"));
      },
    });
  const failed = "No suggestion is available. Your current page is unchanged.";
  let busy = false;
  async function run() {
    if (busy) return;
    busy = true;
    try {
      show("Asking Fleet. Go back at any time to keep working.", { controls: [], choose: () => {} });
      const record = target.record;
      const result = await request(
        o.api,
        {
          app: d.id,
          goal: "fields",
          task: id!,
          revision: view!.revision,
          ...(record && { recordId: record.recordId, recordType: record.recordType }),
        },
        signal,
      );
      if (signal.aborted) return;
      const chosen = fieldsOf(result?.fields, view!.kind, ...fieldsFor(view!.kind, task!));
      if (!chosen) return again(failed, "Try again");
      const now = await o.reread();
      if (signal.aborted) return;
      if (JSON.stringify(now && viewOf(now, id)) !== JSON.stringify(view)) return o.reset();
      show(
        "Fleet suggests these explanations from reviewed documentation. Labels, values, checks and saved settings stay the same.",
        {
          facts: [
            ["Display", chosen.component === "notes" ? "Inline notes" : "Reference list"],
            ...chosen.fields.map((e): [string, string] => [e.label, about(e)]),
          ],
          controls: [
            ["accept", "Use for this visit"],
            ["keep", "Keep current page"],
          ],
          choose: (c) => {
            if (c === "accept") o.saved.set(keyOf(d, id, target), { revision: view!.revision, fields: chosen });
            if (c === "accept" || c === "keep") o.back();
          },
        },
      );
    } finally {
      busy = false;
    }
  }
  again(
    "Ask your Fleet machine to explain these fields from reviewed documentation. The page stays the same until you choose.",
    "Ask Fleet",
  );
  return true;
}
