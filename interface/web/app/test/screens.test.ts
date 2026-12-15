// The Screens page: a screen's versions side by side, liked and disliked by
// anyone in the account, chosen, generated and given a look by those who may
// manage, read from a fake instance through a fake API port.
import { test, ok, same } from "./harness";
import { fakeApi, fakePorts, fakeScreens, later, rows, settled, watched, CATALOGUE, type ApiAnswer } from "./fakes";
import { own, primaries, stage, unstage, noSideways } from "./fixtures";
import type { ApiOutcome } from "../src/ports";
import type { Item } from "../src/state";
import { PAUSE_MS } from "../src/flow/gate";
import { show, type Flow } from "../src/flow/flow";
import { screensFlow } from "../src/flow/screens";
import { plain } from "../src/draw/plain/plain";
import { parseView } from "../src/view";
import builtinViews from "../src/builtin/views.json";

const WORDS = {
  default: "Default",
  starter: "Starter",
  generated: "Generated",
  likes: "Likes",
  dislikes: "Dislikes",
  "look-quiet": "Quiet",
  "look-paper": "Paper",
};

const USER = rows({ displayName: "A person", role: "owner" });
const ACCOUNTS = rows({ accounts: [{ accountId: "self", name: "Example Organization", primary: true, role: "owner" }], sessionAccountId: "self" });

/** The page's own view of os/screens, to draw the flow with. */
const SCREENS_VIEW = parseView((builtinViews as Record<string, unknown>)["os/screens"]).view;

/** The Screens page on a fake instance, with the API's answers changed as given, and its ends listed. */
function screensWith(
  instance: ReturnType<typeof fakeScreens>,
  more: Record<string, ApiAnswer> = {},
  device: "light" | "dark" = "light",
) {
  const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS, ...instance.answers, ...more });
  const clock = fakePorts().clock;
  const ended: string[] = [];
  const flow = screensFlow(
    api,
    device,
    { openHome: () => ended.push("openHome"), signOut: () => ended.push("signOut"), lookChanged: () => ended.push("lookChanged") },
    { clock, words: WORDS },
  );
  return { api, clock, ended, flow, seen: watched(flow) };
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
  same(s.values, { screen: "identity/sign-in", look: "quiet", mode: "light" }, "the choices");
  same(s.options?.["screen"], CATALOGUE.map((c) => ({ id: c.name, label: c.label })), "the screens");
  same(s.options?.["look"], [{ id: "quiet", label: "Quiet" }, { id: "paper", label: "Paper" }], "the looks");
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
  }
  same(page.ended, [], "the ends");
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

test("Use this look saves it and redraws the page in it", async () => {
  const instance = fakeScreens();
  const page = screensWith(instance);
  await settled();
  pause(page);
  await page.flow.act("pickLook", { screen: "identity/sign-in", look: "paper", mode: "light" });
  pause(page);
  await page.flow.act("useLook");
  same(sent(page.api.calls, "interfaceAppearanceSet"), ['builtin interfaceAppearanceSet(accountId: "self", look: "paper", draw: "plain")'], "the call");
  same(instance.look(), "paper", "the look saved");
  same(page.flow.state().notice, { id: "saved" }, "the notice");
  same(page.ended, ["lookChanged"], "the ends");
  same(page.flow.state().values["look"], "paper", "the look chosen");
});

test("a second press while a call runs does nothing, and a choice changed meanwhile is not applied", async () => {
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
  await page.flow.act("makeDefault", {}, second);
  await page.flow.act("generateMore");
  await page.flow.act("useLook");
  await page.flow.act("pickScreen", { screen: "os/home", look: "quiet", mode: "light" });
  await page.flow.act("pickLook", { screen: "identity/sign-in", look: "paper", mode: "light" });
  await page.flow.act("pickMode", { screen: "identity/sign-in", look: "quiet", mode: "dark" });
  same(page.api.calls.length, calls, "calls made while one runs");
  same(page.flow.state().values, { screen: "identity/sign-in", look: "quiet", mode: "light" }, "the choices while one runs");
  ok(items(page.flow).every((i) => i.preview?.mode === "light"), "the mode was applied while a call ran");
  slow.answer(await asInstance(instance, "interfaceVersionVote", { screen: "identity/sign-in", versionId: first!, value: "like" }));
  await voting;
  same(page.flow.state().busy, false, "busy after the vote");
  same(item(page.flow, first!).on, ["like"], "the vote's answer");
  same(page.flow.state().values, { screen: "identity/sign-in", look: "quiet", mode: "light" }, "the choices after");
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
  same([refused.flow.state().step, refused.flow.state().notice], ["problem", { id: "server", reference: "ERR-5" }], "a person who is not a member");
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
    const v = { screen: "identity/sign-in", look: "quiet", mode: "light" };
    pause(page);
    await flow.act("like", v, ids[1]);
    pause(page);
    await flow.act("makeDefault", v, ids[2]);
    pause(page);
    await flow.act("generateMore", v);
    pause(page);
    await flow.act("pickLook", { ...v, look: "paper" });
    await flow.act("pickMode", { ...v, look: "paper", mode: "dark" });
    pause(page);
    await flow.act("useLook", { ...v, look: "paper", mode: "dark" });
    await flow.act("openHome", { ...v, look: "paper", mode: "dark" });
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
