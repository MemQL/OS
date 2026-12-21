import type { ApiPort } from "../ports";
import type { Action, Step } from "../view";
import type { Drawing } from "../draw/way";
import type { formProblems } from "./forms";
import type { Description, Target, RecordRef } from "./destinations";
import { contract, type Values } from "./contracts";

// Owned by one signed-in navigation scope. No draft, review values, or
// preconditions are serialized into history or sent to a layout service.
export interface Draft {
  id: string;
  version: string;
  values: Values;
  original: Values;
  review?: string;
  pending?: boolean;
  uncertain?: boolean;
  detached?: boolean;
}

export interface EditorHost {
  visit?:import("./preferences").Visit;
  api: ApiPort;
  target: Target;
  offer: Description;
  drafts: Map<string, Draft>;
  review?: string;
  /** The account an address asked to switch to, preset as the choice. */
  switchTo?: string;
  validate: typeof formProblems;
  live(): boolean;
  offline(): boolean;
  invalidate(): void;
  authorized(): Promise<boolean>;
  describe(record?: RecordRef): Promise<Description | undefined>;
  draw(
    step: Step,
    values: Values,
    facts: Values,
    act: (action: string, values: Values) => void,
    onLeave?: (values: Values) => void,
  ): Drawing;
  next(review: string): void;
  back(): void;
  exit(record?: Target, message?: string): void;
  reload(): void;
  reset(): void;
}

const button = (id: string, label: string, weight: Action["weight"] = "secondary"): Action => ({
  id,
  label,
  does: id,
  weight,
});
const back = button("back", "Back"),
  cancel = button("cancel", "Cancel", "quiet");
const review = button("review", "Review", "primary");
const different = (a: Values, b: Values) => Object.keys(a).some((k) => a[k] !== b[k]);

