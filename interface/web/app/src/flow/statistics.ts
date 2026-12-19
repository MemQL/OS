// Period selection is a display preference. Never persist account, record,
// filter or measurement data with it.
import type { Item } from "../state";

export const periods = ["day","week","month","quarter","twelve-months"];
export interface ReportPreference {
  period(): string | null;
  remember(period: string): void;
  visible(): boolean;
}

const date = new Intl.DateTimeFormat("en-GB", {
  timeZone:"UTC", day:"2-digit", month:"short", year:"numeric", hour:"2-digit", minute:"2-digit", hourCycle:"h23",
});
function instant(v: unknown) {
  return typeof v === "string" && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/.test(v) && Number.isFinite(Date.parse(v)) ? date.format(new Date(v)) : "";
}

export function windowOf(windows: unknown, period: string) {
  return Array.isArray(windows) && windows.length <= 5 ? windows.find(w=>w?.interval===period) : undefined;
}

export function reportFacts(windows: unknown, period: string, archived = false): Record<string,string> {
  const w = windowOf(windows,period);
  const from = instant(w?.start), to = instant(w?.through);
  if (!from || !to) return {};
  const previous = instant(w.previousStart), end = instant(w.previousEnd);
  const observed = w.measures?.[0]?.points;
  const sample = Array.isArray(observed) && observed.length ?
    " · " + observed.filter(p=>Number.isFinite(p?.value)).length + " of " + observed.length + " intervals observed" : "";
  return {
    range: from + " – " + to + sample + (archived ? ". Completed days." : ". Latest interval in progress."),
    comparison: previous && end ? previous + " – " + end + " UTC" : archived ? "Two complete periods are unavailable for this measure." : "Waiting for observations across both periods.",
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
