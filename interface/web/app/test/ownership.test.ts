import { test, ok, same } from "./harness";
import { fakePorts, refused, settled, unreachable, type Script } from "./fakes";
import { OWNER_CONTENTS } from "./fixtures";
import { ACCEPT_STEPS, ONE_OWNER_SETTINGS, OWNER_SETTINGS, OWNER_STEPS, ownershipStep, ownershipFlow, acceptOwnerFlow, type Call, type Reply } from "../src/flow/ownership";
import type { Result } from "../src/ports";

/** Identity's answer of the reply. */
const answered = (value: Reply) => ({ ok: true, value }) as const;
/** The answer that asks for a passkey, a new one for a person who has no account. */
const asks = (create = false) => answered({ challenge: "challenge", options: { publicKey: {} }, create });

test("ownership uses only the server's current choice and reminder", () => {
  same(ownershipStep({ instance: true, choose: true }), "choose", "self managed");
  same(ownershipStep({ instance: true, choose: true, managed: true }), "managed", "client");
  same(ownershipStep({ instance: true, organization: true, reminder: true }), "reminder", "both");
  same(ownershipStep({ instance: true, organization: true, disabled: true }), "off", "disabled");
  same(ownershipStep({ instance: true, organization: true, pending: "instance" }), "pending", "pending");
  same(ownershipStep({ instance: true }), "instance", "technical only");
  same(ownershipStep({ organization: true }), "organization", "business only");
});

test("the one Owner hands on everything, and is asked for nothing else", async () => {
  const both = { instance: true, organization: true };
  for (const v of [both, { instance: true }, { ...both, reminder: true }, { ...both, disabled: true }, { instance: true, choose: true }, { instance: true, choose: true, managed: true }]) {
    same(ownershipStep(v, true), "both", JSON.stringify(v));
  }
  same([ownershipStep({ organization: true }, true), ownershipStep({ ...both, pending: "instance" }, true)], ["problem", "pending"], "the others");
  const p = fakePorts(),
    requests: unknown[] = [];
  const flow = ownershipFlow(
    p.clock,
    async (body) => (requests.push(body.action), answered({ ...both, pending: "instance", recipient: "next@example.test" })),
    p.passkey,
    both,
    () => {},
    true,
  );
  await settled();
  for (const refused of ["claim", "defer", "snooze", "disable", "enable", "confirm", "business"]) {
    p.clock.advance(600);
    await flow.act(refused);
    same([flow.state().step, requests], ["both", []], refused);
  }
  p.clock.advance(600);
  await flow.act("technical");
  same([flow.state().step, flow.state().facts?.scope], ["transfer-instance", "Owner"], "the form");
  p.clock.advance(600);
  await flow.act("read");
  same([flow.state().step, flow.state().facts?.scope], ["pending", "Owner"], "an open invitation");
  same(ONE_OWNER_SETTINGS.every((step) => OWNER_SETTINGS.includes(step)), true, "steps of the page");
});

