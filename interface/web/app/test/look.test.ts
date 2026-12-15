// Your look (os/look): the person's style, colour, room and light or dark,
// read from a fake instance through a fake API port, each change saved at
// once with only its own value.
import { test, ok, same } from "./harness";
import { INVALID_BODY, LOOK_NAMES, LOST_RACE_BODY, fakeApi, fakeOwnLook, fakePorts, later, rows, settled, watched, type ApiAnswer } from "./fakes";
import type { ApiOutcome } from "../src/ports";
import { PAUSE_MS } from "../src/flow/gate";
import { lookFlow, lostTheRace, type LookName } from "../src/flow/look";
import { httpApi } from "../src/http/api";
import { parseView } from "../src/view";
import { httpLookNames, lookNamesIn, namesIn, welcomeDocument } from "../src/http/looks";
import { show } from "../src/flow/flow";
import { plain } from "../src/draw/plain/plain";
import { own, stage, unstage } from "./fixtures";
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
    [{ kind: "refused", code: "InvalidArgument", reference: "ERR-2" }, { id: "refused", reference: "ERR-2" }],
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

test("the looks' names are fetched once for the page's life, and a failed fetch is not kept", async () => {
  const asked: string[] = [];
  let status = 503;
  const welcome = { format: 1, looks: LOOK_NAMES };
  const get: typeof globalThis.fetch = (input) => {
    asked.push(String(input));
    return Promise.resolve(new Response(JSON.stringify(welcome), { status, headers: { "Content-Type": "application/json" } }));
  };
  const names = httpLookNames("", get);
  same(await names(), undefined, "the names when the document cannot be read");
  status = 200;
  const want = LOOK_NAMES.map(({ id, name, label }) => ({ id, name, label }));
  const [first, second] = await Promise.all([names(), names()]);
  same(first, want, "the names once the document is read");
  same(second, want, "the names asked for while they were read");
  same(await names(), want, "the names asked for again");
  same(asked, ["/_interface/welcome", "/_interface/welcome"], "the fetches: the failed one, then one for every ask after it");
});

test("the welcome's document is fetched once for the page's life, for the welcome and the looks' names alike", async () => {
  const asked: string[] = [];
  const welcome = { format: 1, looks: LOOK_NAMES };
  const get: typeof globalThis.fetch = (input) => {
    asked.push(String(input));
    return Promise.resolve(new Response(JSON.stringify(welcome), { status: 200, headers: { "Content-Type": "application/json" } }));
  };
  const doc = welcomeDocument("", get);
  const names = lookNamesIn(doc);
  same(await doc(), welcome, "the document, as the welcome reads it");
  same(await names(), LOOK_NAMES.map(({ id, name, label }) => ({ id, name, label })), "the names, from the same document");
  same(await doc(), welcome, "the document asked for again");
  same(asked, ["/_interface/welcome"], "the fetches");
});

/** The outcome the API port gives for a body the instance sends, through the port itself. */
function onTheWire(body: unknown): Promise<ApiOutcome> {
  const fetch: typeof globalThis.fetch = () => Promise.resolve(new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } }));
  return httpApi("https://api.example.test", () => "token", () => Promise.resolve({ ok: true, value: null }), { fetch }).call("interfaceLookSet", { accountId: "self", mode: "dark" });
}

test("lostTheRace is an InvalidArgument with the protocol code VALIDATION_FAILED, and nothing else", async () => {
  same(lostTheRace(await onTheWire(LOST_RACE_BODY)), true, "the lost race");
  same(lostTheRace(await onTheWire(INVALID_BODY)), false, "another InvalidArgument");
  same(lostTheRace({ kind: "refused", code: "PermissionDenied", reference: "", protocol: "VALIDATION_FAILED" }), false, "another code with the protocol code");
  same(lostTheRace({ kind: "unreachable" }), false, "no answer");
});

