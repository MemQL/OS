import type { Action, Step } from "../view";
// Only reviewed record adapters read data. The editor has its own exact
// input and output contracts. Neither path evaluates a supplied operation.
import type { ApiPort } from "../ports";
import type { Choice, Description, Kind, Page, RecordRef, Target, Task } from "./destinations";
import { DataManager } from "./data";
export { DataManager };
import { edit as form, type EditorHost } from "./editor";
type Directory = typeof import("./directory");
const loadDirectory = (path: string): Promise<Directory> => import(path);
let retries = 0;
export async function edit(host: EditorHost, page: Page, signal: AbortSignal) {
  if (page.step === "task" && await form(host)) return true;
  if (!host.live()) return true;
  let module: Directory;
  try {
    module = await loadDirectory("/directory.js" + (retries ? "?retry=" + retries : ""));
  } catch (error) {
    retries++;
    throw error;
  }
  return !host.live() || module.openTask(host,page,signal);
}
import { contract } from "./contracts";
type Row = Record<string, unknown>;
const valid = (s: unknown): s is string => typeof s === "string" && /^[A-Za-z0-9_-]{1,128}$/.test(s);
const text = (s: unknown): s is string => typeof s === "string" && !!s.trim();
const title = (s: string) =>
  s.charAt(0).toUpperCase() + s.slice(1).replace(/([a-z])([A-Z])/g, (_, a, b) => a + " " + b.toLowerCase());

// Each adapter is keyed by the reviewed provider, operation and channel.
// A newly registered list gets ordinary task details until its output is reviewed.
interface Picker {
  kind: string;
  channel: "query" | "builtin";
  label: string;
  observe?: boolean;
  container?: string;
  key?: string;
}
const campaign = (kind: string, label = "name"): Picker => ({ kind, channel: "query", label, observe: true });
const lists = new Map<string, Picker>([
  ["campaigns.audiences", campaign("audience")],
  ["campaigns.templatesForAccount", campaign("template")],
  ["campaigns.senderIdentitiesForAccount", campaign("sender", "fromName")],
  ["campaigns.journeys", campaign("journey")],
  ["branding.brandKitList", { channel: "builtin", kind: "kit", key: "kitId", label: "name" }],
  ["deployables.deployableInventory", { channel: "builtin", kind: "website", container: "records", label: "label" }],
  ["fleet.fleetMachines", { channel: "builtin", kind: "machine", container: "machines", label: "name" }],
]);

function picker(app: string, t: Task) {
  const known = lists.get(app + "." + t.operation);
  return t.intent === "list" && known?.channel === t.channel ? known : undefined;
}

// The kind or page of the answer that holds a task, or the page a workflow
// is on: the first to name it.
function holder(a: Description, id: string, flow?: boolean) {
  return (
    flow
      ? a.pages?.find((p) => p.workflows?.includes(id))
      : (a.kinds?.find((k) => [k.list, k.read, ...(k.create ?? []), ...(k.facts ?? [])].includes(id)) ??
        a.pages?.find((p) => p.tasks?.includes(id)))
  )?.id;
}

// The list a kind's screen draws: the kind's own, offered, and read by a
// reviewed adapter that names the kind's records.
function listOf(a: Description, k?: Kind) {
  const t = k && a.tasks.find((t) => t.id === k.list);
  return t && picker(a.id, t)?.kind === k!.id ? t.id : undefined;
}

// An address names a kind or page, and a record by its kind: find them in
// the answer, with the list the kind is drawn from. A kind's list has no
// address of its own, and a record none without its kind's list. A task
// named without its place, as the account switch is, is on no screen unless
// a kind or page of the answer holds it.
export function located(a: Description, t: Target): Target | undefined {
  const place = t.place ?? (t.task && !t.protected ? holder(a, t.task) : undefined);
  const k = a.kinds?.find((k) => k.id === place);
  const list = listOf(a, k);
  if (
    (t.record && !list) ||
    (t.task && t.task === list) ||
    (t.task && !t.protected && !place) ||
    (place && !k && !a.pages?.some((p) => p.id === place))
  )
    return;
  return { ...t, place, list };
}

function observedOperation(app: Description, target: Target) {
  const t = app.tasks.find((t) => t.id === target.list);
  const adapter = t && picker(app.id, t);
  if (!adapter || adapter.kind !== target.place || !t) throw Error();
  return adapter.observe ? t.operation : undefined;
}

