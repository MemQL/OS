// Signing in with a passkey: the sign-in node's challenge, the browser's
// prompt, the node's check, then a session.
import type { Failure, Ports, Result, Session } from "../ports";
import { callEnd, makeFlow, noticeOf, type Core, type Flow } from "./flow";
import { signInNotice } from "./refusal";

/** The steps of identity/sign-in, in order. */
export const SIGN_IN_STEPS: readonly string[] = ["start", "waiting", "finishing", "problem", "unsupported"];
export const EMAIL_STEPS = [...SIGN_IN_STEPS, "methods", "email", "sent", "confirm", "email-problem", "sending"];

/** The sign-in flow. It ends by handing the session to ends.signedIn. */
export function signInFlow(ports: Ports, ends: { signedIn(session: Session): void }, options?: {enabled: boolean;token?: string;path?: string}): Flow {
  const { identity, passkey } = ports;

  const mail = options?.enabled ? identity.email : undefined;
  const first = mail ? "methods" : "start";
  let token = options?.token;
  const fail = (core: Core, failure: Failure) => {
    const id = signInNotice(failure);
    if (id === "busy") core.gate.hold();
    core.go(mail ? "methods" : "problem", noticeOf(id, failure));
  };

  /** Back to the first step after a cancel, holding first when the answer was too many tries. */
  const back = (core: Core, answer: Result<unknown>) => {
    if (!answer.ok && signInNotice(answer.failure) === "busy") core.gate.hold();
    core.go(first);
  };

  return makeFlow(ports.clock, mail && token ? "confirm" : first, ["waiting", "finishing", "sending"], async (core, does, values) => {
    const at = core.state().step;
    if (mail) {
      if (does === "emailSignIn" && ["methods","sent","email-problem"].includes(at)) return core.go("email",undefined,{});
      if (does === "backEmail" && (at === "email" || at === "email-problem")) return core.go(first,undefined,{});
      const op = does === "sendLink" && at === "email" ? "request" :
        does === "completeEmail" && at === "confirm" && token ? "complete" :
        does === "cancelEmail" && (at === "sent" || at === "confirm") ? "cancel" : undefined;
      if (op) return core.run(async ({live}) => {
        const input = op === "complete" ? token : op === "request" ? values.email?.trim() : undefined;
        token = undefined;
        if (op === "request" && (!input || !input.includes("@") || input.length > 254)) return core.go("email-problem",undefined,{});
        core.go(op === "complete" ? "finishing" : "sending",undefined,{});
        const result = await mail(op,input, op === "request" ? options?.path : undefined);
        if (!live()) return;
        if (!result.ok || !result.value) return core.go("email-problem");
        if (op !== "complete") return core.go(op === "request" ? "sent" : first);
        const session = await identity.refresh();
        if (!live()) return;
        if (!session.ok || !callEnd(() => ends.signedIn(session.value))) return core.go("email-problem");
      });
    }
    if (does === "cancel") {
      if (at === "waiting") core.cancel();
      return;
    }
    if (does !== "passkeySignIn" || (at !== first && at !== "problem")) return;
    await core.run(async ({ signal, live }) => {
      if (!passkey.supported()) return core.go(mail ? "email" : "unsupported");
      core.go("waiting");
      const begun = await identity.loginBegin();
      if (!live()) return;
      if (signal.aborted) return back(core, begun);
      if (!begun.ok) return fail(core, begun.failure);
      const got = await passkey.get(begun.value.publicKey, signal);
      if (!live()) return;
      if (got.kind === "cancelled" || signal.aborted) return core.go(first);
      if (got.kind === "unsupported") return core.go(mail ? "email" : "unsupported");
      if (got.kind !== "credential") return core.go(mail ? "methods" : "problem", { id: "server" });
      core.go("finishing");
      const finished = await identity.loginFinish(begun.value.challengeId, got.credential);
      if (!live()) return;
      if (!finished.ok) return fail(core, finished.failure);
      const session = await identity.refresh();
      if (!live()) return;
      if (!session.ok) return core.go(mail ? "methods" : "problem", noticeOf("server", session.failure));
      core.gate.settle();
      // A page that fails after sign-in must not leave the person waiting.
      if (!callEnd(() => ends.signedIn(session.value))) core.go("problem", { id: "server" });
    });
  });
}
