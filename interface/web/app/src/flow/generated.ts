// Read one authorized page at a time. Keep no record cache across reads.
import type { ApiPort } from "../ports";
import type { Item } from "../state";
import { systemClock } from "../http/clock";
import { makeFlow, type Flow } from "./flow";
import { accountIdOf, type FlowOptions } from "./home";
import type models from "../builtin/apps.json";

type Model = (typeof models)[number];
export const GENERATED_STEPS = ["loading", "inventory", "details", "section", "edit", "value", "review", "statistics", "problem"];
type Page = "inventory" | "details" | "section" | "statistics";
const valid = (v: unknown): v is string => typeof v === "string" && /^[A-Za-z0-9_.-]{1,128}$/.test(v);

function figures(summary: unknown, period: string) {
  const windows = (summary as { windows?: unknown })?.windows;
  if (!Array.isArray(windows) || !windows.length || windows.length > 5) return undefined;
  return { period, rememberPeriod: true, periods: windows.map((w) => ({ id: w.interval, counters: w.totals, series: w.measures })) };
}

export function generatedFlow(
  model: Model,
  api: ApiPort,
  ends: { ownHost?: string; leave?(address: string): void; openHome(): void; signOut(): unknown },
  options: FlowOptions = {},
): Flow {
  let period = "day";
  let category = "",
    selection = "",
    revision = "",
    pending = "";
  let inputs: Record<string, string> = {};
  const commands = new Map<string, Item>();
  const links = new Map<string, string>();
  let id = "",
    after = "",
    next = "",
    scope = "",
    metric = model.metrics[0]!.id;
  return makeFlow(
    options.clock ?? systemClock,
    "loading",
    ["loading"],
    async (core, does, values, item) => {
      const state = core.state();
      const at = state.step;
      if (does === "home" && at !== "loading") return ends.openHome();
      if (does === "selectPeriod" && at === "statistics") {
        const current = state.pieces?.figures as { periods?: { id: string }[] } | undefined;
        if (values.period && current?.periods?.some((p) => p.id === values.period)) {
          period = values.period;
          core.show({ pieces: { figures: { ...current, period } } });
        }
        return;
      }
      if (does === "prepare" && (at === "edit" || at === "value") && pending) {
        const { entry = "", field = "" } = values;
        if (
          at === "edit"
            ? !/^[A-Za-z][A-Za-z0-9_]{0,63}$/.test(field) || field.endsWith("Ref") || !/^[a-zA-Z0-9:/_.-]{1,128}$/.test(entry)
            : !/^[a-zA-Z0-9_-]{1,128}$/.test(entry)
        ) {
          core.go(at, { id: "invalid" }, values);
          return;
        }
        inputs = at === "edit" ? { field, entry } : { entry };
        core.show({ facts: { ...state.facts, input: at === "edit" ? field + " = " + entry : entry } });
        core.go("review");
        return;
      }
      let page: Page;
      let section = category,
        detail = selection;
      if (does === "choose" && at === "section" && item && state.items?.some((x) => x.id === item)) {
        const destination = links.get(item);
        if (destination) {
          const domain = ends.ownHost?.split(".").slice(1).join(".");
          const prefix = destination.split(".")[0]!;
          if (domain && /^[a-z0-9][a-z0-9-]{1,62}$/.test(prefix) && destination === prefix + "." + domain)
            ends.leave?.("https://" + destination + "/");
          return;
        }
        const action = commands.get(item);
        if (!action) return;
        if (!selection && model.sections.find((s) => s.id === category)?.detail) {
          detail = item;
        } else {
          pending = item;
          inputs = {};
          const editor = model.editors.find((x) => x.id === pending);
          core.show({ facts: { hostname: state.facts?.hostname ?? "", change: action.label, effect: action.note ?? "" }, items: [] });
          core.go(editor ? (editor.pair ? "edit" : "value") : "review");
          return;
        }
      }
      let target = id,
        cursor = after,
        selected = metric;
      if (does === "load" && (at === "loading" || at === "problem")) {
        page = "inventory";
        target = cursor = "";
        period = "day";
        selected = model.metrics[0]!.id;
      } else if (does === "inspect" && at === "inventory" && item && state.items?.some((x) => x.id === item)) {
        page = "details";
        target = item;
      } else if (does === "next" && at === "inventory" && next) {
        page = "inventory";
        cursor = next;
      } else if (does === "first" && at === "inventory" && after) {
        page = "inventory";
        cursor = "";
      } else if (does === "list" && (at === "details" || at === "statistics")) {
        page = "inventory";
        target = "";
      } else if (does === "explore" && at === "details" && item && state.items?.some((x) => x.id === item)) {
        page = "section";
        section = item;
        detail = "";
      } else if (does === "choose" && at === "section" && detail !== selection) page = "section";
      else if (does === "parent" && at === "section") {
        page = detail ? "section" : "details";
        detail = "";
      } else if (does === "cancel" && (at === "review" || at === "edit" || at === "value")) page = "section";
      else if (does === "apply" && at === "review" && pending && revision) page = "details";
      else if (does === "measure" && at === "details") page = "statistics";
      else if (does === "record" && at === "statistics") page = "details";
      else if (does === "reload" && (at === "inventory" || at === "details" || at === "statistics" || at === "section")) page = at;
      else if (does === "selectMetric" && at === "statistics" && model.metrics.some((m) => m.id === values.metric)) {
        page = "statistics";
        selected = values.metric!;
      } else return;

      await core.run(async ({ live }) => {
        core.show({ facts: {}, items: [], pieces: {}, off: [] });
        core.go("loading");
        const fail = (kind: string) => {
          id = next = after = scope = "";
          if (kind === "signedOut") {
            void ends.signOut();
            return;
          }
          core.go("problem", { id: kind === "refused" ? "refused" : kind === "unreachable" ? "unreachable" : "server" });
        };
        const mine = await api.call("myAccounts");
        if (!live()) return;
        if (mine.kind !== "rows" || mine.rows.length !== 1) return fail(mine.kind);
        const accountId = accountIdOf(mine.rows);
        if (!valid(accountId) || (does !== "load" && accountId !== scope)) return fail("refused");
        const args: Record<string, string> = { accountId };
        if (page !== "inventory") args.siteId = target;
        if (page === "inventory" && cursor) args.after = cursor;
        if (page === "statistics") args.metric = selected;
        const part = { ...args, section, ...(detail ? { selection: detail } : {}) };
        if (does === "apply") {
          const operation = pending;
          pending = "";
          const change = await api.call(model.change, { ...part, operation, revision, ...inputs });
          if (!live()) return;
          if (change.kind !== "rows" || change.rows.length !== 1 || change.rows[0]?.id !== target || change.rows[0]?.applied !== operation)
            return fail(change.kind);
        }
        commands.clear();
        links.clear();
        inputs = {};
        pending = revision = "";
        const result = await api.call(model[page], page === "section" ? part : args);
        if (!live()) return;
        if (result.kind !== "rows" || result.rows.length !== 1) return fail(result.kind);
        const row = result.rows[0]!;
        if (page === "inventory") {
          if (!Array.isArray(row.records) || row.records.length > 50) return fail("failed");
          const items: Item[] = [];
          for (const r of row.records) {
            if (!valid(r?.id) || typeof r.label !== "string" || items.some((x) => x.id === r.id)) return fail("failed");
            items.push({ id: r.id, label: r.label, note: typeof r.note === "string" ? r.note : "" });
          }
          next = valid(row.next) ? row.next : "";
          core.show({ items, off: [...(!next ? ["next"] : []), ...(!cursor ? ["first"] : [])] });
        } else {
          if (row.id !== target) return fail("refused");
          const facts: Record<string, string> = {};
          for (const key of page === "details" ? model.fields.map((f) => f.id) : ["hostname", "coverage", "updated"]) {
            const value = row[key];
            if (typeof value === "string" && value) facts[key] = value;
          }
          const items: Item[] = [];
          if (page === "details") {
            for (const s of model.sections) if (Array.isArray(row.sections) && row.sections.includes(s.id)) items.push({ id: s.id, label: s.label });
          } else if (page === "section") {
            const spec = model.sections.find((s) => s.id === section);
            if (!spec || row.section !== section || !valid(row.revision)) return fail("refused");
            category = section;
            selection = detail;
            revision = row.revision;
            facts.category = detail ? spec.detail! : spec.label;
            for (const kind of ["facts", "records", "links"]) {
              const data = row[kind] ?? [];
              if (!Array.isArray(data) || data.length > 100) return fail("failed");
              for (const entry of data) {
                if (!valid(entry?.id) || typeof entry.label !== "string" || typeof entry.note !== "string") return fail("failed");
                const { id: key, label, note } = entry;
                if (kind === "facts") {
                  items.push({ id: "fact." + key, label, note, off: ["choose"] });
                  continue;
                }
                if (items.some((x) => x.id === key)) return fail("failed");
                const button = kind === "links" ? "Visit" : !detail && spec.detail ? "Inspect" : "Review";
                const option = { id: key, label, note, says: { choose: button } };
                if (kind === "links") links.set(key, note);
                else commands.set(key, option);
                items.push(option);
              }
            }
          }
          core.show({ facts, items, pieces: page === "statistics" ? { figures: figures(row.summary, period) } : {} });
        }
        scope = accountId;
        id = target;
        after = cursor;
        metric = selected;
        core.go(page, undefined, { metric });
      });
    },
    "load",
  );
}
