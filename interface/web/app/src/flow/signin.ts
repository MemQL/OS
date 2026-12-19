// Signing in with a passkey: the sign-in node's challenge, the browser's
// prompt, the node's check, then a session.
import type { Failure, Ports, Result, Session } from "../ports";
import { callEnd, makeFlow, noticeOf, type Core, type Flow } from "./flow";
import { PAUSE_MS } from "./gate";
import { validEmail } from "./forms";
import { signInNotice } from "./refusal";

/** The steps of identity/sign-in, in order. */
export const SIGN_IN_STEPS: readonly string[] = ["start", "waiting", "finishing", "problem", "unsupported"];
export const EMAIL_STEPS = ["waiting", "finishing", "methods", "email", "sent", "confirm", "email-problem", "sending", "await-code", "other-browser", "show-code", "code-ended"];

/** The sign-in flow. It ends by handing the session to ends.signedIn. */
export function signInFlow(ports: Ports, ends: { signedIn(session: Session): void; changeLook?(): Promise<boolean> }, options?: {enabled: boolean; token?: string; path?: string; transfer?: boolean; pending?: boolean}): Flow {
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

  const transfer = !!(mail && options?.transfer && identity.generateEmailCode);
  const initial = mail && token ? (transfer && !options?.pending ? "other-browser" : "confirm")
    : transfer && options?.pending ? "sent" : first;
  let stopTimer = () => {};
  let expiresAt = 0;
  const hide = (core: Core) => {
    stopTimer();
    token = undefined;
    core.show({facts:{}});
    core.go("code-ended", undefined, {});
  };
  let choosing = false;
  const flow = makeFlow(ports.clock, initial, ["waiting", "finishing", "sending"], async (core, does, values) => {
    const at = core.state().step;
    if (choosing) return;
    if (does === "changeLook" && ends.changeLook && (at === first || (mail && at === "email"))) {
      // Keep only an email draft in this flow. No sign-in fragment, code
      // or field value is passed to the picker or the browser preference.
      const draft: Record<string,string> = {};
      if (at === "email" && values.email) draft.email = values.email;
      core.go(at, undefined, draft);
      choosing = true;
      try {
        if (!(await ends.changeLook())) core.go(at, {id:"lookload"}, draft);
      } finally {
        choosing = false;
      }
      return;
    }
    if (mail) {
      if (does === "enterCode" && at === "sent" && transfer) return core.go("await-code", undefined, {});
      if (does === "backToLink" && at === "await-code") return core.go("sent", undefined, {});
      if (does === "emailSignIn" && ["methods", "sent", "await-code", "email-problem"].includes(at)) {
        token = undefined;
        return core.go("email", undefined, {});
      }
      if (does === "backEmail" && ["email", "email-problem", "code-ended"].includes(at)) return core.go(first, undefined, {});
      if (does === "useAnotherBrowser" && at === "confirm" && transfer && token) return core.go("other-browser");
      if (does === "copyCode" && at === "show-code") {
        const digits = core.state().facts?.code?.replace(/ /g, "");
        if (!digits || !/^[0-9]{8}$/.test(digits) || ports.clock.now() >= expiresAt) return hide(core);
        let copied = false;
        try {
          if (ports.copyText) {
            await ports.copyText(digits);
            copied = true;
          }
        } catch { /* A browser may refuse clipboard access. */ }
        if (core.state().step !== "show-code") return;
        if (ports.clock.now() >= expiresAt) return hide(core);
        return core.go("show-code", {id: copied ? "copied" : "manual"});
      }
      if (does === "dismissCode" && (at === "other-browser" || at === "show-code")) return hide(core);
      if (does === "generateCode" && at === "other-browser" && transfer && token) {
        return core.run(async ({live}) => {
          if (!token) return;
          const link = token;
          token = undefined;
          core.go("sending", undefined, {});
          const result = await identity.generateEmailCode!(link);
          if (!live()) return;
          if (!result.ok) return core.go("email-problem");
          const {code, seconds} = result.value;
          // Keep the number still and selectable while it is being copied.
          expiresAt = ports.clock.now() + seconds * 1000;
          const expires = new Date(expiresAt).toLocaleTimeString();
          core.show({facts: {code: code.slice(0,4) + " " + code.slice(4), expires}});
          stopTimer = ports.clock.after(seconds * 1000, () => hide(core));
          core.go("show-code");
        });
      }
      const op = does === "sendLink" && at === "email" ? "request" :
        does === "completeEmail" && at === "confirm" && token ? "complete" :
        does === "redeemCode" && at === "await-code" && transfer ? "redeem" :
        does === "cancelEmail" && ["sent","confirm","await-code"].includes(at) ? "cancel" : undefined;
      if (op === "request" && !validEmail(values.email?.trim() ?? "")) return;
      const digits = values.code?.replace(/[\s-]/g, "") ?? "";
      if (op === "redeem" && !/^[0-9]{8}$/.test(digits)) return;
      if (op) return core.run(async ({live}) => {
        const input = op === "complete" ? token : op === "request" ? values.email?.trim() : op === "redeem" ? digits : undefined;
        token = undefined;
        core.go(op === "complete" || op === "redeem" ? "finishing" : "sending", undefined, {});
        const started = ports.clock.now();
        const result = await mail(op, input, op === "request" ? options?.path : undefined);
        if (!live()) return;
        if (!result.ok || !result.value) {
          if (op === "redeem") {
            // Once the retry field reappears even an immediate paste should
            // work. Keep the normal minimum interval between submissions.
            const left = started + PAUSE_MS - ports.clock.now();
            if (left > 0) await new Promise<void>(resolve => ports.clock.after(left, resolve));
            if (live()) core.go("await-code", {id: !result.ok && result.failure.kind === "unreachable" ? "unreachable" : "wrong"}, {});
            return;
          }
          // A cookie may be for an unrelated request. Offer transfer only
          // after confirmation fails, never spend the token automatically.
          if (op === "complete" && transfer && !result.ok && result.failure.kind === "refused" && result.failure.status === 401) {
            token = input;
            return core.go("other-browser");
          }
          return core.go("email-problem");
        }
        if (op === "request") {
          core.show({off: transfer ? [] : ["entercode"]});
          return core.go("sent");
        }
        if (op === "cancel") return core.go(first);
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
  return { ...flow, reset() { stopTimer(); flow.reset(); } };
}