async function records(
  api: ApiPort,
  app: Description,
  target: Target,
  data: DataManager,
  fresh: boolean,
  signal: AbortSignal,
  after?: string,
) {
  const task = app.tasks.find((t) => t.id === target.list);
  const spec = task && picker(app.id, task);
  if (!task || !spec || spec.kind !== target.place) throw new Error();
  // A record is named by the field its kind declares, else by the adapter's.
  const titled = app.kinds?.find((k) => k.id === spec.kind)?.title;
  const args: Record<string, string> = {};
  if (spec.kind !== "machine") {
    const accounts = await api.call("myAccounts", undefined, signal);
    if (signal.aborted || accounts.kind === "unreachable")
      throw new DOMException("Connection interrupted", "NetworkError");
    if (accounts.kind !== "rows" || !accounts.rows.length) throw new Error();
    const current = accounts.rows[0]?.sessionAccountId;
    if (!valid(current)) throw new Error();
    args.accountId = current;
  }
  if (after && spec.kind === "website") args.after = after;
  if (signal.aborted) throw new DOMException("Connection interrupted", "NetworkError");
  return data.read(
    {
      app: app.id,
      operation: task.operation,
      channel: task.channel,
      revision: app.revision,
      projection: "choices/v1/" + task.id + "/" + spec.kind,
      args: after && spec.channel === "query" ? { ...args, cursor: after } : args,
    },
    async (current) => {
      const result =
        spec.channel === "builtin"
          ? await api.call(task.operation, args, current)
          : await api.query(task.operation, args, current, after);
      if (result.kind === "unreachable") throw new DOMException("Connection interrupted", "NetworkError");
      if (result.kind === "refused") throw new DOMException("Access denied", "NotAllowedError");
      if (result.kind !== "rows") throw new Error();
      const head = result.rows[0];
      let rows = (spec.container ? head?.[spec.container] : result.rows) as Row[];
      if (!Array.isArray(rows)) throw new Error();
      // A multi-kit builtin can return one keyed node set, whereas the
      // HTTP reader already unwraps a single kit. Verify every keyed node.
      if (spec.kind === "kit" && rows.length === 1 && head && !head.kitId) {
        rows = Object.entries(head).map(([key, node]) => {
          const r = (node as Row)?.payload as Row;
          if (!valid(r?.kitId) || key !== "v1:branding:brandKit:" + r.kitId || (r.accountId && r.accountId !== args.accountId)) throw Error();
          return r;
        });
        if (!rows.length) throw Error();
      }
      const seen = new Set<string>();
      const choices: Choice[] = [];
      for (const row of rows) {
        if (spec.kind === "kit" && row.accountId !== undefined && row.accountId !== args.accountId) throw Error();
        const agent = spec.kind === "machine" ? (row.agent as Row | undefined) : undefined;
        const raw = row[spec.key ?? "id"] ?? agent?.ID ?? agent?.id;
        const id = typeof raw === "string" ? raw.replace(/^v\d+:[a-z0-9/]+:[A-Za-z0-9_]+:/, "") : undefined;
        if (!id || !/^[\w.-]{1,128}$/.test(id) || seen.has(id)) throw new Error();
        seen.add(id);
        const label = titled && text(row[titled]) ? row[titled] : row[spec.label];
        choices.push({
          key: id,
          label: text(label) ? label : "Unnamed " + spec.kind,
          note: text(row.status) ? row.status : undefined,
          target: {
            ...target,
            recordLabel: text(label) ? label : undefined,
            record: { recordId: id, recordType: spec.kind },
          },
        });
      }
      const next =
        spec.kind === "website" && text(head?.next) ? head.next : spec.channel === "query" ? result.cursor : undefined;
      return { choices, next };
    },
    fresh,
  );
}

function consequence(t: Task) {
  return /^(archive|archiveSource|remove|removeDomain|removeReview|delete|revoke|reject|cancel|transfer|discardAnalysis|cancelAnalysis|close|private|pause|disable|discard|destroy|unpublish|deactivate)(\.|$)/.test(
    t.intent,
  );
}
const kinds = (t: Task) =>
  consequence(t)
    ? "Review carefully"
    : t.confirm
      ? "Confirmation required"
      : t.channel === "query" || ["read", "list", "count", "size", "check"].includes(t.intent)
        ? "View"
        : "Action";

