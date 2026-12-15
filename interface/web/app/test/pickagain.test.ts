// Picking again, signed in: Your look shows the person's combination among
// the welcome's examples and offers Pick from examples; home offers its card
// when the person's look says one is due. Either starts a later visit of the
// welcome in the page's host, from the person's look; what it ends with is
// saved with every pick, and the screen comes back. Then the page's order
// before and after sign-in, cell by cell. Stand-ins for the API, the
// storage, the welcome's loads and the clock.
import { test, ok, same } from "./harness";
import { LOOK_NAMES, SESSION, fakeApi, fakeOwnLook, fakePorts, rows, settled, type ApiAnswer } from "./fakes";
import { own, role, stage, unstage } from "./fixtures";
import type { ApiOutcome, ApiPort, Result, Session } from "../src/ports";
import type { Pick } from "../src/welcome/types";
import { plain } from "../src/draw/plain/plain";
import { startSignedIn } from "../src/signedin";
import { startShell, firstShown, type ShellPlace, type ShellPorts } from "../src/shell";
import { ENTRY_KEY, TAB_KEY, type WelcomePort } from "../src/firstvisit";
import { PAUSE_MS } from "../src/flow/gate";
import { allPicks, browserEntry, type EntryKeep } from "../src/ownlook";
import * as welcome from "../src/welcome/main";
import type { Outcome, WelcomeDeps } from "../src/welcome/main";
import { beginLater, count, result, type Result as Picked } from "../src/welcome/rules";
import { parseWelcome } from "../src/welcome/parse";
import { servedJSON } from "./welcome.stage";
import type { Wear } from "../src/http/views";
import golden from "./data/view.sign-in.json";
import builtinViews from "../src/builtin/views.json";

const USER = rows({ displayName: "Instance Owner", role: "owner" });
const ACCOUNTS = rows({ accounts: [{ accountId: "self", name: "Example Organization", primary: true, role: "owner" }], sessionAccountId: "self" });
const NO_SESSION: Result<Session> = { ok: false, failure: { kind: "refused", status: 401, code: "invalid_grant", reference: "" } };

const SAVED_PICKS: Pick[] = [
  { kind: "signin", step: "style", shown: ["quiet", "paper"], chosen: "paper" },
  { kind: "signin", step: "layout", shown: ["panel", "split"], chosen: "split" },
  { kind: "form", step: "colour", shown: ["evergreen"], chosen: null },
  { kind: "list", step: "layout", shown: ["cards", "rows"], chosen: null },
];
const TASTE = { v: 1 as const, looks: { paper: 1 }, traits: {}, ways: { signin: "split" } };

async function until(what: string, holds: () => boolean): Promise<void> {
  for (let i = 0; i < 300; i++) {
    if (holds()) return;
    await settled();
  }
  throw new Error(`never: ${what}`);
}

/**
 * A stand-in for the welcome's port: the welcome's own module, whose start
 * is listed with what it was handed and draws nothing, so a test ends the
 * visit as a person would; the stylesheet fails when failing says so.
 */
function welcomeLoads(o: { failing?: boolean } = {}) {
  const started: WelcomeDeps[] = [];
  const loads: string[] = [];
  const module = {
    ...welcome,
    start(host: HTMLElement, deps: WelcomeDeps) {
      started.push(deps);
      host.replaceChildren();
      return { stop() {} };
    },
  } as typeof welcome;
  const port: WelcomePort = {
    keep: { read: () => null, write: () => {}, mark: () => {} },
    module: () => (loads.push("module"), Promise.resolve(module)),
    styles: () => (loads.push("styles"), o.failing ? Promise.reject(new Error("the stylesheet did not load")) : Promise.resolve()),
    document: () => (loads.push("document"), servedJSON()),
    seed: () => 7,
    reducedMotion: () => true,
  };
  return { port, started, loads };
}

