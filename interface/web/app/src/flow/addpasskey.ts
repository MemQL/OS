// Adding a passkey with the code of an enrolment link: the sign-in node's
// challenge, the browser's prompt to make a passkey, then the node keeps it.
import type { Failure, Ports, Result } from "../ports";
import { callEnd, makeFlow, noticeOf, type Core, type Flow } from "./flow";
import { addPasskeyNotice } from "./refusal";

/** The steps of identity/add-passkey, in order. */
export const ADD_PASSKEY_STEPS: readonly string[] = ["start", "waiting", "done", "problem", "refused", "unsupported"];

/**
 * The add-passkey flow for the code. The code is held here only, never in
 * the state; it ends by calling ends.goSignIn when the person asks.
 */
export function addPasskeyFlow(ports: Ports, code: string, ends: { goSignIn(): void }): Flow {
  const { identity, passkey } = ports;
  const authorization = "Enrolment " + code;

  const fail = (core: Core, failure: Failure) => {
    const { step, id } = addPasskeyNotice(failure);
    if (id === "busy") core.gate.hold();
    core.go(step, noticeOf(id, failure));
  };

  /** Back to the first step after a cancel, holding first when the answer was too many tries. */
  const back = (core: Core, answer: Result<unknown>) => {
    if (!answer.ok && addPasskeyNotice(answer.failure).id === "busy") core.gate.hold();
    core.go("start");
  };

  return makeFlow(ports.clock, "start", ["waiting"], async (core, does, values) => {
    const at = core.state().step;
    if (does === "cancel") {
      if (at === "waiting") core.cancel();
      return;
    }
    if (does === "goSignIn") {
      if (at === "done") callEnd(() => ends.goSignIn()); // a throw leaves the flow at done
      return;
    }
    if (does !== "passkeyCreate" || (at !== "start" && at !== "problem")) return;
    const typed = { ...core.state().values, ...values };
    const label = typed.label ?? "";
    await core.run(async ({ signal, live }) => {
      if (!passkey.supported()) return core.go("unsupported", undefined, typed);
      core.go("waiting", undefined, typed);
      const begun = await identity.registerBegin(authorization, label);
      if (!live()) return;
      if (signal.aborted) return back(core, begun);
      if (!begun.ok) return fail(core, begun.failure);
      const made = await passkey.create(begun.value.publicKey, signal);
      if (!live()) return;
      if (made.kind === "cancelled" || signal.aborted) return core.go("start");
      if (made.kind === "unsupported") return core.go("unsupported");
      if (made.kind === "duplicate") return core.go("problem", { id: "duplicate" });
      if (made.kind !== "credential") return core.go("problem", { id: "server" });
      const kept = await identity.registerFinish(authorization, begun.value.challengeId, label, made.credential);
      if (!live()) return;
      // A passkey the sign-in node kept is kept, cancel or not.
      if (!kept.ok && signal.aborted) return back(core, kept);
      if (!kept.ok) return fail(core, kept.failure);
      core.gate.settle();
      core.go("done");
    });
  });
}