function taskTitle(t: Task) {
  if (t.intent === "list") return t.effect.split(".")[0]!.replace(/ (in|for) (this|the) .+$/, "");
  if (t.intent === "read") return "View " + t.subject;
  if (t.intent === "models") return "Change model assignments";
  if (t.intent === "limits") return "Change limits";
  return title(t.intent.split(".")[0]!);
}

// A task's heading names what it acts on. A read keeps the words of its own
// label, with the name of the object in place of its kind's, so that two reads
// of one record stay apart. Any other verb takes the name of the object: the
// record's, else its kind's, else its page's. A title of more than a verb
// stays as it is.
function heading(t: Task, object?: string, kind?: string) {
  if (t.intent === "read")
    return "View " + (object && kind ? (" " + t.subject + " ").replace(" " + kind + " ", () => " " + object + " ").trim() : t.subject);
  const verb = taskTitle(t);
  return object && !verb.includes(" ") ? verb + " " + object : verb;
}

// Build each destination from today's offer. A removed task cannot be
// restored from an old menu, even with an unchanged account. The app's
// screen lists its kinds and pages; a kind's screen is its list, with its
// other tasks below, or else its tasks; a page shows its tasks and
// workflows; a record shows its own.
export function destination(a: Description, target: Target, selected?: Description): Page | undefined {
  const { place, record, task, sensitive } = target;
  const here = selected ?? a;
  const kind = a.kinds?.find((k) => k.id === place);
  const list = listOf(a, kind);
  const named = kind ? title(record ? kind.name : kind.plural) : a.pages?.find((p) => p.id === place)?.name;
  if ((target.list && target.list !== list) || (place && !named)) return;
  const allTasks = selected ? here.tasks.filter((t) => !a.tasks.some((base) => base.id === t.id)) : a.tasks;
  // Identity owns execution. Never expose those operations as generic tasks.
  const tasks = allTasks.filter((t) => t.channel !== "identity" || t.operation !== "ownership");
  const workflows = selected
    ? here.workflows.filter((w) => !a.workflows.some((base) => base.id === w.id))
    : a.workflows;
  // A record's own workflows are its group. Any other is on its page, and
  // only one on no page is in the app's group.
  const flows = record ? workflows : workflows.filter((w) => holder(a, w.id, true) === place);
  const item = (w: { id: string; title: string }): Choice => ({
    key: w.id,
    label: w.title,
    mark: "Protected",
    target: { ...target, task: w.id },
  });
  if (target.protected) {
    const title = "Protected workflows";
    if (task) {
      const w = flows.find((w) => w.id === task);
      return (
        w && {
          step: "workflow",
          title: w.title,
          lead: "This action is not done on this page. You can review its purpose here.",
        }
      );
    }
    return flows.length ? { step: "workflows", title, choices: flows.map(item) } : undefined;
  }
  const protectedEntry: Choice = {
    key: "protected",
    label: "Protected workflows",
    note: "These actions have their own access checks.",
    target: { ...target, protected: true },
  };
  if (!place) {
    const choices: Choice[] = [];
    if (a.id === "identity" && a.ownerRevision && !selected)
      choices.push({
        key: "settings",
        label: "Ownership",
        note: "Review owner roles and invitations.",
        target: { app: a.id, ownership: true },
      });
    for (const p of [...(a.kinds ?? []), ...(a.pages ?? [])]) {
      const own = tasks.filter((t) => holder(a, t.id) === p.id);
      const count = own.length + workflows.filter((w) => holder(a, w.id, true) === p.id).length;
      if (count)
        choices.push({
          key: "place:" + p.id,
          label: "plural" in p ? title(p.plural) : p.name,
          note: count === 1 ? "1 action" : count + " actions",
          subjects: [...new Set(own.map((t) => t.subject))],
          target: { app: a.id, place: p.id, list: listOf(a, p as Kind) },
        });
    }
    if (flows.length) choices.push(protectedEntry);
    const page: Page = { step: "app", title: a.name, lead: a.purpose, choices };
    if (!choices.length) {
      page.lead += " A selection is required before any actions are available.";
      page.choices = undefined;
    }
    return page;
  }
  const available = tasks.filter((t) => record || holder(a, t.id) === place);
  const filtered = available.filter((t) => consequence(t) === !!sensitive);
  if (task) {
    const w = !record && !sensitive && flows.find((w) => w.id === task);
    if (w)
      return {
        step: "workflow",
        title: w.title,
        lead: "This action is not done on this page. You can review its purpose here.",
      };
    const action = filtered.find((t) => t.id === task && t.id !== list);
    if (!action) return;
    return {
      step: "task",
      title: heading(action, record ? (target.recordLabel ?? kind?.name) : (kind?.name ?? named), kind?.name),
      lead:
        action.effect +
        " " +
        (sensitive ? "Review the consequences before confirming. " : "") +
        "This preview makes no changes.",
    };
  }
  const choices: Choice[] = filtered.map((t) => ({
    key: "action:" + t.id,
    editor: !!contract({ ...target, task: t.id }, here),
    label: taskTitle(t),
    mark: kinds(t),
    note: t.id === list ? undefined : t.effect,
    target: t.id === list ? { ...target, list } : { ...target, task: t.id },
  }));
  const careful = available.filter(consequence);
  if (!sensitive && careful.length)
    choices.push({
      key: "careful",
      label: "Changes with consequences",
      note: careful.length === 1 ? careful[0]!.effect : "Review each change and its effects before continuing.",
      target: { ...target, sensitive: true },
    });
  if (record && flows.length && !sensitive) choices.push(protectedEntry);
  if (!record && !sensitive) choices.push(...flows.map(item));
  // A kind drawn from its list opens on it, with the kind's other tasks below.
  if (target.list && !record && !sensitive)
    return {
      step: "records",
      title: named!,
      more: choices.filter((c) => c.key !== "action:" + list),
    };
  if (!choices.length)
    return record && !sensitive
      ? {
          step: "record",
          title: target.recordLabel ?? named!,
          lead: "There are no actions available for this selection. Go back to choose another.",
        }
      : undefined;
  return {
    step: sensitive ? "consequences" : record ? "record" : "actions",
    title: sensitive ? "Changes with consequences" : (target.recordLabel ?? named!),
    choices,
  };
}

