// Project the permitted Identity tasks into the shared signed-in renderer.
// Identity alone sees the private recipient and performs the ceremony.
import type { Action, Field, Step } from "../view";
import type { Task, Description } from "./destinations";
import type { EditorHost } from "./editor";
import type { Call, Ownership } from "./ownership";

export interface OwnerPort {
  call: Call;
  approve(call: Call, request: Record<string, unknown>, signal: AbortSignal): ReturnType<Call>;
  requested?: boolean;
  reminder?: boolean;
  open?(): void;
}

const invite = (t: Task) => t.intent === "assign" || t.intent === "transfer";

const button = (id: string, label: string, weight: Action["weight"] = "secondary"): Action => ({
  id,
  does: id,
  label,
  weight,
});
const back = button("back", "Back", "quiet");
const home = button("home", "Continue to workspace", "quiet");

// The channel is a closed contract. A new intent or operand requires
// review. Never derive an endpoint or a passkey request from prose.
export function compileOwnership(app: Description, v: Ownership) {
  if (
    app.ownerRoles?.map((r) => r.subject).join() !== "instance,organization" ||
    app.ownerRoles.some((r) => !r.label.trim())
  )
    throw Error();
  if (
    app.id !== "identity" ||
    !v.revision ||
    v.revision !== app.ownerRevision ||
    !(v.instance || v.organization) ||
    (v.choose && (!v.instance || v.organization)) ||
    (v.pending && !["instance", "organization"].includes(v.pending))
  )
    throw Error();
  const tasks = app.tasks.filter(
    (t) => t.operation === "ownership" || t.adapter === "ownerSettings" || t.id.startsWith("ownership."),
  );
  for (const t of tasks) {
    const { subject: s, intent: i, inputs: f } = t;
    const scoped = invite(t) || i === "cancel";
    if (
      t.channel !== "identity" ||
      t.operation !== "ownership" ||
      t.adapter !== "ownerSettings" ||
      t.id !== "ownership." + s + "." + i ||
      !t.label?.trim() ||
      !t.effect.trim() ||
      t.shape !== "one" ||
      t.outputs?.join() !== "instance,organization" ||
      (scoped ? !["instance", "organization"].includes(s) : s !== "ownership") ||
      !!t.confirm !== (scoped || i === "claim" || i === "disable") ||
      !Array.isArray(f) ||
      f.length !== (invite(t) && !(v.managed && v.choose) ? 1 : 0) ||
      (f.length &&
        (f[0]?.name !== "email" ||
          !f[0].required ||
          f[0].type !== "email" ||
          f[0].source !== "input" ||
          f[0].maxLength !== 254 ||
          "value" in f[0]))
    )
      throw Error();
    if (v.pending) {
      if (i !== "cancel" || s !== v.pending || !v.recipient) throw Error();
    } else if (v.choose) {
      if (
        !(
          (i === "defer" && !v.deferred) ||
          (i === "claim" && !v.managed) ||
          (i === "assign" && s === "organization" && (!v.managed || v.recipient))
        )
      )
        throw Error();
    } else if (i === "transfer") {
      if (!(s === "instance" ? v.instance : v.organization)) throw Error();
    } else if (!v.instance || !v.organization || !(v.disabled ? i === "enable" : i === "snooze" || i === "disable"))
      throw Error();
  }
  return tasks;
}

