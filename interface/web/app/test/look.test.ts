// Your look (os/look): the person's style, colour, room and light or dark,
// read from a fake instance through a fake API port, each change saved at
// once with only its own value.
import { test, ok, same } from "./harness";
import { LOOK_NAMES, fakeApi, fakeOwnLook, fakePorts, later, rows, settled, watched, type ApiAnswer } from "./fakes";
import type { ApiOutcome } from "../src/ports";
import { PAUSE_MS } from "../src/flow/gate";
import { lookFlow, type LookName } from "../src/flow/look";
import { parseView } from "../src/view";
import { namesIn } from "../src/http/looks";
import builtinViews from "../src/builtin/views.json";

const LOOK_VIEW = parseView((builtinViews as Record<string, unknown>)["os/look"]).view;
const WORDS = LOOK_VIEW.contents.words ?? {};

const ACCOUNTS = rows({ accounts: [{ accountId: "self", name: "Example Organization", primary: true, role: "user" }], sessionAccountId: "self" });
const TWO_KITS = [{ id: "evergreen", name: "Evergreen" }, { id: "RRF2IN42UF3AXIGTYZXWHTHTXG", name: "Harbour" }];

/** Your look on a fake instance, with the names of the looks given, the API's answers changed as given, and its ends listed. */
function lookWith(instance: ReturnType<typeof fakeOwnLook>, more: Record<string, ApiAnswer> = {}, names: () => Promise<LookName[] | undefined> = () => Promise.resolve(LOOK_NAMES.map((l) => ({ ...l })))) {
  const api = fakeApi({ myAccounts: ACCOUNTS, ...instance.answers, ...more });
  const clock = fakePorts().clock;
  const ended: string[] = [];
  const read: string[] = [];
  const flow = lookFlow(
    api,
    () => (read.push("names"), names()),
    { openHome: () => ended.push("openHome"), signOut: () => ended.push("signOut"), lookChanged: (field) => ended.push(`lookChanged ${field}`) },
    { clock, words: WORDS },
  );
  return { api, clock, ended, read, flow, seen: watched(flow) };
}

const sets = (calls: string[]) => calls.filter((c) => c.startsWith("builtin interfaceLookSet("));
const labels = (page: ReturnType<typeof lookWith>, field: string) => (page.flow.state().options?.[field] ?? []).map((o) => o.label);
const ids = (page: ReturnType<typeof lookWith>, field: string) => (page.flow.state().options?.[field] ?? []).map((o) => o.id);

test("Your look shows the person's four values, As the account where they have none", async () => {
  const page = lookWith(fakeOwnLook({ kits: TWO_KITS, own: { look: "tidy", kit: "", density: "roomy", mode: "dark" } }));
  same(page.flow.state().step, "loading", "the first step");
  await settled();
  same(page.flow.state().step, "look", "the step");
  ok(page.api.calls.includes('builtin interfaceLookRead(accountId: "self")'), `the look read: ${page.api.calls}`);
  same(page.flow.state().values, { look: "tidy", kit: "", density: "roomy", mode: "dark" }, "the values");
  same(labels(page, "look"), ["As the account", "Quiet · Calm and plain", "Tidy · Neat and light", "Paper · Warm and printed"], "the styles");
  same(ids(page, "look"), ["", "quiet", "tidy", "paper"], "the styles' ids");
  same(labels(page, "kit"), ["As the account", "Evergreen", "Harbour"], "the colours");
  same(ids(page, "kit"), ["", "evergreen", "RRF2IN42UF3AXIGTYZXWHTHTXG"], "the colours' ids, as read");
  same(labels(page, "density"), ["As the account", "Tight", "Balanced", "Airy"], "the rooms");
  same(ids(page, "density"), ["", "compact", "normal", "roomy"], "the rooms' ids");
  same(labels(page, "mode"), ["As this device", "Light", "Dark"], "light or dark");
  same(ids(page, "mode"), ["auto", "light", "dark"], "light or dark's ids");

  const empty = lookWith(fakeOwnLook({ kits: TWO_KITS }));
  await settled();
  same(empty.flow.state().values, { look: "", kit: "", density: "", mode: "auto" }, "the values of a person with none");
});

test("the colour field is left out when the account offers one kit, or the answer names none", async () => {
  const one = lookWith(fakeOwnLook({ kits: [{ id: "evergreen", name: "Evergreen" }] }));
  await settled();
  same(one.flow.state().step, "look", "the step with one kit");
  same(one.flow.state().options?.["kit"], [], "the colours with one kit");
  const read = fakeOwnLook().answers["interfaceLookRead"] as () => ApiOutcome;
  const none = lookWith(fakeOwnLook(), {
    interfaceLookRead: () => {
      const answer = read() as { kind: "rows"; rows: Record<string, unknown>[] };
      delete answer.rows[0]!["kits"];
      return answer;
    },
  });
  await settled();
  same(none.flow.state().step, "look", "the step with no kits named");
  same(none.flow.state().options?.["kit"], [], "the colours with no kits named");
});