// The provider can return a continuation on its last full page.
// Skip empty batches while searching and look ahead at a boundary before
// offering Next. Keep only the current batch and the next matching position.
async function matchingPage(
  load: (cursor?: string) => Promise<{ choices: Choice[]; next?: string }>,
  seen: readonly string[],
  filter: string,
  offset: number,
  size: number,
) {
  const visited = new Set(seen);
  const query = filter.trim().toLocaleLowerCase();
  let cursor = seen.at(-1);
  let current: Choice[] | undefined;
  for (;;) {
    const page = await load(cursor);
    const matches = query ? page.choices.filter((c) => c.label.toLocaleLowerCase().includes(query)) : page.choices;
    if (matches.length) {
      if (current) return { choices: current, next: cursor };
      current = page.choices;
      if (offset + size < matches.length) return { choices: current, next: page.next };
    }
    if (!page.next) return { choices: current ?? [] };
    if (visited.has(page.next)) throw Error("Repeated continuation");
    visited.add(page.next);
    cursor = page.next;
  }
}

// Run the same access checks before and after each projection, even for
// cache hits. Only a connectivity failure may retain the current drawing.
export function observeRecords(
  api: ApiPort,
  data: DataManager,
  app: Description,
  target: Target,
  position: { cursors?: { cursor: string }[]; filter?: string; offset?: number },
  size: number,
  fresh: boolean,
  view: {
    describe: (signal: AbortSignal) => Promise<Description | undefined>;
    show: (choices: Choice[], next: string | undefined, checked: Description) => void;
    status: (id?: string) => void;
    denied: () => void;
    failed: (reason?: string) => void;
  },
) {
  const operation = observedOperation(app, target);
  let last = "";
  data.observe(
    {
      api,
      app: app.id,
      // Filtering can span multiple server pages. Reconcile the whole
      // filtered window on the visible timer instead of watching a single page.
      operation: position.filter ? undefined : operation,
      page: position.cursors?.at(-1)?.cursor,
      status(id) {
        if (!last && (id === "stale" || id === "offline")) view.failed(id);
        else view.status(id);
      },
      async load(force, signal) {
        try {
          const current = await view.describe(signal);
          if (signal.aborted) return;
          if (!current || observedOperation(current, target) !== operation) return view.denied();
          const result = await matchingPage(
            (cursor) => records(api, current, target, data, force, signal, cursor),
            position.cursors?.map((c) => c.cursor) ?? [],
            position.filter ?? "",
            position.offset ?? 0,
            size,
          );
          if (signal.aborted) return;
          const checked = await view.describe(signal);
          if (signal.aborted) return;
          if (!checked || checked.revision !== current.revision || observedOperation(checked, target) !== operation)
            return view.denied();
          // A changed offer redraws the same rows.
          const snapshot = JSON.stringify([result, checked.views, checked.kinds]);
          if (last === snapshot) return;
          view.show(result.choices, result.next, checked);
          last = snapshot;
        } catch (error) {
          if (signal.aborted) return;
          if (error instanceof DOMException && error.name === "NetworkError") throw error;
          data.leave();
          data.invalidate(app.id);
          view.failed(error instanceof DOMException && error.name === "NotAllowedError" ? "denied" : undefined);
        }
      },
    },
    fresh,
  );
}