/** The signed-in part on the path, with the API, the welcome's port and the entry's keeper given. */
function signedInAt(path: string, api: ApiPort, port: WelcomePort, keep?: EntryKeep) {
  const host = stage(1280);
  const place = {
    pathname: path,
    hash: "",
    replace(to: string) {
      place.pathname = to;
    },
  };
  const ports = fakePorts();
  const inner = startSignedIn(host, place, SESSION, () => {}, {
    identity: ports.identity,
    api: () => api,
    way: plain,
    clock: ports.clock,
    ownHost: "os.example.test",
    leave: () => {},
    lookNames: () => Promise.resolve(LOOK_NAMES.map((l) => ({ ...l }))),
    welcome: port,
    ...(keep ? { keep } : {}),
  });
  return {
    host,
    place,
    clock: ports.clock,
    stop() {
      inner.stop();
      unstage();
    },
  };
}

function instanceApi(look: ReturnType<typeof fakeOwnLook>, more: Record<string, ApiAnswer> = {}) {
  return fakeApi({ currentUser: USER, myAccounts: ACCOUNTS, ...look.answers, ...more });
}

/** The combination the welcome's rules count for what is known, as Your look shows it. */
async function combination(known: { kit: string; look: string; density: "compact" | "normal" | "roomy"; taste: typeof TASTE; asked: string[] }): Promise<string> {
  const doc = parseWelcome(await servedJSON());
  return `${result(beginLater(doc, 0, known)).number.toLocaleString("en-US")} of ${count(doc).toLocaleString("en-US")}`;
}

const factValue = (host: HTMLElement, label: string) =>
  [...(role(host, "facts")?.querySelectorAll("dt") ?? [])].find((dt) => dt.textContent === label)?.nextElementSibling?.textContent ?? null;
const action = (host: HTMLElement, id: string) => own<HTMLButtonElement>(host, `[data-action="${id}"]`)[0];
const noticeText = (host: HTMLElement) => role(host, "notices")?.querySelector("p")?.textContent ?? "";
const saves = (calls: string[]) => calls.filter((c) => c.startsWith("builtin interfaceLookSaveWelcome("));

/** What a later visit ended with: three picks of its own. */
function picked(): Picked {
  return {
    kit: "evergreen",
    look: "paper",
    density: "roomy",
    ways: { signin: "split" },
    taste: { v: 1, looks: { paper: 2 }, traits: { "frame=split": 1 }, ways: { signin: "split", form: "bare" } },
    picks: [
      { kind: "form", step: "layout", shown: ["panel", "bare"], chosen: "bare" },
      { kind: "detail", step: "layout", shown: ["centred", "left"], chosen: null },
      { kind: "list", step: "layout", shown: ["cards", "rows"], chosen: "rows" },
    ],
    chips: [],
    number: 5,
  };
}

// ---------- Your look ----------

test("Your look: with the examples loaded, the combination is counted by the rules and Pick from examples starts a later visit", async () => {
  const look = fakeOwnLook({ own: { look: "paper", density: "roomy", mode: "dark" }, taste: TASTE, picks: SAVED_PICKS });
  const api = instanceApi(look);
  const w = welcomeLoads();
  const page = signedInAt("/look", api, w.port);
  try {
    await until("Your look is drawn with its combination", () => page.host.dataset.step === "look" && factValue(page.host, "Combination") !== null);
    same([...w.loads].sort(), ["document", "module", "styles"], "the three loads");
    const known = { kit: "evergreen", look: "paper", density: "roomy" as const, taste: TASTE, asked: ["signin", "list"] };
    same(factValue(page.host, "Combination"), await combination(known), "the combination");
    ok(/^\d{1,3}(,\d{3})* of \d{1,3}(,\d{3})*$/.test(factValue(page.host, "Combination")!), `the combination's form: ${factValue(page.host, "Combination")}`);
    const pick = action(page.host, "examples");
    ok(pick && pick.textContent === "Pick from examples", "the action Pick from examples");
    pick.click();
    await until("the welcome is started", () => w.started.length === 1);
    same(w.started[0]!.later, known, "what the later visit starts from: only layout picks are asked");
    same(w.started[0]!.mode, "dark", "the later visit's light or dark");
    same(role(page.host, "title"), null, "Your look is taken down");
  } finally {
    page.stop();
  }
});

