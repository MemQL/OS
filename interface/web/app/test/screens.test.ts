// The Screens page: a screen's versions side by side, liked and disliked by
// anyone in the account, chosen, generated and given a look by those who may
// manage, read from a fake instance through a fake API port.
import { test, ok, same } from "./harness";
import { fakeApi, fakePorts, fakeScreens, later, rows, settled, watched, CATALOGUE, LOOK_NAMES, type ApiAnswer } from "./fakes";
import { own, primaries, stage, unstage, noSideways } from "./fixtures";
import type { ApiOutcome } from "../src/ports";
import type { Item } from "../src/state";
import { PAUSE_MS } from "../src/flow/gate";
import { show, type Flow } from "../src/flow/flow";
import { screensFlow } from "../src/flow/screens";
import type { LookName } from "../src/flow/look";
import { plain } from "../src/draw/plain/plain";
import { parseView } from "../src/view";
import builtinViews from "../src/builtin/views.json";

const WORDS = {
  default: "Default",
  starter: "Starter",
  generated: "Generated",
  likes: "Likes",
  dislikes: "Dislikes",
  yours: "Yours",
  "stop-mine": "Stop using for me",
};

const USER = rows({ displayName: "A person", role: "owner" });
const ACCOUNTS = rows({ accounts: [{ accountId: "self", name: "Example Organization", primary: true, role: "owner" }], sessionAccountId: "self" });

/** The page's own view of os/screens, to draw the flow with. */
const SCREENS_VIEW = parseView((builtinViews as Record<string, unknown>)["os/screens"]).view;

/** The Screens page on a fake instance, with the API's answers changed as given, the looks' names given, and its ends listed. */
function screensWith(
  instance: ReturnType<typeof fakeScreens>,
  more: Record<string, ApiAnswer> = {},
  device: "light" | "dark" = "light",
  names: () => Promise<LookName[] | undefined> = () => Promise.resolve(LOOK_NAMES.map(({ id, name, label }) => ({ id, name, label }))),
) {
  const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS, ...instance.answers, ...more });
  const clock = fakePorts().clock;
  const ended: string[] = [];
  const read: string[] = [];
  const flow = screensFlow(
    api,
    device,
    { openHome: () => ended.push("openHome"), signOut: () => ended.push("signOut"), lookChanged: () => ended.push("lookChanged") },
    { clock, words: WORDS },
    () => (read.push("names"), names()),
  );
  return { api, clock, ended, read, flow, seen: watched(flow) };
}

/** Moves the clock past the gate's pause, so the next press may start. */
function pause(page: { clock: { advance(ms: number): void } }) {
  page.clock.advance(PAUSE_MS);
}

const items = (flow: Flow): Item[] => flow.state().items ?? [];
const item = (flow: Flow, id: string): Item => items(flow).find((i) => i.id === id)!;
const sent = (calls: string[], name: string) => calls.filter((c) => c.startsWith(`builtin ${name}(`));

/** What the fake instance itself answers the operation, whatever the test made the API answer. */
function asInstance(instance: ReturnType<typeof fakeScreens>, name: string, args: Record<string, string> = {}): Promise<ApiOutcome> {
  const a = instance.answers[name]!;
  return Promise.resolve(typeof a === "function" ? a(args) : a);
}

const FIRST = 'builtin interfaceVersionList(accountId: "self", screen: "identity/sign-in")';

test("the Screens page lists a screen's versions with their previews, marks and counts", async () => {
  const instance = fakeScreens({ starters: 3, generated: 1 });
  const [a, b, , g] = instance.versions("identity/sign-in");
  a!.likes = 2;
  a!.dislikes = 1;
  a!.mine = "like";
  b!.mine = "dislike";
  b!.dislikes = 1;
  const page = screensWith(instance);
  same(page.flow.state().step, "loading", "the first step");
  await settled();
  same(
    page.api.calls,
    [
      "query currentUser",
      "builtin myAccounts",
      'builtin interfaceAppearanceRead(accountId: "self")',
      FIRST,
      'builtin interfaceViewRead(accountId: "self", screen: "identity/sign-in", look: "quiet")',
    ],
    "the calls",
  );
  const s = page.flow.state();
  same(s.step, "manage", "the step");
  same(s.values, { screen: "identity/sign-in", look: "quiet", room: "normal", mode: "light" }, "the choices");
  same(s.options?.["room"], undefined, "rooms from the instance: the page's own field lists them");
  same(s.options?.["screen"], CATALOGUE.map((c) => ({ id: c.name, label: c.label })), "the screens");
  same(s.options?.["look"], [{ id: "quiet", label: "Quiet · Calm and plain" }, { id: "paper", label: "Paper · Warm and printed" }], "the looks");
  same(
    items(page.flow).map((i) => [i.label, i.marks ?? [], i.note, i.on ?? [], i.off ?? []]),
    [
      ["Starter starter-1", ["Default"], "Likes 2 · Dislikes 1", ["like"], ["make-default"]],
      ["Starter starter-2", [], "Likes 0 · Dislikes 1", ["dislike"], []],
      ["Starter starter-3", [], "Likes 0 · Dislikes 0", [], []],
      [`Generated ${g!.id.slice(0, 8)}`, [], "Likes 0 · Dislikes 0", [], []],
    ],
    "the items",
  );
  same(items(page.flow).map((i) => i.id), instance.versions("identity/sign-in").map((v) => v.id), "the order");
  for (const [at, i] of items(page.flow).entries()) {
    const p = i.preview;
    ok(p, `${i.label} has no preview`);
    same(p.view.version, i.id, `the version of ${i.label}'s preview`);
    same(p.view.arrangement, instance.versions("identity/sign-in")[at]!.arrangement, `the arrangement of ${i.label}'s preview`);
    same(p.view.screen, "identity/sign-in", `the screen of ${i.label}'s preview`);
    same([p.state.step, p.state.busy, p.mode], ["start", false, "light"], `the step and mode of ${i.label}'s preview`);
    same(p.view.density, "normal", `the room of ${i.label}'s preview`);
  }
  same(page.ended, [], "the ends");
});

