// Reference controller kept in tests for comparison with the pre-MI4 behavior.
import { confirm, type Ownership, type Call } from "../src/flow/ownership";
import type { Clock, PasskeyPort } from "../src/ports";
import { makeFlow } from "../src/flow/flow";
export function ownershipStep(v: Ownership) {
  if (v.pending) return "pending";
  if (v.choose) return v.managed ? "managed" : "choose";
  if (v.instance && v.organization) return v.disabled ? "off" : v.reminder ? "reminder" : "both";
  return v.instance ? "instance" : v.organization ? "organization" : "problem";
}
const role = (scope: string) => (scope === "instance" ? "Instance Owner" : "Organization Owner");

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
        if (action === "send") core.go("waiting");
        try {
          const reply =
            action === "send"
              ? await confirm(call, passkey, { action: "invite", scope, email }, signal)
              : await call({ action: op });
          if (!live()) return;
          if (!reply) return core.go("problem");
          if (op === "snooze" || op === "defer") return home();
          display(reply);
        } catch {
          if (live()) core.go("problem");
        }
      });
    },
    "init",
  );
}
