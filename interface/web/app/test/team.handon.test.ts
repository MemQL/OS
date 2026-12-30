// Handing the instance on, on both sides.
import { test, ok, same } from "./harness";
import { fakePorts, refused, settled, unreachable, type Script } from "./fakes";
import type { Result } from "../src/ports";
import { handOnFlow, takeOnFlow, type HandOver } from "../src/flow/team/handon";
import type { TeamMate } from "../src/flow/team/common";
import type { Flow } from "../src/flow/flow";

/** What losing the place on the team means, by the days that the tests have. */
export const MEANS = "They can be brought back within 30 days. Their data is erased after 40 days, and that can’t be undone.";
export const ANA: TeamMate = { id: "ana", name: "Ana", email: "ana@example.test", role: "member", me: false };
export const BEN: TeamMate = { id: "ben", name: "Ben", email: "ben@example.test", role: "member", me: false };
export const PEOPLE: TeamMate[] = [
  { id: "me", name: "Olga", email: "olga@example.test", role: "owner", me: true },
  { id: "mia", name: "Mia", email: "mia@example.test", role: "manager", me: false }, ANA, BEN,
];
/** Identity's answer that asks for a passkey. */
export const asksFor = (create = false) => ({ ok: true, value: { challenge: "c", options: { publicKey: {} }, create } }) as const;

/** Presses one after the other, each once the pause before it has passed. */
export function presser(flow: Flow, clock: { advance(ms: number): void }) {
  return async (does: string, values?: Record<string, string>, item?: string) => {
    clock.advance(600);
    await flow.act(does, values, item);
    await settled();
    return flow.state();
  };
}

const owner = { instance: true, instanceName: "Olga" };

async function giving(answer: (body: Record<string, unknown>) => Result<object>, script: Partial<Script> = {}, people: () => Promise<TeamMate[] | undefined> = async () => PEOPLE) {
  const p = fakePorts(script);
  const asked: Record<string, unknown>[] = [];
  const went: string[] = [];
  const flow = handOnFlow({ clock: p.clock, passkey: p.passkey, people, call: async (body) => (asked.push(body), answer(body)) }, { home: () => went.push("home"), manager: () => went.push("manager") });
  await settled();
  return { flow, asked, went, press: presser(flow, p.clock) };
}

test("the Owner chooses whom and who is their own team, and the passkey is for what the page shows", async () => {
  const { flow, asked, press } = await giving((body) => (body.action === "read" ? { ok: true, value: owner } : body.credential ? { ok: true, value: { ...owner, pending: "instance", recipient: "next@example.test" } } : asksFor()));
  same([flow.state().step, flow.state().facts], ["both", { instance: "Olga", recipient: "" }], "the page");
  await press("technical");
  let state = await press("next", { email: "next@example.test" });
  same([state.step, state.items?.map((i) => [i.label, i.marks])], ["team", [["Ana", []], ["Ben", []]]], "members alone, and nobody is chosen beforehand");
  await press("tick", undefined, "ana");
  await press("tick", undefined, "mia"); // not on the list
  state = await press("next");
  same([state.step, state.facts], ["confirm", { recipient: "next@example.test", team: "Ana" }], "what is signed");
  same(asked.length, 1, "nothing was asked before the confirmation");
  state = await press("send");
  const invite = { action: "invite", scope: "instance", email: "next@example.test", team: ["ana"] };
  same(asked.slice(1), [invite, { ...invite, challenge: "c", credential: { id: "key-1" } }], "the calls");
  same([state.step, state.facts?.recipient], ["pending", "next@example.test"], "the invitation is open");
});

test("whoever gets the instance is not offered as the team of the Owner, and a team of nobody is no question", async () => {
  const { press } = await giving(() => ({ ok: true, value: owner }), {}, async () => [PEOPLE[0]!, ANA]);
  await press("technical");
  same((await press("next", { email: " ANA@example.test " })).step, "confirm", "Ana was the only member");
});

test("a team that can't be read is no empty one", async () => {
  const { press } = await giving(() => ({ ok: true, value: owner }), {}, async () => undefined);
  await press("technical");
  const state = await press("next", { email: "next@example.test" });
  same([state.step, state.notice, state.values.email], ["transfer-instance", { id: "people" }, "next@example.test"], "the form says so");
});