test("a save that lost to another tab reads the look again, shows what is stored, and says so", async () => {
  const instance = fakeOwnLook({ own: { mode: "light", density: "roomy" } });
  const set = instance.answers["interfaceLookSet"] as (args: Record<string, string | number>) => ApiOutcome;
  const race = await onTheWire(LOST_RACE_BODY);
  let lost = false;
  const page = lookWith(instance, {
    interfaceLookSet: (args) => {
      if (lost) return set(args);
      lost = true;
      // Another tab saved meanwhile.
      set({ accountId: "self", density: "compact" });
      return race;
    },
  });
  await settled();
  const reads = () => page.api.calls.filter((c) => c === 'builtin interfaceLookRead(accountId: "self")').length;
  same(reads(), 1, "the reads before");
  await page.flow.act("pickMode", { ...page.flow.state().values, mode: "dark" });
  await settled();
  same(reads(), 2, "the reads after the conflict");
  same(page.flow.state().values, { look: "", kit: "", density: "compact", mode: "light" }, "what is stored now");
  same(page.flow.state().notice, { id: "changed", reference: "ERR-RACE" }, "the notice");
  same(LOOK_VIEW.contents.steps.find((s) => s.id === "look")!.notices!.find((n) => n.id === "changed")?.text, "Your look changed in another tab. Try again.", "the notice's words");
  same(page.flow.state().heldFields, [], "the fields held");
  same(page.ended, [], "the ends");
  await page.flow.act("pickMode", { ...page.flow.state().values, mode: "dark" });
  await settled();
  same(instance.own().mode, "dark", "the mode saved on trying again");
  same(page.flow.state().notice, undefined, "the notice after trying again");

  const invalid = await onTheWire(INVALID_BODY);
  const other = lookWith(fakeOwnLook({ own: { mode: "light" } }), { interfaceLookSet: invalid });
  await settled();
  await other.flow.act("pickMode", { ...other.flow.state().values, mode: "dark" });
  await settled();
  same(other.flow.state().notice, { id: "refused", reference: "ERR-INVALID" }, "a plain InvalidArgument's notice");
  same(other.flow.state().values["mode"], "light", "the field put back");
  same(other.api.calls.filter((c) => c.startsWith("builtin interfaceLookRead(")).length, 1, "reads for a plain InvalidArgument");
});

test("two saves answered in reverse order each show only what they saved", async () => {
  const instance = fakeOwnLook({ own: { mode: "light", density: "roomy" } });
  const set = instance.answers["interfaceLookSet"] as (args: Record<string, string | number>) => ApiOutcome;
  const pending: { args: Record<string, string | number>; done: ReturnType<typeof later<ApiOutcome>> }[] = [];
  const page = lookWith(instance, {
    interfaceLookSet: (args) => {
      const done = later<ApiOutcome>();
      const p = done.call();
      pending.push({ args, done });
      return p;
    },
  });
  await settled();
  void page.flow.act("pickMode", { ...page.flow.state().values, mode: "dark" });
  await settled();
  void page.flow.act("pickRoom", { ...page.flow.state().values, density: "compact" });
  await settled();
  same(pending.length, 2, "saves out");
  // The instance saves in order; the room's answer comes back first.
  const first = set(pending[0]!.args);
  const second = set(pending[1]!.args);
  // The mode's answer, as the instance gave it before the room was saved, holds the old room.
  same((first as { rows: Record<string, unknown>[] }).rows[0]!["density"], "roomy", "the older answer's room");
  pending[1]!.done.answer(second);
  await settled();
  pending[0]!.done.answer(first);
  await settled();
  same(page.flow.state().values["mode"], "dark", "the mode shown");
  same(page.flow.state().values["density"], "compact", "the room shown after the older answer");
  same(page.flow.state().heldFields, [], "the fields held");
  const before = page.api.calls.length;
  void page.flow.act("pickRoom", { ...page.flow.state().values, density: "roomy" });
  await settled();
  same(page.api.calls.slice(before), ['builtin interfaceLookSet(accountId: "self", density: "roomy")'], "a third pick sends the room");
});