test("Your look: when a load fails, neither the combination nor Pick from examples is shown, and a change still saves", async () => {
  const look = fakeOwnLook({ kits: [{ id: "evergreen", name: "Evergreen" }, { id: "orchid", name: "Orchid" }] });
  const api = instanceApi(look);
  const w = welcomeLoads({ failing: true });
  const page = signedInAt("/look", api, w.port);
  try {
    await until("Your look is drawn", () => page.host.dataset.step === "look");
    for (let i = 0; i < 20; i++) await settled();
    same(factValue(page.host, "Combination"), null, "the combination");
    same(action(page.host, "examples"), undefined, "Pick from examples");
    ok(action(page.host, "home"), "Home is still there");
    const roomy = own<HTMLInputElement>(page.host, 'input[name="density"][value="roomy"]')[0]!;
    roomy.click();
    await until("the room is saved", () => api.calls.includes('builtin interfaceLookSet(accountId: "self", density: "roomy")'));
    same(look.own().density, "roomy", "the room saved");
  } finally {
    page.stop();
  }
});

test("a later visit from Your look: finished, the result is saved with every pick in order, the entry follows it, and Your look comes back", async () => {
  window.localStorage.removeItem(ENTRY_KEY);
  const before = { local: Object.keys(window.localStorage).sort(), session: Object.keys(window.sessionStorage).sort() };
  const look = fakeOwnLook({ own: { look: "tidy", mode: "dark" }, taste: TASTE, picks: SAVED_PICKS });
  const api = instanceApi(look);
  const w = welcomeLoads();
  const page = signedInAt("/look", api, w.port, browserEntry());
  try {
    await until("Pick from examples is offered", () => !!action(page.host, "examples"));
    action(page.host, "examples")!.click();
    await until("the welcome is started", () => w.started.length === 1);
    const r = picked();
    w.started[0]!.done({ kind: "finished", result: r });
    await until("Your look is drawn again", () => page.host.dataset.step === "look");
    same(saves(api.calls), [
      `builtin interfaceLookSaveWelcome(accountId: "self", look: "paper", kit: "evergreen", density: "roomy", mode: "dark", taste: ${JSON.stringify(JSON.stringify(r.taste))}, picks: ${JSON.stringify(JSON.stringify([...SAVED_PICKS, ...r.picks]))})`,
    ], "the save: the saved picks, then this visit's, and the person's own mode");
    same(page.place.pathname, "/look", "the address");
    same(look.own(), { look: "paper", kit: "evergreen", density: "roomy", mode: "dark" }, "the look saved");
    const entry = JSON.parse(window.localStorage.getItem(ENTRY_KEY) ?? "null") as Record<string, unknown>;
    same([entry["look"], entry["density"], entry["mode"], entry["saved"]], ["paper", "roomy", "dark", true], "the entry");
    same(Object.keys(entry).sort(), ["at", "density", "kit", "look", "mode", "picks", "saved", "state", "taste", "v", "way"], "the entry's fields");
    same(Object.keys(window.localStorage).sort(), [...before.local, ENTRY_KEY].sort(), "the keys in localStorage");
    same(Object.keys(window.sessionStorage).sort(), before.session.filter((k) => k !== TAB_KEY), "the keys in sessionStorage");
    same(noticeText(page.host), "", "the notice");
  } finally {
    page.stop();
    window.localStorage.removeItem(ENTRY_KEY);
  }
});

