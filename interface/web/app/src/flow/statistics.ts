// Period selection is a display preference. Never persist account, record,
// filter or measurement data with it.
import type { Item } from "../state";

export const periods = ["day","week","month","quarter","twelve-months"];
export interface ReportPreference {
  period(): string | null;
  remember(period: string): void;
  visible(): boolean;
}

function formatIn(zone: string) {
  try {
    return new Intl.DateTimeFormat("en-GB", {
      timeZone:zone, day:"2-digit", month:"short", year:"numeric", hour:"2-digit", minute:"2-digit", hourCycle:"h23",
    });
  } catch { return undefined; }
}

export function windowOf(windows: unknown, period: string) {
  return Array.isArray(windows) && windows.length <= 5 ? windows.find(w=>w?.interval===period) : undefined;
}

export function reportFacts(windows: unknown, period: string, archived = false, zone = "UTC", metric = ""): Record<string,string> {
  const w = windowOf(windows,period);
  const date = formatIn(zone);
  if (!date) return {};
  const instant = (v:unknown) => typeof v === "string" &&
    /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/.test(v) && Number.isFinite(Date.parse(v)) ? date.format(new Date(v)).replace(/, (?=\d\d:)/," at ") : "";
  const from = instant(w?.start), to = instant(w?.through);
  if (!from || !to) return {};
  const previous = instant(w.previousStart), end = instant(w.previousEnd);
  const observed = (metric && Array.isArray(w.measures) ?
    w.measures.find((m:{id?:string}) => m?.id === metric) : w.measures?.[0])?.points;
  const sample = Array.isArray(observed) && observed.length ?
    " · " + observed.filter((p:{value?:number})=>Number.isFinite(p?.value)).length + " of " + observed.length + " intervals observed" : "";
  return {
    range: from + " – " + to + sample + (archived ? ". Completed days." : ". Latest interval in progress."),
    comparison: w.comparable !== false && previous && end ? previous + " – " + end + " " + zone : archived ? "Two complete periods are unavailable for this measure." : "Waiting for observations across both periods.",
    refresh: archived ? "Fixed history" : period === "day" ? "Every 5 minutes while visible" : "Every 15 minutes while visible",
  };
}

export function overviewRows(records: Item[], windows:unknown, period:string, metric:string, filter:string) {
  const sites = windowOf(windows,period)?.ranks?.sites;
  const counts = new Map<string,number>();
  if (Array.isArray(sites) && sites.length <= 50) {
    for (const site of sites) {
      if (Number.isSafeInteger(site?.count) && site.count>0) counts.set(site.label,site.count);
    }
  }
  const unit = metric==="views" ? "page views" : metric;
  return records.filter(item=>filter==="all" || counts.has(item.id)).sort((a,b)=>(counts.get(b.id)??0)-(counts.get(a.id)??0)).map(item=>{
    const n = counts.get(item.id);
    return {...item,note:n ? n.toLocaleString("en")+" "+(n===1 ? unit.slice(0,-1) : unit) : "No observations"};
  });
}

export function reportFigures(summary: unknown, period: string, line = "") {
  const windows = (summary as { windows?: unknown })?.windows;
  if (!Array.isArray(windows) || !windows.length || windows.length > 5) return undefined;
  return { period, rememberPeriod: true, periods: windows.map(w => {
    // The report owns comparison eligibility. Never let stale values leak into
    // a counter, plot or accessible table after a coverage change.
    const selected = line && Array.isArray(w.measures) && w.measures.find((s:{id?:string}) => s?.id === line);
    const series = selected ? [selected] : w.measures;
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
export function rankValue(value:number,unit:string) {
  if (!Number.isSafeInteger(value)) return "—";
  if (!unit) return value.toLocaleString("en");
  const match=/^currency:([A-Z]{3}):([0-6])$/.exec(unit);
  if (!match) return "—";
  const places=Number(match[2]), divisor=10**places;
  const whole=Math.trunc(Math.abs(value)/divisor).toLocaleString("en");
  const fraction=places ? "." + String(Math.abs(value)%divisor).padStart(places,"0") : "";
  return (value<0 ? "−":"")+match[1]+" "+whole+fraction;
}