test("the Screens page names each of the account's looks as Your look does, from the looks' names", async () => {
  const instance = fakeScreens();
  const appearance = (looks: string[]) => ({ interfaceAppearanceRead: rows({ accountId: "self", look: "quiet", draw: "plain", density: "normal", looks, draws: ["plain"], mayManage: true }) });
  const page = screensWith(instance, appearance(["paper", "tidy", "quiet", "square"]));
  await settled();
  same(page.flow.state().step, "manage", "the step");
  same(
    page.flow.state().options?.["look"],
    [
      { id: "paper", label: "Paper · Warm and printed" },
      { id: "tidy", label: "Tidy · Neat and light" },
      { id: "quiet", label: "Quiet · Calm and plain" },
      { id: "square", label: "square" },
    ],
    "the looks, in the appearance's order; one the names lack by its id",
  );
  same(page.read, ["names"], "the names read at load");
  await page.flow.act("pickLook", { ...page.flow.state().values, look: "tidy" });
  await settled();
  same(page.read, ["names"], "the names read once: a pick reads none");
  for (const [name, names] of [
    ["no names", () => Promise.resolve(undefined)],
    ["names that cannot be read", () => Promise.reject(new Error("unreachable"))],
  ] as const) {
    const without = screensWith(fakeScreens(), appearance(["quiet", "tidy"]), "light", names);
    await settled();
    same(without.flow.state().step, "manage", `the step with ${name}`);
    same(without.flow.state().options?.["look"], [{ id: "quiet", label: "quiet" }, { id: "tidy", label: "tidy" }], `the looks with ${name}: each by its id`);
  }
});

test("the Screens page offers managing only to someone who may manage", async () => {
  const page = screensWith(fakeScreens({ mayManage: false }));
  await settled();
  same(page.flow.state().step, "browse", "the step for a viewer");
  const calls = page.api.calls.length;
  const second = items(page.flow)[1]!.id;
  for (const does of ["generateMore", "useLook", "makeDefault"]) {
    pause(page);
    await page.flow.act(does, {}, second);
  }
  same(page.api.calls.length, calls, "calls made for a viewer");
  same(page.flow.state().notice, undefined, "the notice");

  const manager = screensWith(fakeScreens({ mayManage: true }));
  await settled();
  same(manager.flow.state().step, "manage", "the step for a manager");
});

test("a like is sent, shown as on, and taken back by a second press", async () => {
  const instance = fakeScreens();
  const page = screensWith(instance);
  await settled();
  const id = items(page.flow)[1]!.id;
  const before = items(page.flow).map((i) => i.preview);
  pause(page);
  await page.flow.act("like", {}, id);
  same(
    sent(page.api.calls, "interfaceVersionVote"),
    [`builtin interfaceVersionVote(accountId: "self", screen: "identity/sign-in", versionId: "${id}", value: "like")`],
    "the vote sent, with no reason",
  );
  same(item(page.flow, id).on, ["like"], "the like is on");
  same(item(page.flow, id).note, "Likes 1 · Dislikes 0", "the counts");
  same(page.flow.state().busy, false, "busy after the vote");
  ok(
    items(page.flow).every((i, at) => i.preview === before[at]),
    "a like gave a version a new preview",
  );
  pause(page);
  await page.flow.act("like", {}, id);
  same(sent(page.api.calls, "interfaceVersionVote")[1], `builtin interfaceVersionVote(accountId: "self", screen: "identity/sign-in", versionId: "${id}", value: "none")`, "the like taken back");
  same(item(page.flow, id).on ?? [], [], "the like is off");
  same(item(page.flow, id).note, "Likes 0 · Dislikes 0", "the counts after");
});

test("a dislike replaces a like", async () => {
  const page = screensWith(fakeScreens());
  await settled();
  const id = items(page.flow)[0]!.id;
  pause(page);
  await page.flow.act("like", {}, id);
  pause(page);
  await page.flow.act("dislike", {}, id);
  same(sent(page.api.calls, "interfaceVersionVote").map((c) => c.match(/value: "(\w+)"/)?.[1]), ["like", "dislike"], "the values sent");
  same(item(page.flow, id).on, ["dislike"], "what is on");
  same(item(page.flow, id).note, "Likes 0 · Dislikes 1", "the counts");
});

test("Make default moves the Default mark and says Saved", async () => {
  const page = screensWith(fakeScreens());
  await settled();
  const [first, second] = items(page.flow).map((i) => i.id);
  pause(page);
  await page.flow.act("makeDefault", {}, second);
  same(
    sent(page.api.calls, "interfaceDefaultSelect"),
    [`builtin interfaceDefaultSelect(accountId: "self", screen: "identity/sign-in", versionId: "${second}")`],
    "the default sent",
  );
  same(page.flow.state().notice, { id: "saved" }, "the notice");
  same([item(page.flow, first!).marks ?? [], item(page.flow, second!).marks], [[], ["Default"]], "the marks");
  same([item(page.flow, first!).off ?? [], item(page.flow, second!).off], [[], ["make-default"]], "what is offered");
  pause(page);
  await page.flow.act("makeDefault", {}, second);
  same(sent(page.api.calls, "interfaceDefaultSelect").length, 1, "the default made default again");
});

test("Generate more adds the new versions and says so", async () => {
  const page = screensWith(fakeScreens({ starters: 3 }));
  await settled();
  pause(page);
  await page.flow.act("generateMore");
  same(sent(page.api.calls, "interfaceVersionGenerate"), ['builtin interfaceVersionGenerate(accountId: "self", screen: "identity/sign-in")'], "the call");
  same(items(page.flow).length, 5, "the versions");
  ok(items(page.flow)[4]!.label.startsWith("Generated "), `the new version's label: ${items(page.flow)[4]!.label}`);
  ok(items(page.flow)[4]!.preview, "the new version has no preview");
  same(page.flow.state().notice, { id: "made" }, "the notice");
});

test("Generate more sends nothing at the limit and says the screen is full", async () => {
  const page = screensWith(fakeScreens({ generated: 40, limit: 40 }));
  await settled();
  pause(page);
  await page.flow.act("generateMore");
  same(sent(page.api.calls, "interfaceVersionGenerate"), [], "the calls");
  same(page.flow.state().notice, { id: "full" }, "the notice at the limit");

  // Another manager filled it a moment ago: the node refuses, and the page says so.
  const racing = fakeScreens({ generated: 39, limit: 40 });
  const behind = screensWith(racing, { interfaceVersionGenerate: { kind: "refused", code: "InvalidArgument", reference: "ERR-FULL" } });
  await settled();
  pause(behind);
  await behind.flow.act("generateMore");
  same(sent(behind.api.calls, "interfaceVersionGenerate").length, 1, "the call below the limit");
  same(behind.flow.state().notice, { id: "full", reference: "ERR-FULL" }, "the notice on InvalidArgument");
  same(behind.flow.state().step, "manage", "the step");
});

