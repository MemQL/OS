// Only explicit actions consume an invitation or an inbox proof. They live in
// this closure, never in the drawing, stored preferences or normal sign-in.
import type { Ports, SetupCall } from "../ports";
import { makeFlow } from "./flow";

export const OWNER_STEPS = [
  "locked",
  "invite",
  "details",
  "sent",
  "verify",
  "verified",
  "waiting",
  "finishing",
  "expired",
  "done",
  "claimed",
  "error",
] as const;

export function firstOwnerFlow(ports: Ports, call: SetupCall, first: string, secret: string, signIn: () => void) {
  const auth = "FirstOwner session";
  let details: Record<string, string> = {};
  return makeFlow(
    ports.clock,
    first,
    ["waiting"],
    async (core, action, values) => {
      const step = core.state().step;
      if (action === "identify") return core.show({ facts: { instance: location.hostname } });
      if (action === "cancel" && step === "waiting") return core.cancel();
      if (action === "signin" && (step === "done" || step === "claimed")) return signIn();
      if (action === "edit" && step === "sent") return core.go("details", undefined, details);
      if (action === "reload") {
        location.replace("/identity/setup");
        return;
      }
      await core.run(async ({ signal, live }) => {
        try {
          if (action === "create" && step === "verified") {
            if (!ports.passkey.supported()) return core.go("verified", { id: "unsupported" });
            core.go("waiting");
            const begin = await ports.identity.registerBegin(auth, "");
            if (!live()) return;
            if (signal.aborted) return core.go("verified", { id: "retry" });
            if (!begin.ok) {
              if (begin.failure.kind === "refused" && begin.failure.status === 403) return core.go("expired");
              return core.go("verified", { id: "retry" });
            }
            const credential = await ports.passkey.create(begin.value.publicKey, signal);
            if (!live()) return;
            if (credential.kind === "unsupported") return core.go("verified", { id: "unsupported" });
            if (signal.aborted || credential.kind !== "credential") return core.go("verified", { id: "retry" });
            const finish = await ports.identity.registerFinish(auth, begin.value.challengeId, "", credential.credential);
            if (!live()) return;
            if (finish.ok) return core.go("done");
            core.go("verified", { id: "retry" });
            return;
          }
          let next: string;
          if (action === "exchange" && step === "invite") next = await call("exchange", { invite: secret });
          else if (action === "verify" && step === "verify") next = await call("verify", { proof: secret });
          else if (action === "resume" && step === "finishing") next = await call("resume");
          else if (action === "send" && step === "details") {
            details = { first: values.first ?? "", last: values.last ?? "", email: values.email ?? "" };
            next = await call("send", details);
            if (live() && ["check", "error", "busy"].includes(next))
              return core.go("details", { id: next === "error" ? "retry" : next }, details);
          } else return;
          if (!live()) return;
          secret = "";
          if (next === "verified") details = {};
          core.go(["details", "sent", "verified", "expired", "claimed"].includes(next) ? next : "error", undefined, {});
        } catch {
          if (live()) core.go("error");
        }
      });
    },
    "identify",
  );
}