test("an invitation that is refused goes back to what it is about, with everything that was typed and chosen", async () => {
  for (const [code, step] of [["handover_own_team", "team"], ["address_in_use", "transfer-instance"], ["invitation_not_sent", "transfer-instance"]] as const) {
    const { press } = await giving((body) => (body.action === "read" ? { ok: true, value: owner } : refused(403, code, "ERR-1")));
    await press("technical");
    await press("next", { email: "next@example.test" });
    await press("tick", undefined, "ben");
    await press("next");
    let state = await press("send");
    same([state.step, state.notice, state.values.email], [step, { id: code.replace(/_/g, "-"), reference: "ERR-1" }, "next@example.test"], code);
    if (step !== "team") state = await press("next", state.values);
    same(state.items?.map((i) => i.marks), [[], ["Chosen"]], `${code}: who was chosen`);
  }
});

test("a passkey that was not touched sends nothing, and no answer after one is told as not certain", async () => {
  for (const [script, answer, step, notice] of [
    [{ get: { kind: "cancelled" } }, unreachable(), "confirm", "retry"],
    [{ supported: false }, unreachable(), "confirm", "unsupported"],
    [{}, unreachable(), "problem", "uncertain"],
  ] as [Partial<Script>, Result<object>, string, string][]) {
    const { press } = await giving((body) => (body.action === "read" ? { ok: true, value: owner } : body.credential ? answer : asksFor()), script);
    await press("technical");
    await press("next", { email: "next@example.test" });
    await press("next");
    const state = await press("send");
    same([state.step, state.notice?.id, state.facts?.recipient !== undefined], [step, notice, true], notice);
  }
});

test("only the Owner is offered to hand it on", async () => {
  const { flow } = await giving(() => refused(403, "server"));
  same([flow.state().step, flow.state().notice], ["problem", { id: "not-yours" }], "the page");
});

const REVIEW: HandOver = {
  scope: "instance", create: false, revision: "r1", daysToKeep: 7, daysToBringBack: 30, erasedAfterDays: 40,
  former: { userId: "olga", name: "Olga", goesOn: [{ id: "s", name: "Shop", says: "The website Shop is published by them." }] },
  manager: { userId: "mia", name: "Mia" },
  team: [{ userId: "ana", name: "Ana" }],
  broughtIn: [{ userId: "ben", name: "Ben", goesOn: [{ id: "n", name: "News", says: "News is sent by them." }] }, { userId: "cem", name: "Cem", suspended: true }],
  roles: [{ id: "sales", name: "Sales" }, { id: "news", name: "Newsletter" }],
};

async function taking(answer: (body: Record<string, unknown>, asked: number) => Result<object>, script: Partial<Script> = {}) {
  const p = fakePorts(script);
  const asked: Record<string, unknown>[] = [];
  const flow = takeOnFlow({ clock: p.clock, passkey: p.passkey, call: async (body) => (asked.push(body), answer(body, asked.length)) }, "proof", () => {});
  await settled();
  return { flow, asked, press: presser(flow, p.clock) };
}
const accepts = (body: Record<string, unknown>): Result<object> => (body.action === "review" ? { ok: true, value: REVIEW } : body.credential ? { ok: true, value: { accepted: true } } : asksFor());

test("whoever accepts says what becomes of everybody, nothing is answered beforehand, and all of it is on the last page", async () => {
  const { flow, asked, press } = await taking(accepts);
  same([flow.state().step, flow.state().facts, asked], ["offer", { former: "Olga", manager: "Mia" }, [{ action: "review", proof: "proof" }]], "reading changes nothing");
  same([(await press("next")).step, flow.state().values], ["former", {}], "nothing is chosen");
  same((await press("next", { former: "member" })).step, "former-roles", "a member needs roles");
  same((await press("next")).notice, { id: "role-missing" }, "one at least");
  await press("tick", undefined, "sales");
  let state = await press("next");
  same([state.step, state.off, state.facts], ["manager", ["field.manager-else"], { manager: "Mia", means: MEANS }], "the Manager may stay it");
  same((await press("next", { manager: "gone" })).step, "keep", "whom they brought in");
  state = await press("next", { keep: "some" });
  same([state.step, state.items?.map((i) => i.label)], ["people", ["Ben", "Cem (suspended)"]], "who stays");
  await press("tick", undefined, "cem");
  state = await press("next");
  same([state.step, state.facts], ["existing", { "former-is": "Olga: member with Sales", "manager-is": "Mia: not on the team any more", stay: "Cem (suspended)", go: "Ben", means: MEANS, "goes-on": "2, listed below" }], "what is signed");
  same(state.items?.map((i) => [i.label, i.marks]), [["Shop", ["Olga"]], ["News", ["Ben"]]], "what goes on through whoever loses something");
  same(asked.length, 1, "nothing was sent so far");
  same((await press("accept")).step, "accepted", "it is theirs");
  const says = { action: "accept", proof: "proof", revision: "r1", former: { is: "member", roles: ["sales"] }, manager: { is: "gone", keep: ["cem"] } };
  same(asked.slice(1), [says, { ...says, challenge: "c", credential: { id: "key-1" } }], "the calls");
  ok(!JSON.stringify(flow.state()).includes("proof"), "the link is on the page");
});