test("a later visit from Your look: Not now puts the offer off, and Your look comes back", async () => {
  const look = fakeOwnLook({ card: "checkin" });
  const api = instanceApi(look);
  const w = welcomeLoads();
  const page = signedInAt("/look", api, w.port);
  try {
    await until("Pick from examples is offered", () => !!action(page.host, "examples"));
    action(page.host, "examples")!.click();
    await until("the welcome is started", () => w.started.length === 1);
    w.started[0]!.done({ kind: "notNow" } as Outcome);
    await until("Your look is drawn again", () => page.host.dataset.step === "look");
    ok(api.calls.includes('builtin interfaceLookSnooze(accountId: "self")'), `the snooze: ${api.calls}`);
    same(saves(api.calls), [], "the saves");
    same(look.kept().card, "none", "the card");
  } finally {
    page.stop();
  }
});

test("a later visit's save that lost a race reads the look again and saves once more; a second loss says so on Your look", async () => {
  const lost: ApiOutcome = { kind: "refused", code: "InvalidArgument", reference: "ERR-RACE", protocol: "VALIDATION_FAILED" };
  for (const [answers, notice] of [
    [[lost, "save"], ""],
    [[lost, lost], "Your look changed in another tab. Try again."],
    [[{ kind: "refused", code: "InvalidArgument", reference: "ERR-NO" }], "You can't change this."],
  ] as [(ApiOutcome | "save")[], string][]) {
    const look = fakeOwnLook({ picks: SAVED_PICKS.slice(0, 1) });
    const save = look.answers["interfaceLookSaveWelcome"] as (args: Record<string, string | number>) => ApiOutcome;
    const queue = [...answers];
    let reads = 0;
    const read = look.answers["interfaceLookRead"] as () => ApiOutcome;
    const api = instanceApi(look, {
      interfaceLookSaveWelcome: (args) => {
        const next = queue.shift() ?? "save";
        return next === "save" ? save(args) : next;
      },
      interfaceLookRead: () => (reads++, read()),
    });
    const w = welcomeLoads();
    const page = signedInAt("/look", api, w.port);
    try {
      await until("Pick from examples is offered", () => !!action(page.host, "examples"));
      action(page.host, "examples")!.click();
      await until("the welcome is started", () => w.started.length === 1);
      const readsBefore = reads;
      w.started[0]!.done({ kind: "finished", result: picked() });
      await until("Your look is drawn again", () => page.host.dataset.step === "look" && reads > readsBefore);
      for (let i = 0; i < 10; i++) await settled();
      same(saves(api.calls).length, Math.min(answers.length, 2), `the saves (${notice || "saved"})`);
      same(noticeText(page.host), notice, "the notice");
    } finally {
      page.stop();
    }
  }
});

test("all picks: the saved ones, then this visit's, in order; the oldest go beyond 22 picks or 8,192 bytes", () => {
  const p = (n: number, id = "x"): Pick => ({ kind: `k${n}`, step: "layout", shown: [id], chosen: null });
  const saved = Array.from({ length: 21 }, (_, i) => p(i));
  const fresh = [p(100), p(101), p(102)];
  same(allPicks(saved, fresh).map((x) => x.kind), [...saved.slice(2), ...fresh].map((x) => x.kind), "22 at most, the oldest dropped");
  same(allPicks([], fresh), fresh, "none saved");
  const long = "a".repeat(80);
  const big = Array.from({ length: 12 }, (_, i) => ({ kind: `k${i}`, step: "style" as const, shown: Array.from({ length: 8 }, (_, j) => `${long.slice(0, 78)}${j}${i}`), chosen: null }));
  const all = allPicks(big, fresh);
  ok(JSON.stringify(all).length <= 8192, `the picks' text: ${JSON.stringify(all).length} bytes`);
  same(all.slice(-3), fresh, "this visit's picks kept, last");
  same(all[0], big[big.length - (all.length - 3)], "the oldest dropped first");
  ok(JSON.stringify([big[big.length - (all.length - 3) - 1], ...all]).length > 8192, "no more was dropped than needed");
});

// ---------- home's card ----------

