// Adding a passkey, with the code of an enrolment link or as a signed-in
// person: the sign-in node's challenge, the browser's prompt to make a
// passkey, then the node keeps it.
import type { Challenge, Failure, Ports, Result } from "../ports";
import { callEnd, makeFlow, noticeOf, type Core, type Flow } from "./flow";
import { addPasskeyNotice } from "./refusal";

/** The steps of identity/add-passkey, in order. */
export const ADD_PASSKEY_STEPS: readonly string[] = ["start", "waiting", "done", "another", "added", "problem", "refused", "unsupported"];

/**
 * Those that a link's flow goes through, and those of a signed-in person's. A view is drawn
 * only when it has each step asked for, and a node of the version before gives one without all.
 */
export const LINK_PASSKEY_STEPS: readonly string[] = ADD_PASSKEY_STEPS.filter((step) => step !== "added");
export const OWN_PASSKEY_STEPS: readonly string[] = ADD_PASSKEY_STEPS.filter((step) => step !== "another");

/** The sign-in node's two calls, with what authorizes them already said. */
export interface PasskeyCalls {
  begin(label: string): Promise<Result<Challenge>>;
  finish(challengeId: string, label: string, credential: unknown): Promise<Result<{ label: string }>>;
}

/**
 * The add-passkey flow for the code. The code is held here only, never in
 * the state; it ends by calling ends.goSignIn when the person asks. Whoever
 * had a passkey before is told that it still lets its holder in, and
 * ends.openPasskeys leads to where it is removed.
 */
export function addPasskeyFlow(ports: Ports, code: string, ends: { goSignIn(): void; openPasskeys?(): void }): Flow {
  const { identity } = ports;
  const authorization = "Enrolment " + code;
  const calls: PasskeyCalls = {
    begin: (label) => identity.registerBegin(authorization, label),
    finish: (challengeId, label, credential) => identity.registerFinish(authorization, challengeId, label, credential),
  };
  return adding(ports, calls, "start", {
    step: "done", again: "another", ends: { goSignIn: () => ends.goSignIn(), openPasskeys: () => ends.openPasskeys?.() }, at: ["done", "another"],
  });
}

/**
 * The add-passkey flow of a signed-in person, whose session authorizes the
 * calls. They may go on without one, from every step that waits for them. A
 * browser without passkeys says so first. When the screen is taken down, the
 * browser's prompt is closed and nothing more is sent.
 */
export function addOwnPasskeyFlow(ports: Pick<Ports, "passkey" | "clock">, calls: PasskeyCalls, goOn: () => void): Flow {
  const first = ports.passkey.supported() ? "start" : "unsupported";
  const flow = adding(ports, calls, first, { step: "added", ends: { goOn }, at: ["start", "added", "problem", "unsupported"] });
  return { ...flow, dispose: () => flow.reset() };
}

/**
 * The flow from its first step to done: the step once the passkey is kept, the one for whoever had
 * another before, and what ends the flow at which steps.
 */
function adding(
  ports: Pick<Ports, "passkey" | "clock">,
  calls: PasskeyCalls,
  first: string,
  done: { step: string; again?: string; at: readonly string[]; ends: Record<string, () => void> },
): Flow {
  const { passkey } = ports;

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

  return makeFlow(ports.clock, first, ["waiting"], async (core, does, values) => {
    const at = core.state().step;
    if (does === "cancel") {
      if (at === "waiting") core.cancel();
      return;
    }
    const end = Object.hasOwn(done.ends, does) && done.ends[does];
    if (end) {
      if (done.at.includes(at)) callEnd(end); // a throw leaves the flow at its step
      return;
    }
    if (does !== "passkeyCreate" || (at !== "start" && at !== "problem")) return;
    const typed = { ...core.state().values, ...values };
    const label = typed.label ?? "";
    await core.run(async ({ signal, live }) => {
      if (!passkey.supported()) return core.go("unsupported", undefined, typed);
      core.go("waiting", undefined, typed);
      const begun = await calls.begin(label);
      if (!live()) return;
      if (signal.aborted) return back(core, begun);
      if (!begun.ok) return fail(core, begun.failure);
      const made = await passkey.create(begun.value.publicKey, signal);
      if (!live()) return;
      if (made.kind === "cancelled" || signal.aborted) return core.go("start");
      if (made.kind === "unsupported") return core.go("unsupported");
      if (made.kind === "duplicate") return core.go("problem", { id: "duplicate" });
      if (made.kind !== "credential") return core.go("problem", { id: "server" });
      const kept = await calls.finish(begun.value.challengeId, label, made.credential);
      if (!live()) return;
      // A passkey the sign-in node kept is kept, cancel or not.
      if (!kept.ok && signal.aborted) return back(core, kept);
      if (!kept.ok) return fail(core, kept.failure);
      core.gate.settle();
      const had = (begun.value.publicKey as { excludeCredentials?: unknown[] } | undefined)?.excludeCredentials;
      core.go((had?.length && done.again) || done.step);
    });
  });
}
