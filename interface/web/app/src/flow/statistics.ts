// Period selection is a display preference. Never persist account, record,
// filter or measurement data with it.
import type { Formats } from "./preferences";
import type { Item } from "../state";

export const periods = ["day","week","month","quarter","twelve-months"];
export interface ReportPreference {
  format?:Formats;
  period(): string | null;
  remember(period: string): void;
  visible(): boolean;
  /** Subscribe only after a refresh falls due while the tab is hidden. */
  whenVisible?(wake: () => void): () => void;
}

function formatIn(zone: string, language="en-GB") {
  try {
    return new Intl.DateTimeFormat(language, {
      timeZone:zone, day:"2-digit", month:"short", year:"numeric", hour:"2-digit", minute:"2-digit", hourCycle:"h23",
    });
  } catch { return undefined; }
}

export function windowOf(windows: unknown, period: string) {
  return Array.isArray(windows) && windows.length <= 5 ? windows.find(w=>w?.interval===period) : undefined;
}

// A daily point can include only one measured hour. Preserve the
// resolution used by the report to decide if a comparison is available.
function coverageNotice(value: unknown): string | undefined {
  if (!value || typeof value!=="object") return;
  const {unit,observed,possible,previous,priorPossible}=value as Record<string,unknown>;
  const title=unit==="hour"?"Hours":unit==="day"?"Days":unit==="month"?"Months":"";
  const valid=(count:unknown,limit:unknown)=>typeof count==="number" && typeof limit==="number" &&
    Number.isSafeInteger(count) && Number.isSafeInteger(limit) && limit>0 && limit<=24*367 && count>=0 && count<=limit;
  if (!title || !valid(observed,possible) || !valid(previous,priorPossible) ||
      (observed===possible && previous===priorPossible)) return;
  return title+" with measurements · "+observed+" of "+possible+" this period, "+
    previous+" of "+priorPossible+" last period. Comparison needs both periods complete.";
}

export function reportFacts(windows: unknown, period: string, archived = false, zone = "UTC", metric = "", format:Formats={}): Record<string,string> {
  const w = windowOf(windows,period);
  const displayZone=format.timezone??zone;
  const date = formatIn(displayZone,format.language);
  const label = format.timezone ? " "+displayZone+(zone===displayZone?"":" · Reporting zone "+zone) : "";
  if (!date) return {};
  const instant = (v:unknown) => typeof v === "string" &&
    /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/.test(v) && Number.isFinite(Date.parse(v)) ? date.format(new Date(v)).replace(/, (?=\d\d:)/," at ") : "";
  const from = instant(w?.start), to = instant(w?.through);
  if (!from || !to) return {};
  const previous = instant(w.previousStart), end = instant(w.previousEnd);
  const observed = (metric && Array.isArray(w.measures) ?
    w.measures.find((m:{id?:string}) => m?.id === metric) : w.measures?.[0])?.points;
  const notice = archived ? undefined : coverageNotice(w.sampling);
  const sample = !notice && Array.isArray(observed) && observed.length ?
    " · " + observed.filter((p:{value?:number})=>Number.isFinite(p?.value)).length + " of " + observed.length + " intervals observed" : "";
  return {
    range: from + " – " + to + label + sample + (archived ? ". Completed days." : ". Latest interval in progress."),
    comparison: w.comparable !== false && previous && end ? previous + " – " + end + (label || " " + zone) : archived ? "Two complete periods are unavailable for this measure." : notice ?? "Waiting for observations across both periods.",
    refresh: archived ? "Fixed history" : period === "day" ? "Every 5 minutes while visible" : "Every 15 minutes while visible",
  };
}

// Comparisons belong to the same label, with a complete interval on
// both sides. Missing observations are never a zero-valued baseline.
export function previousRank(w: ReturnType<typeof windowOf>, row: {before?:unknown}) {
  const measure=w?.measures?.[0], points=measure?.points, prior=measure?.before;
  const before=row.before;
  if (w?.comparable===false || !Array.isArray(points) || !points.length || points.length>90 ||
      !Array.isArray(prior) || prior.length!==points.length ||
      ![points,prior].every(values=>values.every(p=>typeof p?.at==="string" && Number.isFinite(p.value))) ||
      !Array.isArray(before) || before.length!==points.length ||
      !before.every(n=>Number.isSafeInteger(n) && n>=0)) return;
  return prior.map((p,j)=>({at:p.at as string,value:before[j] as number}));
}

