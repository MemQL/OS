// Naming a Manager, on both sides, and ending it.
import { test, ok, same } from "./harness";
import { fakePorts, refused, settled, unreachable, type Script } from "./fakes";
import type { Result } from "../src/ports";
import { A_MANAGER, managerFlow, takePlaceFlow, type ManagerIs } from "../src/flow/team/manager";
import type { Challenged } from "../src/flow/touch";
import type { TeamMate } from "../src/flow/team/common";
import { asksFor, MEANS, PEOPLE, presser } from "./team.handon.test";

type Asked = Record<string, unknown>;
type Is = ManagerIs & Challenged;
const ROLES = [{ id: "sales", name: "Sales" }, { id: "news", name: "Newsletter" }];

async function owning(answer: (body: Asked) => Result<Is>, script: Partial<Script> = {}, people: () => Promise<TeamMate[] | undefined> = async () => PEOPLE) {
  const p = fakePorts(script);
  const asked: Asked[] = [];
  const flow = managerFlow({ clock: p.clock, passkey: p.passkey, people, roles: async () => ROLES, call: async (body) => (asked.push(body), answer(body)) }, { home: () => {} });
  await settled();
  return { flow, asked, press: presser(flow, p.clock) };
}
const answers = (value: Is): Result<Is> => ({ ok: true, value });

/** Identity with nobody as the Manager: somebody of the team is invited in three calls. */
const naming = (body: Asked): Result<Is> => {
  if (body.action === "read") return answers({});
  if (body.credential) return answers({ done: true, invited: String(body.email), until: "2030-01-02T03:04:05Z" });
  return body.revision ? asksFor() : answers({ name: "Ana", roles: ["Sales"], permissions: ["shop/refund", "shop/sell"], permissionsEnd: [{ says: "Refund orders", money: true }, { says: "Sell" }], revision: "r1" });
};

test("the Owner chooses a Manager, and reads what one can and can't do before the passkey", async () => {
  const { flow, asked, press } = await owning(naming);
  same([flow.state().step, flow.state().items?.map((i) => [i.label, i.note])], ["choose", [["Ana", "ana@example.test"], ["Ben", "ben@example.test"]]], "members to choose from");
  let state = await press("pick", undefined, "ana");
  same([state.step, state.facts], ["confirm", { recipient: "Ana, ana@example.test", ...A_MANAGER, roles: "Sales", permissions: "Refund orders (money), Sell" }], "what it means");
  same(Object.keys(A_MANAGER).length, 5, "lines");
  state = await press("send");
  same([state.step, state.facts?.recipient, Boolean(state.facts?.until)], ["invited", "ana@example.test", true], "the invitation is open");
  const invite = { action: "invite", email: "ana@example.test" };
  same(asked.slice(1), [invite, { ...invite, revision: "r1" }, { ...invite, revision: "r1", challenge: "c", credential: { id: "key-1" } }], "the calls");
});

test("somebody who is not here yet is invited by an address, also when the team can't be read", async () => {
  const { flow, press } = await owning((body) => (body.action === "read" ? answers({}) : answers({ new: true, revision: "r1" })), {}, async () => undefined);
  same([flow.state().step, flow.state().notice], ["choose", { id: "people" }], "the page says so");
  const state = await press("address", { email: " next@example.test " });
  same([state.step, state.facts], ["confirm", { recipient: "next@example.test", ...A_MANAGER }], "nothing ends for them");
});

test("an invitation that is refused keeps the address, and one that is open is taken back", async () => {
  const { press } = await owning((body) => (body.action === "read" ? answers({}) : refused(403, "manager_not_on_team", "ERR-1")));
  const state = await press("address", { email: "gone@example.test" });
  same([state.step, state.notice, state.values.email], ["choose", { id: "manager-not-on-team", reference: "ERR-1" }, "gone@example.test"], "the form");

  let open = true;
  const other = await owning((body) => {
    if (body.action === "withdraw") open = false;
    return answers(body.action === "withdraw" ? { done: true } : open ? { invited: "next@example.test", until: "2030-01-02T03:04:05Z" } : {});
  });
  same(other.flow.state().step, "invited", "the page");
  same((await other.press("withdraw")).step, "choose", "nobody is invited");
});

