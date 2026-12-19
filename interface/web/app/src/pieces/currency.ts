// Currency coordinates are integer minor units. Both the plain report list
// and the lazily loaded charts use this formatter.
const grouped = new Intl.NumberFormat("en", { maximumFractionDigits: 0 });
const compact = new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 });
export function monetary(v:number,unit:string,exactly=true):string {
  // A money series carries integer minor units throughout. Split digits
  // before formatting so a large magnitude cannot round a cent away.
  if (unit?.startsWith("currency:")) {
    const match = /^currency:([A-Z]{3}):([0-6])$/.exec(unit);
    if (!match || !Number.isSafeInteger(v)) return "—";
    const scale = Number(match[2]);
    const raw = Math.abs(v).toString().padStart(scale + 1,"0");
    const whole = Number(raw.slice(0,raw.length-scale));
    const amount = !exactly && whole >= 10000 ? compact.format(whole) :
      grouped.format(whole) + (scale ? "." + raw.slice(-scale) : "");
    return (v < 0 ? "−" : "") + match[1] + " " + amount;
  }
  return grouped.format(v);
}

const axis = new Intl.NumberFormat("en", { maximumFractionDigits: 8 });
export function moneyTick(t:number,unit:string) {
  const match=/^currency:([A-Z]{3}):([0-6])$/.exec(unit);
  if (!match) return null;
  const n=t/(10**Number(match[2]));
  return Math.abs(n)>=10000 ? compact.format(n) : axis.format(n);
}