test("picking another screen reads its versions and its view", async () => {
  const instance = fakeScreens();
  const page = screensWith(instance);
  await settled();
  const calls = page.api.calls.length;
  pause(page);
  await page.flow.act("pickScreen", { screen: "os/home", look: "quiet", mode: "light" });
  same(
    page.api.calls.slice(calls),
    [
      'builtin interfaceVersionList(accountId: "self", screen: "os/home")',
      'builtin interfaceViewRead(accountId: "self", screen: "os/home", look: "quiet")',
    ],
    "the calls",
  );
  same(page.flow.state().values["screen"], "os/home", "the screen chosen");
  same(items(page.flow).map((i) => i.id), instance.versions("os/home").map((v) => v.id), "the versions");
  const p = items(page.flow)[0]!.preview!;
  same([p.view.screen, p.state.step], ["os/home", "home"], "the preview's screen and step");
  same(p.state.facts, { name: "A person", account: "Example Organization", role: "Owner" }, "the person's own facts");
  same(p.state.notice, undefined, "the preview's notice");
});

test("picking another look redraws the previews in it and saves nothing", async () => {
  const instance = fakeScreens();
  const page = screensWith(instance);
  await settled();
  const calls = page.api.calls.length;
  const before = items(page.flow)[0]!.preview!;
  pause(page);
  await page.flow.act("pickLook", { screen: "identity/sign-in", look: "paper", mode: "light" });
  same(page.api.calls.slice(calls), ['builtin interfaceViewRead(accountId: "self", screen: "identity/sign-in", look: "paper")'], "the calls");
  same(page.flow.state().values["look"], "paper", "the look chosen");
  ok(items(page.flow).every((i) => i.preview?.view.look.id === "paper"), "a preview is not in the look picked");
  ok(items(page.flow)[0]!.preview !== before, "the preview was kept");
  same(instance.look(), "quiet", "the look saved");
  same(page.flow.state().notice, undefined, "the notice");
});

test("picking light or dark changes the previews and calls nothing", async () => {
  const page = screensWith(fakeScreens(), {}, "dark");
  await settled();
  same(page.flow.state().values["mode"], "dark", "the device's mode");
  ok(items(page.flow).every((i) => i.preview?.mode === "dark"), "a preview is not dark");
  const calls = page.api.calls.length;
  await page.flow.act("pickMode", { screen: "identity/sign-in", look: "quiet", mode: "light" });
  same(page.api.calls.length, calls, "the calls");
  same(page.flow.state().values["mode"], "light", "the mode chosen");
  ok(items(page.flow).every((i) => i.preview?.mode === "light"), "a preview is not light");
});

test("the Screens page offers Room beside Look as Tight, Balanced and Airy, and starts in the account's room", async () => {
  const view = parseView((builtinViews as Record<string, unknown>)["os/screens"]).view;
  for (const step of ["manage", "browse"]) {
    const fields = view.contents.steps.find((s) => s.id === step)!.fields!;
    same(fields.map((f) => f.id), ["screen", "look", "room", "mode"], `${step}: the fields`);
    const room = fields.find((f) => f.id === "room")!;
    same([room.label, room.kind, room.does], ["Room", "choice", "pickRoom"], `${step}: the room field`);
    same(room.options, [{ id: "compact", label: "Tight" }, { id: "normal", label: "Balanced" }, { id: "roomy", label: "Airy" }], `${step}: the rooms`);
    same(view.contents.steps.find((s) => s.id === step)!.actions!.filter((a) => a.weight === "primary").length, step === "manage" ? 1 : 0, `${step}: primary actions`);
  }
  const instance = fakeScreens({ density: "compact" });
  const page = screensWith(instance);
  await settled();
  same(page.flow.state().values["room"], "compact", "the room chosen at first");
  ok(items(page.flow).every((i) => i.preview?.view.density === "compact"), "a preview is not in the account's room");
});

test("picking a room redraws the previews at it and calls nothing", async () => {
  const instance = fakeScreens();
  const page = screensWith(instance);
  await settled();
  const calls = page.api.calls.length;
  const before = items(page.flow)[0]!.preview!;
  await page.flow.act("pickRoom", { screen: "identity/sign-in", look: "quiet", room: "roomy", mode: "light" });
  same(page.api.calls.length, calls, "the calls");
  same(page.flow.state().values["room"], "roomy", "the room chosen");
  ok(items(page.flow).every((i) => i.preview?.view.density === "roomy"), "a preview is not in the room picked");
  ok(items(page.flow)[0]!.preview !== before, "the preview was kept");
  same(instance.density(), "normal", "the room saved");
  await page.flow.act("pickRoom", { screen: "identity/sign-in", look: "quiet", room: "huge", mode: "light" });
  same(page.flow.state().values["room"], "roomy", "a room not known was taken");
  pause(page);
  await page.flow.act("pickLook", { screen: "identity/sign-in", look: "paper", room: "roomy", mode: "light" });
  ok(items(page.flow).every((i) => i.preview?.view.density === "roomy" && i.preview.view.look.id === "paper"), "a new look lost the room picked");
});

test("Use this look saves the room with the look", async () => {
  const instance = fakeScreens();
  const page = screensWith(instance);
  await settled();
  await page.flow.act("pickRoom", { screen: "identity/sign-in", look: "quiet", room: "compact", mode: "light" });
  pause(page);
  await page.flow.act("useLook");
  same(sent(page.api.calls, "interfaceAppearanceSet"), ['builtin interfaceAppearanceSet(accountId: "self", look: "quiet", draw: "plain", density: "compact")'], "the call");
  same([instance.look(), instance.density()], ["quiet", "compact"], "the look and room saved");
  same(page.flow.state().notice, { id: "saved" }, "the notice");
  same(page.ended, ["lookChanged"], "the ends");
  same(page.flow.state().values["room"], "compact", "the room chosen");
});

