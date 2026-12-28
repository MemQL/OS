// Picking again, signed in: Your look shows the person's combination among
// the welcome's examples and offers Pick from examples; home offers its card
// when the person's look says one is due. The first card and Pick from
// examples run the first visit's steps with no opening, the check-in card a
// check-in. Each hands the welcome a save and the words of its way back: the
// result is saved, changing only what the visit asked, with every pick, before
// the welcome says so; a save that did not go through gives the welcome the
// screen's notice. Then the page's order before and after sign-in, cell by
// cell. Stand-ins for the API, the storage, the welcome's loads and the clock.
import { test, ok, same } from "./harness";
import { LOOK_NAMES, SESSION, fakeApi, fakeOwnLook, fakePorts, rows, settled, type ApiAnswer } from "./fakes";
import { own, role, stage, unstage } from "./fixtures";
import type { ApiOutcome, ApiPort, Result, Session } from "../src/ports";
import type { Pick } from "../src/welcome/types";
import { EMPTY_TASTE } from "./fakes";
import { plain } from "../src/draw/plain/plain";
import { startSignedIn } from "../src/signedin";
import { startShell, firstShown, type ShellPlace, type ShellPorts } from "../src/shell";
import { ENTRY_KEY, TAB_KEY, type WelcomePort } from "../src/firstvisit";
import { PAUSE_MS } from "../src/flow/gate";
import { allPicks, browserEntry, changes, personLookOf, type EntryKeep } from "../src/ownlook";
import * as welcome from "../src/welcome/main";
import type { Outcome, WelcomeDeps } from "../src/welcome/main";
import { answer, begin, beginLater, count, next, result, type Result as Picked } from "../src/welcome/rules";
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

/** A promise the test lets go of when it says. */
function gate(): { opened: Promise<void>; open(): void } {
  let open: () => void = () => {};
  const opened = new Promise<void>((resolve) => (open = resolve));
  return { opened, open };
}

/** Counts the errors the page reports, keeping them out of the console, until stopped. */
function reported(): { count(): number; stop(): void } {
  let n = 0;
  const seen = (e: ErrorEvent) => {
    n++;
    e.preventDefault();
  };
  window.addEventListener("error", seen);
  return { count: () => n, stop: () => window.removeEventListener("error", seen) };
}

/**
 * A stand-in for the welcome's port: the welcome's own module, whose start
 * is listed with what it was handed and draws nothing, so a test ends the
 * visit as a person would; the stylesheet comes once wait has, and fails when
 * failing says so.
 */
