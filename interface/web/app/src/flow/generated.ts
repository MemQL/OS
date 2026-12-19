// Read one authorized page at a time. Keep no record cache across reads.
import type { ApiPort } from "../ports";
import type { Item } from "../state";
import { systemClock } from "../http/clock";
import { makeFlow, type Flow } from "./flow";
import { accountIdOf, type FlowOptions } from "./home";
import type models from "../builtin/apps.json";

type Model = (typeof models)[number];
export const GENERATED_STEPS = ["loading", "inventory", "details", "section", "edit", "domain", "value", "review", "statistics", "audience", "trend", "problem"];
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
  let anchor = "", more = "";
  let period = "day";
  let dimension = model.dimensions[0]!.id;
  let rankings: unknown = null;
  const trends = new Map<string, { at:string; value:number|null }[]>();
  const comparisons = new Map<string, { at:string; value:number }[]>();
  let pageNext = "", pageStart = 0;
  const ranked = (): Item[] => {
    pageNext = "";
    pageStart = 0;
    trends.clear(); comparisons.clear();
    if (!Array.isArray(rankings)) return [];
    const window = rankings.find((w) => w?.interval === period);
    const data = window?.ranks?.[dimension], points = window?.measures?.[0]?.points;
    if (!Array.isArray(data) || data.length > 100) return [];
    const rows:Item[] = data.flatMap((x,i) => {
      if (typeof x?.label !== "string" || x.label.length > 100 || !Number.isSafeInteger(x.count) || x.count <= 0) return [];
      const id = String(i+1);
      if (Array.isArray(points) && points.length <= 90 && points.every(p => typeof p?.at === "string") &&
          Array.isArray(x.trend) && x.trend.length === points.length &&
          x.trend.every((n:unknown) => typeof n === "number" && Number.isSafeInteger(n) && n >= 0) &&
          x.trend.reduce((a:number,b:number) => a+b, 0) === x.count) {
        const prior = window?.measures?.[0]?.before;
        if (Array.isArray(prior) && prior.length === points.length &&
            prior.every(p => typeof p?.at === "string" && Number.isFinite(p.value)) &&
            Array.isArray(x.before) && x.before.length === points.length &&
            x.before.every((n:unknown) => typeof n === "number" && Number.isSafeInteger(n) && n >= 0)) {
          comparisons.set(id, prior.map((p,j) => ({ at:p.at, value:x.before[j] })));
        }
        trends.set(id, points.map((p,j) => ({ at:p.at, value:x.trend[j] || (p.value == null ? null : 0) })));
      }
      return [{id,label:x.label,note:String(x.count),off:["pagesnext","pagesfirst",...(trends.has(id) ? [] : ["drill"])]}];
    });
    if (dimension==="pages" && Number.isSafeInteger(window.pageTotal) && window.pageTotal > 100 && window.pageTotal<=250000) {
      const start=window.pageStart??0;
      if(!Number.isSafeInteger(start) || start<0 || start>=window.pageTotal || start%99!==0)return [];
      pageStart=start;
      const next=window.nextPages;
      if (valid(next) && next.startsWith(period+"."+(start+99)+".") && start+99<window.pageTotal)pageNext=next;
      if (pageNext || pageStart) {
        const summary=rows.at(-1);
        if(summary?.label==="Other pages" && !pageStart){
          // The aggregate stays a chart. Use its card for the first continuation.
          const history=trends.get(summary.id);
          if(history)trends.set(":ranks",history);
          trends.delete(summary.id);
          summary.id=":ranks";
          summary.off=[...(!history?["drill"]:[]),"pagesfirst"];
        }else if(rows.length<100){
          rows.push({id:":ranks",label:"Page rankings",note:(pageStart+1)+"–"+(pageStart+rows.length)+" of "+window.pageTotal,off:["drill",...(!pageNext?["pagesnext"]:[]),...(!pageStart?["pagesfirst"]:[])]});
        }
      }
    }
    return rows;
  };
  let category = "",
    selection = "",
    revision = "",
    pending = "";
  let inputs: Record<string, string> = {};
  const groups = new Map<string, Item[]>();
  let choosing = false;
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
      const audience = at === "audience";
      if (does === "drill" && audience && item) {
        const row = state.items?.find(x => x.id === item), points = trends.get(item);
        if (!row || !points) return;
        const category = model.dimensions.find(d => d.id === dimension)!.label;
        const range: Record<string,string> = {day:"24 hours", week:"7 days",month:"30 days",quarter:"90 days","twelve-months":"12 months"};
        const before = comparisons.get(item);
        const series = [{id:dimension, label:row.label, points, before}];
        const counters = [{id:dimension, label:category, value:Number(row.note), before:before?.reduce((n,p)=>n+p.value,0)}];
        core.show({items:[], facts:{...state.facts,category,result:row.label,range:range[period]!},pieces:{figures:{period,periods:[{id:period,counters,series}]}}});
        core.go("trend");
        return;
      }
      if (does === "breakdowns" && at === "trend") {
        core.show({items:ranked(),pieces:{figures:figures({windows:rankings},period)}});
        core.go("audience",undefined,{metric,dimension});
        return;
      }
      if (does === "selectCounter" && audience && values.counter) {
        does = "selectMetric";
        values = {metric:values.counter};
      }
      if (does === "selectDimension" && audience && model.dimensions.some(d => d.id === values.dimension)) {
        dimension = values.dimension!;
        core.show({items:ranked()});
        core.go(at,undefined,{metric,dimension});
        return;
      }
      if (does === "selectPeriod" && (at === "statistics" || audience)) {
        const current = state.pieces?.figures as { periods?: { id: string }[] } | undefined;
        if (values.period && current?.periods?.some((p) => p.id === values.period)) {
          period = values.period;
          core.show({ pieces: { figures: { ...current, period } }, ...(audience ? {items:ranked()} : {}) });
        }
        return;
      }
      if (does === "prepare" && (at === "edit" || at === "value" || at === "domain") && pending) {
        const { entry = "", field = "" } = values;
        if (
          at === "edit"
            ? !/^[A-Za-z][A-Za-z0-9_]{0,63}$/.test(field) || field.endsWith("Ref") || !/^[a-zA-Z0-9:/_.-]{1,128}$/.test(entry)
            : at === "domain" ? entry.length>128 || !/^(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$/.test(entry)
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
      let rankingCursor="";
      let page: Page;
      let section = category,
        detail = selection;
      if (does === "choose" && at === "section" && item && state.items?.some((x) => x.id === item)) {
        const group = groups.get(item);
        if (group) {
          choosing = true;
          core.show({items:group, facts:{...state.facts, category:"Choose a reason"}});
          core.go("section");
          return;
        }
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
          core.go(editor ? (editor.pair ? "edit" : editor.kind === "domain" ? "domain" : "value") : "review");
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
        anchor = more = "";
        section = item;
        detail = "";
      } else if (at === "section" && !selection && model.sections.some(s=>s.id===category && s.detail) && ((does==="older" && more) || (does==="newest" && anchor))) {
        anchor=does==="older" ? more : "";
        page="section";
      } else if (does === "choose" && at === "section" && detail !== selection) page = "section";
      else if (does === "parent" && at === "section") {
        page = detail ? "section" : "details";
        if (!choosing) detail = "";
      } else if (does === "cancel" && (at === "review" || at === "edit" || at === "value" || at === "domain")) page = "section";
      else if (does === "apply" && at === "review" && pending && revision) page = "details";
      else if ((does === "measure" && at === "details") || (does === "health" && audience)) {
        page = "statistics";
        selected = model.metrics[0]!.id;
      } else if (does === "audience" && at === "statistics") {
        page = "statistics";
        selected = model.audience[0]!.id;
      } else if (audience && dimension==="pages" && item===":ranks" && state.items?.some(x=>x.id===item) &&
        ((does==="pagesnext" && pageNext) || (does==="pagesfirst" && pageStart))) {
        rankingCursor=does==="pagesnext"?pageNext:"";
        page="statistics";
      } else if (does === "reload" && audience) page = "statistics";
      else if (does === "record" && (at === "statistics" || audience)) page = "details";
      else if (does === "reload" && (at === "inventory" || at === "details" || at === "statistics" || at === "section")) page = at;
      else if (does === "selectMetric" && (at === "statistics" || audience) && (audience ? model.audience : model.metrics).some((m) => m.id === values.metric)) {
        page = "statistics";
        selected = values.metric!;
      } else return;

      await core.run(async ({ live }) => {
        choosing = false;
        groups.clear();
        rankings = null;
        trends.clear(); comparisons.clear();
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
        if(page==="section" && !detail && anchor && model.sections.some(s=>s.id===section && s.detail)) args.after=anchor;
        if (page === "statistics") args.metric = selected;
        if(rankingCursor)args.after=rankingCursor;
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
            more = !detail && spec.detail && valid(row.next) ? row.next : "";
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
                  items.push({ id: "fact." + key, label, note, off: ["choose", "older", "newest"] });
                  continue;
                }
                if (items.some((x) => x.id === key) || commands.has(key)) return fail("failed");
                const button = kind === "links" ? "Visit" : !detail && spec.detail ? "Inspect" : "Review";
                const option = { id: key, label, note, off: ["older", "newest"], says: { choose: button } };
                if (kind === "links") links.set(key, note);
                else commands.set(key, option);
                const group = detail && kind === "records" && spec.groups?.find(g => key.startsWith(g.id + "."));
                if (group) {
                  const id = ":group." + group.id;
                  if (!groups.has(id)) {
                    groups.set(id, []);
                    items.push({...option, id, label:group.label, note:"Choose a reason before confirming.", says:{choose:"Choose"}});
                  }
                  groups.get(id)!.push(option);
                } else items.push(option);
              }
            }
            if (spec.detail && !detail && (more || anchor)) {
              items.push({
                id: ":pages",
                label: spec.label,
                says: spec.oldestFirst ? { older: "Newer", newest: "Oldest" } : { older: "Older", newest: "Newest" },
                off: ["choose", ...(!more ? ["older"] : []), ...(!anchor ? ["newest"] : [])],
              });
            }
          }
          if (page === "statistics" && model.audience.some(m => m.id === selected)) {
            rankings = (row.summary as {windows?:unknown})?.windows;
            items.push(...ranked());
            if(rankingCursor && !pageStart)facts.coverage=(facts.coverage??"")+" Rankings changed. Showing the first page.";
          }
          core.show({ facts, items, pieces: page === "statistics" ? { figures: figures(row.summary, period) } : {} });
        }
        scope = accountId;
        id = target;
        after = cursor;
        metric = selected;
        if (page === "statistics" && model.audience.some(m => m.id === selected)) core.go("audience",undefined,{metric,dimension});
        else core.go(page, undefined, { metric });
      });
    },
    "load",
  );
}
