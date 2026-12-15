// Signing in with a passkey: the sign-in node's challenge, the browser's
// prompt, the node's check, then a session.
import type { Failure, Ports, Session } from "../ports";
import { makeFlow, noticeOf, type Core, type Flow } from "./flow";
import { signInNotice } from "./refusal";

/** The steps of identity/sign-in, in order. */
export const SIGN_IN_STEPS: readonly string[] = ["start", "waiting", "finishing", "problem", "unsupported"];

/** The sign-in flow. It ends by handing the session to ends.signedIn. */
export function signInFlow(ports: Ports, ends: { signedIn(session: Session): void }): Flow {
  const { identity, passkey } = ports;

  const fail = (core: Core, failure: Failure) => {
    const id = signInNotice(failure);
    if (id === "busy") core.gate.hold();
    core.go("problem", noticeOf(id, failure));
  };

  return makeFlow(ports.clock, "start", ["waiting", "finishing"], async (core, does) => {
    const at = core.state().step;
    if (does === "cancel") {
      if (at === "waiting") core.cancel();
      return;
    }
    if (does !== "passkeySignIn" || (at !== "start" && at !== "problem")) return;
    await core.run(async ({ signal, live }) => {
      if (!passkey.supported()) return core.go("unsupported");
      core.go("waiting");
      const begun = await identity.loginBegin();
      if (!live()) return;
      if (!begun.ok) return fail(core, begun.failure);
      if (signal.aborted) return core.go("start");
      const got = await passkey.get(begun.value.publicKey, signal);
      if (!live()) return;
      if (got.kind === "cancelled" || signal.aborted) return core.go("start");
      if (got.kind === "unsupported") return core.go("unsupported");
      if (got.kind !== "credential") return core.go("problem", { id: "server" });
      core.go("finishing");
      const finished = await identity.loginFinish(begun.value.challengeId, got.credential);
      if (!live()) return;
      if (!finished.ok) return fail(core, finished.failure);
      const session = await identity.refresh();
      if (!live()) return;
      if (!session.ok) return core.go("problem", noticeOf("server", session.failure));
      core.gate.settle();
      ends.signedIn(session.value);
    });
  });
}