test("with the former Owner as the Manager the other one stops, and deciding later says so by no list", async () => {
  const { asked, press } = await taking(accepts);
  await press("next");
  let state = await press("next", { former: "manager" });
  same([state.step, state.off], ["manager", ["field.manager"]], "there is one Manager");
  await press("next", { "manager-else": "gone" });
  state = await press("next", { keep: "later" });
  same(state.facts, { "former-is": "Olga: the Manager", team: "Ana", "manager-is": "Mia: not on the team any more", later: "Ben, Cem (suspended). They leave after 7 days, unless you keep them.", means: MEANS, "goes-on": "1, listed below" }, "what is signed");
  await press("accept");
  same([asked[1]?.former, asked[1]?.manager], [{ is: "manager" }, { is: "gone" }], "no list");
});

test("somebody new says their name and makes a passkey, and an instance without a Manager asks about none", async () => {
  const { asked, press } = await taking((body) => (body.action === "review" ? { ok: true, value: { ...REVIEW, create: true, manager: undefined, broughtIn: undefined } } : body.credential ? { ok: true, value: { accepted: true } } : asksFor(true)));
  await press("next");
  same((await press("next", { former: "gone" })).step, "new", "the last page");
  same((await press("accept", { name: " Nia " })).step, "accepted", "accepted");
  same([asked[1]?.name, asked[1]?.manager, asked[2]?.credential], ["Nia", undefined, { id: "key-2" }], "a new passkey for the name");
});

test("when something has changed the page reads it anew and keeps the answers that still fit", async () => {
  let changed = false;
  const { asked, press } = await taking((body) => {
    if (body.action === "review") return { ok: true, value: changed ? { ...REVIEW, revision: "r2", roles: [{ id: "news", name: "Newsletter" }] } : REVIEW };
    changed = true;
    return refused(403, "roles_look_again", "ERR-1");
  });
  await press("next");
  await press("next", { former: "member" });
  await press("tick", undefined, "sales");
  await press("tick", undefined, "news");
  await press("next");
  await press("next", { manager: "manager" });
  let state = await press("accept");
  same([state.step, state.notice], ["offer", { id: "roles-look-again", reference: "ERR-1" }], "from the beginning");
  await press("next");
  state = await press("next", { former: state.values.former! });
  same(state.items?.map((i) => [i.id, i.marks]), [["news", ["Chosen"]]], "the role that is there still is chosen still");
  await press("next");
  await press("next");
  await press("accept");
  same(asked[asked.length - 2]?.revision, "r2", "what is signed now");
});

test("a suspended Manager can't become a member, and the page says it before the passkey", async () => {
  const { asked, press } = await taking(() => ({ ok: true, value: { ...REVIEW, manager: { ...REVIEW.manager!, suspended: true } } }));
  await press("next");
  await press("next", { former: "gone" });
  const state = await press("next", { manager: "member" });
  same([state.step, state.notice, asked.length], ["manager", { id: "manager-suspended" }, 1], "the question");
});

test("while there are several Owners both sides read whom to ask", async () => {
  const { flow } = await giving(() => refused(403, "owners_several"));
  same([flow.state().step, flow.state().notice], ["problem", { id: "owners-several" }], "an Owner who opens the page");
  const { press } = await giving((body) => (body.action === "read" ? { ok: true, value: owner } : refused(403, "owners_several")));
  await press("technical");
  await press("next", { email: "next@example.test" });
  await press("next");
  const state = await press("send");
  same([state.step, state.notice?.id], ["problem", "owners-several"], "an Owner who sends the letter");
  const taker = await taking(() => refused(403, "owners_several"));
  same([taker.flow.state().step, taker.flow.state().notice], ["account", { id: "owners-several" }], "whoever has the letter");
});