// Called only after discovery has resolved both the parent and selected
// record. A task without a reviewed form still has ordinary action details.
export async function edit(host: EditorHost): Promise<boolean> {
  const { api, target, drafts, offer } = host;
  const binding = contract(target, offer);
  if (!binding) return false;
  const c = binding;
  const key = JSON.stringify([target.app, target.task, target.record?.recordType, target.record?.recordId]);
  const old = drafts.get(key);
  const id = old?.id ?? target.record?.recordId ?? crypto.randomUUID();
  const record = { recordId: id, recordType: c.kind };

  const defaults = old?.original ?? (c.create ? c.initial : await c.read(api, id, offer));
  if (!host.live()) return true;
  if (!defaults) throw new Error("selection unavailable");
  const draft: Draft = old ?? { version: c.version, id, original: defaults, values: { ...defaults } };
  drafts.set(key, draft);
  const current = () => host.live() && drafts.get(key) === draft;
  const fields = c.fields;
  const path = "Home / " + offer.name + " / " + (draft.original.name || target.recordLabel || c.kind);
  const normalized = (values: Values) => Object.fromEntries(fields.map((f) => [f.id, (values[f.id] ?? "").trim()]));
  const issues = (values: Values) => {
    const errors = host.validate(fields, values);
    c.validate(values, errors);
    return errors;
  };
  let busy = false;
  let prepared = false;
  let latest: { version: string; values: Values } | undefined;
  function paint(step: Step, facts: Values = {}, capture?: (v: Values) => void) {
    const drawing = host.draw(
      step,
      step.id === "edit" ? draft.values : {},
      facts,
      (act, values) => {
        if (!current() || busy) return;
        if (act === "back") {
          if (step.id === "recovery" && !host.review) {
            if (draft.pending) return;
            draft.detached = false;
            return host.reload();
          }
          return host.back();
        }
        if (act === "keep" && latest) {
          // Rebase only fields the person actually edited. A field they left
          // untouched must retain the other writer's change.
          for (const f of fields)
            if (draft.values[f.id] === draft.original[f.id]) draft.values[f.id] = latest.values[f.id]!;
          draft.version = latest.version;
          draft.original = latest.values;
          draft.review = undefined;
          draft.uncertain = draft.detached = false;
          return host.reload();
        }
        if (act === "cancel") {
          drafts.delete(key);
          return host.exit();
        }
        if (act === "reload") {
          drafts.delete(key);
          return host.reload();
        }
        if (act === "review") {
          draft.values = normalized(values);
          const errors = issues(draft.values);
          if (errors.size) {
            drawing.fieldErrors?.(errors);
            return;
          }
          prepared = true;
          draft.uncertain = draft.detached = false;
          draft.review = crypto.randomUUID();
          return host.next(draft.review);
        }
        if (act === "check" || act === "confirm") void perform(act === "check");
      },
      capture,
    );
  }
  function summary() {
    const facts: Values = {};
    const labels = fields.map((f) => {
      const v = draft.values[f.id] ?? "";
      facts[f.id] =
        f.options?.find((o) => o.id === v)?.label ?? (v || (draft.original[f.id] ? "Clear this value" : "Not set"));
      return { id: f.id, label: f.label };
    });
    return { facts, labels };
  }
  async function conflict(now: Description) {
    const next = contract(target, now);
    if (!next || next.create || next.effect !== c.effect || JSON.stringify(next.fields) !== JSON.stringify(fields))
      return host.reset();
    const values = await next.read(api, id, now);
    if (!current()) return;
    const verified = await host.describe(record);
    if (!current()) return;
    if (!verified) return host.reset();
    if (!values || contract(target, verified)?.version !== next.version) return recovery(false);
    latest = { version: next.version, values };
    draft.review = undefined;
    const { facts, labels } = summary();
    for (const f of fields) {
      const v = values[f.id] ?? "";
      if (v === draft.values[f.id]) continue;
      const saved = f.options?.find((o) => o.id === v)?.label ?? (v || "Not set");
      const changed = draft.original[f.id] !== draft.values[f.id];
      facts[f.id] = "Saved — " + saved + (changed ? " · Yours — " + facts[f.id] : " · Keeping saved value");
    }
    paint(
      {
        id: "conflict",
        title: "This record changed",
        lead: "Keep your edits to review them alongside the latest saved values, or reload to discard your draft.",
        facts: labels,
        actions: [button("keep", "Keep my edits", "primary"), button("reload", "Reload current"), cancel],
      },
      facts,
    );
  }
  async function afterError(unknown: boolean) {
    // A late error must not reveal a draft after access changed. If the
    // directory is offline leave the draft in memory, out of the drawing.
    const allowed = await host.authorized().catch(() => undefined);
    if (!current()) return;
    if (allowed === false) return host.reset();
    recovery(unknown, allowed === true);
  }
  function recovery(unknown: boolean, show = true) {
    const { facts, labels } = summary();
    paint(
      {
        id: "recovery",
        title: unknown ? "Check whether your changes were saved" : "Review your changes",
        lead:
          host.offline() && !unknown
            ? "You’re offline. Go back when reconnected and review your changes again. Nothing was sent."
            : unknown
              ? "The result could not be verified. Check the record before trying again. Your change will not be sent again automatically."
              : "The change could not be saved. Go back to check your entries and review them again.",
        facts: show ? labels : [],
        actions: unknown ? [back, button("check", "Check result", "primary"), cancel] : [back, cancel],
      },
      facts,
    );
  }
  function finish() {
    drafts.delete(key);
    host.exit(
      { app: target.app, subject: target.subject, list: c.list, record, recordLabel: draft.values.name },
      c.create ? "Record created." : "Changes saved.",
    );
  }
  function saving(label: string) {
    paint({ id: "saving", title: label, lead: "Please wait while the instance responds.", actions: [] });
  }
  async function perform(check: boolean) {
    if (busy || draft.pending || !current()) return;
    if (!check && (!host.review || draft.review !== host.review || issues(draft.values).size)) return;
    if (host.offline()) return recovery(check, false);
    busy = true;
    saving(check ? "Checking the record" : "Checking your access");
    let sent = false;
    try {
      // Read the session account, never accept it from a field or a saved
      // choice. Re-resolve the exact operation before the single write.
      const account = await api.call("myAccounts");
      if (!current()) return;
      if (account.kind !== "rows" || account.rows.length !== 1) throw new Error();
      const accountId = account.rows[0]?.sessionAccountId;
      if (typeof accountId !== "string" || !/^[A-Za-z0-9_-]{1,128}$/.test(accountId)) throw new Error();
      const now = await host.describe(check ? record : target.record);
      if (!current()) return;
      if (!now) return host.reset();
      if (check) {
        const actual = await c.read(api, id, now);
        if (!current()) return;
        const verified = await host.describe(record);
        if (!current()) return;
        if (!verified) return host.reset();
        if (actual && !different(draft.values, actual)) return finish();
        return recovery(true);
      }
      const allowed = await host.authorized();
      if (!current()) return;
      if (!allowed) return host.reset();
      const fresh = contract(target, now);
      if (!fresh) return host.reset();
      if (fresh.effect !== c.effect || JSON.stringify(fresh.fields) !== JSON.stringify(fields)) return host.reset();
      if (fresh.version !== draft.version) return await conflict(now);
      if (host.offline()) return recovery(false, false);
      draft.review = undefined;
      draft.pending = true;
      sent = true;
      saving("Saving changes");
      // Even a lost reply may have committed. Invalidate before any
      // redirect, including when the caller left during this request.
      const result = await fresh.save(api, accountId, id, draft.values).finally(host.invalidate);
      if (!current()) return;
      if (result.kind === "rows" && result.rows.length === 1 && fresh.accepted(result.rows[0]!, id, draft.values))
        return finish();
      if (
        result.kind === "signedOut" ||
        (result.kind === "refused" && ["PermissionDenied", "SessionChanged", "Unauthenticated"].includes(result.code))
      )
        return host.reset();
      draft.uncertain = !(result.kind === "refused" && result.code === "InvalidArgument");
      await afterError(draft.uncertain);
    } catch {
      if (current()) {
        draft.uncertain = check || sent;
        await afterError(draft.uncertain);
      }
    } finally {
      busy = false;
      if (sent) {
        draft.pending = false;
        // A browser traversal during submission must not reopen a live
        // confirmation or let its late reply redirect the newer page.
        if (!host.live() && drafts.get(key) === draft) draft.detached = draft.uncertain = true;
      }
    }
  }
  if (draft.pending || draft.detached || (draft.uncertain && host.review)) {
    recovery(true);
    return true;
  }
  if (draft.version !== c.version) {
    await conflict(offer);
    return true;
  }
  if (host.review) {
    if (draft.review !== host.review || issues(draft.values).size) {
      recovery(!!draft.uncertain);
      return true;
    }
    const { facts, labels } = summary();
    const caution =
      draft.values.status === "archived" ? " The audience will be archived. Its history will be kept." : "";
    paint(
      {
        id: "review",
        title: "Review changes",
        lead: c.effect + caution,
        facts: [{ id: "path", label: "Location" }, ...labels],
        actions: [back, button("confirm", "Confirm", "primary"), cancel],
      },
      { path, ...facts },
    );
    return true;
  }
  if (!old && !c.create) {
    const checked = await host.describe(target.record);
    if (!current()) return true;
    if (!checked) {
      host.reset();
      return true;
    }
    if (contract(target, checked)?.version !== c.version) {
      await conflict(checked);
      return true;
    }
  }
  const hasDraft = different(draft.values, draft.original);
  paint(
    {
      id: "edit",
      title: c.title,
      lead: (hasDraft ? "Draft restored. " : "") + "Back keeps this draft for this visit. Cancel discards it.",
      facts: [{ id: "path", label: "Location" }],
      fields,
      submit: "review",
      actions: [back, review, cancel],
    },
    { path },
    (values) => {
      if (prepared || drafts.get(key) !== draft) return;
      const next = Object.fromEntries(fields.map((f) => [f.id, values[f.id] ?? ""]));
      if (different(next, draft.values)) draft.review = undefined;
      draft.values = next;
    },
  );
  return true;
}
