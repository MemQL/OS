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
  const text = exactly ? exact.format(Math.abs(v)) : digits(Math.abs(v));
  return withUnit(v < 0 && text !== "0" ? MINUS + text : text, unit);
}

/**
 * A share of a whole, given as a fraction, whole, with one decimal only
 * under 1% and not zero: 0.46 is "46%", 0.046 is "5%", 0.004 is "0.4%", 0
 * is "0%". A share too small for one decimal, but not zero, is "<0.1%".
 */
export function share(fraction: number | null | undefined): string {
  if (!known(fraction)) return MISSING;
  const percent = fraction * 100;
  if (percent > 0 && percent < 0.05) return "<0.1%";
  return number(percent > 0 && percent < 1 ? Math.round(percent * 10) / 10 : Math.round(percent), "%");
}

/** A change, signed: "+12%", "−3", "0". The unit as number takes it. */
export function change(v: number | null | undefined, unit?: string): string {
  if (!known(v)) return MISSING;
  const text = digits(Math.abs(v));
  const sign = text === "0" ? "" : v > 0 ? "+" : v < 0 ? MINUS : "";
  return withUnit(sign + text, unit);
}