test("each change sends only its own value, then the screen is read again", async () => {
  const instance = fakeOwnLook({ kits: TWO_KITS, own: { look: "tidy", kit: "evergreen", density: "roomy", mode: "dark" } });
  const page = lookWith(instance);
  await settled();
  const cases: [string, string, string, string][] = [
    ["pickLook", "look", "paper", 'builtin interfaceLookSet(accountId: "self", look: "paper")'],
    ["pickKit", "kit", "RRF2IN42UF3AXIGTYZXWHTHTXG", 'builtin interfaceLookSet(accountId: "self", kit: "RRF2IN42UF3AXIGTYZXWHTHTXG")'],
    ["pickRoom", "density", "compact", 'builtin interfaceLookSet(accountId: "self", density: "compact")'],
    ["pickMode", "mode", "light", 'builtin interfaceLookSet(accountId: "self", mode: "light")'],
    ["pickLook", "look", "", 'builtin interfaceLookSet(accountId: "self", look: "")'],
    ["pickKit", "kit", "", 'builtin interfaceLookSet(accountId: "self", kit: "")'],
    ["pickRoom", "density", "", 'builtin interfaceLookSet(accountId: "self", density: "")'],
    ["pickMode", "mode", "auto", 'builtin interfaceLookSet(accountId: "self", mode: "auto")'],
  ];
  for (const [does, field, value, call] of cases) {
    const before = sets(page.api.calls).length;
    await page.flow.act(does, { ...page.flow.state().values, [field]: value });
    await settled();
    same(sets(page.api.calls).slice(before), [call], `the call for ${field} ${JSON.stringify(value)}`);
    same(page.flow.state().values[field], value, `the value of ${field} after`);
    same(page.ended[page.ended.length - 1], `lookChanged ${field}`, `the screen read again after ${field}`);
    same(page.flow.state().notice, undefined, "the notice");
    same(page.flow.state().heldFields ?? [], [], "the fields held after");
  }
  same(instance.own(), { look: "", kit: "", density: "", mode: "auto" }, "what the instance keeps");
  same(page.ended.length, cases.length, "the ends");
});

test("a pick of the value already saved sends nothing", async () => {
  const page = lookWith(fakeOwnLook({ own: { look: "tidy" } }));
  await settled();
  await page.flow.act("pickLook", { ...page.flow.state().values, look: "tidy" });
  same(sets(page.api.calls), [], "the calls");
});

test("while it saves, the field is held, and a change to it is put back", async () => {
  const instance = fakeOwnLook({ own: { look: "tidy" } });
  const slow = later<ApiOutcome>();
  const set = instance.answers["interfaceLookSet"] as (args: Record<string, string | number>) => ApiOutcome;
  let answer: ApiOutcome | undefined;
  const page = lookWith(instance, {
    interfaceLookSet: (args) => {
      answer = set(args);
      return slow.call();
    },
  });
  await settled();
  void page.flow.act("pickLook", { ...page.flow.state().values, look: "paper" });
  await settled();
  same(page.flow.state().heldFields, ["look"], "the fields held");
  same(page.flow.state().values["look"], "paper", "the pick shown while it saves");
  const states = page.seen.states.length;
  await page.flow.act("pickLook", { ...page.flow.state().values, look: "quiet" });
  same(sets(page.api.calls).length, 1, "calls while held");
  same(page.flow.state().values["look"], "paper", "the value after a change while held");
  ok(page.seen.states.length > states, "the state was not told again, so the drawing keeps the change");
  slow.answer(answer!);
  await settled();
  same(page.flow.state().heldFields, [], "the fields held after the answer");
  same(page.flow.state().values["look"], "paper", "the value saved");
});

test("a refusal puts the field back and shows the screen's notice", async () => {
  const cases: [ApiOutcome, unknown][] = [
    [{ kind: "refused", code: "PermissionDenied", reference: "ERR-1" }, { id: "refused", reference: "ERR-1" }],
    [{ kind: "refused", code: "InvalidArgument", reference: "ERR-2" }, { id: "server", reference: "ERR-2" }],
    [{ kind: "unreachable" }, { id: "unreachable" }],
  ];
  for (const [refusal, notice] of cases) {
    const page = lookWith(fakeOwnLook({ own: { density: "roomy" } }), { interfaceLookSet: refusal });
    await settled();
    await page.flow.act("pickRoom", { ...page.flow.state().values, density: "compact" });
    await settled();
    same(page.flow.state().step, "look", `the step after ${refusal.kind}`);
    same(page.flow.state().values["density"], "roomy", `the room put back after ${refusal.kind}`);
    same(page.flow.state().notice, notice, `the notice after ${refusal.kind}`);
    same(page.flow.state().heldFields, [], "the fields held");
    same(page.ended, [], "the ends");
  }
});