test("Use this look saves it and redraws the page in it", async () => {
  const instance = fakeScreens();
  const page = screensWith(instance);
  await settled();
  pause(page);
  await page.flow.act("pickLook", { screen: "identity/sign-in", look: "paper", mode: "light" });
  pause(page);
  await page.flow.act("useLook");
  same(sent(page.api.calls, "interfaceAppearanceSet"), ['builtin interfaceAppearanceSet(accountId: "self", look: "paper", draw: "plain", density: "normal")'], "the call");
  same(instance.look(), "paper", "the look saved");
  same(page.flow.state().notice, { id: "saved" }, "the notice");
  same(page.ended, ["lookChanged"], "the ends");
  same(page.flow.state().values["look"], "paper", "the look chosen");
});

test("a press of a button while a call runs does nothing", async () => {
  const instance = fakeScreens();
  const slow = later<ApiOutcome>();
  const page = screensWith(instance, { interfaceVersionVote: () => slow.call() });
  await settled();
  const [first, second] = items(page.flow).map((i) => i.id);
  pause(page);
  const voting = page.flow.act("like", {}, first);
  await settled();
  same(page.flow.state().busy, true, "busy while the vote runs");
  pause(page);
  const calls = page.api.calls.length;
  await page.flow.act("like", {}, second);
  await page.flow.act("dislike", {}, second);
  await page.flow.act("makeDefault", {}, second);
  await page.flow.act("generateMore");
  await page.flow.act("useLook");
  same(page.api.calls.length, calls, "calls made while one runs");
  slow.answer(await asInstance(instance, "interfaceVersionVote", { screen: "identity/sign-in", versionId: first!, value: "like" }));
  await voting;
  same(page.flow.state().busy, false, "busy after the vote");
  same(item(page.flow, first!).on, ["like"], "the vote's answer");
  same(item(page.flow, second!).on ?? [], [], "the second version's votes");
  same(sent(page.api.calls, "interfaceDefaultSelect").length + sent(page.api.calls, "interfaceVersionGenerate").length + sent(page.api.calls, "interfaceAppearanceSet").length, 0, "changes sent");
});

test("a refusal says You can't change this; another failure shows its reference", async () => {
  const cases: [ApiAnswer, unknown][] = [
    [{ kind: "refused", code: "PermissionDenied", reference: "ERR-1" }, { id: "refused", reference: "ERR-1" }],
    [{ kind: "refused", code: "Internal", reference: "ERR-2" }, { id: "server", reference: "ERR-2" }],
    [{ kind: "failed", reference: "ERR-3" }, { id: "server", reference: "ERR-3" }],
    [{ kind: "unreachable" }, { id: "unreachable" }],
  ];
  for (const [answer, notice] of cases) {
    const page = screensWith(fakeScreens(), { interfaceDefaultSelect: answer, interfaceVersionVote: answer });
    await settled();
    const second = items(page.flow)[1]!.id;
    pause(page);
    await page.flow.act("makeDefault", {}, second);
    same([page.flow.state().step, page.flow.state().notice], ["manage", notice], `make default for ${JSON.stringify(answer)}`);
    same(item(page.flow, second).marks ?? [], [], "the mark moved on a failure");
    pause(page);
    await page.flow.act("like", {}, second);
    same(page.flow.state().notice, notice, `a like for ${JSON.stringify(answer)}`);
    same(item(page.flow, second).on ?? [], [], "the like shown on a failure");
    same(page.ended, [], "the ends");
  }
});

test("after a failed change the list is read again, once", async () => {
  const instance = fakeScreens();
  // Another manager chose the second version while this one's call failed.
  const page = screensWith(instance, {
    interfaceDefaultSelect: async (args) => {
      await asInstance(instance, "interfaceDefaultSelect", args as Record<string, string>);
      return { kind: "refused", code: "Internal", reference: "ERR-4" };
    },
  });
  await settled();
  const second = items(page.flow)[1]!.id;
  pause(page);
  const calls = page.api.calls.length;
  await page.flow.act("makeDefault", {}, second);
  same(
    page.api.calls.slice(calls),
    [`builtin interfaceDefaultSelect(accountId: "self", screen: "identity/sign-in", versionId: "${second}")`, FIRST],
    "the calls",
  );
  same(page.flow.state().notice, { id: "server", reference: "ERR-4" }, "the notice");
  same(item(page.flow, second).marks, ["Default"], "the list as the instance holds it");
  same(page.flow.state().busy, false, "busy after");
});

test("an answer for a screen no longer chosen is dropped", async () => {
  const instance = fakeScreens();
  const slow = later<ApiOutcome>();
  const page = screensWith(instance, {
    interfaceVersionList: (args) => (args["screen"] === "os/home" ? slow.call() : asInstance(instance, "interfaceVersionList", args as Record<string, string>)),
  });
  await settled();
  pause(page);
  const picking = page.flow.act("pickScreen", { screen: "os/home", look: "quiet", mode: "light" });
  await settled();
  page.clock.advance(PAUSE_MS);
  page.flow.reset();
  await settled();
  same(page.flow.state().values["screen"], "identity/sign-in", "the screen after the reset");
  slow.answer(await asInstance(instance, "interfaceVersionList", { screen: "os/home" }));
  await picking;
  await settled();
  same(page.flow.state().step, "manage", "the step");
  same(page.flow.state().values["screen"], "identity/sign-in", "the screen chosen");
  same(items(page.flow).map((i) => i.id), instance.versions("identity/sign-in").map((v) => v.id), "the versions shown");
});

test("the Screens page shows a problem when it cannot load, and loads again on Try again", async () => {
  const answers: ApiOutcome[] = [{ kind: "unreachable" }];
  const instance = fakeScreens();
  const page = screensWith(instance, {
    interfaceAppearanceRead: () => answers.shift() ?? asInstance(instance, "interfaceAppearanceRead"),
  });
  await settled();
  same([page.flow.state().step, page.flow.state().notice], ["problem", { id: "unreachable" }], "the problem");
  pause(page);
  await page.flow.act("load");
  same(page.seen.steps, ["problem", "loading", "manage"], "the steps");
  await page.flow.act("openHome");
  same(page.ended, ["openHome"], "the ends");

  const refused = screensWith(fakeScreens(), { interfaceVersionList: { kind: "refused", code: "PermissionDenied", reference: "ERR-5" } });
  await settled();
  same([refused.flow.state().step, refused.flow.state().notice], ["problem", { id: "refused", reference: "ERR-5" }], "a person who is not a member");
});

