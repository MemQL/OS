// The way back for an Owner who can't sign in, and for an instance whose
// Owner is gone.
import { test, ok, same } from "./harness";
import { fakePorts, refused, settled, unreachable, type Script } from "./fakes";
import type { Result } from "../src/ports";
import type { TeamMate } from "../src/flow/team/common";
import { TEAM_CONTENTS } from "./fixtures";
import { WAY_BACK_REFUSALS, wayBackFlow, type Way, type Ways } from "../src/flow/team/wayback";
import { asksFor, PEOPLE, presser } from "./team.handon.test";

type Asked = Record<string, unknown>;
const as = (role: string): TeamMate[] => PEOPLE.map((one) => ({ ...one, me: one.role === role }));
const at = (when: string) => new Date(when).toLocaleString();
const day = (ms: number) => new Date(ms).toLocaleDateString(undefined, { day: "numeric", month: "long", year: "numeric" });
const DAY = 24 * 60 * 60 * 1000;

async function looking(role: string, answer: (body: Asked) => Result<object>, script: Partial<Script> = {}, people: () => Promise<TeamMate[] | undefined> = async () => as(role)) {
  const p = fakePorts(script);
  const asked: Asked[] = [];
  const flow = wayBackFlow({ clock: p.clock, passkey: p.passkey, people, call: async (body) => (asked.push(body), answer(body)) }, () => {});
  await settled();
  return { flow, asked, clock: p.clock, press: presser(flow, p.clock) };
}
const stand = (...waysBack: Way[]): Result<Ways> => ({ ok: true, value: { waysBack } });
const LINK: Way = { kind: "link", askedAt: "2030-01-01T10:00:00Z", letterAt: "2030-01-01T10:01:00Z", linkAt: "2030-01-02T10:01:00Z" };
const INSTANCE: Way = { kind: "instance", askedAt: "2030-01-01T10:00:00Z", letterAt: "2030-01-01T10:01:00Z", days: 3, needed: 30 };

test("the Manager starts a link, and reads on which day it goes out", async () => {
  const { flow, asked, clock, press } = await looking("manager", (body) => (body.action === "start" ? stand(LINK) : stand()));
  same([flow.state().step, flow.state().facts], ["manager", {}], "nothing is under way");
  let state = await press("link");
  same([state.step, state.facts], ["link", { opens: `${new Date(clock.now() + DAY).toLocaleString()}, at the earliest` }], "what it means");
  same(asked.length, 1, "nothing is started by reading");
  state = await press("startLink");
  same([state.step, state.facts], ["link-on", { asked: at(LINK.askedAt!), letter: `Went out on ${at(LINK.letterAt!)}`, link: `Goes out on ${at(LINK.linkAt!)}` }], "how it stands");
  same(asked[1], { action: "start", kind: "link" }, "the call");
  await press("end");
  state = await press("back");
  same(state.step, "link-on", "not ended yet");
});

test("a letter that has not gone out is said, and no day is promised", async () => {
  const { flow, press } = await looking("manager", () => stand({ kind: "link", askedAt: LINK.askedAt!, letterOwed: true }, { ...INSTANCE, letterAt: "", letterOwed: true, days: 0 }));
  same(flow.state().facts, { link: "Waits for the first letter", instance: "Waits for a letter, and no day counts" }, "the overview");
  same((await press("link")).facts, { asked: at(LINK.askedAt!), letter: "Has not gone out yet. Nothing goes on before it does." }, "the link");
  await press("back");
  const { facts } = await press("instance");
  same([facts?.days, facts?.opens], ["0 of 30", undefined], "the instance");
});

test("the Manager asks for the instance with a passkey, and reads when it can be taken at the earliest", async () => {
  const { asked, clock, press } = await looking("manager", (body) => (body.credential ? stand(INSTANCE) : body.action === "start" ? asksFor() : stand()));
  let state = await press("instance");
  same(state.facts, { opens: `${day(clock.now() + 30 * DAY)}, at the earliest` }, "before it is asked for");
  state = await press("startInstance");
  same([state.step, state.facts?.days, state.facts?.opens], ["instance-on", "3 of 30", `${day(clock.now() + 27 * DAY)}, at the earliest`], "how it stands");
  same(asked.slice(1), [{ action: "start", kind: "instance" }, { action: "start", kind: "instance", challenge: "c", credential: { id: "key-1" } }], "the calls");
});

test("once it is ready the Manager takes the instance with a passkey, and it is told as theirs only when Identity says so", async () => {
  const ready = { ...INSTANCE, days: 30, ready: true, readyUntil: "2030-02-14T10:00:00Z" };
  for (const [answer, step, notice] of [
    [{ ok: true, value: { waysBack: [], taken: true } }, "taken", undefined],
    [{ ok: true, value: { waysBack: [] } }, "problem", "uncertain"],
    [unreachable(), "problem", "uncertain"],
    [refused(503, "ownership_uncertain"), "problem", "ownership-uncertain"],
    [refused(403, "way_back_owner_returns"), "manager", "way-back-owner-returns"],
  ] as [Result<Ways>, string, string | undefined][]) {
    const { press } = await looking("manager", (body) => (body.credential ? answer : body.action === "finish" ? asksFor() : stand(ready)));
    let state = await press("instance");
    same([state.step, state.facts], ["ready", { until: at(ready.readyUntil) }], "the page");
    state = await press("take");
    same([state.step, state.notice?.id], [step, notice], String(notice));
  }
});

