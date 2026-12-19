import { test, ok, same } from "./harness";
import { fakePorts } from "./fakes";
import { firstOwnerFlow } from "../src/flow/firstowner";
test("ownership needs an explicit exchange and verification before a first passkey", async () => {
  const p = fakePorts(),
    ops: string[] = [];
  const flow = firstOwnerFlow(
    p,
    async (op) => {
      ops.push(op);
      return op === "exchange" ? "details" : op === "send" ? "sent" : "verified";
    },
    "invite",
    "secret",
    () => {},
  );
  await flow.act("create");
  same(ops, [], "no early passkey");
  p.clock.advance(600);
  await flow.act("exchange");
  same(flow.state().step, "details", "after exchange");
  p.clock.advance(600);
  await flow.act("send", { first: "A", last: "B", email: "ab@example.test" });
  same(flow.state().step, "sent", "after send");
  same(ops, ["exchange", "send"], "request");
  ok(!JSON.stringify(flow.state()).includes("secret"), "no secret");
  const link = firstOwnerFlow(
    p,
    async (op) => {
      ops.push(op);
      return "verified";
    },
    "verify",
    "proof",
    () => {},
  );
  await link.act("verify");
  same(link.state().step, "verified", "inbox");
  p.clock.advance(600);
  await link.act("create");
  same(link.state().step, "done", "finished");
  same(ops, ["exchange", "send", "verify"], "no implicit login");
});

test("first-owner setup keeps verification separate from login and handles device failures", async () => {
  let sessions = 0;
  for (const [supported, step] of [
    [true, "retry"],
    [false, "unsupported"],
  ] as const) {
    const p = fakePorts({ supported, create: { kind: "cancelled" } });
    const flow = firstOwnerFlow(
      p,
      async () => "verified",
      "verified",
      "",
      () => sessions++,
    );
    same(flow.state().facts?.instance, location.hostname, "check the address");
    await flow.act("create");
    same(flow.state().step, "verified", "pause without creating the owner");
    same(flow.state().notice?.id, step, "specific reason for pausing");
    await flow.act("signin");
    same(sessions, 0, "no session");
  }
  const p = fakePorts();
  const expired = firstOwnerFlow(
    p,
    async () => "expired",
    "verify",
    "proof",
    () => sessions++,
  );
  await expired.act("verify");
  same(expired.state().step, "expired", "invalid link");
  await expired.act("create");
  same(p.calls, [], "no registration");
});