test("a session ended elsewhere signs out", async () => {
  const atStart = screensWith(fakeScreens(), { interfaceAppearanceRead: { kind: "signedOut" } });
  await settled();
  same(atStart.ended, ["signOut"], "the ends at start");

  const onLike = screensWith(fakeScreens(), { interfaceVersionVote: { kind: "signedOut" } });
  await settled();
  pause(onLike);
  await onLike.flow.act("like", {}, items(onLike.flow)[0]!.id);
  same(onLike.ended, ["signOut"], "the ends on a like");
  same(sent(onLike.api.calls, "interfaceVersionList").length, 1, "lists read");
});

test("the Screens page of the Screens page shows three items and no previews inside previews", async () => {
  const instance = fakeScreens({ starters: 5 });
  const page = screensWith(instance);
  await settled();
  pause(page);
  await page.flow.act("pickScreen", { screen: "os/screens", look: "quiet", mode: "light" });
  const p = items(page.flow)[0]!.preview!;
  same(p.state.step, "manage", "the preview's step");
  same(p.state.items?.map((i) => i.id), instance.versions("os/screens").slice(0, 3).map((v) => v.id), "the preview's items");
  ok(p.state.items?.every((i) => i.preview === undefined), "a preview inside a preview");

  const host = stage(1280);
  const drawing = show(plain, host, SCREENS_VIEW, page.flow);
  try {
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    const previews = host.querySelectorAll(".mi-preview");
    same(previews.length, 5, "previews drawn");
    for (const box of previews) {
      same(box.querySelectorAll(".mi-preview").length, 0, "previews inside a preview");
      same(box.querySelectorAll(".mi-item").length, 3, "items inside a preview");
    }
  } finally {
    drawing.destroy();
    unstage();
  }
});

test("the Screens page works at 320 pixels with 48 versions, by keyboard order alone", async () => {
  const page = screensWith(fakeScreens({ starters: 8, generated: 40 }));
  await settled();
  same(items(page.flow).length, 48, "the versions");
  const host = stage(320);
  const drawing = show(plain, host, SCREENS_VIEW, page.flow);
  try {
    await new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve)));
    noSideways("the Screens page", host, 320);
    const controls = own<HTMLElement>(host, "button, input");
    ok(controls.length >= 48 * 2, `controls: ${controls.length}`);
    for (const el of controls) {
      ok(!el.hasAttribute("tabindex") && !el.hasAttribute("disabled"), `${el.outerHTML} is out of the keyboard's order`);
      el.focus();
      ok(document.activeElement === el, `${el.dataset.action ?? el.dataset.itemAction ?? el.getAttribute("value")} cannot take focus`);
    }
    for (const box of host.querySelectorAll<HTMLElement>(".mi-preview")) {
      ok(box.closest("[inert]") || box.querySelector("[inert]"), "a preview is not inert");
    }
    same(own(host, 'button[data-item-action="like"]').length, 48, "the like buttons");
    same(own(host, 'button[data-item-action="make-default"]').length, 47, "the make-default buttons");
    same(primaries(host).length, 1, "primary actions");
  } finally {
    drawing.destroy();
    unstage();
  }
});

/** How a run of the Screens script went: the calls made, the steps seen and the last state's step, notice, values and items. */
async function screensScript(press: (flow: Flow, host: HTMLElement | null, page: ReturnType<typeof screensWith>) => Promise<void>, drawn: boolean) {
  const page = screensWith(fakeScreens());
  await settled();
  const host = drawn ? stage(1280) : null;
  const drawing = host ? show(plain, host, SCREENS_VIEW, page.flow) : null;
  try {
    await press(page.flow, host, page);
    const s = page.flow.state();
    return {
      calls: page.api.calls,
      steps: page.seen.steps,
      last: [s.step, s.notice, s.values, s.items?.map((i) => [i.id, i.label, i.marks, i.note, i.on, i.off])],
      ended: page.ended,
    };
  } finally {
    drawing?.destroy();
    unstage();
  }
}

test("the same Screens script through the drawing makes the same calls as through the flow alone", async () => {
  const ids = fakeScreens().versions("identity/sign-in").map((v) => v.id);
  const direct = await screensScript(async (flow, _host, page) => {
    const v = { screen: "identity/sign-in", look: "quiet", room: "normal", mode: "light" };
    pause(page);
    await flow.act("like", v, ids[1]);
    pause(page);
    await flow.act("makeDefault", v, ids[2]);
    pause(page);
    await flow.act("generateMore", v);
    pause(page);
    await flow.act("pickLook", { ...v, look: "paper" });
    await flow.act("pickRoom", { ...v, look: "paper", room: "roomy" });
    await flow.act("pickMode", { ...v, look: "paper", room: "roomy", mode: "dark" });
    pause(page);
    await flow.act("useLook", { ...v, look: "paper", room: "roomy", mode: "dark" });
    await flow.act("openHome", { ...v, look: "paper", room: "roomy", mode: "dark" });
  }, false);
  const viaDrawing = await screensScript(async (_flow, host, page) => {
    const click = async (selector: string) => {
      pause(page);
      const el = own<HTMLElement>(host!, selector)[0];
      ok(el, `nothing to press at ${selector}`);
      el.click();
      for (let i = 0; i < 5; i++) await settled();
    };
    await click(`li[data-item="${ids[1]}"] [data-item-action="like"]`);
    await click(`li[data-item="${ids[2]}"] [data-item-action="make-default"]`);
    await click('[data-action="generate"]');
    await click('input[name="look"][value="paper"]');
    await click('input[name="room"][value="roomy"]');
    await click('input[name="mode"][value="dark"]');
    await click('[data-action="use-look"]');
    await click('[data-action="home"]');
  }, true);
  same(viaDrawing.calls, direct.calls, "the calls");
  same(viaDrawing.steps, direct.steps, "the steps");
  same(viaDrawing.last, direct.last, "the last state");
  same(viaDrawing.ended, direct.ended, "the ends");
  same(direct.ended, ["lookChanged", "openHome"], "the ends of the script");
});

test("the Screens page loads again after a reset while its first load is still running", async () => {
  const instance = fakeScreens();
  const first = later<ApiOutcome>();
  const answers: (() => Promise<ApiOutcome> | ApiOutcome)[] = [() => first.call(), () => asInstance(instance, "interfaceAppearanceRead")];
  const page = screensWith(instance, { interfaceAppearanceRead: () => answers.shift()!() });
  await settled();
  same(page.flow.state().step, "loading", "while the first load runs");
  page.flow.reset();
  await settled();
  same(page.flow.state().step, "manage", "the step after the reset");
  first.answer({ kind: "unreachable" });
  await settled();
  same([page.flow.state().step, page.flow.state().notice], ["manage", undefined], "after the stopped load answers");
  same(items(page.flow).map((i) => i.id), instance.versions("identity/sign-in").map((v) => v.id), "the versions shown");
});