test("accepting that is not known to have worked says so, and one that did not work says that", async () => {
  for (const [script, answer, step, notice] of [
    [{}, unreachable(), "uncertain", "uncertain"],
    [{}, refused(503, "ownership_uncertain"), "uncertain", "uncertain"],
    [{}, refused(503, "ownership_not_changed"), "account", "not-changed"],
    [{}, refused(403, "server"), "unavailable", "sent"],
    [{}, refused(403, "owners_several"), "account", "owners-several"],
    [{ get: { kind: "cancelled" } }, unreachable(), "existing", "retry"],
  ] as [Partial<Script>, Result<object>, string, string][]) {
    const { press } = await taking((body) => (body.action === "review" ? { ok: true, value: { ...REVIEW, manager: undefined } } : body.credential ? answer : asksFor()), script);
    await press("next");
    await press("next", { former: "gone" });
    const state = await press("accept");
    same([state.step, state.notice?.id], [step, notice], notice);
  }
});

test("the former Owner's own team stays unless whoever accepts leaves somebody out, and nobody stands in two places", async () => {
  const shared: HandOver = { ...REVIEW, team: [{ userId: "ana", name: "Ana" }, { userId: "ben", name: "Ben" }] };
  const answer = (body: Record<string, unknown>): Result<object> => (body.action === "review" ? { ok: true, value: shared } : accepts(body));
  for (const [keep, out, list, facts] of [
    ["later", false, undefined, { team: "Ana, Ben", later: "Cem (suspended). They leave after 7 days, unless you keep them." }],
    ["all", false, ["ben", "cem"], { team: "Ana, Ben", stay: "Cem (suspended)", go: "Nobody" }],
    ["some", false, ["ben"], { team: "Ana, Ben", stay: "Nobody", go: "Cem (suspended)" }],
    ["some", true, [], { team: "Ana", stay: "Nobody", go: "Ben, Cem (suspended)" }],
  ] as const) {
    const { asked, press } = await taking(answer);
    await press("next");
    await press("next", { former: "manager" });
    await press("next", { "manager-else": "gone" });
    let state = await press("next", { keep });
    if (keep === "some") {
      same(state.items?.map((i) => i.marks), [["Stays, Olga’s own team"], []], "the list");
      if (out) await press("tick", undefined, "ben");
      state = await press("next");
    }
    const { "goes-on": _, "former-is": __, "manager-is": ___, means, ...said } = state.facts!;
    same([said, means], [facts, MEANS], `${keep} ${out}`);
    same(state.items?.some((i) => i.marks?.[0] === "Ben"), out, `${keep} ${out}: what goes on through Ben`);
    await press("accept");
    same(asked[1]?.manager, { is: "gone", ...(list ? { keep: list } : {}) }, `${keep} ${out}: the call`);
  }
});

test("a team that is no longer kept as the former Owner's is chosen from nothing", async () => {
  const { press } = await taking((body) => (body.action === "review" ? { ok: true, value: { ...REVIEW, team: [{ userId: "ben", name: "Ben" }] } } : accepts(body)));
  await press("next");
  await press("next", { former: "manager" });
  await press("next", { "manager-else": "gone" });
  await press("next", { keep: "some" });
  for (let i = 0; i < 3; i++) await press("back");
  await press("next", { former: "gone" });
  await press("next", { manager: "gone" });
  same((await press("next", { keep: "some" })).items?.map((i) => i.marks), [[], []], "the list");
});

test("another Manager is asked about anew when something has changed", async () => {
  let looks = 0;
  const { press } = await taking((body) => {
    if (body.action !== "review") return refused(403, "roles_look_again");
    return { ok: true, value: ++looks === 1 ? REVIEW : { ...REVIEW, revision: "r2", manager: { userId: "zoe", name: "Zoe" } } };
  });
  await press("next");
  await press("next", { former: "gone" });
  await press("next", { manager: "member" });
  await press("tick", undefined, "news");
  await press("next");
  await press("next", { keep: "all" });
  const state = await press("accept");
  same([state.step, state.values], ["offer", { former: "gone" }], "what was said of the other one is not kept");
  await press("next");
  await press("next");
  same((await press("next", { manager: "member" })).items?.map((i) => i.marks), [[], []], "nor are the roles");
});

test("a name that is too long is said before the passkey, and a page without its link says to open it again", async () => {
  const { asked, press } = await taking((body) => (body.action === "review" ? { ok: true, value: { ...REVIEW, create: true, manager: undefined } } : asksFor(true)));
  await press("next");
  await press("next", { former: "gone" });
  const state = await press("accept", { name: "N".repeat(121) });
  same([state.step, state.notice, asked.length], ["new", { id: "name-missing" }, 1], "the form");
  const p = fakePorts();
  const flow = takeOnFlow({ clock: p.clock, passkey: p.passkey, call: async () => unreachable() }, "", () => {});
  await settled();
  same(flow.state().step, "again", "after a reload");
});