test("what has changed since is shown before the passkey is asked for again", async () => {
  let looks = 0;
  const { asked, press } = await owning((body) => {
    if (body.action === "read") return answers({});
    if (body.revision === "r1") return refused(403, "roles_look_again", "ERR-1");
    looks++;
    return answers({ name: "Ana", roles: looks === 1 ? ["Sales"] : ["Newsletter"], revision: `r${looks}` });
  });
  await press("pick", undefined, "ana");
  const state = await press("send");
  same([state.step, state.notice, state.facts?.roles], ["confirm", { id: "roles-look-again", reference: "ERR-1" }, "Newsletter"], "the page");
  await press("send");
  same(asked[asked.length - 1]?.revision, "r2", "what is signed now");
});

const MIA = { userId: "mia", name: "Mia" };
const STOPS: ManagerIs = {
  name: "Mia", permissions: ["shop/refund"], daysToKeep: 7, daysToBringBack: 30, erasedAfterDays: 40, revision: "r1",
  goesOn: [{ id: "s", name: "Shop", says: "It is read as this person." }],
  broughtIn: [{ userId: "ben", name: "Ben", goesOn: [{ id: "n", name: "News", says: "It is sent as this person." }] }, { userId: "cem", name: "Cem", suspended: true }],
};
const stopping = (body: Asked): Result<Is> => (body.action === "read" ? answers({ manager: MIA }) : body.credential ? answers({ done: true }) : body.revision ? asksFor() : answers(STOPS));

test("ending it asks what they become and who of theirs stays, and all of it is on the last page", async () => {
  const { flow, asked, press } = await owning(stopping);
  same([flow.state().step, flow.state().facts?.manager], ["manager", "Mia"], "the page");
  let state = await press("end");
  same([state.step, state.values], ["end", {}], "nothing is chosen");
  await press("next", { end: "member" });
  same((await press("next")).notice, { id: "role-missing" }, "one role at least");
  await press("tick", undefined, "news");
  await press("next");
  state = await press("next", { keep: "some" });
  same([state.step, state.items?.map((i) => i.label)], ["people", ["Ben", "Cem (suspended)"]], "who stays");
  await press("tick", undefined, "cem");
  state = await press("next");
  same([state.step, state.facts], ["end-confirm", { "manager-is": "Mia: member with Newsletter", permissions: "1 of their own", stay: "Cem (suspended)", go: "Ben", means: MEANS, "goes-on": "2, listed below" }], "what is signed");
  same(state.items?.map((i) => [i.label, i.note, i.marks]), [["Shop", "It is read as this person.", ["Mia"]], ["News", "It is sent as this person.", ["Ben"]]], "what goes on through them");
  same((await press("stop")).step, "ended", "the end");
  const says = { action: "end", roles: ["news"], keep: ["cem"], revision: "r1" };
  same(asked.slice(1), [{ action: "end", remove: true }, says, { ...says, challenge: "c", credential: { id: "key-1" } }], "the calls");
});

test("taking the Manager off the team and deciding later about the others sends no list of them", async () => {
  const { asked, press } = await owning(stopping);
  await press("end");
  await press("next", { end: "gone" });
  const state = await press("next", { keep: "later" });
  same(state.facts?.later, "Ben, Cem (suspended). They leave after 7 days, unless you keep them.", "what is signed");
  await press("stop");
  same(asked[2], { action: "end", remove: true, revision: "r1" }, "the call");
});

test("an end that is refused goes back to the question it is about, with the answers", async () => {
  const { press } = await owning((body) => (body.revision ? refused(403, "manager_suspended", "ERR-1") : stopping(body)));
  await press("end");
  await press("next", { end: "gone" });
  await press("next", { keep: "all" });
  const state = await press("stop");
  same([state.step, state.notice, state.values], ["end", { id: "manager-suspended", reference: "ERR-1" }, { end: "gone", keep: "all" }], "the question");
});