// Keep unsubmitted input and focus during a background update. Match
// record buttons by stable identity even if a different row moved into place.
export function preserve(host: HTMLElement, keys: string[], redraw: () => string[]) {
  const field = host.querySelector<HTMLInputElement>('input[name="filter"]');
  const focus = document.activeElement;
  const item = focus?.closest<HTMLElement>("li[data-item]");
  const key = item ? keys[Number(item.dataset.item)] : undefined;
  const action = focus?.closest("button")?.textContent;
  const scroll = host.scrollTop,
    top = window.scrollY;
  const next = redraw();
  const replacement = host.querySelector<HTMLInputElement>('input[name="filter"]');
  if (field && replacement) {
    replacement.value = field.value;
    replacement.setSelectionRange(field.selectionStart, field.selectionEnd);
  }
  if (focus === field) replacement?.focus({ preventScroll: true });
  else if (key)
    host.querySelector<HTMLElement>('li[data-item="' + next.indexOf(key) + '"] button')?.focus({ preventScroll: true });
  else if (action)
    Array.from(host.querySelectorAll("button"))
      .find((b) => b.textContent === action && !b.closest("li"))
      ?.focus({ preventScroll: true });
  host.scrollTop = scroll;
  window.scrollTo(0, top);
}

// Only a loaded app can have a record or action list. Keep its controls
// with the list adapters, outside the initial sign-in and home page.
export function collection(
  page: Page,
  step: Step,
  entry: { filter?: string; offset?: number; cursors?: { before: number }[] },
  size: number,
  button: (id: string, label: string, weight?: Action["weight"]) => Action,
  next?: string,
) {
  const actions = step.actions!;
  const list = page.choices;
  const query = entry.filter?.trim().toLocaleLowerCase();
  const matched = list?.filter((c) => !query || c.label.toLocaleLowerCase().includes(query));
  const start = Math.min(entry.offset ?? 0, Math.max(0, Math.floor(((matched?.length ?? 0) - 1) / size) * size));
  if (page.step === "records") entry.offset = start;
  const choices = matched?.slice(start, start + size);
  if (choices && matched) {
    const before = entry.cursors?.at(-1)?.before ?? 0;
    const paged = matched.length > size || !!next || !!entry.cursors?.length;
    const range =
      paged && choices.length
        ? " · " +
          (before + start + 1) +
          "–" +
          (before + start + choices.length) +
          (next ? "" : " of " + (before + matched.length))
        : "";
    step.collection = {
      id: "options",
      label: (page.step === "records" ? "Records" : "Options") + range,
      heading: paged,
      empty: query ? "No matching items. Clear the filter to see everything." : "Nothing available here.",
      actions: [button("open", "Open")],
    };
    if (page.step === "records" || (list?.length ?? 0) > size || query) {
      step.fields = [{ id: "filter", kind: "text", label: "Filter this list", required: false }];
      step.submit = "filter";
      actions.push(button("filter", "Filter", "primary"));
    }
    if (start || entry.cursors?.length) actions.push(button("previous", "Previous"));
    if (start + size < matched.length || next) actions.push(button("next", "Next"));
  }
  if (page.step === "records") {
    actions.push(button("refresh", "Refresh"));
  }
  // A kind's other tasks follow its list, outside its filter and pages.
  const shown = page.more ? [...(choices ?? []), ...page.more] : choices;
  if (page.more?.length && !choices?.length) step.lead = step.collection?.empty;
  const items = shown?.map((c, i) => ({
    id: String(i),
    label: c.label,
    note: c.note,
    marks: c.mark ? [c.mark] : undefined,
    says: {
      open: c.editor
        ? "Open form"
        : c.target.task
          ? "Details"
          : c.target.list && !c.target.record
            ? "Browse"
            : "Open",
    },
  }));
  return { choices: shown, matched, start, items };
}

