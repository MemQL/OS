// The ticks of a chart's axis, and where a value lies on it.

/** The ticks of an axis, low to high, and where a value lies between the first and the last. */
export interface Scale {
  ticks: number[];
  /** 0 at the first tick, 1 at the last, clamped. */
  at(value: number): number;
}

/** The round steps: 1, 2, 2.5 and 5 times a power of ten. */
const STEPS = [1, 2, 2.5, 5];

/** A number with the error of adding tenths taken off. */
function clean(x: number): number {
  return Number(x.toPrecision(12));
}

/**
 * Three to five round ticks (count, from 3 to 5, is the most; 5 if not
 * given) covering the values: a step of 1, 2, 2.5 or 5 times a power of ten,
 * whole when every value is whole. zero starts the axis at zero, as bars
 * need. A single value, or values all equal, are shown against zero; with no
 * value the axis runs from 0 to 1. A missing value (null, undefined, or not a
 * finite number) is skipped.
 */
export function ticks(values: readonly (number | null | undefined)[], options: { zero?: boolean; count?: number } = {}): Scale {
  const most = Math.min(5, Math.max(3, Math.round(options.count ?? 5)));
  const known = values.filter((v): v is number => typeof v === "number" && Number.isFinite(v));
  const whole = known.length > 0 && known.every((v) => Number.isInteger(v));
  let lo = known.length ? Math.min(...known) : 0;
  let hi = known.length ? Math.max(...known) : 1;
  if (options.zero || lo === hi) {
    lo = Math.min(lo, 0);
    hi = Math.max(hi, 0);
  }
  if (lo === hi) hi = lo + 1;
  let first = lo;
  let step = 1;
  let n = 2;
  const power = Math.floor(Math.log10((hi - lo) / (most - 1)));
  search: for (let p = power - 1; p <= power + 2; p++) {
    for (const m of STEPS) {
      const s = clean(m * 10 ** p);
      if (whole && !Number.isInteger(s)) continue;
      const a = Math.floor(clean(lo / s));
      const b = Math.ceil(clean(hi / s));
      if (b - a + 1 <= most) {
        first = a;
        step = s;
        n = b - a + 1;
        break search;
      }
    }
  }
  // A range narrower than one whole step has two ticks: one more above.
  n = Math.max(3, n);
  const out = Array.from({ length: n }, (_, i) => clean((first + i) * step));
  const low = out[0]!;
  const span = out[out.length - 1]! - low;
  return {
    ticks: out,
    at: (value) => Math.min(1, Math.max(0, (value - low) / span)),
  };
}
