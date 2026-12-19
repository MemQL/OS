// Read one authorized page at a time. Keep no record cache across reads.
import type { ApiPort } from "../ports";
import type { Item } from "../state";
import { systemClock } from "../http/clock";
import { makeFlow, type Flow } from "./flow";
import { accountIdOf, type FlowOptions } from "./home";
import type models from "../builtin/apps.json";

type Model = (typeof models)[number];
export const GENERATED_STEPS = ["loading", "inventory", "details", "statistics", "problem"];
type Page = "inventory" | "details" | "statistics";
const valid = (v: unknown): v is string => typeof v === "string" && /^[A-Za-z0-9_.-]{1,128}$/.test(v);

function figures(summary: unknown, period: string) {
  const windows = (summary as { windows?: unknown })?.windows;
  if (!Array.isArray(windows) || !windows.length || windows.length > 5) return undefined;
  return { period, rememberPeriod: true, periods: windows.map((w) => ({ id: w.interval, counters: w.totals, series: w.measures })) };
}

export function generatedFlow(model: Model, api: ApiPort, ends: { openHome(): void; signOut(): unknown }, options: FlowOptions = {}): Flow {
  let period = "day";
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
      let page: Page;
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
      } else if (does === "measure" && at === "details") page = "statistics";
      else if (does === "record" && at === "statistics") page = "details";
      else if (does === "reload" && (at === "inventory" || at === "details" || at === "statistics")) page = at;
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
        const result = await api.call(model[page], args);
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
          core.show({ facts, pieces: page === "statistics" ? { figures: figures(row.summary, period) } : {} });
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