test("without the looks' names the style field shows each look's id, from the account's appearance", async () => {
  const page = lookWith(
    fakeOwnLook(),
    { interfaceAppearanceRead: rows({ accountId: "self", look: "quiet", draw: "plain", density: "normal", looks: ["quiet", "tidy", "paper"], draws: ["plain"], mayManage: false }) },
    () => Promise.resolve(undefined),
  );
  await settled();
  same(page.flow.state().step, "look", "the step");
  same(labels(page, "look"), ["As the account", "quiet", "tidy", "paper"], "the styles");
});

test("Your look shows a problem when the look cannot be read, and loads again on Try again", async () => {
  const instance = fakeOwnLook();
  const answers: ApiAnswer[] = [{ kind: "unreachable" }, instance.answers["interfaceLookRead"]!];
  const page = lookWith(instance, {
    interfaceLookRead: (args) => {
      const a = answers.shift()!;
      return typeof a === "function" ? a(args) : a;
    },
  });
  await settled();
  same(page.flow.state().step, "problem", "the step");
  same(page.flow.state().notice, { id: "unreachable" }, "the notice");
  page.clock.advance(PAUSE_MS);
  await page.flow.act("load");
  await settled();
  same(page.flow.state().step, "look", "the step after Try again");
  await page.flow.act("openHome");
  same(page.ended, ["openHome"], "the ends");
});

test("Home leaves Your look, and a session that has ended signs out", async () => {
  const page = lookWith(fakeOwnLook());
  await settled();
  await page.flow.act("openHome");
  same(page.ended, ["openHome"], "Home");
  const ended = lookWith(fakeOwnLook(), { interfaceLookRead: { kind: "signedOut" } });
  await settled();
  same(ended.ended, ["signOut"], "the ends when the session has ended");
  const saving = lookWith(fakeOwnLook(), { interfaceLookSet: { kind: "signedOut" } });
  await settled();
  await saving.flow.act("pickMode", { ...saving.flow.state().values, mode: "dark" });
  await settled();
  same(saving.ended, ["signOut"], "the ends when the session ends on a save");
});

test("the looks' names are read from the welcome's document, in order, and nothing else of it", () => {
  same(
    namesIn({ format: 1, kits: [{ id: "evergreen", name: "Evergreen", label: "Evergreen" }], looks: [
      { id: "quiet", name: "Quiet", label: "Calm and plain", family: "plain", values: {} },
      { id: 7, name: "Bad", label: "Bad" },
      { id: "tonal", name: "Tonal", label: "Rounded and tinted", family: "soft", values: {} },
    ] }),
    [{ id: "quiet", name: "Quiet", label: "Calm and plain" }, { id: "tonal", name: "Tonal", label: "Rounded and tinted" }],
    "the names",
  );
  for (const doc of [null, {}, { looks: [] }, { looks: "quiet" }, "looks"]) same(namesIn(doc), undefined, `the names in ${JSON.stringify(doc)}`);
});

test("a save that lost to another tab reads the look again, shows what is stored, and says so", async () => {
  const instance = fakeOwnLook({ own: { mode: "light", density: "roomy" } });
  const set = instance.answers["interfaceLookSet"] as (args: Record<string, string | number>) => ApiOutcome;
  let lost = false;
  const page = lookWith(instance, {
    interfaceLookSet: (args) => {
      if (lost) return set(args);
      lost = true;
      // Another tab saved meanwhile.
      set({ accountId: "self", density: "compact" });
      return { kind: "refused", code: "InvalidArgument", reference: "ERR-7", reason: "changed" };
    },
  });
  await settled();
  const reads = () => page.api.calls.filter((c) => c === 'builtin interfaceLookRead(accountId: "self")').length;
  same(reads(), 1, "the reads before");
  await page.flow.act("pickMode", { ...page.flow.state().values, mode: "dark" });
  await settled();
  same(reads(), 2, "the reads after the conflict");
  same(page.flow.state().values, { look: "", kit: "", density: "compact", mode: "light" }, "what is stored now");
  same(page.flow.state().notice, { id: "changed", reference: "ERR-7" }, "the notice");
  same(LOOK_VIEW.contents.steps.find((s) => s.id === "look")!.notices!.find((n) => n.id === "changed")?.text, "Your look changed in another tab. Try again.", "the notice's words");
  same(page.flow.state().heldFields, [], "the fields held");
  same(page.ended, [], "the ends");
  await page.flow.act("pickMode", { ...page.flow.state().values, mode: "dark" });
  await settled();
  same(instance.own().mode, "dark", "the mode saved on trying again");
  same(page.flow.state().notice, undefined, "the notice after trying again");

  const other = lookWith(fakeOwnLook({ own: { mode: "light" } }), { interfaceLookSet: { kind: "refused", code: "InvalidArgument", reference: "ERR-8", reason: "other" } });
  await settled();
  await other.flow.act("pickMode", { ...other.flow.state().values, mode: "dark" });
  await settled();
  same(other.flow.state().notice, { id: "server", reference: "ERR-8" }, "another reason's notice");
  same(other.api.calls.filter((c) => c.startsWith("builtin interfaceLookRead(")).length, 1, "reads for another reason");
});
