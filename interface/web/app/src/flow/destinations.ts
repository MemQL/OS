// Discovery describes the current offer, never executable instructions.
import type { ApiOutcome, ApiPort } from "../ports";

export interface App {
  id: string;
  name: string;
  purpose: string;
}
export interface Task {
  label?: string;
  id: string;
  intent: string;
  subject: string;
  effect: string;
  operation: string;
  channel: string;
  confirm?: boolean;
  shape?: string;
  inputs?: Operand[];
  outputs?: string[];
  adapter?: string;
}
export interface Operand {
  name: string;
  source: string;
  type: string;
  required: boolean;
  description?: string;
  choices?: string[];
  value?: unknown;
  maxLength?: number;
}
interface Workflow {
  id: string;
  title: string;
}
export interface Description extends App {
  ownerRevision?: string;
  ownerRoles?: { subject: string; label: string }[];
  revision: string;
  tasks: Task[];
  workflows: Workflow[];
}
export interface RecordRef {
  recordId: string;
  recordType: string;
}
export interface Target {
  ownership?: boolean;
  reminder?: boolean;
  app: string;
  subject?: string;
  list?: string;
  record?: RecordRef;
  recordLabel?: string;
  protected?: boolean;
  sensitive?: boolean;
  task?: string;
}
export interface Choice {
  key: string;
  label: string;
  note?: string;
  mark?: string;
  editor?: boolean;
  target: Target;
}
export interface Page {
  step: string;
  title: string;
  path: string;
  choices?: Choice[];
  lead?: string;
  launch?: string;
  launchLabel?: string;
}
const valid = (s: unknown): s is string => typeof s === "string" && /^[A-Za-z0-9_-]{1,128}$/.test(s);
const text = (s: unknown): s is string => typeof s === "string" && !!s.trim();
const distinct = <T extends { id: string }>(items: T[]) => new Set(items.map((i) => i.id)).size === items.length;
const summary = (a: App) => a && valid(a.id) && text(a.name) && text(a.purpose);

function answer(result: ApiOutcome) {
  if (result.kind !== "rows" || result.rows.length !== 1) throw new Error();
  const row = result.rows[0]!;
  if (
    row.version !== 1 ||
    typeof row.scope !== "string" ||
    !/^[a-f0-9]{64}$/.test(row.scope) ||
    typeof row.revision !== "string" ||
    !/^[a-f0-9]{64}$/.test(row.revision)
  )
    throw new Error();
  return { scope: row.scope, row };
}

export async function directory(api: ApiPort, signal?: AbortSignal) {
  const { scope, row } = answer(await api.call("myApps", undefined, signal));
  const apps = (row.apps === undefined ? [] : row.apps) as App[];
  if (!Array.isArray(apps) || !apps.every(summary) || !distinct(apps)) throw new Error();
  return { scope, apps };
}

export async function describe(
  api: ApiPort,
  app: string,
  scope: string,
  record?: RecordRef,
  signal?: AbortSignal,
): Promise<Description | undefined> {
  const result = await api.call("appForMe", { app, ...record }, signal);
  if (result.kind === "unreachable") throw new DOMException("Connection interrupted", "NetworkError");
  if (result.kind === "refused") return;
  const { scope: now, row } = answer(result);
  if (scope !== now) return;
  const a = row.app as Description;
  const workflows = a?.workflows ?? [];
  if (
    !summary(a) ||
    a.id !== app ||
    !Array.isArray(a.tasks) ||
    !Array.isArray(workflows) ||
    !a.tasks.every((t) => t && [t.id, t.subject, t.effect, t.intent, t.operation, t.channel].every(text)) ||
    !workflows.every((w) => w && text(w.id) && w.id.startsWith(app + ".") && text(w.title)) ||
    !distinct(a.tasks) ||
    !distinct(workflows)
  )
    throw new Error();
  // Never keep input defaults, proofs, fixed operands or the raw response in history.
  return { ...a, workflows, revision: row.revision as string };
}
