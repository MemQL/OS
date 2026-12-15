// Right after sign-in, before the first signed-in screen is drawn: the
// person's look is read; a welcome finished in this browser is saved to the
// person when they have no look yet or finished it in this tab; the browser's
// entry then follows the person's look; the tab's mark goes. Each case is run
// through the signed-in part as the page starts it, with stand-ins for the
// API, the storage and the clock.
import { test, ok, same } from "./harness";
import { EMPTY_TASTE, LOOK_NAMES, LOST_RACE_BODY, SESSION, fakeApi, fakeOwnLook, fakePorts, rows, settled, type ApiAnswer } from "./fakes";
import { own, stage, unstage } from "./fixtures";
import type { ApiOutcome, ApiPort } from "../src/ports";
import { plain } from "../src/draw/plain/plain";
import { startSignedIn } from "../src/signedin";
import { ENTRY_KEY, TAB_KEY } from "../src/firstvisit";
import { browserEntry, type EntryKeep } from "../src/ownlook";
import { httpApi } from "../src/http/api";
import builtinViews from "../src/builtin/views.json";

const USER = rows({ displayName: "Instance Owner", role: "owner" });
const ACCOUNTS = rows({ accounts: [{ accountId: "self", name: "Example Organization", primary: true, role: "owner" }], sessionAccountId: "self" });
const NOW = Date.parse("2026-12-15T11:00:00Z");
const FIELDS = ["at", "density", "kit", "look", "mode", "picks", "saved", "state", "taste", "v", "way"];

const TASTE = { v: 1, looks: { paper: 1 }, traits: { "frame=split": 1 }, ways: { signin: "split" } };
const PICKS = [
  { kind: "signin", step: "style", shown: ["quiet", "paper"], chosen: "paper" },
  { kind: "signin", step: "layout", shown: ["panel", "split"], chosen: "split" },
];

/** The entry of a welcome finished in this browser and not yet saved, with the changes laid over it. */
function finished(changes: Record<string, unknown> = {}): string {
  return JSON.stringify({ v: 1, state: "done", look: "paper", kit: "evergreen", density: "roomy", mode: "auto", way: "split", taste: TASTE, picks: PICKS, at: "2026-12-15T10:00:00Z", saved: false, ...changes });
}

/** A stand-in for the browser's entry and the tab's mark, in memory. */
function fakeKeep(entry: string | null, marked: boolean) {
  const kept = { entry, tab: marked ? "1" : null as string | null, writes: 0 };
  const keep: EntryKeep = {
    read: () => kept.entry,
    write(text) {
      kept.entry = text;
      kept.writes++;
    },
    marked: () => kept.tab !== null,
    unmark() {
      kept.tab = null;
    },
  };
  return { keep, kept };
}