test("whoever may not name a Manager reads who does, and an answer that did not come is not told as done", async () => {
  const other = await owning(() => refused(403, "manager_not_yours", "ERR-1"));
  same([other.flow.state().step, other.flow.state().notice?.id], ["not-done", "manager-not-yours"], "the page");
  const { press } = await owning((body) => (body.credential ? unreachable() : naming(body)));
  await press("pick", undefined, "ana");
  const state = await press("send");
  same([state.step, state.notice?.id], ["problem", "uncertain"], "the page");
});

async function taking(answer: (body: Asked) => Result<Is>, script: Partial<Script> = {}) {
  const p = fakePorts(script);
  const asked: Asked[] = [];
  const flow = takePlaceFlow({ clock: p.clock, passkey: p.passkey, call: async (body) => (asked.push(body), answer(body)) }, "the-key", () => {});
  await settled();
  return { flow, asked, press: presser(flow, p.clock) };
}

test("whoever is invited reads the same five lines and what ends, and accepts with a passkey", async () => {
  const { flow, asked, press } = await taking((body) => (body.credential ? answers({ done: true }) : body.revision ? asksFor() : answers({ name: "Ana", roles: ["Sales"], permissions: ["shop/refund"], revision: "r1" })));
  same([flow.state().step, flow.state().facts], ["existing", { ...A_MANAGER, roles: "Sales", permissions: "1 of your own" }], "the page");
  same((await press("accept")).step, "accepted", "the end");
  same(asked.map((body) => [body.key, body.revision, "credential" in body]), [["the-key", undefined, false], ["the-key", "r1", false], ["the-key", "r1", true]], "the calls");
  ok(!JSON.stringify(flow.state()).includes("the-key"), "the key is on the page");
});

test("somebody new says their name and makes a passkey", async () => {
  const { flow, asked, press } = await taking((body) => (body.credential ? answers({ done: true }) : body.revision ? asksFor(true) : answers({ new: true, revision: "r1" })));
  same(flow.state().step, "new", "the page");
  same((await press("accept", { name: " Nia " })).step, "accepted", "the end");
  same([asked[1]?.name, asked[2]?.credential], ["Nia", { id: "key-2" }], "a new passkey for the name");
});

test("an invitation that is over says whom to ask, and a passkey that was not touched accepts nothing", async () => {
  const over = await taking(() => refused(403, "manager_offer_over", "ERR-1"));
  same([over.flow.state().step, over.flow.state().notice?.id], ["over", "manager-offer-over"], "the page");
  const { press } = await taking((body) => (body.revision ? asksFor(true) : answers({ new: true, revision: "r1" })), { create: { kind: "cancelled" } });
  const state = await press("accept", { name: "Nia" });
  same([state.step, state.notice?.id, state.values.name], ["new", "retry", "Nia"], "the form");
});

test("another Manager is asked about from the beginning, and never with what was said of the one before", async () => {
  let other = false;
  const { press } = await owning((body) => {
    if (body.revision) {
      other = true;
      return refused(403, "roles_look_again", "ERR-1");
    }
    return body.action === "read" && other ? answers({ manager: { userId: "zoe", name: "Zoe" } }) : stopping(body);
  });
  await press("end");
  await press("next", { end: "gone" });
  await press("next", { keep: "all" });
  const state = await press("stop");
  same([state.step, state.notice?.id, state.facts?.manager, state.values], ["manager", "manager-changed", "Zoe", {}], "the page");
});

test("a passkey that has ended says what to do, for the Owner and for whoever is invited", async () => {
  const owner = await owning((body) => (body.credential ? refused(403, "passkey_ended") : naming(body)));
  await owner.press("pick", undefined, "ana");
  let state = await owner.press("send");
  same([state.step, state.notice?.id], ["not-done", "passkey-ended"], "the Owner");
  const invited = await taking((body) => (body.credential ? refused(403, "passkey_ended") : body.revision ? asksFor() : answers({ name: "Ana", revision: "r1" })));
  state = await invited.press("accept");
  same([state.step, state.notice?.id], ["existing", "passkey-ended"], "whoever is invited");
});

test("a name that is too long for the Manager is said before the passkey", async () => {
  const { asked, press } = await taking(() => answers({ new: true, revision: "r1" }));
  const state = await press("accept", { name: "N".repeat(121) });
  same([state.step, state.notice?.id, asked.length], ["new", "manager-name-missing", 1], "the form");
});