test("the Screens page loads again after a reset within the gate's pause", async () => {
  const answers: ApiOutcome[] = [{ kind: "unreachable" }];
  const instance = fakeScreens();
  const page = screensWith(instance, {
    interfaceAppearanceRead: () => answers.shift() ?? asInstance(instance, "interfaceAppearanceRead"),
  });
  await settled();
  same(page.flow.state().step, "problem", "the first load's step");
  page.flow.reset();
  await settled();
  same(page.flow.state().step, "manage", "the step after the reset");
  same(page.api.calls.filter((c) => c.startsWith("builtin interfaceAppearanceRead(")).length, 2, "appearance reads");
});

/** Lets every answer the fakes have given be taken up. */
async function settle(times = 10): Promise<void> {
  for (let i = 0; i < times; i++) await settled();
}

/** The Screens page on a fake instance, drawn the plain way on a new stage. */
function drawnScreens(instance: ReturnType<typeof fakeScreens>, more: Record<string, ApiAnswer> = {}) {
  const page = screensWith(instance, more);
  const host = stage(1280);
  const drawing = show(plain, host, SCREENS_VIEW, page.flow);
  const radio = (name: string, value: string) => own<HTMLInputElement>(host, `input[name="${name}"][value="${value}"]`)[0]!;
  /** Picks the option the way a person does: the radio takes the focus, then the click. */
  const pick = (name: string, value: string) => {
    const r = radio(name, value);
    r.focus();
    r.click();
    return r;
  };
  const checked = (name: string) => own<HTMLInputElement>(host, `input[name="${name}"]:checked`)[0]?.value;
  const button = (id: string, action: string) => own<HTMLButtonElement>(host, `li[data-item="${id}"] [data-item-action="${action}"]`)[0]!;
  const busy = () => own(host, "main")[0]?.getAttribute("aria-busy") === "true";
  const notice = () => own(host, '[data-role="notices"] p')[0]?.textContent ?? "";
  return {
    ...page,
    host,
    radio,
    pick,
    checked,
    button,
    busy,
    notice,
    stop() {
      drawing.destroy();
      unstage();
    },
  };
}

const listsOf = (calls: string[], screen: string) => calls.filter((c) => c === `builtin interfaceVersionList(accountId: "self", screen: "${screen}")`).length;
const viewsOf = (calls: string[], screen: string) => calls.filter((c) => c.startsWith(`builtin interfaceViewRead(accountId: "self", screen: "${screen}"`)).length;

/** The words of the notice on the step of os/screens. */
function screensNotice(step: string, id: string): string {
  return SCREENS_VIEW.contents.steps.find((s) => s.id === step)!.notices!.find((n) => n.id === id)!.text;
}

test("a pick made while a like is out stays checked and focused, and is read once the like answers", async () => {
  const instance = fakeScreens();
  const slow = later<ApiOutcome>();
  const page = drawnScreens(instance, { interfaceVersionVote: () => slow.call() });
  try {
    await settle();
    const first = items(page.flow)[0]!.id;
    pause(page);
    page.button(first, "like").click();
    await settle();
    const home = page.pick("screen", "os/home");
    await settle();
    ok(home.checked, "the radio picked is not checked while the like is out");
    ok(document.activeElement === home, `the focus is on ${document.activeElement?.outerHTML.slice(0, 80)}`);
    ok(page.busy(), "the page is not busy while the pick waits");
    same(listsOf(page.api.calls, "os/home"), 0, "home's lists read while the like is out");
    slow.answer(await asInstance(instance, "interfaceVersionVote", { screen: "identity/sign-in", versionId: first, value: "like" }));
    await settle();
    ok(home.checked && document.activeElement === home, "the pick after the like answered");
    page.clock.advance(PAUSE_MS);
    await settle();
    same([listsOf(page.api.calls, "os/home"), viewsOf(page.api.calls, "os/home")], [1, 1], "home's list and view read");
    same(items(page.flow).map((i) => i.id), instance.versions("os/home").map((v) => v.id), "the versions shown");
    same(own(page.host, "li[data-item]").length, instance.versions("os/home").length, "the versions drawn");
    same(page.checked("screen"), "os/home", "the screen checked");
    ok(document.activeElement === page.radio("screen", "os/home"), "the focus after the read");
    ok(!page.busy(), "busy after the read");
  } finally {
    page.stop();
  }
});

test("three picks inside the pause read only the last", async () => {
  const instance = fakeScreens();
  const page = drawnScreens(instance);
  try {
    await settle();
    const calls = page.api.calls.length;
    for (const screen of ["os/home", "identity/add-passkey", "os/screens"]) {
      page.pick("screen", screen);
      await settle();
    }
    same(page.api.calls.length, calls, "calls inside the pause");
    same(page.checked("screen"), "os/screens", "the screen checked inside the pause");
    page.clock.advance(PAUSE_MS);
    await settle();
    same(
      page.api.calls.slice(calls),
      ['builtin interfaceVersionList(accountId: "self", screen: "os/screens")', 'builtin interfaceViewRead(accountId: "self", screen: "os/screens", look: "quiet")'],
      "the calls after the pause",
    );
    same(items(page.flow).map((i) => i.id), instance.versions("os/screens").map((v) => v.id), "the versions shown");
    same(page.flow.state().values["screen"], "os/screens", "the screen chosen");
  } finally {
    page.stop();
  }
});

test("a pick whose read cannot reach the instance goes back, with the notice, and the checked radio has the focus", async () => {
  const instance = fakeScreens();
  const page = drawnScreens(instance, {
    interfaceVersionList: (args) => (args["screen"] === "os/home" ? { kind: "unreachable" } : asInstance(instance, "interfaceVersionList", args as Record<string, string>)),
  });
  try {
    await settle();
    pause(page);
    page.pick("screen", "os/home");
    await settle();
    same(page.flow.state().values["screen"], "identity/sign-in", "the screen chosen");
    same(page.checked("screen"), "identity/sign-in", "the screen checked");
    ok(document.activeElement === page.radio("screen", "identity/sign-in"), `the focus is on ${document.activeElement?.outerHTML.slice(0, 80)}`);
    same(page.flow.state().notice, { id: "unreachable" }, "the notice");
    same(page.notice(), screensNotice("manage", "unreachable"), "the notice drawn");
    same(items(page.flow).map((i) => i.id), instance.versions("identity/sign-in").map((v) => v.id), "the versions shown");
  } finally {
    page.stop();
  }
});