async function until(what: string, holds: () => boolean): Promise<void> {
  for (let i = 0; i < 200; i++) {
    if (holds()) return;
    await settled();
  }
  throw new Error(`never: ${what}`);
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
 * The signed-in part started on the path as the page starts it after sign-in,
 * with the API given, the entry's stand-in and a fake clock at NOW.
 */
function signedInAt(path: string, api: ApiPort, keep?: EntryKeep) {
  const host = stage(1280);
  const place = {
    pathname: path,
    hash: "",
    replace(to: string) {
      place.pathname = to;
    },
  };
  const ports = fakePorts();
  ports.clock.advance(NOW);
  const inner = startSignedIn(host, place, SESSION, () => {}, {
    identity: ports.identity,
    api: () => api,
    way: plain,
    clock: ports.clock,
    ownHost: "os.example.test",
    leave: () => {},
    lookNames: () => Promise.resolve(LOOK_NAMES.map((l) => ({ ...l }))),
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

/** An instance with home's reads, the person's look as given and anything else laid over it. */
function instanceApi(look: ReturnType<typeof fakeOwnLook>, more: Record<string, ApiAnswer> = {}) {
  return fakeApi({ currentUser: USER, myAccounts: ACCOUNTS, ...look.answers, ...more });
}

const saves = (calls: string[]) => calls.filter((c) => c.startsWith("builtin interfaceLookSaveWelcome("));
const entryOf = (text: string | null) => JSON.parse(text ?? "null") as Record<string, unknown>;
const homeDrawn = (host: HTMLElement) => host.dataset.step === "home";

test("after sign-in: a welcome finished here is saved for a person with no look, before home is drawn", async () => {
  const look = fakeOwnLook({ card: "first" });
  const api = instanceApi(look);
  const { keep, kept } = fakeKeep(finished(), false);
  const page = signedInAt("/", api, keep);
  try {
    await until("home is drawn", () => homeDrawn(page.host));
    same(
      saves(api.calls),
      [`builtin interfaceLookSaveWelcome(accountId: "self", look: "paper", kit: "evergreen", density: "roomy", mode: "auto", taste: ${JSON.stringify(JSON.stringify(TASTE))}, picks: ${JSON.stringify(JSON.stringify(PICKS))})`],
      "the save",
    );
    const read = api.calls.indexOf('builtin interfaceLookRead(accountId: "self")');
    const saved = api.calls.findIndex((c) => c.startsWith("builtin interfaceLookSaveWelcome("));
    const view = api.calls.indexOf('builtin interfaceViewRead(accountId: "self", screen: "os/home")');
    ok(read >= 0 && read < saved && saved < view, `the order of the calls: ${api.calls.join(" | ")}`);
    same(
      entryOf(kept.entry),
      { v: 1, state: "done", look: "paper", kit: "evergreen", density: "roomy", mode: "auto", way: "split", taste: { ...EMPTY_TASTE, ...TASTE }, picks: PICKS, at: "2026-12-15T11:00:00Z", saved: true },
      "the entry: the look saved, as the instance answers it",
    );
    same(kept.tab, null, "the tab's mark");
    same(look.kept().has, true, "the person has a look");
  } finally {
    page.stop();
  }
});

test("after sign-in: a person who has a look, on a tab the welcome was not finished in, keeps it; the entry follows it", async () => {
  const look = fakeOwnLook({ own: { look: "tidy", kit: "", density: "compact", mode: "dark" }, taste: { v: 1, looks: {}, traits: {}, ways: { signin: "bare" } }, picks: PICKS.slice(1) });
  const api = instanceApi(look);
  const { keep, kept } = fakeKeep(finished(), false);
  const page = signedInAt("/", api, keep);
  try {
    await until("home is drawn", () => homeDrawn(page.host));
    same(saves(api.calls), [], "the saves");
    same(
      entryOf(kept.entry),
      { v: 1, state: "done", look: "tidy", kit: "evergreen", density: "compact", mode: "dark", way: "bare", taste: { v: 1, looks: {}, traits: {}, ways: { signin: "bare" } }, picks: PICKS.slice(1), at: "2026-12-15T11:00:00Z", saved: true },
      "the entry: the person's look",
    );
    same(kept.tab, null, "the tab's mark");
  } finally {
    page.stop();
  }
});

test("after sign-in: a person who has a look, on the tab the welcome was finished in, takes the newer picks", async () => {
  const look = fakeOwnLook({ own: { look: "tidy", kit: "", density: "compact", mode: "dark" } });
  const api = instanceApi(look);
  const { keep, kept } = fakeKeep(finished(), true);
  const page = signedInAt("/", api, keep);
  try {
    await until("home is drawn", () => homeDrawn(page.host));
    same(saves(api.calls).length, 1, "the saves");
    same(look.own(), { look: "paper", kit: "evergreen", density: "roomy", mode: "auto" }, "the person's look");
    same([entryOf(kept.entry)["look"], entryOf(kept.entry)["saved"]], ["paper", true], "the entry");
    same(kept.tab, null, "the tab's mark");
  } finally {
    page.stop();
  }
});

test("after sign-in: an entry already saved is not saved again, and follows the person's look", async () => {
  const look = fakeOwnLook({ own: { look: "quiet" } });
  const api = instanceApi(look);
  const { keep, kept } = fakeKeep(finished({ saved: true }), true);
  const page = signedInAt("/", api, keep);
  try {
    await until("home is drawn", () => homeDrawn(page.host));
    same(saves(api.calls), [], "the saves");
    same([entryOf(kept.entry)["look"], entryOf(kept.entry)["saved"]], ["quiet", true], "the entry");
  } finally {
    page.stop();
  }
});

test("after sign-in: I already have an account saves nothing; the entry becomes the person's look, or stays as it is when they have none", async () => {
  const skipped = JSON.stringify({ v: 1, state: "skipped", at: "2026-12-15T10:00:00Z" });
  for (const [has, marked] of [[true, false], [true, true], [false, false], [false, true]] as const) {
    const look = fakeOwnLook(has ? { own: { look: "paper", density: "roomy" } } : {});
    const api = instanceApi(look);
    const { keep, kept } = fakeKeep(skipped, marked);
    const page = signedInAt("/", api, keep);
    try {
      await until("home is drawn", () => homeDrawn(page.host));
      same(saves(api.calls), [], `the saves (a look: ${has}, the mark: ${marked})`);
      if (has) same([entryOf(kept.entry)["state"], entryOf(kept.entry)["look"], entryOf(kept.entry)["saved"]], ["done", "paper", true], "the entry of a person with a look");
      else same(kept.entry, skipped, "the entry of a person with none");
      same(kept.tab, null, "the tab's mark");
    } finally {
      page.stop();
    }
  }
  // No entry at all: a person with a look gets one; a person with none is left with none.
  for (const has of [true, false]) {
    const look = fakeOwnLook(has ? { own: { look: "paper" } } : {});
    const { keep, kept } = fakeKeep(null, false);
    const page = signedInAt("/", instanceApi(look), keep);
    try {
      await until("home is drawn", () => homeDrawn(page.host));
      same(kept.entry === null, !has, `an entry where there was none (a look: ${has})`);
    } finally {
      page.stop();
    }
  }
});

test("after sign-in: a kit the account does not offer is tried once more as the account's, and a second refusal drops the picks", async () => {
  // The kit is not offered: the second try sends it empty, as the account's, and keeps the rest.
  {
    const look = fakeOwnLook();
    const api = instanceApi(look);
    const { keep, kept } = fakeKeep(finished({ kit: "orchid" }), false);
    const page = signedInAt("/", api, keep);
    try {
      await until("home is drawn", () => homeDrawn(page.host));
      const tries = saves(api.calls);
      same(tries.length, 2, "the tries");
      ok(tries[0]!.includes('kit: "orchid"') && tries[1]!.includes('kit: ""') && tries[1]!.includes('look: "paper"'), `the tries: ${tries}`);
      same(look.own(), { look: "paper", kit: "", density: "roomy", mode: "auto" }, "the person's look");
      same([entryOf(kept.entry)["kit"], entryOf(kept.entry)["look"], entryOf(kept.entry)["saved"]], ["evergreen", "paper", true], "the entry");
    } finally {
      page.stop();
    }
  }
  // The kit is offered: the second try sends the look as the account's.
  {
    const look = fakeOwnLook();
    const api = instanceApi(look);
    const { keep } = fakeKeep(finished({ look: "loud" }), false);
    const page = signedInAt("/", api, keep);
    try {
      await until("home is drawn", () => homeDrawn(page.host));
      const tries = saves(api.calls);
      ok(tries.length === 2 && tries[1]!.includes('look: ""') && tries[1]!.includes('kit: "evergreen"'), `the tries: ${tries}`);
      same(look.own().look, "", "the look saved");
    } finally {
      page.stop();
    }
  }
  // Refused twice: nothing is saved, the entry follows what the instance answers, one error is reported, home is drawn.
  {
    const errors = reported();
    const look = fakeOwnLook();
    const api = instanceApi(look);
    const { keep, kept } = fakeKeep(finished({ kit: "orchid", look: "loud" }), true);
    const page = signedInAt("/", api, keep);
    try {
      await until("home is drawn", () => homeDrawn(page.host));
      for (let i = 0; i < 10; i++) await settled();
      same(saves(api.calls).length, 2, "the tries");
      same(look.kept().has, false, "the person has a look");
      same([entryOf(kept.entry)["look"], entryOf(kept.entry)["kit"], entryOf(kept.entry)["saved"]], ["quiet", "evergreen", true], "the entry: the picks dropped");
      same(kept.tab, null, "the tab's mark");
      same(errors.count(), 1, "the errors reported");
    } finally {
      errors.stop();
      page.stop();
    }
  }
});

test("after sign-in: a look that cannot be read leaves the browser as it is, is reported once, and home is drawn", async () => {
  for (const failing of [{ kind: "failed", reference: "" }, { kind: "unreachable" }, { kind: "refused", code: "PermissionDenied", reference: "ERR" }, rows()] as ApiOutcome[]) {
    const errors = reported();
    const api = instanceApi(fakeOwnLook(), { interfaceLookRead: failing });
    const { keep, kept } = fakeKeep(finished(), true);
    const page = signedInAt("/", api, keep);
    try {
      await until("home is drawn", () => homeDrawn(page.host));
      for (let i = 0; i < 10; i++) await settled();
      same(saves(api.calls), [], `the saves (${failing.kind})`);
      same([kept.entry, kept.tab, kept.writes], [finished(), "1", 0], `the browser (${failing.kind})`);
      same(errors.count(), 1, `the errors reported (${failing.kind})`);
    } finally {
      errors.stop();
      page.stop();
    }
  }
  // A save that cannot be made (no answer) leaves the browser as it is too, so the next sign-in tries again.
  const api = instanceApi(fakeOwnLook(), { interfaceLookSaveWelcome: { kind: "unreachable" } });
  const { keep, kept } = fakeKeep(finished(), true);
  const errors = reported();
  const page = signedInAt("/", api, keep);
  try {
    await until("home is drawn", () => homeDrawn(page.host));
    same([kept.entry, kept.tab], [finished(), "1"], "the browser after a save with no answer");
    same(errors.count(), 1, "the errors reported");
  } finally {
    errors.stop();
    page.stop();
  }
});

test("after sign-in: a save that lost a race reads the look again and decides once more; a second loss drops the picks", async () => {
  const lost: ApiOutcome = { kind: "refused", code: "InvalidArgument", reference: "ERR-RACE", protocol: "VALIDATION_FAILED" };
  // Lost once, and meanwhile another tab saved a look: this tab's picks, finished here, still win.
  {
    const look = fakeOwnLook();
    const save = look.answers["interfaceLookSaveWelcome"] as (args: Record<string, string | number>) => ApiOutcome;
    let tries = 0;
    const api = instanceApi(look, { interfaceLookSaveWelcome: (args) => (tries++ === 0 ? lost : save(args)) });
    const { keep, kept } = fakeKeep(finished(), true);
    const page = signedInAt("/", api, keep);
    try {
      await until("home is drawn", () => homeDrawn(page.host));
      same(api.calls.filter((c) => c === 'builtin interfaceLookRead(accountId: "self")').length >= 2, true, "the look read again");
      same(saves(api.calls).length, 2, "the saves");
      same(entryOf(kept.entry)["saved"], true, "the entry saved");
    } finally {
      page.stop();
    }
  }
  // Lost once on a tab the welcome was not finished in, and the look read again now has one: the saved look wins.
  {
    const look = fakeOwnLook();
    let tries = 0;
    const api = instanceApi(look, {
      interfaceLookSaveWelcome: () => {
        tries++;
        (look.answers["interfaceLookSet"] as (args: Record<string, string | number>) => ApiOutcome)({ look: "tidy" });
        return lost;
      },
    });
    const { keep, kept } = fakeKeep(finished(), false);
    const page = signedInAt("/", api, keep);
    try {
      await until("home is drawn", () => homeDrawn(page.host));
      same(tries, 1, "the saves");
      same(entryOf(kept.entry)["look"], "tidy", "the entry: the look saved in the other tab");
    } finally {
      page.stop();
    }
  }
  // Lost twice: the picks are dropped, once reported.
  {
    const errors = reported();
    const api = instanceApi(fakeOwnLook(), { interfaceLookSaveWelcome: lost });
    const { keep, kept } = fakeKeep(finished(), true);
    const page = signedInAt("/", api, keep);
    try {
      await until("home is drawn", () => homeDrawn(page.host));
      for (let i = 0; i < 10; i++) await settled();
      same(saves(api.calls).length, 2, "the saves");
      same([entryOf(kept.entry)["look"], entryOf(kept.entry)["saved"], kept.tab], ["quiet", true, null], "the entry: the picks dropped");
      same(errors.count(), 1, "the errors reported");
    } finally {
      errors.stop();
      page.stop();
    }
  }
  // As the API port reads the lost race off the wire.
  {
    const body = JSON.stringify(LOST_RACE_BODY);
    const look = fakeOwnLook();
    const sent: string[] = [];
    const fetch: typeof globalThis.fetch = async (_input, init) => {
      const query = (JSON.parse(String(init?.body)) as { query: string }).query;
      sent.push(query);
      if (query.startsWith("builtin interfaceLookSaveWelcome(")) return new Response(body, { status: 200 });
      const name = /^(?:builtin|query) (\w+)/.exec(query)![1]!;
      const answer = { currentUser: USER, myAccounts: ACCOUNTS, interfaceLookRead: (look.answers["interfaceLookRead"] as () => ApiOutcome)() }[name];
      const data = answer?.kind === "rows" ? answer.rows.map((r) => (name === "currentUser" ? r : { [name]: { payload: r } })) : undefined;
      return new Response(JSON.stringify({ result: data ? { data } : {} }), { status: 200 });
    };
    const { keep } = fakeKeep(finished(), true);
    const errors = reported();
    const page = signedInAt("/", httpApi("https://api.example.test", () => SESSION.accessToken, () => Promise.resolve({ ok: true, value: SESSION }), { fetch }), keep);
    try {
      await until("home is drawn", () => homeDrawn(page.host));
      same(sent.filter((q) => q.startsWith("builtin interfaceLookRead(")).length >= 2, true, "the look read again after a lost race on the wire");
    } finally {
      errors.stop();
      page.stop();
    }
  }
});

test("after sign-in: the look is read before the first screen with a session, which is drawn in the person's light or dark", async () => {
  // The device here reads dark or light; the person's mode is the other, so it cannot pass by chance.
  const device = window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
  const theirs = device === "dark" ? "light" : "dark";
  for (const path of ["/screens", "/look"]) {
    const look = fakeOwnLook({ own: { mode: theirs } });
    const views = builtinViews as Record<string, Record<string, unknown>>;
    const api = instanceApi(look, {
      // The view of the screen cannot be read: the page draws its own.
      interfaceViewRead: (args) => (args["look"] === undefined ? { kind: "failed", reference: "" } : rows({ ...views["os/screens"]!, mode: theirs })),
      interfaceVersionList: rows({ accountId: "self", screen: "os/home", label: "Home", shape: "s", default: "", chosen: "", mayManage: true, limit: 40, generated: 0, versions: [], screens: [{ name: "os/home", label: "Home" }], mine: "" }),
      interfaceAppearanceRead: rows({ accountId: "self", look: "quiet", draw: "plain", density: "normal", looks: ["quiet"], draws: ["plain"], mayManage: true }),
    });
    const page = signedInAt(path, api);
    try {
      await until(`${path} is drawn`, () => !!page.host.dataset.step && page.host.dataset.step !== "loading");
      const read = api.calls.indexOf('builtin interfaceLookRead(accountId: "self")');
      const view = api.calls.findIndex((c) => c.startsWith("builtin interfaceViewRead("));
      ok(read >= 0 && read < view, `${path}: the look is read before the screen's view: ${api.calls.join(" | ")}`);
      same(page.host.dataset.mode, theirs, `${path}: the mode drawn`);
      if (path === "/screens") {
        const field = own<HTMLInputElement>(page.host, 'input[name="mode"]:checked')[0];
        same(field?.value, theirs, "Preview in");
      }
    } finally {
      page.stop();
    }
  }
});

test("after sign-in: nothing identifying is kept, only the entry of its fields, and no other key in either storage", async () => {
  const before = { local: Object.keys(window.localStorage).sort(), session: Object.keys(window.sessionStorage).sort() };
  window.localStorage.setItem(ENTRY_KEY, finished());
  window.sessionStorage.setItem(TAB_KEY, "1");
  const api = instanceApi(fakeOwnLook());
  const page = signedInAt("/", api, browserEntry());
  try {
    await until("home is drawn", () => homeDrawn(page.host));
    const entry = entryOf(window.localStorage.getItem(ENTRY_KEY));
    same(Object.keys(entry).sort(), FIELDS, "the entry's fields");
    for (const value of Object.values(entry)) {
      const text = JSON.stringify(value);
      for (const word of ["self", "Instance Owner", "Example Organization", SESSION.accessToken, "owner"]) ok(!text.includes(word), `the entry holds ${word}: ${text}`);
    }
    same(Object.keys(window.localStorage).sort(), [...new Set([...before.local, ENTRY_KEY])].sort(), "the keys in localStorage");
    same(Object.keys(window.sessionStorage).sort(), before.session.filter((k) => k !== TAB_KEY), "the keys in sessionStorage");
  } finally {
    page.stop();
    window.localStorage.removeItem(ENTRY_KEY);
    window.sessionStorage.removeItem(TAB_KEY);
  }
});
