// Leaving the team by oneself.
import { test, same } from "./harness";
import { fakePorts, refused, settled, unreachable, type Script } from "./fakes";
import type { Result } from "../src/ports";
import { leaveFlow, type Leaving } from "../src/flow/team/leave";
import { presser } from "./team.handon.test";

const IS: Leaving = {
  place: "member", roles: ["Sales", "Newsletter"], broughtIn: [], daysToKeep: 7, daysToBringBack: 30, erasedAfterDays: 30,
  signInKeys: 2, sessions: 1, connections: 1, invitations: 0, revision: "r1", hasPasskey: true, challenge: "c", options: { publicKey: {} },
  goesOn: [{ id: "s", name: "Shop", says: "It is read as this person." }],
};

async function leaving(answer: (body: Record<string, unknown>, asked: number) => Result<Leaving>, script: Partial<Script> = {}) {
  const p = fakePorts(script);
  const asked: Record<string, unknown>[] = [];
  const went: string[] = [];
  const flow = leaveFlow({ clock: p.clock, passkey: p.passkey, call: async (body) => (asked.push(body), answer(body, asked.length)) }, { home: () => went.push("home"), ownership: () => went.push("ownership"), left: () => went.push("left") });
  await settled();
  return { flow, asked, went, press: presser(flow, p.clock) };
}
const answers = (value: Leaving): Result<Leaving> => ({ ok: true, value });

test("whoever leaves reads what ends, what goes on and when their data is erased, before the passkey", async () => {
  const { flow, asked, went, press } = await leaving((body) => answers(body.credential ? { left: true } : IS));
  same([flow.state().step, flow.state().facts], ["leave", {
    place: "Sales, Newsletter",
    ends: "2 passkeys and tokens, 1 sign-in, 1 connection of an agent provider",
    back: "The Owner or the Manager can bring you back within 30 days",
    data: "Erased after 30 days, and that can’t be undone. Your name stays, with what you did for the organization.",
    ask: "The Owner or the Manager",
    "goes-on": "1, listed below",
  }], "what it comes to");
  same(flow.state().items?.map((i) => [i.label, i.note]), [["Shop", "It is read as this person."]], "what goes on through them");
  same((await press("leave")).step, "left", "the end");
  same(asked, [{}, {}, { revision: "r1", challenge: "c", credential: { id: "key-1" } }], "the calls");
  await press("out");
  same(went, ["left"], "the session is over as well");
});

test("a Manager who leaves reads what becomes of those they brought in, and an instance that keeps data says so", async () => {
  const { flow } = await leaving(() => answers({ ...IS, place: "manager", roles: [], broughtIn: ["Ana", "Ben"], erasedAfterDays: 0, goesOn: [] }));
  same([flow.state().facts?.place, flow.state().facts?.people, flow.state().facts?.data, flow.state().facts?.["goes-on"]], ["The Manager", "Ana, Ben. They leave after 7 days, unless the Owner keeps them.", "Stays here. This instance erases nothing by itself.", undefined], "the facts");
});

test("what has changed since is shown, and no passkey is asked for what the page did not show", async () => {
  const { asked, press } = await leaving((_, n) => answers(n === 1 ? IS : { ...IS, revision: "r2", roles: ["Sales"] }));
  const state = await press("leave");
  same([state.step, state.notice, state.facts?.place], ["leave", { id: "roles-look-again" }, "Sales"], "the page");
  same(asked.filter((body) => body.credential).length, 0, "nothing was confirmed");
});

test("whoever has no passkey reads whom to ask, and the Owner that they hand on first", async () => {
  const none = await leaving(() => answers({ ...IS, place: "manager", hasPasskey: false, challenge: "", options: undefined }));
  same([none.flow.state().step, none.flow.state().facts?.ask], ["no-passkey", "The Owner"], "the page");
  const owner = await leaving(() => refused(403, "leaving_owner", "ERR-1"));
  same([owner.flow.state().step, owner.flow.state().notice?.id], ["owner", "leaving-owner"], "the Owner's page");
  await owner.press("ownership");
  same(owner.went, ["ownership"], "where it leads");
});

test("leaving that is not known to have worked says so, and one that was not confirmed ends nothing", async () => {
  for (const [script, answer, step, notice] of [
    [{}, unreachable(), "problem", "uncertain"],
    [{}, refused(503, "leaving_unavailable"), "problem", "leaving-unavailable"],
    [{}, refused(403, "passkey_refused"), "leave", "passkey-refused"],
    [{ get: { kind: "cancelled" } }, unreachable(), "leave", "retry"],
  ] as [Partial<Script>, Result<Leaving>, string, string][]) {
    const { press } = await leaving((body) => (body.credential ? answer : answers(IS)), script);
    const state = await press("leave");
    same([state.step, state.notice?.id], [step, notice], notice);
  }
});
