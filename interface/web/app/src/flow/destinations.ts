// Discovery describes the current offer, never executable instructions.
import type { ApiOutcome, ApiPort } from "../ports";

export interface App {
  id: string;
  name: string;
  purpose: string;
  /** The kinds and pages the app's own answer would hold for the person, by their names. */
  kinds?: { id: string; name: string; plural: string }[];
  pages?: { id: string; name: string }[];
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
/** A kind of object the app holds, and which of the answer's tasks list, read and create one. */
export interface Kind {
  id: string;
  name: string;
  plural: string;
  /** The field of its list's and its read's rows that names one of them. */
  title?: string;
  list?: string;
  read?: string;
  create?: string[];
  facts?: string[];
}
/** One of the app's own pages, and the answer's tasks and workflows it holds. */
export interface AppPage {
  id: string;
  name: string;
  tasks?: string[];
  workflows?: string[];
}
export interface Description extends App {
  guide?: unknown;
  views?: unknown;
  ownerRevision?: string;
  ownerRoles?: { subject: string; label: string }[];
  revision: string;
  tasks: Task[];
  workflows: Workflow[];
  kinds?: Kind[];
  pages?: AppPage[];
}
export interface RecordRef {
  recordId: string;
  recordType: string;
}
export interface Target {
  compare?: boolean;
  explain?: boolean;
  measurement?:boolean;
  ownership?: boolean;
  reminder?: boolean;
  app: string;
  /** The kind or page of the app the screen belongs to, by its identifier. */
  place?: string;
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
  /** The subjects of the tasks a kind or page holds, for the guide. */
  subjects?: string[];
  target: Target;
}
export interface Page {
  panel?: import("./guide").Panel;
  step: string;
  title: string;
  choices?: Choice[];
  lead?: string;
  launch?: string;
  launchLabel?: string;
  /** A kind's other tasks, below its list. */
  more?: Choice[];
}
const valid = (s: unknown): s is string => typeof s === "string" && /^[A-Za-z0-9_-]{1,128}$/.test(s);
const text = (s: unknown): s is string => typeof s === "string" && !!s.trim();
const distinct = <T extends { id: string }>(items: T[]) => new Set(items.map((i) => i.id)).size === items.length;
const summary = (a: App) => a && valid(a.id) && text(a.name) && text(a.purpose);
// The kinds and pages a summary names share the app's addresses: each has its own identifier and words.
const places = ({ kinds = [], pages = [] }: App) =>
  Array.isArray(kinds) &&
  Array.isArray(pages) &&
  [...kinds, ...pages].every((p) => p && valid(p.id) && text(p.name)) &&
  kinds.every((k) => text(k.plural)) &&
  distinct([...kinds, ...pages]);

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
  if (!Array.isArray(apps) || !apps.every((a) => summary(a) && places(a)) || !distinct(apps)) throw new Error();
  return { scope, apps };
}

// Shared wire checks are passed to the on-demand actions module.
export const checks = { answer, distinct, summary };
