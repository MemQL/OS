import { test, same } from "./harness";
import { fakePorts, settled } from "./fakes";
import { ownershipStep, ownershipFlow, acceptOwnerFlow } from "../src/flow/ownership";
test("ownership uses only the server's current choice and reminder", () => {
  same(ownershipStep({ instance: true, choose: true }), "choose", "self managed");
  same(ownershipStep({ instance: true, choose: true, managed: true }), "managed", "client");
  same(ownershipStep({ instance: true, organization: true, reminder: true }), "reminder", "both");
  same(ownershipStep({ instance: true, organization: true, disabled: true }), "off", "disabled");
  same(ownershipStep({ instance: true, organization: true, pending: "instance" }), "pending", "pending");
  same(ownershipStep({ instance: true }), "instance", "technical only");
  same(ownershipStep({ organization: true }), "organization", "business only");
});

test("ownership remains available when reminders are disabled", async () => {
  const p = fakePorts(),
    requests: unknown[] = [];
  const flow = ownershipFlow(
    p.clock,
    async (body) => {
      requests.push(body);
      return { instance: true, organization: true, disabled: body.action === "disable", reminder: body.action === "enable" };
    },
    p.passkey,
    { instance: true, organization: true },
    () => {},
  );
  await flow.act("disable");
  same(flow.state().step, "disable", "confirm first");
  same(requests, [], "no implicit dismissal");
  p.clock.advance(600);
  await flow.act("confirm");
  same(flow.state().step, "off", "permanent opt out");
  p.clock.advance(600);
  await flow.act("enable");
  same(flow.state().step, "reminder", "show now");
  same(requests, [{ action: "disable" }, { action: "enable" }], "only preferences changed");
});

test("a handoff link must be explicitly accepted and verified", async () => {
  const p = fakePorts(),
    ops: unknown[] = [];
  const flow = acceptOwnerFlow(
    p.clock,
    async (body) => {
      ops.push(body.action);
      if (body.action === "review") return { scope: "organization", create: true };
      if (!body.credential) return { challenge: "challenge", options: { publicKey: {} }, create: true };
      return { accepted: true };
    },
    p.passkey,
    "sensitive",
    () => {},
  );
  await settled();
  same(ops, ["review"], "opening is read only");
  same(flow.state().step, "new", "new recipient");
  p.clock.advance(600);
  await flow.act("accept", { name: "Recipient" });
  same(flow.state().step, "accepted", "explicit acceptance");
  same(ops, ["review", "accept", "accept"], "review, challenge, verification");
  same(JSON.stringify(flow.state()).includes("sensitive"), false, "no proof in rendered state");
});

test("initial organization invitations are distinct from transfers", async () => {
  for (const [current, action, step] of [
    [{ instance: true, choose: true }, "business", "invite"],
    [{ instance: true, choose: true, deferred: true }, "business", "invite"],
    [{ instance: true, choose: true, managed: true }, "business", "bound"],
    [{ instance: true, organization: true }, "business", "transfer-organization"],
    [{ organization: true }, "business", "transfer-organization"],
    [{ instance: true, organization: true }, "technical", "transfer-instance"],
    [{ instance: true }, "technical", "transfer-instance"],
  ] as const) {
    const p = fakePorts();
    const requests: unknown[] = [];
    const flow = ownershipFlow(p.clock, async (body) => {
      requests.push(body);
      return current;
    }, p.passkey, current, () => {});
    await settled();
    p.clock.advance(600);
    await flow.act(action);
    same(flow.state().step, step, "invitation form");
    same(requests, [], "opening the form does not send an invitation");
  }
});