test("ownership remains available when reminders are disabled", async () => {
  const p = fakePorts(),
    requests: unknown[] = [];
  const flow = ownershipFlow(
    p.clock,
    async (body) => {
      requests.push(body);
      return answered({ instance: true, organization: true, disabled: body.action === "disable", reminder: body.action === "enable" });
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

test("the address that the instance proposes for its next Owner is filled in, and another can be typed", async () => {
  for (const email of ["proposed@example.test", "another@example.test"]) {
    const p = fakePorts();
    const asked: unknown[] = [];
    const current = { instance: true, organization: true, managed: true, recipient: "proposed@example.test" };
    const flow = ownershipFlow(p.clock, async (body) => (asked.push(body.email), body.credential ? answered({ ...current, pending: "instance", recipient: email }) : asks()), p.passkey, current, () => {});
    await settled();
    same(flow.state().step, "both", "the page");
    p.clock.advance(600);
    await flow.act("technical");
    same([flow.state().step, flow.state().values], ["transfer-instance", { email: "proposed@example.test" }], "the form");
    p.clock.advance(600);
    await flow.act("send", { email });
    same(asked, [email, email], "who is invited");
    same(flow.state().step, "pending", "the invitation is open");
  }
});

test("a handoff link must be explicitly accepted and verified", async () => {
  const p = fakePorts(),
    ops: unknown[] = [];
  const flow = acceptOwnerFlow(
    p.clock,
    async (body) => {
      ops.push(body.action);
      if (body.action === "review") return answered({ scope: "organization", create: true });
      return body.credential ? answered({ accepted: true }) : asks(true);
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
      return answered(current);
    }, p.passkey, current, () => {});
    await settled();
    p.clock.advance(600);
    await flow.act(action);
    same(flow.state().step, step, "invitation form");
    same(requests, [], "opening the form does not send an invitation");
  }
});

/** The form that invites an Organization Owner, filled in, on a device whose passkeys answer as the script says. */
async function inviting(script: Partial<Script>, call: Call) {
  const p = fakePorts(script);
  const requests: Record<string, unknown>[] = [];
  const flow = ownershipFlow(p.clock, (body) => (requests.push(body), call(body)), p.passkey, { instance: true, choose: true }, () => {});
  await flow.act("business");
  await flow.act("send", { email: "next@example.test" });
  return { flow, requests, ...p };
}

/** What a passkey that was not used ends with, and the notice that says why. */
const NOT_CONFIRMED: [Partial<Script>, string][] = [
  [{ get: { kind: "cancelled" }, create: { kind: "cancelled" } }, "retry"],
  [{ get: { kind: "failed" }, create: { kind: "failed" } }, "retry"],
  [{ get: { kind: "unsupported" }, create: { kind: "unsupported" } }, "unsupported"],
  [{ supported: false }, "unsupported"],
];

test("an invitation without a passkey's confirmation is not sent, and the form says why", async () => {
  for (const [script, notice] of NOT_CONFIRMED) {
    const { flow, requests, clock } = await inviting(script, async (body) => (body.action === "read" ? answered({ instance: true, choose: true }) : asks()));
    const state = flow.state();
    same([state.step, state.notice, state.values], ["invite", { id: notice }, { email: "next@example.test" }], `after ${JSON.stringify(script)}`);
    ok(!requests.some((r) => r.credential), "a confirmation was sent");
    clock.advance(600);
    await flow.act("read");
    same(flow.state().step, "choose", "the form's Cancel still reads the assignments");
  }
});

test("an invitation whose email could not be sent keeps the form and says so", async () => {
  const { flow } = await inviting({}, async (body) => (body.credential ? refused(503, "invitation_not_sent", "ERR-1") : asks()));
  const state = flow.state();
  same([state.step, state.notice, state.values], ["invite", { id: "unsent", reference: "ERR-1" }, { email: "next@example.test" }], "the form");
});

/** Why an address cannot take an owner's role, and the notice that says so. */
const ADDRESS_REFUSED = [
  ["account_suspended", "account-suspended"],
  ["address_in_use", "address-in-use"],
  ["address_not_shown", "address-not-shown"],
] as const;

test("an invitation to an address that cannot take the role is not sent, and the form says why", async () => {
  for (const [code, notice] of ADDRESS_REFUSED) {
    const { flow, requests } = await inviting({}, async () => refused(403, code, "ERR-1"));
    const state = flow.state();
    same([state.step, state.notice, state.values], ["invite", { id: notice, reference: "ERR-1" }, { email: "next@example.test" }], code);
    ok(!requests.some((r) => r.credential), "a confirmation was sent");
  }
});

test("every form that invites an owner says why an address cannot take the role, and keeps what was typed", async () => {
  for (const [current, action, step] of [
    [{ instance: true, choose: true }, "business", "invite"],
    [{ instance: true, choose: true, managed: true, recipient: "next@example.test" }, "business", "bound"],
    [{ organization: true }, "business", "transfer-organization"],
    [{ instance: true }, "technical", "transfer-instance"],
  ] as const) {
    for (const [code, notice] of ADDRESS_REFUSED) {
      const p = fakePorts();
      const asked: Record<string, unknown>[] = [];
      const flow = ownershipFlow(p.clock, async (body) => (asked.push(body), refused(403, code, "ERR-1")), p.passkey, current, () => {});
      const typed: Record<string, string> = step === "bound" ? {} : { email: "next@example.test" };
      await flow.act(action);
      await flow.act("send", typed);
      const state = flow.state();
      same([state.step, state.notice, state.values], [step, { id: notice, reference: "ERR-1" }, typed], `${code} at ${step}`);
      same(asked, [{ action: "invite", scope: action === "technical" ? "instance" : "organization", email: "next@example.test" }], `what was asked at ${step}`);
      same(p.calls.filter((c) => c.startsWith("passkey.get")), [], `passkeys touched at ${step}`);
      const words = OWNER_CONTENTS.ownership.steps.find((s) => s.id === step)!.notices!.find((n) => n.id === notice)?.text ?? "";
      ok(words.includes("nothing was sent"), `${notice} at ${step} says: ${words}`);
    }
  }
});

test("a change that Identity refuses or never answers asks to review the assignments", async () => {
  for (const answer of [refused<Reply>(403, "forbidden"), refused<Reply>(429, "server"), unreachable<Reply>()]) {
    const { flow } = await inviting({}, async () => answer);
    same(flow.state().step, "problem", JSON.stringify(answer));
  }
  // Only the form of an invitation has words for an address.
  for (const [code] of ADDRESS_REFUSED) {
    const p = fakePorts();
    const flow = ownershipFlow(p.clock, async () => refused(403, code), p.passkey, { instance: true, choose: true }, () => {});
    await flow.act("claim");
    same([flow.state().step, flow.state().notice], ["problem", undefined], `${code} to somebody who takes the role themselves`);
  }
});

test("an owner role that a passkey did not confirm stays open to accept, and the page says what is missing", async () => {
  for (const create of [true, false]) {
    for (const [script, notice] of NOT_CONFIRMED) {
      const p = fakePorts(script);
      const flow = acceptOwnerFlow(p.clock, async (body) => (body.action === "review" ? answered({ scope: "organization", create }) : asks(create)), p.passkey, "proof", () => {});
      await settled();
      p.clock.advance(600);
      await flow.act("accept", create ? { name: "Recipient" } : {});
      const state = flow.state();
      same([state.step, state.notice, state.values], [create ? "new" : "existing", { id: notice }, create ? { name: "Recipient" } : {}], `after ${JSON.stringify(script)}`);
    }
    const p = fakePorts();
    const flow = acceptOwnerFlow(p.clock, async (body) => (body.action === "review" ? answered({ scope: "organization", create }) : body.credential ? refused(403, "forbidden") : asks(create)), p.passkey, "proof", () => {});
    await settled();
    p.clock.advance(600);
    await flow.act("accept", { name: "Recipient" });
    same(flow.state().step, "unavailable", "a passkey that is not the invited person's");
  }
});

test("an owner role whose person cannot take it says why, and the same page asks again", async () => {
  for (const [code, notice] of ADDRESS_REFUSED) {
    for (const at of ["review", "accept"]) {
      const p = fakePorts();
      let stands = false;
      const flow = acceptOwnerFlow(p.clock, async (body) => (
        body.action === at && !stands ? refused(403, code, "ERR-2")
        : body.action === "review" ? answered({ scope: "organization", create: false }) : body.credential ? answered({ accepted: true }) : asks()
      ), p.passkey, "proof", () => {});
      await settled();
      p.clock.advance(600);
      if (at === "accept") await flow.act("accept", {});
      same([flow.state().step, flow.state().notice], ["account", { id: notice, reference: "ERR-2" }], `${code} at ${at}`);
      stands = true;
      p.clock.advance(600);
      await flow.act("review");
      same([flow.state().step, flow.state().notice], ["existing", undefined], `the same page once ${code} is over`);
    }
  }
});

test("an owner role that could not be stored says that nothing was changed, and the same page tries again", async () => {
  for (const create of [true, false]) {
    const p = fakePorts();
    let stores = false;
    // Whoever is new has their account by then, so the page asks again how they accept.
    const flow = acceptOwnerFlow(p.clock, async (body) => (
      body.action === "review" ? answered({ scope: "organization", create: create && !stores })
      : !body.credential ? asks(create && !stores) : stores ? answered({ accepted: true }) : refused(503, "ownership_not_changed", "ERR-3")
    ), p.passkey, "proof", () => {});
    await settled();
    p.clock.advance(600);
    await flow.act("accept", { name: "Recipient" });
    same([flow.state().step, flow.state().notice], ["account", { id: "not-changed", reference: "ERR-3" }], "the page");
    same(OWNER_CONTENTS.acceptOwner.steps.find((s) => s.id === "account")!.notices!.find((n) => n.id === "not-changed")?.text, "Nothing was changed. Try again.", "its words");
    stores = true;
    p.clock.advance(600);
    await flow.act("review");
    p.clock.advance(600);
    await flow.act("accept", {});
    same(flow.state().step, "accepted", "the second try");
  }
});

test("an owner role that may have been handed over sends whoever accepted it to look, and offers no second try", async () => {
  for (const create of [true, false]) {
    const p = fakePorts(), sent: unknown[] = [];
    const flow = acceptOwnerFlow(p.clock, async (body) => {
      sent.push(body.action);
      return body.action === "review" ? answered({ scope: "instance", create }) : body.credential ? refused(503, "ownership_uncertain", "ERR-4") : asks(create);
    }, p.passkey, "proof", () => {});
    await settled();
    p.clock.advance(600);
    await flow.act("accept", { name: "Recipient" });
    same([flow.state().step, flow.state().notice], ["uncertain", { id: "uncertain", reference: "ERR-4" }], "the page");
    const step = OWNER_CONTENTS.acceptOwner.steps.find((s) => s.id === "uncertain")!;
    same(step.notices?.map((n) => n.text), ["It is not certain that the role was handed over. Look who holds it before you try again."], "its words");
    same(step.actions?.map((a) => a.does), ["leave"], "what it offers");
    const before = sent.length;
    p.clock.advance(600);
    await flow.act("accept", { name: "Recipient" });
    same(sent.length, before, "nothing is sent again");
  }
});

/** What a page hears when Identity says nothing of its own: a connection that ended, a proxy's page, an answer cut short. */
const NO_ANSWER: [string, () => Promise<Result<Reply>>][] = [
  ["a closed connection", async () => unreachable()],
  ["a bare 502", async () => refused(502, "server")],
  ["a bare 504", async () => refused(504, "server")],
  ["a bare 500", async () => refused(500, "")],
  ["an answer cut short", async () => refused(200, "server")],
  ["an answer that says nothing", async () => answered({})],
  ["a call that broke", () => Promise.reject(new Error("no answer"))],
];

test("no answer to an acceptance that was sent is not certain, and one before that changed nothing", async () => {
  for (const [name, silent] of NO_ANSWER) {
    for (const [at, step, notice, sent] of [
      ["review", "account", "not-changed", 1],
      ["challenge", "account", "not-changed", 2],
      ["credential", "uncertain", "uncertain", 3],
    ] as const) {
      const p = fakePorts(), asked: unknown[] = [];
      let silenced = true;
      const flow = acceptOwnerFlow(p.clock, async (body) => {
        const now = body.action === "review" ? "review" : body.credential ? "credential" : "challenge";
        asked.push(now);
        if (now === at && silenced) return silent();
        return now === "review" ? answered({ scope: "instance", create: false }) : now === "challenge" ? asks() : answered({ accepted: true });
      }, p.passkey, "proof", () => {});
      await settled();
      p.clock.advance(600);
      await flow.act("accept", {});
      same([flow.state().step, flow.state().notice], [step, { id: notice }], `${name} to the ${at}`);
      same(asked.length, sent, `what was asked with ${name} to the ${at}`);
      silenced = false;
      p.clock.advance(600);
      if (at === "credential") {
        await flow.act("accept", {});
        same(asked.length, sent, `nothing is sent again after ${name}`);
      } else {
        await flow.act("review");
        same(flow.state().step, "existing", `the same page asks again after ${name} to the ${at}`);
      }
    }
  }
});

// A browser can send a request again by itself when its connection ends without a word. If the first one handed the
// role over, the second is refused, and the page hears of that one alone. So it says where to look.
test("an acceptance that Identity refuses says so, and where to look once it was sent", async () => {
  for (const status of [400, 403, 429]) {
    for (const at of ["review", "challenge", "credential"]) {
      const p = fakePorts();
      const flow = acceptOwnerFlow(p.clock, async (body) => {
        const now = body.action === "review" ? "review" : body.credential ? "credential" : "challenge";
        return now === at ? refused(status, "server") : now === "review" ? answered({ scope: "instance", create: false }) : asks();
      }, p.passkey, "proof", () => {});
      await settled();
      p.clock.advance(600);
      await flow.act("accept", {});
      same([flow.state().step, flow.state().notice], ["unavailable", at === "credential" ? { id: "sent" } : undefined], `${status} to the ${at}`);
    }
  }
  const step = OWNER_CONTENTS.acceptOwner.steps.find((s) => s.id === "unavailable")!;
  same(step.notices?.map((n) => n.text), ["If this goes on, sign in and look who holds the role."], "its words");
});

test("the owner screens have every step and every notice their flows show", () => {
  const steps = (name: keyof typeof OWNER_CONTENTS) => OWNER_CONTENTS[name].steps;
  for (const [name, needed] of [["ownership", OWNER_SETTINGS], ["acceptOwner", ACCEPT_STEPS], ["firstOwner", OWNER_STEPS]] as const) {
    same(needed.filter((id) => !steps(name).some((s) => s.id === id)), [], `steps missing from ${name}`);
  }
  for (const [name, ids, notices] of [
    ["ownership", ["invite", "bound", "transfer-organization", "transfer-instance"], ["retry", "unsupported", "unsent", "account-suspended", "address-in-use", "address-not-shown"]],
    ["acceptOwner", ["new", "existing"], ["retry", "unsupported"]],
    ["acceptOwner", ["account"], ["account-suspended", "address-in-use", "address-not-shown", "not-changed"]],
    ["acceptOwner", ["unavailable"], ["sent"]],
    ["acceptOwner", ["uncertain"], ["uncertain"]],
  ] as const) {
    for (const id of ids) {
      const has = steps(name).find((s) => s.id === id)?.notices?.map((n) => n.id) ?? [];
      same(notices.filter((n) => !has.includes(n)), [], `notices missing from ${name}/${id}`);
    }
  }
});
