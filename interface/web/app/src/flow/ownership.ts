export { firstOwnerFlow, OWNER_STEPS } from "./firstowner";
// The owner settings screen comes with the ceremonies it starts, when it opens.
export { ownerSettings } from "./owner-settings";
// The host only draws the steps offered by Identity. The server owns the
// reminder clock and rechecks both assignments at every change.
import type { Clock, PasskeyPort } from "../ports";
import { makeFlow } from "./flow";

export interface Ownership {
  revision?: string;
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
export type Call = (body: Record<string, unknown>) => Promise<Reply | undefined>;
export const ACCEPT_STEPS = ["checking", "new", "existing", "waiting", "accepted", "unavailable"];
const role = (scope: string) => (scope === "instance" ? "Instance Owner" : "Organization Owner");

export async function confirm(call: Call, passkey: PasskeyPort, request: Record<string, unknown>, signal: AbortSignal) {
  const challenge = await call(request);
  if (
    !challenge?.challenge ||
    !challenge.options?.publicKey ||
    signal.aborted ||
    (request.action === "invite" && challenge.create)
  )
    return;
  const result = challenge.create
    ? await passkey.create(challenge.options.publicKey, signal)
    : await passkey.get(challenge.options.publicKey, signal);
  if (result.kind !== "credential" || signal.aborted) return;
  return call({ ...request, challenge: challenge.challenge, credential: result.credential });
}

// The fragment is kept in this closure. Opening a link never accepts it.
export function acceptOwnerFlow(clock: Clock, call: Call, passkey: PasskeyPort, proof: string, leave: () => void) {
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
            if (!v?.scope) return core.go("unavailable");
            core.show({ facts: { scope: role(v.scope) } });
            return core.go(v.create ? "new" : "existing");
          }
          if (action !== "accept" || !["new", "existing"].includes(core.state().step)) return;
          core.go("waiting");
          const v = await confirm(call, passkey, { action, proof, name: values.name }, signal);
          if (!live()) return;
          if (v?.accepted) {
            proof = "";
            return core.go("accepted", undefined, {});
          }
          core.go("unavailable");
        } catch {
          if (live()) core.go("unavailable");
        }
      });
    },
    "review",
  );
}