test("after a lost race, the look read again never replaces a field whose save started after the read was sent, in either order", async () => {
  for (const order of ["the save's answer first", "the read's answer first"]) {
    const instance = fakeOwnLook({ own: { mode: "light", density: "roomy" } });
    const set = instance.answers["interfaceLookSet"] as (args: Record<string, string | number>) => ApiOutcome;
    const read = instance.answers["interfaceLookRead"] as () => ApiOutcome;
    const race = await onTheWire(LOST_RACE_BODY);
    let raced = false;
    const out: { what: string; answer: ApiOutcome; done: ReturnType<typeof later<ApiOutcome>> }[] = [];
    // An answer the instance gave when asked, handed back when the test says.
    const held = (what: string, answer: ApiOutcome) => {
      const done = later<ApiOutcome>();
      out.push({ what, answer, done });
      return done.call();
    };
    const page = lookWith(instance, {
      interfaceLookSet: (args) => {
        if (raced) return held("save", set(args));
        raced = true;
        // Another tab saved the room meanwhile.
        set({ accountId: "self", density: "compact" });
        return race;
      },
      interfaceLookRead: () => (raced ? held("read", read()) : read()),
    });
    await settled();
    void page.flow.act("pickMode", { ...page.flow.state().values, mode: "dark" });
    await settled();
    same(out.map((o) => o.what), ["read"], `${order}: the look read again is out`);
    void page.flow.act("pickRoom", { ...page.flow.state().values, density: "normal" });
    await settled();
    same(out.map((o) => o.what), ["read", "save"], `${order}: the room's save started after it`);
    same(((out[0]!.answer as { rows: Record<string, unknown>[] }).rows[0]!)["density"], "compact", "the read's answer holds the other tab's room");
    const [first, second] = order === "the save's answer first" ? [out[1]!, out[0]!] : [out[0]!, out[1]!];
    first.done.answer(first.answer);
    await settled();
    second.done.answer(second.answer);
    await settled();
    same(page.flow.state().values, { look: "", kit: "", density: "normal", mode: "light" }, `${order}: what is shown`);
    // The notice is the last answer's: a save that goes through after it clears it, as any does.
    same(page.flow.state().notice, order === "the save's answer first" ? { id: "changed", reference: "ERR-RACE" } : undefined, `${order}: the notice`);
    same(page.flow.state().heldFields, [], `${order}: the fields held`);
    same(instance.own().density, "normal", `${order}: the room stored`);
  }
});

test("a stored value the instance no longer has is shown as As the account, and nothing is written", async () => {
  for (const count of [3, 16]) {
    const many = Array.from({ length: count }, (_, i) => ({ id: `look-${i}`, name: `Look ${i}`, label: "A label" }));
    const page = lookWith(
      fakeOwnLook({ kits: TWO_KITS, own: { look: "gone", kit: "retired", density: "roomy" } }),
      {},
      () => Promise.resolve(many),
    );
    await settled();
    same(page.flow.state().values["look"], "", `${count}: the style shown`);
    same(page.flow.state().values["kit"], "", `${count}: the colour shown`);
    same(page.flow.state().values["density"], "roomy", `${count}: a known room is kept`);
    same(sets(page.api.calls), [], `${count}: calls`);
    const host = stage(1280);
    const drawing = show(plain, host, LOOK_VIEW, page.flow);
    try {
      if (count > 8) same(own<HTMLSelectElement>(host, 'select[name="look"]')[0]?.value, "", "the select shows As the account");
      else same(own<HTMLInputElement>(host, 'input[name="look"]:checked')[0]?.value, "", "the radio checked is As the account");
    } finally {
      drawing.destroy();
      unstage();
    }
  }
});
