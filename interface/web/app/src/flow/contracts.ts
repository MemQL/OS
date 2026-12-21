// App-specific projections and receipts live here. The lifecycle knows only
// the checked fields, a fixed version and how to find the affected record.
import type { ApiOutcome, ApiPort } from "../ports";
import type { Field } from "../view";
import type { Description, Operand, Target, Task } from "./destinations";

export type Values = Record<string, string>;
type Row = Record<string, unknown>;
export interface Contract {
  title: string;
  effect: string;
  version: string;
  create: boolean;
  kind: string;
  list: string;
  fields: Field[];
  initial: Values;
  validate: (values: Values, issues: Map<string, string>) => void;
  read: (api: ApiPort, id: string, offer: Description) => Promise<Values | undefined>;
  save: (api: ApiPort, account: string, id: string, values: Values) => Promise<ApiOutcome>;
  accepted: (row: Row, id: string, values: Values) => boolean;
}

const upper = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);
const digest = /^[a-f0-9]{64}$/;
const bare = (id: unknown) => (typeof id === "string" ? id.replace(/^v\d+:[a-z0-9/]+:[A-Za-z0-9_]+:/, "") : "");

// A changed signature, control type or source needs review before new
// operands can reach a write. Do not silently ignore extra form fields.
function matches(inputs: Operand[], expected: Record<string, string>) {
  return (
    inputs.length === Object.keys(expected).length &&
    new Set(inputs.map((i) => i.name)).size === inputs.length &&
    inputs.every(
      (i) =>
        Object.hasOwn(expected, i.name) &&
        expected[i.name] === i.source &&
        i.type === "string" &&
        typeof i.required === "boolean" &&
        (i.maxLength === undefined || (Number.isSafeInteger(i.maxLength) && i.maxLength > 0)) &&
        (i.description === undefined || typeof i.description === "string") &&
        (i.source === "fixed" || i.value === undefined) &&
        Object.keys(i).every((k) =>
          ["name", "source", "required", "type", "description", "value", "choices", "maxLength"].includes(k),
        ),
    )
  );
}
function fieldsOf(inputs: Operand[], labels: Values) {
  return inputs
    .filter((i) => i.source === "input")
    .map(
      (i): Field => ({
        id: i.name,
        label: labels[i.name]!,
        kind: i.choices ? "choice" : "text",
        required: i.required || !!i.choices,
        multiline: i.name === "description",
        autofill: "off",
        hint: i.description,
        options: i.choices?.map((id) => ({ id, label: upper(id) })),
      }),
    );
}
function validReceiptFields(task: Task, keys: string[]) {
  return (
    Array.isArray(task.outputs) && task.outputs.length === keys.length && keys.every((k) => task.outputs!.includes(k))
  );
}