test("home: a card first or checkin, with its words, Start and Not now; none for none, or when a load fails", async () => {
  const words: Record<string, string> = {
    first: "Start with a look you like. Three picks, about a minute. Your screens follow them.",
    checkin: "A quick check-in. Your apps now use a few kinds of screens you haven’t seen yet. Three picks will fit them to you.",
  };
  for (const card of ["first", "checkin"]) {
    const api = instanceApi(fakeOwnLook({ card }));
    const page = signedInAt("/", api, welcomeLoads().port);
    try {
      await until(`home's card ${card} is drawn`, () => page.host.dataset.step === card);
      same(role(page.host, "lead")?.textContent, words[card], `the card ${card}'s words, under the title`);
      const order = ["title", "lead", "facts"].map((r) => role(page.host, r));
      ok(order.every((e, i) => e && (i === 0 || order[i - 1]!.compareDocumentPosition(e) & Node.DOCUMENT_POSITION_FOLLOWING)), `the card ${card} comes before the facts`);
      same(own<HTMLButtonElement>(page.host, "[data-action]").map((b) => b.textContent), ["Start", "Not now", "Screens", "Sign out"], `the card ${card}'s actions`);
      same(action(page.host, "start")?.dataset.weight, "primary", "Start's weight");
      same(role(page.host, "title")?.textContent, "You're signed in", "the title");
      ok((role(page.host, "facts")?.textContent ?? "").includes("Instance Owner"), "home's facts");
    } finally {
      page.stop();
    }
  }
  for (const [what, card, failing] of [["none", "none", false], ["a load that fails", "first", true]] as const) {
    const api = instanceApi(fakeOwnLook({ card }));
    const page = signedInAt("/", api, welcomeLoads({ failing }).port);
    try {
      await until(`home is drawn (${what})`, () => page.host.dataset.step === "home");
      for (let i = 0; i < 20; i++) await settled();
      same(page.host.dataset.step, "home", `the step (${what})`);
      same(action(page.host, "start"), undefined, `Start (${what})`);
    } finally {
      page.stop();
    }
  }
});

test("home: Not now puts the card off and it goes; Start runs a later visit, which comes back to home", async () => {
  const look = fakeOwnLook({ card: "first" });
  const api = instanceApi(look);
  const page = signedInAt("/", api, welcomeLoads().port);
  try {
    await until("the card is drawn", () => page.host.dataset.step === "first");
    page.clock.advance(PAUSE_MS);
    action(page.host, "not-now")!.click();
    await until("home is drawn without it", () => page.host.dataset.step === "home");
    ok(api.calls.includes('builtin interfaceLookSnooze(accountId: "self")'), `the snooze: ${api.calls}`);
    same(look.kept().card, "none", "the card as the instance keeps it");
  } finally {
    page.stop();
  }
  const look2 = fakeOwnLook({ card: "first" });
  const api2 = instanceApi(look2);
  const w = welcomeLoads();
  const page2 = signedInAt("/", api2, w.port);
  try {
    await until("the card is drawn", () => page2.host.dataset.step === "first");
    action(page2.host, "start")!.click();
    await until("the welcome is started", () => w.started.length === 1);
    same(w.started[0]!.later, { kit: "evergreen", look: "quiet", density: "normal", taste: { v: 1, looks: {}, traits: {}, ways: {} }, asked: [] }, "a first card's later visit: an empty taste, nothing asked");
    w.started[0]!.done({ kind: "finished", result: picked() });
    await until("home is drawn again, without the card", () => page2.host.dataset.step === "home");
    same(saves(api2.calls).length, 1, "the saves");
    same(page2.place.pathname, "/", "the address");
  } finally {
    page2.stop();
  }
});

