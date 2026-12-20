// Read one authorized page at a time. Keep no record cache across reads.
import type { generatedRuntime } from "./load-generated";
import type { ApiPort } from "../ports";
import type { Item } from "../state";
import type { Flow } from "./flow";
import type { FlowOptions } from "./home";
import { connections, proposal, type Registration } from "./registration";
import type { Route } from "memql:routes";
import models from "../builtin/apps.json";

import {buyerFacts, displaySeries, overviewRows, periods, previousRank, rankValue, reportFacts, reportFigures as figures, windowOf, type ReportPreference} from "./statistics";

type Model = (typeof models)[number];
type Page = "inventory" | "details" | "section" | "statistics" | "report";
const valid = (v: unknown): v is string => typeof v === "string" && /^[A-Za-z0-9_.-]{1,128}$/.test(v);

export function generatedFlow(
  { makeFlow, actionValues, textProblem, searchCursor, accountIdOf, systemClock }: typeof generatedRuntime,
  route: Route,
  api: ApiPort,
  ends: { ownHost?: string; leave?(address: string): void; openHome(): void; signOut(): unknown },
  options: FlowOptions & {reports?:ReportPreference;pilot?:import("./measurement").Pilot} = {},
): Flow {
  const match = models.find(m => m.path === route.path && m.screen === route.screen && m.inventory === route.inventory);
  // A stale module must never run a different app on the same path.
  if (!match) return makeFlow(options.clock ?? systemClock, "problem", ["problem"], async (_, action) => {
    if (action === "home" || action === "load") ends.openHome();
  });
  const model: Model = match;
  const pilot=options.pilot;
  const report = model.report;
  const format=options.reports?.format, language=format?.language;
  let registration: Registration | undefined;
  let product="", storeMetric="", buyers=false;
  const productKeys=new Map<string,string>();
  let placements:string[] = [], placement = "", reportMetric = report.metrics[0]!.id, rank = report.ranks[0]!.id;
  let anchor = "", more = "", search = "", stage = "";
  const clock = options.clock ?? systemClock;
  let source = "live", livePeriod = "week";
  let period = "week", overview = "list", line = "", continuation = "";
  let healthMetric = model.metrics[0]!.id, visitorMetric = model.audience[0]!.id;
  let records: Item[] = [];
  let filter = "all";
  let stopped = false, cancelRefresh = () => {};
  const schedule = (watch = false) => {
    cancelRefresh();
    if (stopped || source === "history") return;
    cancelRefresh = clock.after(watch ? 15000 : period==="day" ? 300000 : 900000,()=>{
      if (stopped) return;
      if (options.reports && !options.reports.visible()) {
        if (!options.reports.whenVisible) return schedule(watch);
        cancelRefresh = options.reports.whenVisible(() => {
          cancelRefresh();
          if (!stopped) void flow.act("reload");
        });
        return;
      }
      void flow.act("reload");
    });
  };
  let dimension = model.dimensions[0]!.id;
  let rankings: unknown = null;
  const trends = new Map<string, { at:string; value:number|null }[]>();
  const comparisons = new Map<string, { at:string; value:number }[]>();
  let pageNext = "", pageStart = 0;
  const ranked = (kind=dimension): Item[] => {
    pageNext = "";
    pageStart = 0;
    trends.clear(); comparisons.clear();
    if (!Array.isArray(rankings)) return [];
    const window = windowOf(rankings,period);
    const data = window?.ranks?.[kind], points = window?.measures?.[0]?.points;
    if (!Array.isArray(data) || data.length > 100) return [];
    const rows:Item[] = data.flatMap((x,i) => {
      if (typeof x?.label !== "string" || x.label.length > 100 || !Number.isSafeInteger(x.count) || x.count <= 0) return [];
      const id = String(i+1);
      if (Array.isArray(points) && points.length <= 90 && points.every(p => typeof p?.at === "string") &&
          Array.isArray(x.trend) && x.trend.length === points.length &&
          x.trend.every((n:unknown) => typeof n === "number" && Number.isSafeInteger(n) && n >= 0) &&
          x.trend.reduce((a:number,b:number) => a+b, 0) === x.count) {
        const prior = previousRank(window,x);
        if (prior) comparisons.set(id,prior);
        trends.set(id, points.map((p,j) => ({ at:p.at, value:x.trend[j] || (p.value == null ? null : 0) })));
      }
      const earlier=comparisons.get(id)?.reduce((n,p)=>n+p.value,0);
      const unit=kind==="pages" ? "views" : kind==="sources" ? "visits" : "visitors";
      const marks=[x.count===1 ? unit.slice(0,-1) : unit];
      if (earlier !== undefined) marks.push("Previously "+earlier.toLocaleString(language??"en"));
      return [{id,label:x.label,note:language?x.count.toLocaleString(language):String(x.count),marks,off:["pagesnext","pagesfirst",...(trends.has(id) ? [] : ["drill"])]}];
    });
    const paging=kind==="page-visitors" ? window.visitorPages : window;
    if ((kind==="pages" || kind==="page-visitors") && Number.isSafeInteger(paging?.pageTotal) && paging.pageTotal > 100 && paging.pageTotal<=250000) {
      const start=paging.pageStart??0;
      if(!Number.isSafeInteger(start) || start<0 || start>=paging.pageTotal || start%99!==0)return [];
      pageStart=start;
      const next=paging.nextPages;
      if (valid(next) && next.startsWith((kind==="page-visitors"?"visitors.":"")+period+"."+(start+99)+".") && start+99<paging.pageTotal)pageNext=next;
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
          rows.push({id:":ranks",label:"Page rankings",note:(pageStart+1)+"–"+(pageStart+rows.length)+" of "+paging.pageTotal,off:["drill",...(!pageNext?["pagesnext"]:[]),...(!pageStart?["pagesfirst"]:[])]});
        }
      }
    }
    return rows;
  };
  const breakdown = () => filter==="source-visitors" || filter==="countries";
  const inventoryRows = (): Item[] => {
    if (breakdown()) {
      // Rank indices and site IDs occupy separate namespaces, even if
      // their text matches. Never route a breakdown to a site action.
      return ranked(filter).map(r=>({...r,off:[...r.off??[],"inspect","traffic"]}));
    }
    const sites=overview==="list" ? records : overviewRows(records,rankings,period,overview,filter,language);
    return sites.map(r=>({...r,off:["drill"]}));
  };
  let category = "",
    selection = "",
    revision = "",
    pending = "";
  let inputs: Record<string, string> = {};
  const formFor = (operation: string) => model.forms.find(f => f.operations.includes(operation));
  let destinations: {id:string;label:string}[] = [];
  type Edit = {field:string; entry:string} | {field:string; remove:true};
  let edits:Edit[] = [];
  let removing = false;
  const groups = new Map<string, Item[]>();
  let choosing = false;
  const availableSections = new Set<string>();
  let related: { section: string; selection: string } | undefined;
  let returnTo: { section: string; selection: string; anchor: string } | undefined;
  let subject = "";
  const commands = new Map<string, Item>();
  const links = new Map<string, string>();
  let id = "",
    after = "",
    next = "",
    scope = "",
    metric = model.metrics[0]!.id;
  const flow:Flow = makeFlow(
    clock,
    "loading",
    ["loading"],
    async (core, does, values, item) => {
      const state = core.state();
      // A rank number can identify a different source after a fresh read.
      // Reopen only an unambiguous match on the same period and page.
      const refreshTrend = state.step==="trend" && does==="reload";
      const previousPeriod = period, previousPage = pageStart;
      if (refreshTrend) does="breakdowns";
      const backToOverview = state.step==="trend" && does==="breakdowns" && !id;
      const at = backToOverview ? "inventory" : state.step;
      if (backToOverview) does="reload";
      if (does === "home" && at !== "loading") { cancelRefresh(); return ends.openHome(); }
      const accountReport = at === "inventory" && overview !== "list";
      // A trend can stay open across account or grant changes. Return via
      // the same scoped read as Refresh, retaining only the offered cursor.
      const returning = at === "trend" && does === "breakdowns";
      const audience = at === "audience" || returning;
      if (returning) does = "reload";
      if ((at === "report" || at === "reportdetail") && does === "selectCounter") {
        does = "reportMetric";
        values = {metric:values.counter ?? ""};
      }
      if (at === "inventory" && does === "filterSites" && ["all","measured","source-visitors","countries"].includes(values.filter ?? "")) {
        filter=values.filter!;
        if (!accountReport && filter!=="all") {
          does="selectOverview";
          values={overview:model.audience[0]!.id};
        } else {
          core.show({items:inventoryRows()});
          return core.go(at,undefined,{overview,filter});
        }
      }
      const showTrend = (row: Item | undefined) => {
        const facts = core.state().facts;
        const points = row && trends.get(row.id);
        if (!row || !points) return;
        const kind = audience ? dimension : filter;
        const category = model.dimensions.find(d => d.id === kind)!.label;
        const range: Record<string,string> = {day:"24 hours", week:"7 days",month:"30 days",quarter:"90 days","twelve-months":"12 months"};
        const before = comparisons.get(row.id);
        const series = displaySeries([{id:kind, label:row.label, points, before}],format);
        // ranked already checked the sum against the source count. Never
        // turn the localized row label back into a number.
        const value = points.reduce((sum, point) => sum + (point.value ?? 0), 0);
        const counters = [{id:kind, label:category, value, before:before?.reduce((n,p)=>n+p.value,0)}];
        core.show({items:[], facts:{...facts,category,result:row.label,range:facts?.range ?? range[period]!,comparison:before ? facts?.comparison ?? "" : "No comparable prior observations for this selection."},pieces:{figures:{...(language?{language}:{}),period,periods:[{id:period,counters,series}]}}});
        core.go("trend");
        schedule();
        return true;
      };
      if (does === "drill" && (audience || (accountReport && breakdown())) && item) {
        showTrend(state.items?.find(x=>x.id===item));
        return;
      }
      let requestedLine = "";
      if (does === "selectCounter" && (audience || at==="statistics" || accountReport) && values.counter) {
        if (accountReport) {
          does = "selectOverview";
          values = {overview:values.counter};
        } else {
          requestedLine = values.counter;
          does = "selectMetric";
          values = {metric:at==="statistics" && ["p95","median"].includes(requestedLine) ? "latency" : requestedLine};
        }
      }
      if (does === "selectDimension" && source === "live" && audience && model.dimensions.some(d => d.id === values.dimension)) {
        dimension = values.dimension!;
        core.show({items:ranked()});
        core.go(at,undefined,{metric,dimension,source});
        return;
      }
      if (does === "selectPeriod" && (at === "statistics" || audience || accountReport)) {
        const current = state.pieces?.figures as { periods?: { id: string }[] } | undefined;
        if (values.period && periods.includes(values.period) && current?.periods?.some((p) => p.id === values.period)) {
          period = values.period;
          try { if (source === "live") options.reports?.remember(period); } catch { /* Tab-only preferences still work. */ }
          schedule();
          core.show({facts:{...state.facts,...reportFacts(rankings,period,source === "history","UTC","",format)},pieces:{figures:{...current,period}},
            ...(audience ? {items:ranked()} : accountReport ? {items:inventoryRows()} : {})});
        }
        return;
      }
      if (at === "edit" && does === "settingMode" && (values.mode === "set" || values.mode === "remove")) {
        removing = values.mode === "remove";
        core.show({off:removing ? ["field.entry"] : [],heldFields:removing ? ["entry"] : []});
        core.go("edit",undefined,{mode:values.mode,field:values.field??"",entry:""});
        return;
      }
      if (at === "review" && does === "another" && pending && edits.length && edits.length < 8) {
        removing = false;
        core.show({off:[],heldFields:[]});
        core.go("edit",undefined,{mode:"set",field:"",entry:""});
        return;
      }
      const showForm = (form: Model["forms"][number]) => {
        const heldFields = [...new Set(model.forms.flatMap(f => f.fields.map(field => field.id)))].filter(id => !form.fields.some(f => f.id === id));
        const draft = Object.fromEntries(form.fields.map(f => [f.id, inputs[f.argument] ?? ""]));
        core.show({off: heldFields.map(id => "field." + id), heldFields});
        core.go("form", undefined, draft);
      };
      const active = formFor(pending);
      if(does==="cancel" && pending)pilot?.cancel();
      if(does==="revise"&&at==="review")pilot?.back();
      if (active && at === "review" && does === "revise") return showForm(active);
      if (active && at === "form" && does === "prepare") {
        const checked = actionValues(active, values);
        if (!checked) return core.go(at, {id: "invalid"}, values);
        inputs = checked;
        const input = active.fields.map(f => f.label + "\n" + inputs[f.argument]).join("\n\n");
        core.show({facts: {...state.facts, input}, heldFields: [], off: ["another"]});
        return core.go("review", undefined, {});
      }
      if (does === "prepare" && (at === "edit" || at === "value") && pending) {
        const { entry = "", field = "" } = values;
        if (at === "edit"
          ? textProblem("settingName", field) || edits.some(e=>e.field===field) || edits.length>=8 ||
            (!removing && textProblem("publicValue", entry)) || (removing && (entry || values.mode!=="remove"))
          : !destinations.some(o=>o.id===entry)) {
          pilot?.invalid(!field||(!removing&&!entry));
          core.go(at, { id: "invalid" }, values);
          return;
        }
        if (at === "edit") {
          edits.push(removing ? {field,remove:true} : {field,entry});
          inputs = edits.length===1 && !removing ? {field,entry} : {edits:JSON.stringify(edits)};
        } else inputs = {entry};
        pilot?.ready();
        const input = edits.length ? edits.map(e=>"remove" in e ? "Remove " + e.field : e.field + " = " + e.entry).join(" · ") : destinations.find(o=>o.id===entry)!.label;
        core.show({ facts: { ...state.facts, input },heldFields:[],off:edits.length && edits.length < 8 ? ["revise"] : ["another","revise"] });
        core.go("review",undefined,{});
        return;
      }
      let rankingCursor="";
      let page: Page;
      let section = category,
        detail = selection;
      if (does === "choose" && at === "section" && item === ":related" && related && state.items?.some(x=>x.id===item)) {
        returnTo = {section:category, selection, anchor};
        section = related.section;
        detail = related.selection;
        anchor = "";
      } else if (does === "choose" && at === "section" && item && state.items?.some((x) => x.id === item)) {
        const group = groups.get(item);
        if (group) {
          choosing = true;
          const items = subject ? [{id:":subject",label:"Selected record",note:subject,off:["choose","older","newest"]},...group] : group;
          core.show({items, facts:{...state.facts, category:"Choose a reason"}});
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
          const form = formFor(item);
          if (form && !form.sections.includes(category)) return;
          const editor = model.editors.find(x => x.id === item);
          const choosingStore = editor && !editor.pair;
          if (choosingStore && !destinations.length) return;
          cancelRefresh();
          // A closed list of public tasks, independent of the provider label.
          // Do not pass selected identifiers, store choices, private operations
          // or form data into the pilot.
          if(category==="release"&&["promote","pause","resume"].includes(item))pilot?.begin("website.release");
          else if(category==="settings"&&["open","close","configure","configureTest"].includes(item))pilot?.begin("website.settings");
          else pilot?.leave();
          pending = item;
          inputs = {};
          edits = [];
          removing = false;
          core.show({ options:choosingStore ? {entry:destinations} : {}, facts: { hostname: state.facts?.hostname ?? "", ...(subject ? {subject} : {}), change: action.label, effect: action.note ?? "" }, items: [], off:["another","revise"], heldFields:[] });
          if (form) return showForm(form);
          core.go(editor ? (editor.pair ? "edit" : "value") : "review",undefined,editor?.pair ? {mode:"set",field:"",entry:""} : {});
          return;
        }
      }
      let target = id,
        cursor = after,
        selected = metric;
      // Account-level registration uses the inventory scope, even when
      // there is no website. It is never a website change operation.
      const registering = (at === "inventory" && does === "register" && !state.off?.includes("register")) ||
        (at === "repository" && (does === "prepare" || does === "cancel")) ||
        (at === "review" && registration && ["revise","apply","cancel"].includes(does));
      const draft = at === "repository" && does === "prepare" ? proposal(state, values, textProblem) : registration;
      if (registering) {
        if (does === "prepare" && !draft) return core.go(at, {id:"invalid"});
        page = "inventory";
      } else if (does === "load" && (at === "loading" || at === "problem")) {
        page = "inventory";
        target = cursor = "";
        overview = "list";
        filter = "all";
        try {
          const saved = options.reports?.period();
          if (saved && periods.includes(saved)) period = saved;
        } catch { /* Storage may be blocked. */ }
        selected = model.metrics[0]!.id;
      } else if (does === "selectOverview" && at==="inventory" && model.overview.some(m=>m.id===values.overview)) {
        overview=values.overview!;
        if (overview==="list") filter="all";
        page="inventory";
      } else if (does === "traffic" && at==="inventory" && !breakdown() && item && state.items?.some(x=>x.id===item)) {
        page="statistics";
        selected=overview==="list" ? visitorMetric : overview;
        target=item;
      } else if (does === "inspect" && at === "inventory" && !breakdown() && item && state.items?.some((x) => x.id === item)) {
        page = "details";
        target = item;
      } else if (does === "report" && at === "details" && placements.length && !state.off?.includes("report")) {
        product="";buyers=false;
        placement = placements[0]!;
        reportMetric = report.metrics[0]!.id;
        rank = report.ranks[0]!.id;
        page = "report";
      } else if(at==="report" && does==="reportbuyers") {
        buyers=true;
        page="report";
      } else if(at==="reportbuyers"){
        if(does==="reportback")buyers=false;
        else if(does==="reportPeriod" && report.periods.some(r=>r.id===values.interval)){
          period=values.interval!;
          try{options.reports?.remember(period);}catch{ /* Optional preference. */ }
        }else if(does!=="reload")return;
        page="report";
      } else if(at==="report" && does==="reportdetail") {
        const key=item && productKeys.get(item);
        if(!key || !state.items?.some(row=>row.id===item)) return;
        product=key;
        storeMetric=reportMetric;
        reportMetric=report.detailMetrics.includes(storeMetric)?storeMetric:report.detailMetrics[0]!;
        page="report";
      } else if(at==="reportdetail"){
        if(does==="reportback"){product="";reportMetric=storeMetric;}
        else if(does==="reportMetric" && values.metric && report.detailMetrics.includes(values.metric)) reportMetric=values.metric;
        else if(does!=="reload")return;
        page="report";
      } else if (at==="report" && does==="record") {
        page="details";
      } else if (at==="report") {
        if (does==="reportPlacement" && values.placement && placements.includes(values.placement)) placement=values.placement;
        else if (does==="reportMetric" && report.metrics.some(m=>m.id===values.metric)) reportMetric=values.metric!;
        else if (does==="reportRank" && report.ranks.some(r=>r.id===values.rank)) rank=values.rank!;
        else if (does==="reportPeriod" && report.periods.some(r=>r.id===values.interval)) {
          period=values.interval!;
          try { options.reports?.remember(period); } catch { /* Keep tab choice. */ }
        } else if (does!=="reload") return;
        page="report";
      } else if (does === "next" && at === "inventory" && next) {
        page = "inventory";
        cursor = next;
      } else if (does === "first" && at === "inventory" && after) {
        page = "inventory";
        cursor = "";
      } else if (does === "list" && (at === "details" || at === "statistics")) {
        page = "inventory";
        target = "";
      } else if (does === "place" && at === "repository" && !state.off?.includes("place")) {
        page = "section";
        stage = search = anchor = more = detail = "";
        section = target = model.placement.section;
      } else if (does === "explore" && at === "details" && item && state.items?.some((x) => x.id === item)) {
        page = "section";
        stage = search = anchor = more = "";
        section = item;
        detail = "";
      } else if (at === "section" && !selection && does === "selectStage" && stage &&
          model.sections.find(s=>s.id===category)?.stages?.some(s=>s.id===values.stage)) {
        stage = values.stage!;
        anchor = more = "";
        page = "section";
      } else if (at === "section" && !selection && (does === "search" || does === "clear")
          && model.sections.some(s=>s.id===category && s.search)) {
        const term = does === "search" ? values.search ?? "" : "";
        if (textProblem("search",term)) return;
        search = term.trim();
        anchor = more = "";
        page = "section";
      } else if (at === "section" && !selection && model.sections.some(s=>s.id===category && s.detail) && ((does==="older" && more) || (does==="newest" && anchor))) {
        anchor=does==="older" ? more : "";
        page="section";
      } else if (does === "choose" && at === "section" && (detail !== selection || section !== category)) page = "section";
      else if (does === "parent" && at === "section") {
        page = detail ? "section" : category === model.placement.section ? "inventory" : "details";
        if (page === "inventory") target = "";
        if (!choosing && returnTo) {
          section = returnTo.section;
          detail = returnTo.selection;
          anchor = returnTo.anchor;
          returnTo = undefined;
        } else if (!choosing) detail = "";
      } else if (does === "cancel" && (at === "review" || at === "edit" || at === "value" || at === "form")) page = "section";
      else if (does === "apply" && at === "review" && pending && revision) page = category === model.placement.section ? "section" : "details";
      else if ((does === "measure" && at === "details") || (does === "health" && audience && !state.off?.includes("health"))) {
        page = "statistics";
        selected = state.off?.includes("health") ? visitorMetric : healthMetric;
      } else if (does === "audience" && at === "statistics") {
        page = "statistics";
        selected = visitorMetric;
      } else if (audience && (dimension==="pages" || dimension==="page-visitors") && item===":ranks" && state.items?.some(x=>x.id===item) &&
        ((does==="pagesnext" && pageNext) || (does==="pagesfirst" && pageStart))) {
        rankingCursor=does==="pagesnext"?pageNext:"";
        page="statistics";
      } else if (does === "selectSource" && (audience || at === "statistics") &&
                 !state.off?.includes("field.source") && (values.source === "live" || values.source === "history") && values.source !== source) {
        page = "statistics";
        source = values.source;
        if (source === "history") {
          livePeriod = period;
          period = "week";
        } else period = livePeriod;
      } else if (does === "reload" && audience) page = "statistics";
      else if (does === "record" && (at === "statistics" || audience)) page = "details";
      else if (does === "reload" && (at === "inventory" || at === "details" || at === "statistics" || at === "section")) page = at;
      else if (does === "selectMetric" && (at === "statistics" || audience) && (audience ? model.audience : model.metrics).some((m) => m.id === values.metric)) {
        page = "statistics";
        selected = values.metric!;
      } else return;

      await core.run(async ({ live }) => {
        registration = undefined;
        if (does !== "apply") inputs = {};
        cancelRefresh();
        if (page !== "statistics" && source === "history") {
          source = "live";
          period = livePeriod;
        }
        if (page==="statistics" && does==="reload") requestedLine=line;
        if (audience && (does==="reload" || does==="selectMetric") && pageStart) rankingCursor=continuation;
        continuation=rankingCursor;
        records=[];
        choosing = false;
        groups.clear();
        related = undefined;
        subject = "";
        if (page !== "section") {
          stage = search = "";
          availableSections.clear();
          returnTo = undefined;
        }
        productKeys.clear();
        rankings = null;
        trends.clear(); comparisons.clear();
        edits = [];
        removing = false;
        destinations=[];
        core.show({ facts: {}, items: [], pieces: {}, options: {}, off: [],heldFields:[] });
        core.go("loading",undefined,{});
        const fail = (kind: string) => {
          if(kind==="refused"||kind==="signedOut")pilot?.disable();else pilot?.leave();
          inputs = {};
          pending = revision = "";
          stage = search = anchor = more = "";
          returnTo = undefined;
          id = next = after = scope = "";
          if (kind === "signedOut") {
            void ends.signOut();
            return;
          }
          core.go("problem", { id: kind === "refused" ? "refused" : kind === "unreachable" ? "unreachable" : "server" });
        };
        const mine = await api.call("myAccounts");
        if (!live() || stopped) return;
        if (mine.kind !== "rows" || mine.rows.length !== 1) return fail(mine.kind);
        const accountId = accountIdOf(mine.rows);
        if (!valid(accountId) || (does !== "load" && accountId !== scope)) return fail("refused");
        const placing = page === "section" && section === model.placement.section;
        if (placing || (registering && does !== "cancel") || (active && does === "apply")) {
          const accounts = mine.rows[0]?.accounts;
          if (!Array.isArray(accounts) || !accounts.some(a => a?.accountId === accountId)) return fail("refused");
        }
        if (registering && does !== "cancel") {
          const { operation, public: publicLabel, title, effect, defaultBranch } = model.registration;
          const asking = does === "register" || does === "revise";
          const request: Record<string, string> = { accountId };
          if (!asking) {
            if (!draft) return fail("refused");
            Object.assign(request, draft.args);
            if (does === "apply") request.revision = draft.revision;
          }
          const answer = await api.call(operation, request);
          if (!live() || stopped) return;
          if (answer.kind !== "rows" || answer.rows.length !== 1) return fail(answer.kind);
          const reply = answer.rows[0]!;
          if (asking) {
            const connection = connections(reply.connections, publicLabel);
            const fields = draft?.args;
            if (!connection || (draft && !connection.some(c => c.id === (fields?.connection ?? "") && c.label === draft.label)))
              return fail("refused");
            const recent = reply.recent ?? [];
            if (!Array.isArray(recent) || recent.length > 5 || recent.some(r => !valid(r?.id) || typeof r.automatic !== "boolean"))
              return fail("refused");
            core.show({ off: reply.canPlace === true ? [] : ["place"], options: { connection }, facts: { account: accountId },
              items: recent.map(r => ({id: r.id, label: r.id, note: r.automatic ? "Automatic builds on" : "Automatic builds off"})) });
            return core.go("repository", undefined, { package: fields?.packageId ?? "", url: fields?.repoUrl ?? "",
              branch: fields?.repoRef ?? "", connection: fields?.connection ?? "" });
          }
          if (!draft || reply.packageId !== draft.args.packageId) return fail("refused");
          if (does === "prepare") {
            const { packageId, repoUrl, repoRef } = draft.args;
            if (reply.repoUrl !== repoUrl || reply.repoRef !== (repoRef ?? "") || reply.connectionLabel !== draft.label ||
                typeof reply.revision !== "string" || !/^[a-f0-9]{64}$/.test(reply.revision)) return fail("refused");
            registration = { ...draft, revision: reply.revision };
            core.show({ facts: { account: accountId, repository: repoUrl + " · " + (repoRef || defaultBranch),
              connection: draft.label, change: title + " · " + packageId, effect }, off: ["another"] });
            return core.go("review", undefined, {});
          }
          if (reply.status !== "active") return fail("failed");
        }
        const args: Record<string, string> = { accountId };
        if (page !== "inventory" && !placing) args.siteId = target;
        if (page === "inventory" && cursor) args.after = cursor;
        if (page === "inventory" && overview !== "list") args.metric = overview;
        if (page === "section" && !detail && search) args.searchKey = search;
        if (page === "section" && !detail && stage && stage !== "all") args.stage = stage;
        if(page==="section" && !detail && anchor && model.sections.some(s=>s.id===section && s.detail)) args.after=anchor;
        if (page === "statistics") args.metric = source === "history" ? "history-" + selected : selected;
        if(rankingCursor)args.after=rankingCursor;
        const part = { ...args, ...(placing ? {} : { section }), ...(detail ? { selection: detail } : {}) };
        if (does === "apply" && !registering) {
          const operation = pending;
          pending = "";
          // Generate the pass only on confirmation. The API and any transport
          // diagnostics see only the verifier. Never retry an uncertain issue.
          let code = "";
          if (section === "siteAccess" && (operation === "issueAccess" || operation === "rotateAccess")) {
            const hex = (bytes: Uint8Array) => Array.from(bytes, b => b.toString(16).padStart(2,"0")).join("");
            try {
              code = hex(crypto.getRandomValues(new Uint8Array(32)));
              inputs.passDigestKey = hex(new Uint8Array(await crypto.subtle.digest("SHA-256", new TextEncoder().encode(code))));
            } catch { return fail("refused"); }
            if (!live() || stopped) return;
          }
          const change = await api.call(placing ? model.placement.operation : model.change, { ...part, operation, revision, ...inputs });
          if (!live()) return;
          if (change.kind !== "rows" || change.rows.length !== 1 || change.rows[0]?.id !== target || change.rows[0]?.applied !== operation)
            return fail(change.kind);
          const download = model.downloads?.find(d => d.operation === operation && d.section === section);
          if (download) {
            const data = change.rows[0].document;
            if (stopped || typeof data !== "string" || data.length > 4194304) return fail("failed");
            try {
              if (JSON.parse(data)?.format !== download.format) return fail("failed");
              const a = document.createElement("a");
              a.href = URL.createObjectURL(new Blob([data], {type:"application/json"}));
              a.download = download.file;
              try { a.click(); } finally { setTimeout(() => URL.revokeObjectURL(a.href), 1000); }
            } catch { return fail("failed"); }
          }
          pilot?.finish();
          if (code) {
            inputs = {}; revision = ""; commands.clear(); links.clear();
            selection = ""; anchor = more = "";
            core.show({facts:{hostname:target,category:"Access codes"},off:["field.search","search","clear","field.stage"],
              items:[{id:"fact.code",label:"Copy this code now. It appears only once.",note:code,off:["choose","older","newest"]}]});
            return core.go("section",undefined,{});
          }
        }
        commands.clear();
        links.clear();
        inputs = {};
        pending = revision = "";
        const result = page==="report" ?
          await api.call(report.operation,{...args,placement,period,...(product?{product}:{})}) :
          await api.call(placing ? model.placement.operation : model[page], page === "section" ? part : args);
        if (!live()) return;
        if (result.kind !== "rows" || result.rows.length !== 1) return fail(result.kind);
        const row = result.rows[0]!;
        if (page==="report") {
          if (row.id!==target || row.placement!==placement || typeof row.domain!=="string" || !placements.includes(placement)) return fail("refused");
          const ready=row.state==="ready";
          const windows=(row.summary as {windows?:unknown})?.windows;
          const window=windowOf(windows,period);
          const zone=typeof row.zone==="string" ? row.zone : "";
          const facts:Record<string,string>={
            store:(row.development===true?"Development store · Test activity · ":"")+row.domain,
            placement:row.shared===true ? "Shared by production and sandbox" : report.placements.find(p=>p.id===placement)!.label,
            coverage:typeof row.coverage==="string" ? row.coverage : "No verified readings.",
          };
          const off:string[]=[];
          if (placements.length<2 || row.shared===true) off.push("field.placement");
          const items:Item[]=[];
          if (ready) {
            if (!zone || !window || !Array.isArray(window.measures) || !window.measures.some((m:{id?:string})=>m?.id===reportMetric)) return fail("failed");
            Object.assign(facts,reportFacts(windows,period,false,zone,reportMetric,format));
            if (!facts.range) return fail("failed");
            if (window.comparable===false) facts.comparison="Available history does not cover both periods.";
            facts.zone=zone+" · "+String(row.currency ?? "");
            facts.updated=String(row.updated ?? "");
            if(product){
              if(typeof window.product!=="string"||!window.product)return fail("failed");
              facts.selection=window.product;
            } else {
              if(window.product)return fail("failed");
              if(buyers)Object.assign(facts,buyerFacts(window,zone,format));
              if(!buyers&&typeof row.grouping==="string")facts.coverage+=" Products grouped by "+row.grouping.toLowerCase()+".";
              if(!buyers&&window.complete===false&&window.recorded)facts.coverage+=" Rankings reflect recorded dates only.";
            }
            const top=product||buyers?undefined:(window.complete===false?window.recorded:window.ranks)?.[rank];
            if (Array.isArray(top) && top.length<=100) {
              for (const entry of top) {
                if(typeof entry?.label!=="string"||!Number.isSafeInteger(entry.value)||typeof entry.unit!=="string")return fail("failed");
                const id=String(items.length+1);
                const enabled=typeof entry.key==="string" && /^[a-f0-9]{32}$/.test(entry.key);
                if(enabled)productKeys.set(id,entry.key);
                items.push({id,label:entry.label,note:rankValue(entry.value,entry.unit,language),...(!enabled?{off:["reportdetail"]}:{})});
              }
            }
          } else off.push("field.metric","field.rank","field.interval","collection.leaders");
          core.show({facts,items,off,pieces:ready&&!buyers ? {figures:figures(row.summary,period,reportMetric,format,zone)} : {}});
          core.go(product?"reportdetail":buyers?"reportbuyers":"report",undefined,{placement,interval:period,metric:reportMetric,rank});
          schedule();
          return;
        }
        const reporting=page==="statistics" || (page==="inventory" && overview!=="list");
        if (reporting) {
          rankings=(row.summary as {windows?:unknown})?.windows;
          if (Array.isArray(rankings) && !windowOf(rankings,period) && periods.includes(rankings[0]?.interval)) period=rankings[0].interval;
        }
        if (page === "inventory") {
          if (!Array.isArray(row.records) || row.records.length > 50) return fail("failed");
          const items: Item[] = [];
          for (const r of row.records) {
            if (!valid(r?.id) || typeof r.label !== "string" || items.some((x) => x.id === r.id)) return fail("failed");
            items.push({ id: r.id, label: r.label, note: typeof r.note === "string" ? r.note : "" });
          }
          next = valid(row.next) ? row.next : "";
          records=items;
          const facts=reportFacts(rankings,period,source === "history","UTC","",format);
          for (const key of ["coverage","updated"]) if (reporting && typeof row[key]==="string") facts[key]=row[key];
          core.show({facts, items:inventoryRows(),
            pieces:reporting ? {figures:figures(row.summary,period,"",format)} : {},
            off: [...(row.canRegister === true ? [] : ["register"]), ...(!next ? ["next"] : []), ...(!cursor ? ["first"] : [])] });
        } else {
          if (row.id !== target) return fail("refused");
          const facts: Record<string, string> = {};
          for (const key of page === "details" ? model.fields.map((f) => f.id) : ["hostname", "coverage", "updated"]) {
            const value = row[key];
            if (typeof value === "string" && value) facts[key] = value;
          }
          const items: Item[] = [];
          if (page === "details") {
            placements=report.placements.map(p=>p.id).filter(p=>Array.isArray(row.reportPlacements)&&row.reportPlacements.includes(p));
            for (const s of model.sections) if (s.id !== model.placement.section && Array.isArray(row.sections) && row.sections.includes(s.id)) {
              availableSections.add(s.id);
              items.push({ id: s.id, label: s.label });
            }
          } else if (page === "section") {
            const spec = model.sections.find((s) => s.id === section);
            if (!spec || row.section !== section || !valid(row.revision)) return fail("refused");
            const selectedStage = spec.stages?.find(s=>s.id===row.stage);
            if (!detail) {
              if (row.stage !== undefined && !selectedStage || stage && stage !== "all" && row.stage !== stage) return fail("refused");
              stage = selectedStage?.id ?? "";
            }
            more = !detail && spec.detail && typeof row.next === "string" && (search ? searchCursor(row.next) : valid(row.next)) ? row.next : "";
            category = section;
            selection = detail;
            revision = row.revision;
            const choices=row.choices ?? [];
            if (!Array.isArray(choices) || choices.length>100) return fail("failed");
            for (const option of choices) {
              if (!valid(option?.id) || typeof option.label!=="string" || !option.label.trim() ||
                  destinations.some(o=>o.id===option.id || o.label===option.label)) return fail("failed");
              destinations.push({id:option.id,label:option.label});
            }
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
            if (detail && typeof row.subject === "string") subject = row.subject;
            // Only a declared destination offered on the same record can
            // receive the key. Reopen it through the usual authorized read.
            if (detail && row.related && spec.relatedSection && availableSections.has(spec.relatedSection)) {
              const record = row.related as Partial<Item>;
              if (!valid(record.id) || typeof record.label !== "string" || typeof record.note !== "string") return fail("failed");
              related = {section:spec.relatedSection, selection:record.id};
              items.push({id:":related",label:record.label,note:record.note,off:["older","newest"],says:{choose:"Open"}});
            }
            if (spec.detail && !detail && (more || anchor)) {
              items.push({
                id: ":pages",
                label: spec.label,
                says: spec.priorityFirst ? { older: "Next", newest: "First" } :
                  spec.oldestFirst || selectedStage?.oldestFirst ? { older: "Newer", newest: "Oldest" } : { older: "Older", newest: "Newest" },
                off: ["choose", ...(!more ? ["older"] : []), ...(!anchor ? ["newest"] : [])],
              });
            }
          }
          if (page === "statistics" && model.audience.some(m => m.id === selected)) {
            visitorMetric=selected;
            items.push(...ranked());
            if(rankingCursor && !pageStart)facts.coverage=(facts.coverage??"")+" Rankings changed. Showing the first page.";
          }
          if (reporting) {
            if (model.metrics.some(m=>m.id===selected)) healthMetric=selected;
            line=selected==="latency" ? requestedLine==="median" ? "median" : "p95" : "";
            Object.assign(facts,reportFacts(rankings,period,source === "history","UTC","",format));
          }
          const off = source === "history" ? ["field.dimension","collection.rankings","reload"] :
            reporting && row.historyAllowed !== true ? ["field.source"] : [];
          if (page === "section") {
            if (detail || !stage) off.push("field.stage");
            if (detail || !model.sections.some(s=>s.id===section && s.search)) off.push("field.search","search","clear");
            else if (!search) off.push("clear");
          }
          if (page==="details" && !placements.length) off.push("report");
          if (row.healthAllowed === false) off.push("health");
          core.show({ facts, items, off, pieces: reporting ? {figures:figures(row.summary,period,line,format)} : {} });
        }
        scope = accountId;
        id = target;
        after = cursor;
        metric = selected;
        if (refreshTrend && period===previousPeriod && pageStart===previousPage && !stopped) {
          const matches=core.state().items?.filter(x=>x.label===state.facts?.result);
          if (matches?.length===1 && showTrend(matches[0])) return;
        }
        if (page === "statistics" && model.audience.some(m => m.id === selected)) core.go("audience",undefined,{metric,dimension,source});
        else if (page === "section") core.go(page, undefined, detail ? {} : stage ? {stage} : search ? {search} : {});
        else core.go(page, registering && does === "apply" ? {id:"registered"} : undefined, page==="inventory" ? {overview,filter} : page==="statistics" ? {metric,source} : {metric});
        if (reporting) schedule();
        else if (page === "section" && detail && row.watch === true && !pending) schedule(true);
      });
    },
    "load",
  );
  return {...flow,invalid(missing:boolean){pilot?.invalid(missing)},dispose(){ pilot?.leave();stopped=true; inputs={}; cancelRefresh(); }};
}