function welcomeLoads(o: { failing?: boolean; wait?: Promise<void> } = {}) {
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
    styles: () => {
      loads.push("styles");
      return (o.wait ?? Promise.resolve()).then(() => {
        if (o.failing) throw new Error("the stylesheet did not load");
      });
    },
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

/** What a first visit's steps ended with: a colour, a style and a layout. */
function firstVisit(): Picked {
  return {
    kit: "evergreen",
    look: "paper",
    density: "normal",
    ways: { signin: "split" },
    taste: { v: 1, looks: { paper: 1 }, traits: {}, ways: { signin: "split" } },
    picks: [
      { kind: "signin", step: "colour", shown: ["evergreen", "orchid"], chosen: "evergreen" },
      { kind: "signin", step: "style", shown: ["quiet", "paper"], chosen: "paper" },
      { kind: "signin", step: "layout", shown: ["panel", "split"], chosen: "split" },
    ],
    chips: [],
    number: 9,
  };
}

/** What a check-in ended with: three picks of its own, of layouts only. */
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

test("Your look: with the examples loaded, the combination is counted by the rules and Pick from examples starts the first visit's steps", async () => {
  const look = fakeOwnLook({ own: { look: "paper", density: "roomy", mode: "dark" }, taste: TASTE, picks: SAVED_PICKS });
  const api = instanceApi(look);
  const w = welcomeLoads();
  const page = signedInAt("/look", api, w.port);
  try {
    await until("Your look is drawn with its combination", () => page.host.dataset.step === "look" && factValue(page.host, "Combination") !== "…" && factValue(page.host, "Combination") !== null);
    same([...w.loads].sort(), ["document", "module", "styles"], "the three loads");
    const known = { kit: "evergreen", look: "paper", density: "roomy" as const, taste: TASTE, asked: ["signin", "list"] };
    same(factValue(page.host, "Combination"), await combination(known), "the combination");
    ok(/^\d{1,3}(,\d{3})* of \d{1,3}(,\d{3})*$/.test(factValue(page.host, "Combination")!), `the combination's form: ${factValue(page.host, "Combination")}`);
    const pick = action(page.host, "examples");
    ok(pick && pick.textContent === "Pick from examples", "the action Pick from examples");
    pick.click();
    await until("the welcome is started", () => w.started.length === 1);
    same(w.started[0]!.later, undefined, "a check-in: the first visit's steps are run");
    same(w.started[0]!.signedIn?.back, "Back to Your look", "the way back, named");
    same(w.started[0]!.mode, "dark", "the visit's light or dark");
    same(role(page.host, "title"), null, "Your look is taken down");
  } finally {
    page.stop();
  }
});

test("Your look: the combination's row is there with … while the examples load, and goes only when they fail", async () => {
  for (const fails of [false, true]) {
    const look = fakeOwnLook();
    const held = gate();
    const w = welcomeLoads({ failing: fails, wait: held.opened });
    const page = signedInAt("/look", instanceApi(look), w.port);
    try {
      await until("Your look is drawn", () => page.host.dataset.step === "look");
      for (let i = 0; i < 5; i++) await settled();
      same(factValue(page.host, "Combination"), "…", "the combination while the examples load");
      same(action(page.host, "examples"), undefined, "Pick from examples while the examples load");
      held.open();
      if (fails) {
        await until("the row goes", () => factValue(page.host, "Combination") === null);
        same(action(page.host, "examples"), undefined, "Pick from examples once the examples failed");
      } else {
        await until("the combination", () => /^\d/.test(factValue(page.host, "Combination") ?? ""));
        ok(action(page.host, "examples"), "Pick from examples once the examples came");
      }
    } finally {
      page.stop();
    }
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

test("Pick from examples: the result is saved before the welcome says so, changing only what was asked, with every pick; the entry follows; the way back is Your look", async () => {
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
    const r = firstVisit();
    same(await w.started[0]!.signedIn!.save(r), undefined, "the save's answer to the welcome");
    same(saves(api.calls), [
      `builtin interfaceLookSaveWelcome(accountId: "self", look: "paper", kit: "evergreen", density: "", mode: "dark", taste: ${JSON.stringify(JSON.stringify(r.taste))}, picks: ${JSON.stringify(JSON.stringify([...SAVED_PICKS, ...r.picks]))})`,
    ], "the save: the style and colour asked, the person's own room and mode, the saved picks then this visit's");
    same(look.own(), { look: "paper", kit: "evergreen", density: "", mode: "dark" }, "the look saved");
    const entry = JSON.parse(window.localStorage.getItem(ENTRY_KEY) ?? "null") as Record<string, unknown>;
    same([entry["look"], entry["kit"], entry["density"], entry["mode"], entry["saved"]], ["paper", "evergreen", "normal", "dark", true], "the entry, as the instance answers");
    same(Object.keys(entry).sort(), ["at", "density", "kit", "look", "mode", "picks", "saved", "state", "taste", "v", "way"], "the entry's fields");
    w.started[0]!.done({ kind: "back" });
    await until("Your look is drawn again", () => page.host.dataset.step === "look");
    same(page.place.pathname, "/look", "the address");
    same(saves(api.calls).length, 1, "the saves");
    same(noticeText(page.host), "", "the notice");
    same(Object.keys(window.localStorage).sort(), [...before.local, ENTRY_KEY].sort(), "the keys in localStorage");
    same(Object.keys(window.sessionStorage).sort(), before.session.filter((k) => k !== TAB_KEY), "the keys in sessionStorage");
  } finally {
    page.stop();
    window.localStorage.removeItem(ENTRY_KEY);
  }
});

test("Pick from examples: a result with no room step is drawn and counted in the person's own room, and its combination is the one Your look shows after the save", async () => {
  const doc = parseWelcome(await servedJSON());
  const look = fakeOwnLook({ own: { look: "paper", density: "roomy", mode: "dark" }, taste: TASTE, picks: SAVED_PICKS, kits: doc.kits.map((k) => ({ id: k.id, name: k.name })) });
  const api = instanceApi(look);
  const w = welcomeLoads();
  const page = signedInAt("/look", api, w.port);
  try {
    await until("Pick from examples is offered", () => !!action(page.host, "examples"));
    action(page.host, "examples")!.click();
    await until("the welcome is started", () => w.started.length === 1);
    const deps = w.started[0]!;
    same(deps.signedIn?.applied, { look: "paper", kit: "evergreen", density: "roomy" }, "what applies now, handed to the welcome");
    // The visit as the welcome deals it: a colour, a style and a layout, no room.
    let v = begin(doc, deps.seed, deps.signedIn!.applied);
    const named = new Set(LOOK_NAMES.map((l) => l.id));
    for (const what of ["colour", "style", "layout"]) {
      const s = next(v)!;
      same(s.what, what, "the step");
      const o = s.options.find((x) => x.kit !== "evergreen" && named.has(x.look) && x.look !== "paper") ?? s.options.find((x) => named.has(x.look))!;
      v = answer(v, o.id);
    }
    const r = result(v);
    ok(r.picks.every((p) => p.step !== "room"), "a room step was asked");
    same(r.density, "roomy", "the result's room: the person's own, which the visit did not ask");
    same(await deps.signedIn!.save(r), undefined, "the save's answer");
    same([look.own().look, look.own().kit, look.own().density], [r.look, r.kit, "roomy"], "the look saved: the style and colour picked, the person's own room");
    deps.done({ kind: "back" });
    await until("Your look is drawn again with its combination", () => page.host.dataset.step === "look" && /^\d/.test(factValue(page.host, "Combination") ?? ""));
    same(factValue(page.host, "Combination"), `${r.number.toLocaleString("en-US")} of ${count(doc).toLocaleString("en-US")}`, "Your look's combination: the result's");
  } finally {
    page.stop();
  }
});

test("Pick from examples: Not now comes back to Your look and puts nothing off", async () => {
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
    same(page.place.pathname, "/look", "the address");
    same(api.calls.filter((c) => c.startsWith("builtin interfaceLookSnooze(")), [], "the snoozes");
    same(look.kept().card, "checkin", "home's card");
  } finally {
    page.stop();
  }
});

test("a save that fails tells the welcome in Your look's words or home's, a refusal is reported, and going back says nothing more", async () => {
  const lost: ApiOutcome = { kind: "refused", code: "InvalidArgument", reference: "ERR-RACE", protocol: "VALIDATION_FAILED" };
  const plain: ApiOutcome = { kind: "refused", code: "InvalidArgument", reference: "ERR-NO" };
  const cases: [string, (ApiOutcome | "save")[], string | undefined, number][] = [
    ["lost once", [lost, "save"], undefined, 0],
    ["lost twice", [lost, lost], "Your look changed in another tab. Try again.", 1],
    ["refused", [plain], "Your picks weren't saved. Try again.", 1],
    ["unreachable", [{ kind: "unreachable" }], "Can't reach the instance. Check your connection, then try again.", 0],
    ["failed", [{ kind: "failed", reference: "ERR-500" }], "Something went wrong on our side. Try again in a moment.", 0],
  ];
  for (const from of ["/look", "/"]) {
    for (const [what, answers, notice, reports] of cases) {
      const look = fakeOwnLook({ picks: SAVED_PICKS.slice(0, 1), card: "checkin" });
      const save = look.answers["interfaceLookSaveWelcome"] as (args: Record<string, string | number>) => ApiOutcome;
      const queue = [...answers];
      const api = instanceApi(look, {
        interfaceLookSaveWelcome: (args) => {
          const next = queue.shift() ?? "save";
          return next === "save" ? save(args) : next;
        },
      });
      const w = welcomeLoads();
      const errors = reported();
      const page = signedInAt(from, api, w.port);
      const name = `${what}, from ${from}`;
      try {
        await until(`${name}: the way in`, () => !!action(page.host, from === "/" ? "start" : "examples"));
        page.clock.advance(PAUSE_MS);
        action(page.host, from === "/" ? "start" : "examples")!.click();
        await until(`${name}: the welcome is started`, () => w.started.length === 1);
        const answer = await w.started[0]!.signedIn!.save(picked());
        same(answer, notice, `${name}: what the welcome is told`);
        same(saves(api.calls).length, Math.min(answers.length, 2), `${name}: the saves`);
        same(errors.count(), reports, `${name}: the refusals reported`);
        w.started[0]!.done({ kind: "back" });
        await until(`${name}: back`, () => page.host.dataset.step === (from === "/" ? (notice ? "checkin" : "home") : "look"));
        for (let i = 0; i < 5; i++) await settled();
        same(noticeText(page.host), "", `${name}: the notice after going back`);
        same(saves(api.calls).length, Math.min(answers.length, 2), `${name}: the saves after going back`);
      } finally {
        errors.stop();
        page.stop();
      }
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

test("what a save changes: only what the visit asked; a step passed or not asked keeps the person's own, \"\" included; the mode is always theirs", () => {
  const person = personLookOf(
    rows({
      has: true, look: "", kit: "orchid", density: "", mode: "dark",
      effective: { look: "quiet", kit: "orchid", density: "normal", mode: "dark", signInWay: "panel" },
      taste: TASTE, picks: [], card: "none", kits: [{ id: "evergreen" }, { id: "orchid" }],
    }),
  )!;
  const asked = (...steps: [Pick["step"], string | null][]) => steps.map(([step, chosen]): Pick => ({ kind: "list", step, shown: ["a", "b"], chosen }));
  const result = { look: "paper", kit: "evergreen", density: "roomy" };
  same(changes(person, result, asked(["layout", "rows"])), { look: "", kit: "orchid", density: "", mode: "dark" }, "a check-in: layouts only");
  same(changes(person, result, asked(["colour", "evergreen"], ["style", "paper"], ["room", "roomy"])), { look: "paper", kit: "evergreen", density: "roomy", mode: "dark" }, "each asked");
  same(changes(person, result, asked(["colour", null], ["style", null], ["room", null])), { look: "", kit: "orchid", density: "", mode: "dark" }, "each passed");
  same(changes(person, { ...result, kit: "lagoon" }, asked(["colour", "lagoon"])), { look: "", kit: "", density: "", mode: "dark" }, "a kit the account does not offer: the account's");
  const stale = personLookOf(rows({ has: true, look: "gone", kit: "gone", density: "", mode: "", effective: { look: "quiet", kit: "evergreen", density: "normal", mode: "auto", signInWay: "panel" }, taste: TASTE, picks: [], card: "none", kits: [{ id: "evergreen" }] }))!;
  same(changes(stale, result, asked(["layout", "rows"])), { look: "", kit: "", density: "", mode: "" }, "an own value the instance no longer draws: the account's");
});

// ---------- home's cards ----------

test("home: each card is an invitation of its own words, with Start, Not now, Your look and Sign out; none for none, or when a load fails", async () => {
  const cards: Record<string, [string, string]> = {
    first: ["Start with a look you like.", "Three picks, about a minute. Your screens follow them."],
    checkin: ["A quick check-in.", "Three picks keep your screens fitted to you."],
  };
  for (const card of ["first", "checkin"]) {
    const api = instanceApi(fakeOwnLook({ card }));
    const page = signedInAt("/", api, welcomeLoads().port);
    try {
      await until(`home's card ${card} is drawn`, () => page.host.dataset.step === card);
      same([role(page.host, "title")?.textContent, role(page.host, "lead")?.textContent], cards[card], `the card ${card}'s words`);
      same(role(page.host, "facts"), null, `the card ${card}: nothing between its words and Start`);
      same(own<HTMLButtonElement>(page.host, "[data-action]").map((b) => b.textContent), ["Start", "Not now", "Your look", "Sign out"], `the card ${card}'s actions`);
      same(action(page.host, "start")?.dataset.weight, "primary", "Start's weight");
      page.clock.advance(PAUSE_MS);
      action(page.host, "look")!.click();
      await until("Your look", () => page.place.pathname === "/look");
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
      ok((role(page.host, "facts")?.textContent ?? "").includes("Instance Owner"), `home's facts (${what})`);
    } finally {
      page.stop();
    }
  }
});

test("home: a recovery key that waits is said instead of a card, with the time from which it works; one that is missing is still said after Not now", async () => {
  const opensAt = "2026-05-06T07:08:09Z";
  const answers = (recoveryKey: object) => ({ myAccounts: rows({ accounts: [{ accountId: "self", name: "Example Organization", primary: true, role: "owner" }], sessionAccountId: "self", recoveryKey }) });
  const waits: [object, string][] = [
    [{ opensAt, own: true, owns: "instance" }, "Your recovery key was used."],
    [{ opensAt, own: false, owns: "instance" }, "The other owner's recovery key was used."],
    [{ opensAt, own: false, owns: "" }, "Somebody's recovery key was used."],
  ];
  for (const [said, words] of waits) {
    const page = signedInAt("/", instanceApi(fakeOwnLook({ card: "first" }), answers(said)), welcomeLoads().port);
    try {
      await until(`home is drawn (${words})`, () => page.host.dataset.step === "home");
      ok(noticeText(page.host).startsWith(words), `the notice: ${noticeText(page.host)}`);
      same(factValue(page.host, "Recovery key works from"), new Date(opensAt).toLocaleString(), "the time");
      same(action(page.host, "start"), undefined, "no card");
    } finally {
      page.stop();
    }
  }
  const page = signedInAt("/", instanceApi(fakeOwnLook({ card: "first" }), answers({ missing: true })), welcomeLoads().port);
  try {
    await until("the card is drawn", () => page.host.dataset.step === "first");
    page.clock.advance(PAUSE_MS);
    action(page.host, "not-now")!.click();
    await until("home is drawn", () => page.host.dataset.step === "home");
    ok(noticeText(page.host).startsWith("You have no recovery key."), `the notice: ${noticeText(page.host)}`);
    same(factValue(page.host, "Recovery key works from"), null, "no time");
  } finally {
    page.stop();
  }
});

test("home: the first card runs the first visit's steps, the check-in card a check-in; each saves, comes back home, and Not now puts the card off", async () => {
  // Not now on the card.
  {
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
  }
  for (const card of ["first", "checkin"]) {
    const look = fakeOwnLook({ card, own: card === "checkin" ? { look: "", kit: "", density: "", mode: "" } : {}, has: card === "checkin", picks: card === "checkin" ? SAVED_PICKS : [] });
    const api = instanceApi(look);
    const w = welcomeLoads();
    const page = signedInAt("/", api, w.port);
    try {
      await until(`the card ${card} is drawn`, () => page.host.dataset.step === card);
      page.clock.advance(PAUSE_MS);
      action(page.host, "start")!.click();
      await until("the welcome is started", () => w.started.length === 1);
      same(w.started[0]!.signedIn?.back, "Back to home", `${card}: the way back`);
      if (card === "first") same(w.started[0]!.later, undefined, "the first card: the first visit's steps");
      else same(w.started[0]!.later, { kit: "evergreen", look: "quiet", density: "normal", taste: EMPTY_TASTE, asked: ["signin", "list"] }, "the check-in card: a check-in from the person's look");
      const r = card === "first" ? firstVisit() : picked();
      same(await w.started[0]!.signedIn!.save(r), undefined, `${card}: the save's answer`);
      const sent = card === "first"
        ? `look: "paper", kit: "evergreen", density: "", mode: "", taste: ${JSON.stringify(JSON.stringify(r.taste))}, picks: ${JSON.stringify(JSON.stringify(r.picks))}`
        : `look: "", kit: "", density: "", mode: "", taste: ${JSON.stringify(JSON.stringify(r.taste))}, picks: ${JSON.stringify(JSON.stringify([...SAVED_PICKS, ...r.picks]))}`;
      same(saves(api.calls), [`builtin interfaceLookSaveWelcome(accountId: "self", ${sent})`], `${card}: the save, changing only what was asked`);
      w.started[0]!.done({ kind: "back" });
      await until("home is drawn again, without the card", () => page.host.dataset.step === "home");
      same(page.place.pathname, "/", "the address");
    } finally {
      page.stop();
    }
  }
  // Not now inside a visit from home puts the card off.
  {
    const look = fakeOwnLook({ card: "first" });
    const api = instanceApi(look);
    const w = welcomeLoads();
    const page = signedInAt("/", api, w.port);
    try {
      await until("the card is drawn", () => page.host.dataset.step === "first");
      page.clock.advance(PAUSE_MS);
      action(page.host, "start")!.click();
      await until("the welcome is started", () => w.started.length === 1);
      w.started[0]!.done({ kind: "notNow" } as Outcome);
      await until("home is drawn", () => page.host.dataset.step === "home");
      ok(api.calls.includes('builtin interfaceLookSnooze(accountId: "self")'), `the snooze: ${api.calls}`);
    } finally {
      page.stop();
    }
  }
});

test("home: a view of os/home read from the instance without the card's steps is not drawn; the page's own is, at the card", async () => {
  const home = structuredClone((builtinViews as Record<string, { contents: { steps: { id: string }[] } }>)["os/home"]!);
  home.contents.steps = home.contents.steps.filter((s) => s.id !== "first" && s.id !== "checkin");
  const api = instanceApi(fakeOwnLook({ card: "first" }), { interfaceViewRead: rows(home as unknown as Record<string, unknown>) });
  const page = signedInAt("/", api, welcomeLoads().port);
  try {
    await until("the card is drawn", () => page.host.dataset.step === "first" && role(page.host, "lead") !== null);
    same(role(page.host, "lead")?.textContent, "Three picks, about a minute. Your screens follow them.", "the card's words");
  } finally {
    page.stop();
  }
});

test("a member of an account other than the primary starts a check-in from a kit the welcome's document lists, and the browser keeps only a listed kit", async () => {
  window.localStorage.removeItem(ENTRY_KEY);
  const doc = parseWelcome(await servedJSON());
  const look = fakeOwnLook({ card: "checkin", kits: [{ id: "house-colours", name: "House colours" }], has: true, picks: SAVED_PICKS });
  const api = instanceApi(look);
  const w = welcomeLoads();
  const page = signedInAt("/", api, w.port, browserEntry());
  try {
    await until("the card is drawn", () => page.host.dataset.step === "checkin");
    page.clock.advance(PAUSE_MS);
    action(page.host, "start")!.click();
    await until("the welcome is started", () => w.started.length === 1);
    same(w.started[0]!.later?.kit, doc.kits[0]!.id, "the kit the check-in starts from");
    same(await w.started[0]!.signedIn!.save(picked()), undefined, "the save");
    ok(saves(api.calls)[0]?.includes('kit: ""'), `the kit saved: ${saves(api.calls)[0]}`);
    const entry = JSON.parse(window.localStorage.getItem(ENTRY_KEY) ?? "null") as Record<string, unknown>;
    same(entry["kit"], doc.kits[0]!.id, "the kit the browser keeps");
  } finally {
    page.stop();
    window.localStorage.removeItem(ENTRY_KEY);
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

test("a signed-in look editor asks only on demand, cancels a held suggestion and keeps the manual path", async () => {
  for (const enabled of [false, true]) {
    const look = fakeOwnLook();
    const base = look.answers["interfaceLookRead"] as (args: Record<string, string | number>) => ApiOutcome;
    const states: string[] = [];
    const api = instanceApi(look, {
      interfaceLookRead(args) {
        const value = base(args);
        if (enabled && value.kind === "rows") return rows({ ...value.rows[0], previewRevision: "f".repeat(64) });
        return value;
      },
      interfaceLookPreview(args) {
        states.push(String(args["action"]));
        return rows({ state: "waiting", ticket: "27." + "b".repeat(64) });
      },
    });
    const w = welcomeLoads(),
      page = signedInAt("/look", api, w.port);
    try {
      await until("pick from examples", () => !!action(page.host, "examples"));
      action(page.host, "examples")!.click();
      await until("opened", () => w.started.length === 1);
      const assist = w.started[0]!.suggest;
      same(!!assist, enabled, "opt-in");
      same(states, [], "no call to draw the page");
      if (!assist) continue;
      const abort = new AbortController();
      const result = assist(
        { current: { look: "tidy", kit: "evergreen", density: "normal" }, looks: ["tidy"], kits: ["evergreen"], request: "Use “Classic”" },
        abort.signal,
      );
      await until("request", () => states.length > 0);
      abort.abort();
      await result;
      await until("cancel", () => states.includes("cancel"));
      same(saves(api.calls), [], "no saves");
    } finally {
      page.stop();
    }
  }
});

test("Your look keeps each confirmed direct change for the next sign-in, including after leaving the editor", async () => {
  const look = fakeOwnLook({ kits: [{ id: "evergreen", name: "Evergreen" }, { id: "lagoon", name: "Lagoon" }] });
  const w = welcomeLoads();
  let entry: string | null = null;
  const keep: EntryKeep = { read: () => entry, write: text => { entry = text; }, marked: () => false, unmark() {} };
  const api = instanceApi(look);
  const page = signedInAt("/look", api, w.port, keep);
  try {
    await until("look ready", () => page.host.dataset.step === "look");
    for (const [field, value] of [["look","tidy"],["kit","lagoon"],["density","roomy"],["mode","dark"],["density",""]] as const) {
      own<HTMLInputElement>(page.host, 'input[name="' + field + '"][value="' + value + '"]')[0]!.click();
      await until("choice saved", () => look.own()[field] === value);
      await settled();
      const local = JSON.parse(keep.read() ?? "{}");
      same([local[field],local.saved], [value || "normal",true], "saved " + field);
    }
    action(page.host, "home")!.click();
    await until("back home", () => page.place.pathname === "/");
    const { look: style, kit, density, mode } = JSON.parse(keep.read() ?? "{}");
    same([style,kit,density,mode], ["tidy","lagoon","normal","dark"], "complete effective choice");
    same(saves(api.calls), [], "no second save through the welcome");
  } finally { page.stop(); }
});

test("a delayed colour reply cannot replace the newer style for sign-in", async () => {
  const look = fakeOwnLook({ kits: [{ id: "evergreen", name: "Evergreen" }, { id: "lagoon", name: "Lagoon" }] });
  const held = gate();
  let entry: string | null = null;
  const keep: EntryKeep = { read: () => entry, write: text => { entry = text; }, marked: () => false, unmark() {} };
  const set = look.answers["interfaceLookSet"];
  if (typeof set !== "function") throw new Error("missing look editor");
  const api = instanceApi(look, {
    async interfaceLookSet(args) {
      const answer = await set(args);
      if (args["kit"]) await held.opened;
      return answer;
    },
  });
  const page = signedInAt("/look", api, welcomeLoads().port, keep);
  try {
    await until("look ready", () => page.host.dataset.step === "look");
    own<HTMLInputElement>(page.host, 'input[name="kit"][value="lagoon"]')[0]!.click();
    await until("colour accepted", () => look.own().kit === "lagoon");
    own<HTMLInputElement>(page.host, 'input[name="look"][value="tidy"]')[0]!.click();
    await until("style saved", () => JSON.parse(keep.read() ?? "{}").look === "tidy");
    held.open();
    await until("colour saved", () => JSON.parse(keep.read() ?? "{}").kit === "lagoon");
    same(JSON.parse(keep.read() ?? "{}").look, "tidy", "retains both picks");
  } finally { held.open(); page.stop(); }
});
