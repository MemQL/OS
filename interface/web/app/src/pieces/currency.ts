// Currency coordinates are integer minor units. Keep this in sync with
// the independent plain report list in flow/statistics.
export function currency(language = "en") {
  const grouped = new Intl.NumberFormat(language, { maximumFractionDigits: 0 });
  const compact = new Intl.NumberFormat(language, { notation: "compact", maximumFractionDigits: 1 });
  const separator = new Intl.NumberFormat(language).formatToParts(1.1).find((p) => p.type === "decimal")?.value ?? ".";
  const digits = Array.from({ length: 10 }, (_, n) => grouped.format(n));
  function monetary(v: number, unit: string, exactly = true): string {
    // A money series carries integer minor units throughout. Split digits
    // before formatting so a large magnitude cannot round a cent away.
    if (unit?.startsWith("currency:")) {
      const match = /^currency:([A-Z]{3}):([0-6])$/.exec(unit);
      if (!match || !Number.isSafeInteger(v)) return "—";
      const scale = Number(match[2]);
      const raw = Math.abs(v)
        .toString()
        .padStart(scale + 1, "0");
      const whole = Number(raw.slice(0, raw.length - scale));
      const amount =
        !exactly && whole >= 10000
          ? compact.format(whole)
          : grouped.format(whole) +
            (scale ? separator + raw.slice(-scale).replace(/[0-9]/g, (n) => digits[Number(n)]!) : "");
      return (v < 0 ? "−" : "") + match[1] + " " + amount;
    }
    return grouped.format(v);
  }

  const axis = new Intl.NumberFormat(language, { maximumFractionDigits: 8 });
  function moneyTick(t: number, unit: string) {
    const match = /^currency:([A-Z]{3}):([0-6])$/.exec(unit);
    if (!match) return null;
    const n = t / 10 ** Number(match[2]);
    return Math.abs(n) >= 10000 ? compact.format(n) : axis.format(n);
  }

  return { monetary, moneyTick };
}
export const { monetary, moneyTick } = currency();