test("an answer for a pick no longer the latest changes nothing", async () => {
  const instance = fakeScreens();
  const slow = later<ApiOutcome>();
  const page = drawnScreens(instance, {
    interfaceVersionList: (args) => (args["screen"] === "os/home" ? slow.call() : asInstance(instance, "interfaceVersionList", args as Record<string, string>)),
  });
  try {
    await settle();
    pause(page);
    page.pick("screen", "os/home");
    await settle();
    page.pick("screen", "identity/add-passkey");
    await settle();
    slow.answer(await asInstance(instance, "interfaceVersionList", { screen: "os/home" }));
    await settle();
    same(items(page.flow).map((i) => i.id), instance.versions("identity/sign-in").map((v) => v.id), "the versions once the abandoned pick answers");
    same(page.checked("screen"), "identity/add-passkey", "the screen checked");
    page.clock.advance(PAUSE_MS);
    await settle();
    same(items(page.flow).map((i) => i.id), instance.versions("identity/add-passkey").map((v) => v.id), "the versions of the latest pick");
    same(listsOf(page.api.calls, "os/home"), 1, "home's lists read");
    same(page.flow.state().values["screen"], "identity/add-passkey", "the screen chosen");
  } finally {
    page.stop();
  }
});

test("a pick of the preview mode while a call runs is applied at once and reads nothing", async () => {
  const instance = fakeScreens();
  const slow = later<ApiOutcome>();
  const page = drawnScreens(instance, { interfaceVersionVote: () => slow.call() });
  try {
    await settle();
    const first = items(page.flow)[0]!.id;
    pause(page);
    page.button(first, "like").click();
    await settle();
    const calls = page.api.calls.length;
    page.pick("mode", "dark");
    await settle();
    same(page.api.calls.length, calls, "calls for the mode");
    same(page.flow.state().values["mode"], "dark", "the mode chosen");
    ok(items(page.flow).every((i) => i.preview?.mode === "dark"), "a preview is not dark");
    same(page.checked("mode"), "dark", "the mode checked");
    slow.answer(await asInstance(instance, "interfaceVersionVote", { screen: "identity/sign-in", versionId: first, value: "like" }));
    await settle();
    ok(items(page.flow).every((i) => i.preview?.mode === "dark"), "a preview is not dark after the like");
  } finally {
    page.stop();
  }
});

test("a reset while a pick waits makes no read for it", async () => {
  const instance = fakeScreens();
  const page = drawnScreens(instance);
  try {
    await settle();
    page.pick("screen", "os/home");
    await settle();
    page.flow.reset();
    await settle();
    page.clock.advance(PAUSE_MS * 2);
    await settle();
    same([listsOf(page.api.calls, "os/home"), viewsOf(page.api.calls, "os/home")], [0, 0], "home's reads");
    same(page.flow.state().values["screen"], "identity/sign-in", "the screen chosen");
    same(page.checked("screen"), "identity/sign-in", "the screen checked");
  } finally {
    page.stop();
  }
});

test("a change that fails while a pick waits shows its notice, then reads only the pick", async () => {
  const instance = fakeScreens();
  const slow = later<ApiOutcome>();
  const page = drawnScreens(instance, { interfaceDefaultSelect: () => slow.call() });
  try {
    await settle();
    const second = items(page.flow)[1]!.id;
    pause(page);
    page.button(second, "make-default").click();
    await settle();
    page.pick("screen", "os/home");
    await settle();
    slow.answer({ kind: "refused", code: "Internal", reference: "ERR-6" });
    await settle();
    same(page.flow.state().notice, { id: "server", reference: "ERR-6" }, "the change's notice");
    same(page.checked("screen"), "os/home", "the screen checked");
    page.clock.advance(PAUSE_MS);
    await settle();
    same(listsOf(page.api.calls, "identity/sign-in"), 1, "the sign-in screen's lists read");
    same(listsOf(page.api.calls, "os/home"), 1, "home's lists read");
    same(items(page.flow).map((i) => i.id), instance.versions("os/home").map((v) => v.id), "the versions shown");
  } finally {
    page.stop();
  }
});

test("a person who is not in the account is told their account can't see these screens", async () => {
  const denied: ApiOutcome = { kind: "refused", code: "PermissionDenied", reference: "ERR-7" };
  for (const read of ["interfaceAppearanceRead", "interfaceVersionList", "interfaceViewRead"]) {
    const page = drawnScreens(fakeScreens(), { [read]: denied });
    try {
      await settle();
      same([page.flow.state().step, page.flow.state().notice], ["problem", { id: "refused", reference: "ERR-7" }], `the step when ${read} is refused`);
      same(page.notice(), "Your account can't see these screens.", `the words when ${read} is refused`);
    } finally {
      page.stop();
    }
  }
});

test("a pick whose read is refused says the account can't see these screens", async () => {
  const instance = fakeScreens();
  const page = drawnScreens(instance, {
    interfaceViewRead: (args) => (args["screen"] === "os/home" ? { kind: "refused", code: "PermissionDenied", reference: "ERR-8" } : asInstance(instance, "interfaceViewRead", args as Record<string, string>)),
  });
  try {
    await settle();
    pause(page);
    page.pick("screen", "os/home");
    await settle();
    same(page.flow.state().step, "problem", "the step");
    same(page.notice(), "Your account can't see these screens.", "the words");
  } finally {
    page.stop();
  }
});

test("after Make default the card's Like button has the focus", async () => {
  const page = drawnScreens(fakeScreens());
  try {
    await settle();
    const second = items(page.flow)[1]!.id;
    pause(page);
    const button = page.button(second, "make-default");
    button.focus();
    button.click();
    await settle();
    same(item(page.flow, second).marks, ["Default"], "the mark");
    ok(!page.button(second, "make-default"), "the button is still drawn");
    ok(document.activeElement === page.button(second, "like"), `the focus is on ${document.activeElement?.outerHTML.slice(0, 80)}`);
  } finally {
    page.stop();
  }
});