export function overviewRows(records: Item[], windows:unknown, period:string, metric:string, filter:string, language="en"): Item[] {
  const w=windowOf(windows,period), sites=w?.ranks?.sites;
  const counts = new Map<string,{count:number;previous?:number}>();
  if (Array.isArray(sites) && sites.length <= 50) {
    for (const site of sites) {
      if (Number.isSafeInteger(site?.count) && site.count>0) counts.set(site.label,{
        count:site.count,previous:previousRank(w,site)?.reduce((sum,p)=>sum+p.value,0),
      });
    }
  }
  const unit = metric==="views" ? "page views" : metric;
  return records.filter(item=>filter==="all" || counts.has(item.id)).sort((a,b)=>(counts.get(b.id)?.count??0)-(counts.get(a.id)?.count??0)).map(item=>{
    const {count:n,previous}=counts.get(item.id)??{};
    return {...item,note:n ? n.toLocaleString(language)+" "+(n===1 ? unit.slice(0,-1) : unit) : "No observations",
      marks:previous===undefined ? [] : ["Previously "+previous.toLocaleString(language)]};
  });
}

// Translate only timestamp coordinates. Period names and reporting buckets
// are already meaningful labels. Keep raw observations for later refreshes.
export function displaySeries(series: unknown, format: Formats = {}, zone = "UTC") {
  if (!Array.isArray(series)) return [];
  if (!format.language && !format.timezone) return series;
  const date = formatIn(format.timezone ?? zone, format.language);
  if (!date) return series;
  const labels = (points: unknown) => !Array.isArray(points) ? points : points.map(p => {
    if (typeof p?.at !== "string" || !/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)$/.test(p.at)) return p;
    const value = Date.parse(p.at);
    return Number.isFinite(value) ? { ...p, at: date.format(value) } : p;
  });
  return series.map(s => s && ({ ...s, points: labels(s.points), ...(s.before ? {before: labels(s.before)} : {}) }));
}

export function reportFigures(summary: unknown, period: string, line = "", format:Formats = {}, zone = "UTC") {
  const language = format.language;
  const windows = (summary as { windows?: unknown })?.windows;
  if (!Array.isArray(windows) || !windows.length || windows.length > 5) return undefined;
  return { ...(language?{language}:{}), period, rememberPeriod: true, periods: windows.map(w => {
    // The report owns comparison eligibility. Never let stale values leak into
    // a counter, plot or accessible table after a coverage change.
    const selected = line && Array.isArray(w.measures) && w.measures.find((s:{id?:string}) => s?.id === line);
    const series = displaySeries(selected ? [selected] : w.measures, format, zone);
    const counters = Array.isArray(w.totals) ? [...w.totals] : [];
    // A hero must describe the selected line even for multi-counter reports.
    const active = series?.[0]?.id;
    if (active) counters.sort((a,b)=>Number(b?.id===active)-Number(a?.id===active));
    if (w.comparable === false) {
      const current = (row: object) => ({...row, before: undefined});
      return {id:w.interval, counters:counters.map(current), series:Array.isArray(series) ? series.map(current) : []};
    }
    return {id:w.interval, counters, series};
  }) };
}

// Ranked items belong to the base list. They render even when a chart
// bundle is not loaded. Format the whole units as integers for precision.
export function rankValue(value:number,unit:string,language="en") {
  if (!Number.isSafeInteger(value)) return "—";
  if (!unit) return value.toLocaleString(language);
  const match=/^currency:([A-Z]{3}):([0-6])$/.exec(unit);
  if (!match) return "—";
  const places=Number(match[2]);
  const raw=Math.abs(value).toString().padStart(places+1,"0");
  const grouped=new Intl.NumberFormat(language);
  const whole=grouped.format(Number(raw.slice(0,raw.length-places)));
  const decimal=grouped.formatToParts(1.1).find(part=>part.type==="decimal")?.value??".";
  const fraction=places ? decimal+raw.slice(-places).replace(/[0-9]/g,n=>grouped.format(Number(n))) : "";
  return (value<0 ? "−":"")+match[1]+" "+whole+fraction;
}

// People are distinct within each period. Orders without an assigned buyer
// remain a separate order count and cannot be summed into the buyer count.
export function buyerFacts(w: Record<string, unknown>, zone: string, format:Formats={}): Record<string,string> {
  const read = (o:unknown) => {
    if (!o || typeof o!=="object") return;
    const r=o as Record<string,number>;
    return ["new","returning","unassigned"].every(k=>Number.isSafeInteger(r[k]) && r[k]!>=0) ? r : undefined;
  };
  const now=read(w.buyers), prev=w.comparable===true ? read(w.previousBuyers) : undefined;
  const since=typeof w.buyerSince==="string"?Date.parse(w.buyerSince):NaN;
  const formatter=formatIn(format.timezone??zone,format.language);
  if (!now || !Number.isFinite(since) || !formatter) return {buyerhistory:"Buyer classification unavailable for this connection."};
  const value=(n:number)=>format.language?n.toLocaleString(format.language):String(n);
  const count=(id:string)=>value(now[id]!)+(prev?" · Previous "+value(prev[id]!):"");
  return {
    buyerhistory:(w.complete===false?"Recorded dates only. ":"")+"New means first seen in the selected period. History starts "+formatter.format(new Date(since))+(format.timezone?" "+format.timezone:"")+".",
    newbuyers:count("new"), returningbuyers:count("returning"),guestorders:count("unassigned"),
  };
}