const key = "identity/ownership";
// Address drafts are confined to a single review. Neither nested history
// entries nor the directory carry the address or a ceremony challenge.
export async function ownerSettings(
  h: EditorHost,
  port: OwnerPort,
  signal: AbortSignal,
  nested: boolean,
  finish: (home: boolean, reminder?: boolean) => void,
) {
  const { drafts, offer } = h;
  const forget = () => drafts.delete(key);
  const latest = async () => {
    const v = await port.call({ action: "settings" });
    if (!v || !h.live() || !(await h.authorized())) throw Error();
    const current = await h.describe();
    if (!current || !h.live() || current.revision !== offer.revision) throw Error();
    return { v, tasks: compileOwnership(current, v) };
  };
  const failed = () => {
    if (!h.live()) return;
    forget();
    h.draw(
      {
        id: "recovery",
        title: "Review ownership",
        lead: "Access or ownership may have changed. Check the current assignments before trying again.",
        actions: [button("reload", "Check current settings", "primary"), home],
      },
      {},
      {},
      (a) => finish(a === "home"),
    );
  };
  try {
    const { v, tasks } = await latest();
    const version = v.revision!;
    let busy = false;
    const draft = drafts.get(key);
    const role = (s: string) => offer.ownerRoles!.find((r) => r.subject === s)!.label;
    const names: Record<string, string> = {};
    for (const r of offer.ownerRoles!)
      names[r.subject] = (r.subject === "instance" ? v.instanceName : v.organizationName) || "Unassigned";
    if (v.pending || (v.managed && v.choose)) names.recipient = v.recipient ?? "";
    if (v.pending) names.scope = role(v.pending);
    const dual = v.instance && v.organization;
    if (dual && !v.pending)
      names.reminders = v.disabled
        ? "Off"
        : v.next && Date.parse(v.next) > 0
          ? "Next on " + new Date(v.next).toLocaleDateString()
          : "On";
    const facts = (values: Record<string, string>) =>
      Object.keys(values).map((id) => ({
        id,
        label: id === "recipient" ? "Recipient" : id === "scope" ? "Role" : id === "reminders" ? "Reminders" : role(id),
      }));
    const run = async (t: Task, email?: string) => {
      if (busy || !h.live()) return;
      busy = true;
      try {
        if (h.offline()) return failed();
        h.draw(
          { id: "saving", busy: true, title: invite(t) ? "Confirm with your passkey" : "Checking ownership" },
          {},
          {},
          () => {},
        );
        // A person can spend minutes at the device prompt. Check the offer
        // again immediately before returning an assertion to Identity.
        const checked: Call = async (request) => {
          const current = await latest();
          if (
            signal.aborted ||
            !h.live() ||
            h.offline() ||
            !current.tasks.some((x) => x.id === t.id) ||
            current.v.recipient !== v.recipient
          )
            return;
          return port.call(request);
        };
        const args = { expected: version, intent: t.intent };
        const reply = invite(t)
          ? await port.approve(
              checked,
              { ...args, action: "invite", scope: t.subject, email: v.choose && v.managed ? v.recipient : email },
              signal,
            )
          : await checked({ ...args, action: t.intent });
        h.invalidate();
        if (!h.live()) return;
        if (!reply) return failed();
        forget();
        if (t.intent === "claim") {
          port.requested = true;
          port.reminder = !!reply.reminder;
          return finish(true);
        }
        finish(t.intent === "defer" || t.intent === "snooze", !!reply.reminder);
      } catch {
        failed();
      }
    };
    if (!h.review) {
      forget();
      const prompt = dual && !v.pending && !v.disabled && h.target.reminder;
      const heading = v.pending
        ? "Invitation pending"
        : v.choose
          ? "Who owns the organization?"
          : prompt
            ? "You hold both owner roles"
            : "Ownership";
      const lead = v.pending
        ? "The recipient must verify their email and accept with a passkey. Assignments stay in place until then."
        : v.choose
          ? v.managed
            ? "Invite the person chosen during installation. You’ll stay the Instance Owner."
            : "You’re the Instance Owner. Choose who will manage business access."
          : dual
            ? "For added security, we recommend a different Organization Owner. You can keep both roles."
            : v.instance
              ? "You operate this installation. The Organization Owner manages business access."
              : "You manage business access. The Instance Owner operates this installation.";
      // Place optional deferral after both first-assignment choices. Do
      // not suggest transferring a role as a default.
      const offered = prompt
        ? tasks.filter((t) => t.intent === "snooze")
        : tasks.sort((a, b) => Number(a.intent === "defer") - Number(b.intent === "defer"));
      const actions = offered.map((t, i) =>
        button("option" + i, t.label!, i === 0 && !prompt && v.choose && !v.pending ? "primary" : "secondary"),
      );
      if (prompt) actions.unshift(button("manage", "Review ownership", "primary"));
      if (nested) actions.push(back);
      if ((!nested || !v.choose) && !tasks.some((t) => t.intent === "defer")) actions.push(home);
      const cooling = v.choose && !v.pending && !tasks.some((t) => t.intent === "assign");
      if (cooling || !tasks.length) actions.unshift(button("reload", "Refresh"));
      h.draw(
        {
          id: "ownership",
          title: heading,
          lead:
            lead +
            (cooling
              ? " Refresh in a minute to send another invitation."
              : !tasks.length
                ? " No changes are available right now."
                : ""),
          facts: facts(names),
          actions,
        },
        {},
        names,
        (a) => {
          if (busy) return;
          if (a === "back") return h.back();
          if (a === "home" || a === "manage" || a === "reload") return finish(a === "home");
          const t = offered.find((_, i) => a === "option" + i);
          if (!t) return;
          if (!t.confirm) return void run(t);
          const id = crypto.randomUUID();
          drafts.set(key, { id, version, original: { task: t.id }, values: {} });
          h.next(id);
        },
      );
      // Only presentation of a due, authorized warning can consume it.
      // This write is never issued by settings discovery, timers or prefetch.
      if (prompt && v.reminder && !document.hidden && h.live() && !h.offline()) {
        busy = true;
        const shown = await port.call({ action: "home", intent: "present", expected: version });
        if (h.live()) finish(false, !!shown?.reminder);
      }
      return;
    }
    const t = tasks.find((x) => x.id === draft?.original.task);
    if (!draft || !t?.confirm || version !== draft.version || !(h.review === draft.id || h.review === draft.review))
      return failed();
    const edit = !!t.inputs?.length && h.review === draft.id;
    const fields: Field[] = edit
      ? t.inputs!.map((f) => ({
          id: f.name,
          label: "Email address",
          kind: "email",
          autofill: "email",
          hint: f.description,
          required: f.required,
        }))
      : [];
    const values: Record<string, string> = {};
    if (invite(t) || v.pending) {
      values.scope = role(t.subject);
      if (!edit) values.recipient = ((v.choose && v.managed) || v.pending ? v.recipient : draft.values.email) ?? "";
      if (!edit && !values.recipient) return failed();
    }
    const title =
      t.intent === "disable"
        ? "Turn off ownership reminders?"
        : t.intent === "claim"
          ? "Hold both owner roles?"
          : t.label!;
    const label = edit
      ? "Review"
      : invite(t)
        ? "Confirm and send"
        : t.intent === "claim"
          ? "Confirm both roles"
          : t.label!;
    const step: Step = {
      id: edit ? "edit" : "review",
      title,
      lead: t.effect,
      facts: facts(values),
      fields,
      actions: [button(edit ? "review" : "confirm", label, "primary"), back, button("cancel", "Cancel", "quiet")],
    };
    const drawing = h.draw(step, edit ? draft.values : {}, values, (a, input) => {
      if (busy || drafts.get(key) !== draft) return;
      if (a === "back") return h.back();
      if (a === "cancel") {
        forget();
        return finish(false);
      }
      if (edit && a === "review") {
        draft.values = { email: input.email?.trim() ?? "" };
        const errors = h.validate(fields, draft.values);
        if (errors.size) return drawing.fieldErrors?.(errors);
        draft.review = crypto.randomUUID();
        h.next(draft.review);
      }
      if (!edit && a === "confirm") void run(t, draft.values.email);
    });
  } catch {
    failed();
  }
}