test("a person who may not manage likes a version as the instance keeps it", async () => {
  const instance = fakeScreens({ mayManage: false });
  const page = drawnScreens(instance);
  try {
    await settle();
    const second = items(page.flow)[1]!.id;
    pause(page);
    page.button(second, "like").click();
    await settle();
    same(instance.versions("identity/sign-in")[1]!.mine, "like", "the like the instance keeps");
    same(page.flow.state().step, "browse", "the step");
    same(item(page.flow, second).note, "Likes 1 · Dislikes 0", "the counts");
    same(page.button(second, "like").getAttribute("aria-pressed"), "true", "the like pressed");
  } finally {
    page.stop();
  }
});

test("the Screens page works without the person's name and stops without their accounts", async () => {
  const nameless = screensWith(fakeScreens(), { currentUser: { kind: "failed", reference: "ERR-9" } });
  await settled();
  same(nameless.flow.state().step, "manage", "the step without the name");
  pause(nameless);
  await nameless.flow.act("pickScreen", { screen: "os/home", look: "quiet", mode: "light" });
  await settled();
  same(items(nameless.flow)[0]!.preview?.state.facts, {}, "home's preview's facts");

  const lost = screensWith(fakeScreens(), { myAccounts: { kind: "failed", reference: "ERR-10" } });
  await settled();
  same([lost.flow.state().step, lost.flow.state().notice], ["problem", { id: "server", reference: "ERR-10" }], "the step without the accounts");
});

test("a session ended elsewhere at a read signs out once", async () => {
  const signedOut: ApiOutcome = { kind: "signedOut" };
  for (const what of ["currentUser", "myAccounts"]) {
    const page = screensWith(fakeScreens(), { [what]: signedOut });
    await settle();
    same(page.ended, ["signOut"], `the ends when ${what} says the session ended`);
  }

  const instance = fakeScreens();
  const onPick = screensWith(instance, {
    interfaceViewRead: (args) => (args["screen"] === "os/home" ? signedOut : asInstance(instance, "interfaceViewRead", args as Record<string, string>)),
  });
  await settle();
  pause(onPick);
  await onPick.flow.act("pickScreen", { screen: "os/home", look: "quiet", mode: "light" });
  await settle();
  same(onPick.ended, ["signOut"], "the ends at a pick's read");

  const lists: (() => ApiOutcome | Promise<ApiOutcome>)[] = [() => asInstance(instance, "interfaceVersionList", { screen: "identity/sign-in" }), () => signedOut];
  const afterChange = screensWith(fakeScreens(), {
    interfaceDefaultSelect: { kind: "refused", code: "Internal", reference: "ERR-11" },
    interfaceVersionList: () => lists.shift()!(),
  });
  await settle();
  pause(afterChange);
  await afterChange.flow.act("makeDefault", {}, items(afterChange.flow)[1]!.id);
  await settle();
  same(afterChange.ended, ["signOut"], "the ends at the read after a failed change");
});

test("Use for me chooses a version for the person, marks it Yours, and Stop using for me clears it", async () => {
  const instance = fakeScreens();
  const page = screensWith(instance, {}, "light");
  await settled();
  const second = items(page.flow)[1]!.id;
  for (const i of items(page.flow)) {
    same(i.off?.includes("use-mine") ?? false, false, `${i.id}: Use for me is not offered`);
    same(i.says, undefined, `${i.id}: an action reads other words before a choice`);
  }
  pause(page);
  await page.flow.act("useForMe", {}, second);
  same(
    sent(page.api.calls, "interfaceOwnChoiceSet"),
    [`builtin interfaceOwnChoiceSet(accountId: "self", screen: "identity/sign-in", versionId: "${second}")`],
    "the choice sent",
  );
  same(instance.mine("identity/sign-in"), second, "the choice the instance keeps");
  same(page.flow.state().notice, { id: "saved" }, "the notice after Use for me");
  ok(item(page.flow, second).marks?.includes("Yours"), `the version is not marked Yours: ${item(page.flow, second).marks}`);
  same(item(page.flow, second).says, { "use-mine": "Stop using for me" }, "what the own version's action reads");
  ok(items(page.flow).filter((i) => i.id !== second).every((i) => !i.marks?.includes("Yours") && !i.says), "another version is marked Yours");
  pause(page);
  await page.flow.act("useForMe", {}, second);
  same(sent(page.api.calls, "interfaceOwnChoiceClear"), ['builtin interfaceOwnChoiceClear(accountId: "self", screen: "identity/sign-in")'], "the clear sent");
  same(instance.mine("identity/sign-in"), "", "the choice the instance keeps after");
  same(page.flow.state().notice, { id: "saved" }, "the notice after Stop using for me");
  ok(!item(page.flow, second).marks?.includes("Yours"), "the version is still marked Yours");
  same(page.flow.state().step, "manage", "the step");
});

test("a member who may not manage is offered Use for me and none of the owner's actions", async () => {
  const instance = fakeScreens({ mayManage: false });
  const page = drawnScreens(instance);
  try {
    await settle();
    same(page.flow.state().step, "browse", "the step");
    const second = items(page.flow)[1]!.id;
    same(own(page.host, '[data-item-action="make-default"]').length, 0, "the owner's Make default is drawn");
    for (const action of ["generate", "use-look"]) same(own(page.host, `[data-action="${action}"]`).length, 0, `the owner's ${action} is drawn`);
    same(own(page.host, '[data-item-action="use-mine"]').length, 3, "Use for me on each version");
    same(page.button(second, "use-mine").textContent, "Use for me", "the action's words");
    pause(page);
    page.button(second, "use-mine").click();
    await settle();
    same(instance.mine("identity/sign-in"), second, "the choice the instance keeps");
    same(page.button(second, "use-mine").textContent, "Stop using for me", "the own version's action");
    same(page.notice(), "Saved.", "the notice heard after Use for me");
    same(page.button(second, "use-mine").getAttribute("aria-label")?.startsWith("Stop using for me: "), true, "the own version's action's name");
    ok(own(page.host, `li[data-item="${second}"] .mi-tag`).some((t) => t.textContent === "Yours"), "the own version is not marked Yours");
    pause(page);
    page.button(second, "use-mine").click();
    await settle();
    same(instance.mine("identity/sign-in"), "", "the choice the instance keeps after");
    same(page.button(second, "use-mine").textContent, "Use for me", "the action's words after");
  } finally {
    page.stop();
  }
});
