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
/** The page's steps where an instance has one Owner, who hands on all of it at once. */
export const ONE_OWNER_SETTINGS = ["both", "transfer-instance", "pending", "waiting", "problem"];
export const ACCEPT_STEPS = ["checking", "new", "existing", "waiting", "accepted", "unavailable", "account", "uncertain"];
export function ownershipStep(v: Ownership, oneOwner = false) {
  if (v.pending) return "pending";
  if (oneOwner) return v.instance ? "both" : "problem";
  if (v.choose) return v.managed ? "managed" : "choose";
  if (v.instance && v.organization) return v.disabled ? "off" : v.reminder ? "reminder" : "both";
  return v.instance ? "instance" : v.organization ? "organization" : "problem";
}
const role = (scope: string, oneOwner: boolean) => (oneOwner ? "Owner" : scope === "instance" ? "Instance Owner" : "Organization Owner");
/** What the page asks of Identity by itself; of the one Owner it refuses all but these. */
const ASKS = ["read", "claim", "defer", "enable", "confirm", "snooze", "send", "cancel"];
const ONE_OWNER_ASKS = ["read", "send", "cancel"];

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

export function ownershipFlow(clock: Clock, call: Call, passkey: PasskeyPort, initial: Ownership, home: () => void, oneOwner = false) {
  let current = initial,
    scope = "";
  return makeFlow(
    clock,
    ownershipStep(initial, oneOwner),
    ["waiting"],
    async (core, action, values) => {
      const display = (v: Ownership) => {
        current = v;
        const next = v.next && Date.parse(v.next) > 0 ? new Date(v.next).toLocaleString() : "";
        core.show({
          facts: {
            instance: v.instanceName || "Unassigned",
            organization: v.organizationName || "Unassigned",
            reminders: oneOwner ? "" : v.disabled ? "Off" : next ? "Next on " + next : "",
            recipient: v.recipient ?? "",
            scope: v.pending ? role(v.pending, oneOwner) : "",
          },
        });
        core.go(ownershipStep(v, oneOwner), undefined, {});
      };
      if (action === "init") return display(initial);
      if (action === "home") return home();
      if (oneOwner && ["disable", "business"].includes(action)) return;
      if (action === "disable") return core.go("disable");
      if (action === "technical" || action === "business") {
        scope = action === "technical" ? "instance" : "organization";
        core.show({ facts: { scope: role(scope, oneOwner), recipient: current.recipient ?? "" } });
        const step = current.choose ? (current.managed ? "bound" : "invite") : "transfer-" + scope;
        // Whom the instance proposes is in the field, and can be changed. Only "bound" is for them alone.
        return core.go(step, undefined, step !== "bound" && current.recipient ? { email: current.recipient } : {});
      }
      if (!(oneOwner ? ONE_OWNER_ASKS : ASKS).includes(action)) return;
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
export function acceptOwnerFlow(clock: Clock, call: Call, passkey: PasskeyPort, proof: string, leave: () => void, oneOwner = false) {
  /**
   * Shows that the role was not given, and why when Identity says it: the invitation, the person's account, or that it
   * could not be stored. No answer, or one that says nothing of the role, leaves that open only once the passkey's answer
   * was sent: Identity may have stored the role by then, and the node ends an answer that takes too long. The page then
   * says that it is not certain, as when Identity cannot tell, and asks for nothing again. Before that nothing was changed.
   */
  const notGiven = (core: Core, sent: boolean, answer?: Result<Reply>) => {
    const said = answer?.ok === false && answer.failure.kind === "refused" ? answer.failure : undefined;
    const refused = said !== undefined && said.status >= 400 && said.status < 500;
    const unchanged = said?.code === "ownership_not_changed" || (!refused && !sent);
    if (said?.code === "ownership_uncertain" || (!refused && !unchanged)) return core.go("uncertain", noticeOf("uncertain", said));
    const notice = unchanged ? "not-changed" : said && addressNotice(said);
    if (notice) return core.go("account", noticeOf(notice, said));
    // A browser may have sent the passkey's answer twice, and Identity refuses the second one.
    core.go("unavailable", sent ? noticeOf("sent", said) : undefined);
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
        let sent = false;
        const asking: Call = (body) => {
          sent = "credential" in body;
          return call(body);
        };
        try {
          if (action === "review") {
            const v = await call({ action, proof });
            if (!live()) return;
            if (!v.ok || !v.value.scope) return notGiven(core, sent, v);
            core.show({ facts: { scope: role(v.value.scope, oneOwner) } });
            return core.go(v.value.create ? "new" : "existing");
          }
          const form = core.state().step;
          if (action !== "accept" || !["new", "existing"].includes(form)) return;
          core.go("waiting");
          const v = await confirm(asking, passkey, { action, proof, name: values.name }, signal);
          if (!live()) return;
          if (typeof v === "string") return core.go(form, { id: v }, values);
          if (v.ok && v.value.accepted) {
            proof = "";
            return core.go("accepted", undefined, {});
          }
          notGiven(core, sent, v);
        } catch {
          if (live()) notGiven(core, sent);
        }
      });
    },
    "review",
  );
}
