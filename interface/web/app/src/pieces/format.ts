// Numbers as a person reads them, in English.

/** What a missing value reads as. */
export const MISSING = "—";

const MINUS = "−";
const small = new Intl.NumberFormat("en", { maximumFractionDigits: 1 });
const grouped = new Intl.NumberFormat("en", { maximumFractionDigits: 0 });
const compact = new Intl.NumberFormat("en", { notation: "compact", maximumFractionDigits: 1 });
const exact = new Intl.NumberFormat("en", { maximumFractionDigits: 2 });

function known(v: number | null | undefined): v is number {
  return typeof v === "number" && Number.isFinite(v);
}

/** The digits of a magnitude: one decimal at most below 10, whole and grouped below 10,000, then compact ("12.9K"). */
function digits(v: number): string {
  if (v < 10) return small.format(v);
  if (v < 10_000) return grouped.format(v);
  return compact.format(v);
}

/** The unit after a number: "%" close up, any other after a space that does not break. */
function withUnit(text: string, unit?: string): string {
  if (!unit) return text;
  return unit === "%" ? `${text}%` : `${text} ${unit}`;
}

/**
 * A number for people, with its unit after it when it has one: "3.5",
 * "1,234", "12.9K", "182 ms", "−4". Exact, it keeps every digit, grouped,
 * and two decimals at most ("12,202", "3.14"), as a table or a readout
 * gives a value.
 */
export function number(v: number | null | undefined, unit?: string, exactly = false): string {
  if (!known(v)) return MISSING;
  // A money series carries integer minor units throughout. Split digits
  // before formatting so a large magnitude cannot round a cent away.
  if (unit?.startsWith("currency:")) {
    const match = /^currency:([A-Z]{3}):([0-6])$/.exec(unit);
    if (!match || !Number.isSafeInteger(v)) return MISSING;
    const scale = Number(match[2]);
    const raw = Math.abs(v).toString().padStart(scale + 1,"0");
    const whole = Number(raw.slice(0,raw.length-scale));
    const amount = !exactly && whole >= 10000 ? compact.format(whole) :
      grouped.format(whole) + (scale ? "." + raw.slice(-scale) : "");
    return (v < 0 ? MINUS : "") + match[1] + " " + amount;
  }
  const text = exactly ? exact.format(Math.abs(v)) : digits(Math.abs(v));
  return withUnit(v < 0 && text !== "0" ? MINUS + text : text, unit);
}

/** A share of a whole, given as a fraction: 0.46 is "46%", 0.046 is "4.6%". */
export function share(fraction: number | null | undefined): string {
  if (!known(fraction)) return MISSING;
  return number(fraction * 100, "%");
}

/** A change, signed: "+12%", "−3", "0". The unit as number takes it. */
export function change(v: number | null | undefined, unit?: string): string {
  if (!known(v)) return MISSING;
  const text = digits(Math.abs(v));
  const sign = text === "0" ? "" : v > 0 ? "+" : v < 0 ? MINUS : "";
  return withUnit(sign + text, unit);
}