export function contract(target: Target, offered: Description): Contract | undefined {
  const t = offered.tasks.find((t) => t.id === target.task);
  if (
    !t ||
    offered.id !== target.app ||
    t.channel !== "builtin" ||
    t.adapter ||
    t.shape !== "one" ||
    t.id !== t.operation + "." + t.intent ||
    t.confirm !== true ||
    !Array.isArray(t.inputs) ||
    target.protected ||
    target.sensitive ||
    t.inputs.some((i) => !i || typeof i.name !== "string")
  )
    return;
  const inputs = t.inputs;
  const get = (name: string) => inputs.find((i) => i.name === name);
  const version = get("expectedVersion")?.value;
  if (typeof version !== "string" || !get("name")?.required) return;
  const create = t.intent === "create";
  if (create ? target.record || version !== "new" : !target.record || !digest.test(version)) return;
  if (inputs.some((i) => i.choices !== undefined && !["confirmation", "status"].includes(i.name))) return;
  const common = {
    create,
    version,
    effect: t.effect,
    validate(values: Values, issues: Map<string, string>) {
      for (const i of inputs) {
        if (i.source !== "input") continue;
        const s = values[i.name] ?? "";
        const max = Math.min(i.maxLength ?? Infinity, i.name === "description" ? 1000 : 200);
        if ([...s].length > max) issues.set(i.name, "Use at most " + max + " characters.");
        if (i.name === "name" && /\p{Cc}/u.test(s)) issues.set("name", "Use a name without control characters.");
        if (t.subject === "machine" && new TextEncoder().encode(s).length > 120)
          issues.set("name", "Use a shorter label. Machine names allow up to 120 UTF-8 bytes.");
      }
    },
  };
  if (
    target.app === "campaigns" &&
    t.operation === "campaignSaveAudience" &&
    t.subject === "audience" &&
    target.place === "audience" &&
    (create || (t.intent === "edit" && target.record?.recordType === "audience")) &&
    matches(inputs, {
      accountId: "account",
      audienceId: create ? "generated" : "record",
      name: "input",
      description: "input",
      status: "input",
      confirmation: "input",
      expectedVersion: "fixed",
    }) &&
    JSON.stringify(get("confirmation")?.choices) === '["none","required"]' &&
    JSON.stringify(get("status")?.choices) === '["active","archived"]' &&
    validReceiptFields(t, ["audienceId", "status", "saved"])
  ) {
    return {
      ...common,
      title: create ? "Create audience" : "Edit audience",
      kind: "audience",
      list: "audiences.list",
      fields: fieldsOf(inputs, {
        name: "Audience name",
        description: "Description",
        confirmation: "Email confirmation for new members",
        status: "Status",
      }),
      initial: { name: "", description: "", confirmation: "none", status: "active" },
      async read(api, id, offer) {
        if (
          !offer.tasks.some(
            (r) => r.id === "audienceById.read" && r.channel === "query" && r.operation === "audienceById",
          )
        )
          return;
        const result = await api.query("audienceById", { audienceId: id });
        if (result.kind !== "rows" || result.rows.length !== 1) return;
        const r = result.rows[0]!;
        if (
          bare(r.id) !== id ||
          typeof r.name !== "string" ||
          (r.description != null && typeof r.description !== "string") ||
          !["none", "required"].includes(String(r.confirmation || "none")) ||
          !["active", "archived"].includes(String(r.status || "active"))
        )
          return;
        return {
          name: r.name,
          description: String(r.description ?? ""),
          status: String(r.status || "active"),
          confirmation: String(r.confirmation || "none"),
        };
      },
      save: (api, accountId, audienceId, v) =>
        api.call("campaignSaveAudience", {
          accountId,
          audienceId,
          expectedVersion: version,
          name: v.name!,
          description: v.description!,
          confirmation: v.confirmation!,
          status: v.status!,
        }),
      accepted: (r, id, v) => bare(r.audienceId) === id && typeof r.saved === "boolean" && r.status === v.status,
    };
  }
  if (
    target.app === "fleet" &&
    t.operation === "fleetRename" &&
    t.subject === "machine" &&
    target.place === "machine" &&
    t.intent === "rename" &&
    target.record?.recordType === "machine" &&
    matches(inputs, { id: "record", expectedVersion: "fixed", name: "input" }) &&
    validReceiptFields(t, ["ok"])
  ) {
    return {
      ...common,
      title: "Rename machine",
      kind: "machine",
      list: "fleetMachines.list",
      fields: fieldsOf(inputs, { name: "Machine name" }),
      initial: { name: "" },
      async read(api, id, offer) {
        if (
          !offer.tasks.some(
            (r) => r.id === "fleetMachines.list" && r.channel === "builtin" && r.operation === "fleetMachines",
          )
        )
          return;
        const result = await api.call("fleetMachines");
        if (result.kind !== "rows" || result.rows.length !== 1) return;
        const machines = result.rows[0]?.machines;
        if (!Array.isArray(machines)) return;
        const rows = machines.filter((r) => bare(r.agent?.ID ?? r.agent?.id ?? r.id) === id);
        if (rows.length === 1 && typeof rows[0].name === "string") return { name: rows[0].name };
      },
      save: (api, _, id, v) => api.call("fleetRename", { id, expectedVersion: version, name: v.name! }),
      accepted: (r) => r.ok === true,
    };
  }
  return;
}
