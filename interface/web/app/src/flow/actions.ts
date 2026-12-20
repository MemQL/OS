// Only reviewed record adapters read data. The editor has its own exact
// input and output contracts. Neither path evaluates a supplied operation.
import type { ApiPort } from "../ports";
import type { Choice, Description, Page, Target, Task } from "./destinations";
export { edit } from "./editor";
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
  container?: string;
  key?: string;
}
const campaign = (kind: string, label = "name"): Picker => ({ kind, channel: "query", label });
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

export async function records(api: ApiPort, app: Description, target: Target, after?: string) {
  const task = app.tasks.find((t) => t.id === target.list && t.subject === target.subject);
  const spec = task && picker(app.id, task);
  if (!task || !spec) throw new Error();
  const args: Record<string, string> = {};
  if (spec.kind !== "machine") {
    const accounts = await api.call("myAccounts");
    if (accounts.kind !== "rows" || !accounts.rows.length) throw new Error();
    const current = accounts.rows[0]?.sessionAccountId;
    if (!valid(current)) throw new Error();
    args.accountId = current;
  }
  if (after && spec.kind === "website") args.after = after;
  const result = await api[spec.channel === "builtin" ? "call" : "query"](task.operation, args);
  if (result.kind !== "rows") throw new Error();
  const head = result.rows[0];
  const rows = (spec.container ? head?.[spec.container] : result.rows) as Row[];
  if (!Array.isArray(rows)) throw new Error();
  const seen = new Set<string>();
  const choices: Choice[] = [];
  for (const row of rows) {
    const agent = spec.kind === "machine" ? (row.agent as Row | undefined) : undefined;
    const raw = row[spec.key ?? "id"] ?? agent?.ID ?? agent?.id;
    const id = typeof raw === "string" ? raw.replace(/^v\d+:[a-z0-9/]+:[A-Za-z0-9_]+:/, "") : undefined;
    if (!id || !/^[\w.-]{1,128}$/.test(id) || seen.has(id)) throw new Error();
    seen.add(id);
    const label = row[spec.label];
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
  const next = spec.kind === "website" && text(head?.next) ? head.next : undefined;
  return { choices, next };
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

// Build each destination from today's offer. A removed task cannot be
// restored from an old menu, even with an unchanged account.
export function destination(a: Description, target: Target, selected?: Description): Page | undefined {
  const { subject, record, task, sensitive } = target;
  const path = "Home / " + a.name;
  const here = selected ?? a;
  if (target.list && !a.tasks.some((t) => t.id === target.list && t.subject === subject && picker(a.id, t))) return;
  const tasks = selected ? here.tasks.filter((t) => !a.tasks.some((base) => base.id === t.id)) : a.tasks;
  const workflows = selected
    ? here.workflows.filter((w) => !a.workflows.some((base) => base.id === w.id))
    : a.workflows;
  if (target.protected) {
    const title = "Protected workflows";
    if (task) {
      const w = workflows.find((w) => w.id === task);
      return (
        w && {
          step: "workflow",
          title: w.title,
          path: path + " / " + title,
          lead: "This action is available through its own secure workflow. You can review its purpose here.",
        }
      );
    }
    return workflows.length
      ? {
          step: "workflows",
          title,
          path,
          choices: workflows.map((w) => ({
            key: w.id,
            label: w.title,
            mark: "Protected",
            target: { ...target, task: w.id },
          })),
        }
      : undefined;
  }
  const protectedEntry: Choice = {
    key: "protected",
    label: "Protected workflows",
    note: "These actions have their own access checks.",
    target: { ...target, protected: true },
  };
  if (!subject) {
    const groups = new Map<string, number>();
    for (const t of tasks) groups.set(t.subject, (groups.get(t.subject) ?? 0) + 1);
    const choices: Choice[] = [...groups].map(([s, count]) => ({
      key: "group:" + s,
      label: title(s),
      note: count === 1 ? "1 action" : count + " actions",
      target: { ...target, subject: s },
    }));
    if (workflows.length) choices.push(protectedEntry);
    const page: Page = { step: "app", title: a.name, lead: a.purpose, path: "Home / Apps", choices };
    if (!choices.length) {
      page.lead += " A selection is required before any actions are available.";
      page.choices = undefined;
    }
    return page;
  }
  const topic = title(subject);
  const context = path + " / " + topic + (target.recordLabel ? " / " + target.recordLabel : "");
  const available = tasks.filter((t) => record || t.subject === subject);
  const filtered = available.filter((t) => consequence(t) === !!sensitive);
  if (task) {
    const action = filtered.find((t) => t.id === task);
    if (!action) return;
    return {
      step: "task",
      title: taskTitle(action),
      path: context + (sensitive ? " / Changes with consequences" : ""),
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
    note: t.intent === "list" && picker(a.id, t) ? undefined : t.effect,
    target: picker(a.id, t) ? { ...target, list: t.id } : { ...target, task: t.id },
  }));
  const careful = available.filter(consequence);
  if (!sensitive && careful.length)
    choices.push({
      key: "careful",
      label: "Changes with consequences",
      note: careful.length === 1 ? careful[0]!.effect : "Review each change and its effects before continuing.",
      target: { ...target, sensitive: true },
    });
  if (record && workflows.length && !sensitive) choices.push(protectedEntry);
  if (!choices.length)
    return record && !sensitive
      ? {
          step: "record",
          title: topic,
          path,
          lead: "There are no actions available for this selection. Go back to choose another.",
        }
      : undefined;
  return {
    step: sensitive ? "consequences" : record ? "record" : "actions",
    title: sensitive ? "Changes with consequences" : (target.recordLabel ?? topic),
    path: sensitive ? context : record ? path + " / " + topic : path,
    choices,
  };
}
