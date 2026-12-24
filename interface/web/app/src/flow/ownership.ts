export { firstOwnerFlow, OWNER_STEPS } from "./firstowner";
// The host only draws the steps offered by Identity. The server owns the
// reminder clock and rechecks both assignments at every change.
import type { Clock, PasskeyPort, Result } from "../ports";
import { makeFlow, noticeOf, type Core } from "./flow";
import { addressNotice } from "./refusal";

export interface Ownership {
  instance?: boolean;
  organization?: boolean;
  instanceName?: string;
  organizationName?: string;
  managed?: boolean;
  choose?: boolean;
  deferred?: boolean;
  reminder?: boolean;
  disabled?: boolean;
  next?: string;
  pending?: string;
  recipient?: string;
}
export interface Reply extends Ownership {
  scope?: string;
  create?: boolean;
  challenge?: string;
  options?: { publicKey?: unknown };
  accepted?: boolean;
}
export type Call = (body: Record<string, unknown>) => Promise<Result<Reply>>;
export const OWNER_SETTINGS = [
  "choose",
  "managed",
  "reminder",
  "both",
  "off",
  "instance",
  "organization",
  "disable",
  "invite",
  "bound",
  "transfer-organization",
  "transfer-instance",
  "pending",
  "waiting",
  "problem",
];
export const ACCEPT_STEPS = ["checking", "new", "existing", "waiting", "accepted", "unavailable", "account"];
export function ownershipStep(v: Ownership) {
  if (v.pending) return "pending";
  if (v.choose) return v.managed ? "managed" : "choose";
  if (v.instance && v.organization) return v.disabled ? "off" : v.reminder ? "reminder" : "both";
  return v.instance ? "instance" : v.organization ? "organization" : "problem";
}
const role = (scope: string) => (scope === "instance" ? "Instance Owner" : "Organization Owner");

/**
 * Makes the request with a passkey's confirmation: Identity's answer, or the
 * notice of the form for what ended it on this device, where nothing changed.
 */
async function confirm(call: Call, passkey: PasskeyPort, request: Record<string, unknown>, signal: AbortSignal): Promise<Result<Reply> | "retry" | "unsupported"> {
  if (!passkey.supported()) return "unsupported";
  const asked = await call(request);
  if (!asked.ok) return asked;
  const { challenge, create, options } = asked.value;
  if (!challenge || !options?.publicKey) throw new Error("ownership: no challenge to confirm");
  const made = create ? await passkey.create(options.publicKey, signal) : await passkey.get(options.publicKey, signal);
  if (made.kind === "unsupported") return "unsupported";
  if (made.kind !== "credential" || signal.aborted) return "retry";
  return call({ ...request, challenge, credential: made.credential });
}

export function ownershipFlow(clock: Clock, call: Call, passkey: PasskeyPort, initial: Ownership, home: () => void) {
  let current = initial,
    scope = "";
  return makeFlow(
    clock,
    ownershipStep(initial),
    ["waiting"],
    async (core, action, values) => {
      const display = (v: Ownership) => {
        current = v;
        const next = v.next && Date.parse(v.next) > 0 ? new Date(v.next).toLocaleString() : "";
        core.show({
          facts: {
            instance: v.instanceName || "Unassigned",
            organization: v.organizationName || "Unassigned",
            reminders: v.disabled ? "Off" : next ? "Next on " + next : "",
            recipient: v.recipient ?? "",
            scope: v.pending ? role(v.pending) : "",
          },
        });
        core.go(ownershipStep(v), undefined, {});
      };
      if (action === "init") return display(initial);
      if (action === "home") return home();
      if (action === "disable") return core.go("disable");
      if (action === "technical" || action === "business") {
        scope = action === "technical" ? "instance" : "organization";
        core.show({ facts: { scope: role(scope), recipient: current.recipient ?? "" } });
        const step = current.choose ? (current.managed ? "bound" : "invite") : "transfer-" + scope;
        return core.go(step, undefined, {});
      }
      if (!["read", "claim", "defer", "enable", "confirm", "snooze", "send", "cancel"].includes(action)) return;
      await core.run(async ({ signal, live }) => {
        const op = action === "confirm" ? "disable" : action;
        const email = current.managed && current.choose ? current.recipient : values.email;
        const form = core.state().step;
        if (action === "send") core.go("waiting");
        try {
          const answer =
            action === "send"
              ? await confirm(call, passkey, { action: "invite", scope, email }, signal)
              : await call({ action: op });
          if (!live()) return;
          if (typeof answer === "string") return core.go(form, { id: answer }, values);
          if (!answer.ok) {
            const { failure } = answer;
            const unsent = failure.kind === "refused" && failure.code === "invitation_not_sent" ? "unsent" : addressNotice(failure);
            return unsent && action === "send" ? core.go(form, noticeOf(unsent, failure), values) : core.go("problem");
          }
          if (op === "snooze" || op === "defer") return home();
          display(answer.value);
        } catch {
          if (live()) core.go("problem");
        }
      });
    },
    "init",
  );
}

// The fragment is kept in this closure. Opening a link never accepts it.
export function acceptOwnerFlow(clock: Clock, call: Call, passkey: PasskeyPort, proof: string, leave: () => void) {
  /** Shows that the role was not given, and why when it is because of the person's account. */
  const notGiven = (core: Core, answer: Result<Reply>) => {
    const failure = answer.ok ? undefined : answer.failure;
    const notice = failure && addressNotice(failure);
    core.go(notice ? "account" : "unavailable", notice && noticeOf(notice, failure));
  };
  return makeFlow(
    clock,
    "checking",
    ["checking", "waiting"],
    async (core, action, values) => {
      if (action === "leave") {
        proof = "";
        leave();
        return;
      }
      await core.run(async ({ signal, live }) => {
        try {
          if (action === "review") {
            const v = await call({ action, proof });
            if (!live()) return;
            if (!v.ok || !v.value.scope) return notGiven(core, v);
            core.show({ facts: { scope: role(v.value.scope) } });
            return core.go(v.value.create ? "new" : "existing");
          }
          const form = core.state().step;
          if (action !== "accept" || !["new", "existing"].includes(form)) return;
          core.go("waiting");
          const v = await confirm(call, passkey, { action, proof, name: values.name }, signal);
          if (!live()) return;
          if (typeof v === "string") return core.go(form, { id: v }, values);
          if (v.ok && v.value.accepted) {
            proof = "";
            return core.go("accepted", undefined, {});
          }
          notGiven(core, v);
        } catch {
          if (live()) core.go("unavailable");
        }
      });
    },
    "review",
  );
}