test("home: a view of os/home read from the instance without the card's steps is not drawn; the page's own is, at the card", async () => {
  const home = structuredClone((builtinViews as Record<string, { contents: { steps: { id: string }[] } }>)["os/home"]!);
  home.contents.steps = home.contents.steps.filter((s) => s.id !== "first" && s.id !== "checkin");
  const api = instanceApi(fakeOwnLook({ card: "first" }), { interfaceViewRead: rows(home as unknown as Record<string, unknown>) });
  const page = signedInAt("/", api, welcomeLoads().port);
  try {
    await until("the card is drawn", () => page.host.dataset.step === "first" && role(page.host, "lead") !== null);
    same(role(page.host, "lead")?.textContent, "Start with a look you like. Three picks, about a minute. Your screens follow them.", "the card's words");
  } finally {
    page.stop();
  }
});

// ---------- the page's order ----------

test("the page's order: each cell of the table", async () => {
  // The decision itself.
  const cell = (first: boolean, session: boolean, entry: "none" | "done" | "skipped") => firstShown({ first, session, entry, welcome: true });
  same([cell(true, true, "none"), cell(true, true, "done")], ["signedIn", "signedIn"], "/ with a session: home");
  same([cell(true, false, "done"), cell(true, false, "skipped")], ["signIn", "signIn"], "/ with no session and an entry: sign-in");
  same(cell(true, false, "none"), "welcome", "/ with no session and no entry: the welcome");
  same([cell(false, true, "none"), cell(false, false, "done"), cell(false, false, "none")], ["signedIn", "signIn", "signIn"], "any other path: as today");
  same(firstShown({ first: true, session: false, entry: "none", welcome: false }), "signIn", "no welcome's port: sign-in");

  // The same cells through the shell.
  const done = JSON.stringify({ v: 1, state: "done", look: "paper", kit: "orchid", density: "roomy", mode: "dark", way: "split", taste: { v: 1, looks: {}, traits: {}, ways: {} }, picks: [], at: "2026-12-15T10:00:00Z", saved: true });
  for (const path of ["/", "/screens"]) {
    for (const [session, entry] of [[true, null], [false, done], [false, null]] as const) {
      const loads: string[] = [];
      const port: WelcomePort = {
        keep: { read: () => entry, write: () => {}, mark: () => {} },
        module: () => (loads.push("module"), Promise.resolve(welcome)),
        styles: () => (loads.push("styles"), Promise.resolve()),
        document: () => (loads.push("document"), servedJSON()),
        seed: () => 7,
        reducedMotion: () => true,
      };
      const fake = fakePorts();
      fake.identity.refresh = () => Promise.resolve(session ? { ok: true, value: SESSION } : NO_SESSION);
      const reads: [string, Wear | undefined][] = [];
      const ports: ShellPorts = {
        ...fake,
        views: { read: (screen, wear) => (reads.push([screen, wear]), Promise.resolve({ ok: true, value: structuredClone(golden) as unknown })) },
        way: plain,
        welcome: port,
      };
      const place: ShellPlace = { pathname: path, hash: "", replace: (to) => void (place.pathname = to) };
      const host = stage(1280);
      const entered: string[] = [];
      const shell = startShell(host, place, ports, { signedIn: (_s, _out, at) => entered.push(at.pathname) });
      const name = `${path}, ${session ? "a session" : entry ? "no session, an entry" : "no session, no entry"}`;
      try {
        if (session) {
          await until(`${name}: signed in`, () => entered.length === 1);
          same(entered, [path], `${name}: the path handed on`);
        } else if (path === "/" && !entry) {
          await until(`${name}: the welcome opens`, () => host.querySelector(".mw") !== null);
          same([...loads].sort(), ["document", "module", "styles"], `${name}: the loads`);
        } else {
          await until(`${name}: sign-in is drawn`, () => host.dataset.step === "start");
          same(loads, [], `${name}: nothing of the welcome is loaded`);
          const wear = reads.find(([screen]) => screen === "identity/sign-in")?.[1];
          same(wear, entry ? { look: "paper", kit: "orchid", density: "roomy", way: "split" } : undefined, `${name}: what sign-in wears`);
          same(host.dataset.mode, entry ? "dark" : "auto", `${name}: the mode`);
        }
      } finally {
        shell.stop();
        unstage();
      }
    }
  }
});