export function listProblem(problem: Page, reason?: string): Page {
  if (!reason) return problem;
  if (reason === "denied") return {
    step: "forbidden",
    title: "Access has changed",
    lead: "This list is no longer available to you. Go back to see what you can open.",
  };
  return {
    ...problem,
    title: reason === "offline" ? "You’re offline" : "Unable to refresh this list",
    lead: "This list will retry automatically when the connection is available.",
  };
}

// A dependent app can offer its website picker only while the directory
// and the current website inventory contract both authorize that route.
export async function addLaunch(
  page: Page,
  app: Description,
  apps: readonly { id: string }[],
  routes: ReadonlyMap<string, { inventory: string }>,
  read: (id: string) => Promise<Description | undefined>,
) {
  const needsSite = app.id === "wholesale" || app.id === "commerce" || (app.id === "pipelines" && app.workflows.some(w=>w.id==="pipelines.registration"));
  const id = needsSite ? "deployables" : app.id;
  const route = routes.get(id);
  if (!route || !apps.some(a => a.id === id)) return true;
  const source = needsSite ? await read(id) : app;
  if (!source) return false;
  if (app.id === "pipelines" && !source.workflows.some(w=>w.id==="deployables.registration")) return true;
  if (source.tasks.some(t => t.operation === route.inventory && t.intent === "list" && t.channel === "builtin")) {
    page.launch = id;
    if (needsSite) {
      page.launchLabel = app.id === "pipelines" ? "Open website sources" : "Choose website";
      page.lead = app.purpose + " Choose a website to see the options you can use.";
    }
  }
  return true;
}

/**
 * The name of a record opened from its address, from the field its kind
 * declares as its title, read with the kind's own read when that is a query
 * of the record alone. Any other read, or none, gives no name.
 */
export async function recordName(api: ApiPort, a: Description, t: Target, signal: AbortSignal): Promise<string | undefined> {
  const kind = a.kinds?.find((k) => k.id === t.place);
  const read = a.tasks.find((r) => r.id === kind?.read);
  const inputs = read?.inputs ?? [];
  if (!kind?.title || !t.record || read?.channel !== "query" || inputs.length !== 1 || inputs[0]!.source !== "record") return;
  const answer = await api.query(read.operation, { [inputs[0]!.name]: t.record.recordId }, signal);
  const name = answer.kind === "rows" && answer.rows.length === 1 ? answer.rows[0]![kind.title] : undefined;
  return text(name) ? name : undefined;
}

export async function describe(
  { answer, distinct, summary }: typeof import("./destinations").checks,
  api: ApiPort,
  app: string,
  scope: string,
  record?: RecordRef,
  signal?: AbortSignal,
): Promise<Description | undefined> {
  // The interface's own read of appForMe, which adds the guide and views it offers.
  const result = await api.call("interfaceAppForMe", { app, ...record }, signal);
  if (result.kind === "unreachable") throw new DOMException("Connection interrupted", "NetworkError");
  if (result.kind === "refused") return;
  const { scope: now, row } = answer(result);
  if (scope !== now) return;
  const a = row.app as Description;
  const workflows = a?.workflows ?? [];
  const kinds = a?.kinds ?? [];
  const pages = a?.pages ?? [];
  const names = (x: unknown) => x === undefined || (Array.isArray(x) && x.every(text));
  if (
    !summary(a) ||
    a.id !== app ||
    !Array.isArray(a.tasks) ||
    !Array.isArray(workflows) ||
    !a.tasks.every((t) => t && [t.id, t.subject, t.effect, t.intent, t.operation, t.channel].every(text)) ||
    !workflows.every((w) => w && text(w.id) && w.id.startsWith(app + ".") && text(w.title)) ||
    !distinct(a.tasks) ||
    !distinct(workflows) ||
    // A kind and a page share the app's addresses: each has its own identifier.
    !Array.isArray(kinds) ||
    !Array.isArray(pages) ||
    ![...kinds, ...pages].every((p) => p && valid(p.id) && text(p.name)) ||
    !kinds.every((k) => text(k.plural) && (k.title === undefined || valid(k.title)) && names(k.create) && names(k.facts)) ||
    !pages.every((p) => names(p.tasks) && names(p.workflows)) ||
    !distinct([...kinds, ...pages])
  )
    throw new Error();
  // Never keep input defaults, proofs, fixed operands or the raw response in history.
  return { ...a, workflows, kinds, pages, revision: row.revision as string, guide: row.guide, views: row.views };
}
