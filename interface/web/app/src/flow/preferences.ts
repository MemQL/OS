// A visit belongs to one signed-in page. Do not reuse preferences from
// another person's session or use a presentation choice as authorization.
import type { ApiPort } from "../ports";
import type { ReportPreference } from "./statistics";
import { Pilot } from "./measurement";
import { directory } from "./destinations";

import { formats, type Formats } from "./formats";
export { formats, type Formats } from "./formats";
export function instant(value: string, f: Formats) {
  if (
    (!f.language && !f.timezone) ||
    !/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)$/.test(value) ||
    !Number.isFinite(Date.parse(value))
  )
    return value;
  const timeZone = f.timezone ?? "UTC";
  return (
    new Intl.DateTimeFormat(f.language ?? "en-GB", {
      dateStyle: "medium",
      timeStyle: "short",
      timeZone,
      hourCycle: "h23",
    }).format(new Date(value)) +
    " " +
    timeZone
  );
}

const validPeriod = (v: string | null): v is string =>
  !!v && ["day", "week", "month", "quarter", "twelve-months"].includes(v);
export class Visit {
  readonly layouts = new Map<string, { revision: string; subject: string }>();
  readonly pilot = new Pilot();
  private scope = "";
  private revision = 0;
  private periods = new Map<string, string>();
  format: Formats = {};
  profile(value: unknown) {
    this.format = formats(value);
  }
  bind(scope: string) {
    if (!/^[a-f0-9]{64}$/.test(scope)) return this.reset();
    if (this.scope && this.scope !== scope) this.reset();
    this.scope = scope;
  }
  reset() {
    this.pilot.disable();
    this.revision++;
    this.scope = "";
    this.periods.clear();
    this.layouts.clear();
    this.format = {};
  }
  // A direct URL may have bypassed the Home reads. Ignore late responses
  // from a previous account and do not delay reports on unavailable settings.
  async prepare(api: ApiPort, live: () => boolean) {
    const rev = this.revision;
    const [apps, person] = await Promise.all([
      directory(api).catch(() => undefined),
      api.query("currentUser").catch(() => undefined),
    ]);
    if (!live() || rev !== this.revision) return;
    if (apps) this.bind(apps.scope);
    else this.reset();
    this.profile(person?.kind === "rows" && person.rows.length === 1 ? person.rows[0]?.preferences : undefined);
  }
  reports(screen: string): ReportPreference {
    const key = this.scope && "memql.interface.period.v2." + this.scope + "." + screen;
    const rev = this.revision;
    const active = () => !!key && rev === this.revision;
    return {
      format: this.format,
      period: () => {
        if (!active()) return null;
        let period = this.periods.get(screen) ?? null;
        if (!period)
          try {
            period = sessionStorage.getItem(key);
          } catch {}
        return validPeriod(period) ? period : null;
      },
      remember: (period) => {
        if (!active() || !validPeriod(period)) return;
        this.periods.set(screen, period);
        try {
          sessionStorage.setItem(key, period);
        } catch {}
      },
      visible: () => !document.hidden,
      whenVisible(wake) {
        const show = () => {
          if (!document.hidden) wake();
        };
        document.addEventListener("visibilitychange", show);
        return () => document.removeEventListener("visibilitychange", show);
      },
    };
  }
  display(field: string, value: string) {
    return /^(?:createdAt|expiresAt|lastUsedAt|lastActivityAt|firstAuthenticatedAt|revokedAt)$/.test(field)
      ? instant(value, this.format)
      : value;
  }
}