test("a passkey that was not touched asks for nothing", async () => {
  const { press } = await looking("manager", (body) => (body.action === "start" ? asksFor() : stand()), { get: { kind: "cancelled" } });
  await press("instance");
  const state = await press("startInstance");
  same([state.step, state.notice?.id], ["instance", "retry"], "the page");
});

test("the Owner reads what is under way and ends it, and is offered nothing else", async () => {
  const { flow, asked, press } = await looking("owner", (body) => (body.action === "end" ? stand() : stand(INSTANCE)));
  same([flow.state().step, flow.state().facts, flow.state().off], ["owner", { instance: "3 of 30 days have counted" }, ["end-link"]], "the page");
  let state = await press("endInstance");
  same([state.step, state.facts], ["end", { which: "Taking over the instance" }], "what ends");
  state = await press("stop");
  same([state.step, state.facts, state.off], ["owner", { none: "Nothing is under way" }, ["end-link", "end-instance"]], "it is over");
  same(asked[1], { action: "end", kind: "instance" }, "the call");
});

test("a refusal is beside what it is about, for the Owner as well as for the Manager", async () => {
  const manager = await looking("manager", (body) => (body.action === "start" ? refused(403, "way_back_too_soon", "ERR-1") : stand()));
  await manager.press("link");
  let state = await manager.press("startLink");
  same([state.step, state.notice], ["manager", { id: "way-back-too-soon", reference: "ERR-1" }], "the Manager's page");
  const owner = await looking("owner", (body) => (body.action === "end" ? refused(403, "way_back_over") : stand(LINK)));
  await owner.press("endLink");
  state = await owner.press("stop");
  same([state.step, state.notice?.id], ["owner", "way-back-over"], "the Owner's page");
  ok(TEAM_CONTENTS["identity/way-back"]!.steps.find((s) => s.id === "owner")!.notices!.some((n) => n.id === "way-back-over"), "the Owner's page has no words for it");
  same(WAY_BACK_REFUSALS.way_back_over, "manager", "where the table names it");
});

test("nobody else is offered a way back, and a team that can't be read is no answer to who asks", async () => {
  const { flow } = await looking("member", () => stand());
  same([flow.state().step, flow.state().notice?.id], ["not-yours", "manager-required"], "a member");
  const unread = await looking("manager", () => stand(), {}, async () => undefined);
  same([unread.flow.state().step, unread.flow.state().notice?.id], ["problem", "way-back-unavailable"], "an unread team");
});

test("a letter that goes out just now is no alarm, and the page reads again by itself until it went", async () => {
  let ways: Way[] = [];
  const { flow, asked, clock, press } = await looking("manager", () => stand(...ways));
  await press("link");
  // This browser's clock is an hour off.
  ways = [{ kind: "link", askedAt: new Date(clock.now() - 3_600_000).toISOString(), letterOwed: true }];
  same((await press("startLink")).facts?.letter, "Goes out now", "at once");
  ways = [LINK];
  clock.advance(5_000);
  await settled();
  same([flow.state().step, flow.state().facts?.letter], ["link-on", `Went out on ${at(LINK.letterAt!)}`], "some seconds later");
  const reads = asked.length;
  clock.advance(60_000);
  await settled();
  same(asked.length, reads, "it went, so nothing is read again");
});

test("a letter that does not go out is said after a minute, and so is a later one that is due", async () => {
  let ways: Way[] = [];
  const { flow, clock, press } = await looking("manager", () => stand(...ways));
  await press("link");
  ways = [{ kind: "link", askedAt: new Date(clock.now()).toISOString(), letterOwed: true }];
  await press("startLink");
  for (let i = 0; i < 14; i++) {
    clock.advance(5_000);
    await settled();
  }
  same(flow.state().facts?.letter, "Has not gone out yet. Nothing goes on before it does.", "the first one");
  const later = await looking("manager", () => stand({ ...INSTANCE, letterOwed: true }));
  same((await later.press("instance")).facts?.letter, "The next letter is due and has not gone out", "a later one");
});

test("a takeover that was started in another window shows how it stands, without a passkey", async () => {
  let ways: Way[] = [];
  const { asked, press } = await looking("manager", () => stand(...ways));
  await press("instance");
  ways = [INSTANCE];
  const state = await press("startInstance");
  same([state.step, state.facts?.days, asked.length], ["instance-on", "3 of 30", 2], "the page");
});
