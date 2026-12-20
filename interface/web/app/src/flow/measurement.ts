// This pilot never exports events. Its only dimensions are this reviewed
// table and the version of its counting rules. A declaration cannot opt in.
const plans = new Map([
  ["campaigns.campaignSaveAudience.create", "Audience · Create"],
  ["campaigns.campaignSaveAudience.edit", "Audience · Edit"],
  ["fleet.fleetRename.rename", "Machine · Rename"],
  ["branding.brandKitSelectDefault.default", "Brand kit · Default"],
  ["branding.brandKitDelete.archive", "Brand kit · Archive"],
  ["identity.updateMyPreferences.edit", "Personal preferences"],
  ["website.settings", "Website settings"],
  ["website.release", "Website release"],
]);
const version = 1;
const lifetime = 30 * 60 * 1000;
const empty = () => ({
  starts: 0,
  done: 0,
  cancel: 0,
  missing: 0,
  invalid: 0,
  recovered: 0,
  repeat: 0,
  fast: 0,
  medium: 0,
  long: 0,
});
type Counts = ReturnType<typeof empty>;
type Active = { key: string; count: Counts; start: number; backs: number; problem: boolean };

export class Pilot {
  private until = 0;
  private timer?: number;
  private totals = new Map<string, Counts>();
  private active?: Active;
  onExpire?: () => void;
  constructor(private now: () => number = () => Date.now()) {}
  enabled() {
    if (this.until && this.now() >= this.until) this.disable();
    return !!this.until;
  }
  enable() {
    if (this.enabled()) return;
    this.until = this.now() + lifetime;
    this.timer = window.setTimeout(() => {
      this.disable();
      this.onExpire?.();
    }, lifetime);
  }
  disable() {
    clearTimeout(this.timer);
    this.timer = undefined;
    this.until = 0;
    this.clear();
  }
  clear() {
    this.active = undefined;
    this.totals.clear();
  }
  leave() {
    this.active = undefined;
  }
  begin(key: string) {
    if (!this.enabled()) return;
    if (!plans.has(key)) return this.leave();
    if (this.active?.key === key) return;
    const count = this.totals.get(key) ?? empty();
    this.totals.set(key, count);
    count.starts++;
    this.active = { key, count, start: this.now(), backs: 0, problem: false };
  }
  back() {
    if (this.enabled() && this.active && ++this.active.backs === 2) this.active.count.repeat++;
  }
  problem() {
    if (this.enabled() && this.active) this.active.problem = true;
  }
  invalid(missing: boolean) {
    if (!this.enabled() || !this.active) return;
    this.active.count[missing ? "missing" : "invalid"]++;
    this.problem();
  }
  ready() {
    if (this.enabled() && this.active?.problem) {
      this.active.count.recovered++;
      this.active.problem = false;
    }
  }
  cancel() {
    if (this.enabled() && this.active) this.active.count.cancel++;
    this.leave();
  }
  finish() {
    if (!this.enabled() || !this.active) return;
    this.ready();
    const { count, start } = this.active;
    const elapsed = this.now() - start;
    count.done++;
    count[elapsed < 10000 ? "fast" : elapsed < 60000 ? "medium" : "long"]++;
    this.leave();
  }
  summary() {
    if (!this.enabled()) return [];
    return Array.from(this.totals, ([key, c]) => ({
      label: plans.get(key)! + " · v" + version,
      value: [
        "Started " + c.starts,
        "Completed " + c.done,
        "Cancelled " + c.cancel,
        "Missing " + c.missing,
        "Invalid " + c.invalid,
        "Recovered " + c.recovered,
        "Repeated Back " + c.repeat,
        "Under 10 s " + c.fast,
        "10–59 s " + c.medium,
        "1 min or more " + c.long,
      ].join(" · "),
    }));
  }
}
