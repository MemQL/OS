// When the page opens with the welcome, and what it keeps of it: a first
// visit to / with no session and no entry; an entry, a session, another path,
// a load that fails or is late, and an entry that cannot be read, each give
// what the page showed before. Then whole visits by clicks, and what the
// browser holds after them. Stand-ins for the storage, the three loads and
// the clock; the last tests use the browser's own.
import { test, ok, same } from "./harness";
import { SESSION, fakePorts, later, refused, settled, type FakeClock } from "./fakes";
import { primaries, stage, unstage } from "./fixtures";
import type { Result, Session } from "../src/ports";
import { plain } from "../src/draw/plain/plain";
import { httpViews, type Wear } from "../src/http/views";
import { LOADING_DELAY_MS, startShell, type ShellPlace, type ShellPorts } from "../src/shell";
import { ENTRY_KEY, TAB_KEY, WELCOME_WAIT_MS, browserWelcome, type WelcomePort } from "../src/firstvisit";
import { DENSITIES } from "../src/view";
import * as welcome from "../src/welcome/main";
import { button, choices, heading, press, servedJSON, until, words } from "./welcome.stage";
import golden from "./data/view.sign-in.json";

const NO_SESSION = refused<Session>(401, "invalid_grant");
const OPENING = "Start with a look you like.";
const FIELDS = ["at", "density", "kit", "look", "mode", "picks", "saved", "state", "taste", "v", "way"];

function placeAt(pathname: string): ShellPlace {
  const place: ShellPlace = {
    pathname,
    hash: "",
    replace(path) {
      place.pathname = path;
      place.hash = "";
    },
  };
  return place;
}

/** What a stand-in for the browser keeps, and each text written to it. */
interface Kept {
  entry: string | null;
  tab: string | null;
  writes: string[];
}

/**
 * A stand-in for the page's welcome port: the entry and the tab mark are kept
 * in memory, each load is listed and answers with the welcome's own module, at
 * once, and the served document, unless the test gives another answer.
 */
function fakeWelcome(
  o: {
    entry?: string | null;
    module?: () => Promise<typeof welcome>;
    styles?: () => Promise<void>;
    document?: () => Promise<unknown>;
  } = {},
): { port: WelcomePort; kept: Kept; loads: string[] } {
  const kept: Kept = { entry: o.entry ?? null, tab: null, writes: [] };
  const loads: string[] = [];
  const port: WelcomePort = {
    keep: {
      read: () => kept.entry,
      write(text) {
        kept.entry = text;
        kept.writes.push(text);
      },
      mark() {
        kept.tab = "1";
      },
    },
    module() {
      loads.push("module");
      return o.module ? o.module() : Promise.resolve(welcome);
    },
    styles() {
      loads.push("styles");
      return o.styles ? o.styles() : Promise.resolve();
    },
    document() {
      loads.push("document");
      return o.document ? o.document() : servedJSON();
    },
    seed: () => 7,
    reducedMotion: () => true,
  };
  return { port, kept, loads };
}

/**
 * Fake ports with the plain way. The first refresh answers as first says. A
 * view read answers the sign-in screen's view and is listed with what it was
 * asked to wear.
 */
function shellPorts(first: Result<Session>, port?: WelcomePort): { shell: ShellPorts; reads: [string, Wear | undefined][]; clock: FakeClock } {
  const fake = fakePorts();
  const reads: [string, Wear | undefined][] = [];
  let refreshes = 0;
  fake.identity.refresh = () => Promise.resolve(refreshes++ === 0 ? first : { ok: true, value: SESSION });
  const shell: ShellPorts = {
    ...fake,
    views: {
      read(screen, wear) {
        reads.push([screen, wear]);
        return Promise.resolve({ ok: true, value: structuredClone(golden) as unknown });
      },
    },
    way: plain,
    ...(port ? { welcome: port } : {}),
  };
  return { shell, reads, clock: fake.clock };
}

/** Starts a shell on a new stage, and gives the sessions its signedIn end received. */
function run(place: ShellPlace, ports: ShellPorts) {
  const host = stage(1280);
  const ended: Session[] = [];
  const shell = startShell(host, place, ports, { signedIn: (session) => ended.push(session) });
  return {
    host,
    ended,
    stop() {
      shell.stop();
      unstage();
    },
  };
}

/** Lets everything that can settle without the clock settle. */
async function idle(): Promise<void> {
  for (let i = 0; i < 30; i++) await settled();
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

const opened = (host: HTMLElement) => words(heading(host)) === OPENING;
const ids = (host: HTMLElement) => choices(host).map((c) => c.dataset.id ?? "");

/** An entry of a finished welcome, with the changes laid over it. */
function done(changes: Record<string, unknown> = {}): string {
  return JSON.stringify({
    v: 1, state: "done", look: "paper", kit: "orchid", density: "roomy", mode: "dark", way: "split",
    taste: { v: 1, looks: {}, traits: {}, ways: {} }, picks: [], at: "2026-12-15T10:00:00Z", saved: false,
    ...changes,
  });
}

test("welcome start: a first visit to / with no session opens with the welcome", async () => {
  const { port, kept, loads } = fakeWelcome();
  const p = shellPorts(NO_SESSION, port);
  const page = run(placeAt("/"), p.shell);
  try {
    await until("the opening is drawn", () => opened(page.host));
    same([...loads].sort(), ["document", "module", "styles"], "the three loads");
    same(page.host.dataset.step, undefined, "a screen is drawn under the welcome");
    same(page.host.querySelectorAll(".mw").length, 1, "frames of the welcome");
    same(kept.writes, [], "an entry was written before the welcome ended");
    same(kept.tab, null, "the tab was marked before the welcome ended");
    same(document.title, "Start with a look you like. · MemQL", "the page's title");
    same(page.ended, [], "sessions handed on");
  } finally {
    page.stop();
  }
  same(document.querySelectorAll(".mw").length, 0, "frames left after the page stopped");
});

test("welcome start: with an entry, every screen before sign-in is read and drawn as the entry says", async () => {
  const wear = { look: "paper", kit: "orchid", density: "roomy" };
  const cases: [string, string, Wear][] = [
    ["/", "identity/sign-in", { ...wear, way: "split" }],
    ["/screens", "identity/sign-in", { ...wear, way: "split" }],
    ["/signed-out", "identity/signed-out", wear],
    ["/identity/enroll", "identity/add-passkey", wear],
  ];
  for (const [path, screen, asked] of cases) {
    const { port, kept, loads } = fakeWelcome({ entry: done() });
    const p = shellPorts(NO_SESSION, port);
    const page = run(placeAt(path), p.shell);
    try {
      await until(`${path} is drawn`, () => page.host.dataset.step !== undefined);
      same(p.reads, [[screen, asked]], `${path}: the view read`);
      same(page.host.dataset.mode, "dark", `${path}: the mode drawn`);
      same(loads, [], `${path}: loads of the welcome`);
      same(kept.writes, [], `${path}: entries written`);
      ok(!page.host.querySelector(".mw"), `${path}: the welcome is shown`);
    } finally {
      page.stop();
    }
  }
  const { port } = fakeWelcome({ entry: done({ way: undefined, mode: "auto" }) });
  const p = shellPorts(NO_SESSION, port);
  const page = run(placeAt("/"), p.shell);
  try {
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(p.reads, [["identity/sign-in", wear]], "the view read for an entry with no way");
    same(page.host.dataset.mode, "auto", "the mode drawn");
  } finally {
    page.stop();
  }
});

test("welcome start: a signed-in person goes on, and nothing of the welcome is loaded", async () => {
  const { port, kept, loads } = fakeWelcome();
  const p = shellPorts({ ok: true, value: SESSION }, port);
  const page = run(placeAt("/"), p.shell);
  try {
    await until("signedIn is called", () => page.ended.length === 1);
    await idle();
    p.clock.advance(10_000);
    await idle();
    same(loads, [], "loads of the welcome");
    same(kept.writes, [], "entries written");
    same(page.host.childElementCount, 0, "elements drawn");
  } finally {
    page.stop();
  }
});

test("welcome start: the add-passkey link, the signed-out screen, /screens and /sandbox never show the welcome", async () => {
  for (const path of ["/identity/enroll", "/signed-out", "/screens", "/sandbox"]) {
    const { port, kept, loads } = fakeWelcome();
    const p = shellPorts(NO_SESSION, port);
    const page = run(placeAt(path), p.shell);
    try {
      await until(`${path} is drawn`, () => page.host.dataset.step !== undefined);
      p.clock.advance(10_000);
      await idle();
      same(loads, [], `${path}: loads of the welcome`);
      same(kept.writes, [], `${path}: entries written`);
      ok(!page.host.querySelector(".mw"), `${path}: the welcome is shown`);
      same(p.reads.map((r) => r[1]), [undefined], `${path}: what the view was asked to wear`);
    } finally {
      page.stop();
    }
  }
});

test("welcome start: a load that fails gives sign-in, and no entry is written", async () => {
  const fail = () => Promise.reject(new Error("the load failed"));
  const cases: [string, Parameters<typeof fakeWelcome>[0], number][] = [
    ["the module", { module: fail }, 0],
    ["the stylesheet", { styles: fail }, 0],
    ["the document", { document: fail }, 0],
    ["a document that cannot be read", { document: () => Promise.resolve({ format: 1, brand: "MemQL" }) }, 1],
  ];
  for (const [name, o, errors] of cases) {
    const seen = reported();
    const { port, kept, loads } = fakeWelcome(o);
    const p = shellPorts(NO_SESSION, port);
    const page = run(placeAt("/"), p.shell);
    try {
      await until(`${name}: sign-in is drawn`, () => page.host.dataset.step === "start");
      same(loads.length, 3, `${name}: loads started`);
      same(kept.writes, [], `${name}: entries written`);
      same(kept.entry, null, `${name}: the entry`);
      ok(!page.host.querySelector(".mw"), `${name}: the welcome is shown`);
      same(p.reads, [["identity/sign-in", undefined]], `${name}: the view read`);
      same(seen.count(), errors, `${name}: errors reported`);
    } finally {
      seen.stop();
      page.stop();
    }
  }
});

test("welcome start: a load that takes longer than three seconds gives sign-in, and no entry is written", async () => {
  same(WELCOME_WAIT_MS, 3000, "the wait");
  const slow = later<unknown>();
  const { port, kept } = fakeWelcome({ document: () => slow.call() });
  const p = shellPorts(NO_SESSION, port);
  const page = run(placeAt("/"), p.shell);
  try {
    await idle();
    p.clock.advance(WELCOME_WAIT_MS - 1);
    await idle();
    same(page.host.dataset.step, "loading", "the step before the three seconds were over");
    p.clock.advance(1);
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(kept.writes, [], "entries written");
    slow.answer(await servedJSON());
    await idle();
    ok(!page.host.querySelector(".mw"), "the welcome took the place of sign-in when its load came late");
    same(page.host.dataset.step, "start", "the step after the late load");
    same(kept.writes, [], "entries written after the late load");
  } finally {
    page.stop();
  }
});

test("welcome start: while the welcome loads, the loading step shows after a second, as while resuming", async () => {
  same(LOADING_DELAY_MS, 1000, "the delay");
  const slow = later<unknown>();
  const { port, kept } = fakeWelcome({ document: () => slow.call() });
  const p = shellPorts(NO_SESSION, port);
  const page = run(placeAt("/"), p.shell);
  const seen: string[] = [];
  const observer = new MutationObserver(() => {
    const now = page.host.querySelector(".mw") ? "welcome" : (page.host.dataset.step ?? "blank");
    if (seen.at(-1) !== now) seen.push(now);
  });
  observer.observe(page.host, { attributes: true, childList: true });
  try {
    await idle();
    p.clock.advance(LOADING_DELAY_MS - 1);
    await idle();
    same(page.host.childElementCount, 0, "something was drawn before a second");
    p.clock.advance(1);
    await until("the loading step is drawn", () => page.host.dataset.step === "loading");
    p.clock.advance(1000);
    await idle();
    same(page.host.dataset.step, "loading", "the step at two seconds");
    slow.answer(await servedJSON());
    await until("the opening is drawn", () => opened(page.host));
    same([page.host.dataset.step, page.host.childElementCount], [undefined, 1], "what is left of the loading step under the welcome");
    p.clock.advance(10_000);
    await idle();
    ok(opened(page.host), "the welcome was taken down");
    same(seen, ["loading", "welcome"], "what the page showed, in order");
    same(kept.writes, [], "entries written");
  } finally {
    observer.disconnect();
    page.stop();
  }
});

test("welcome start: an entry that cannot be read gives sign-in in the default look, and is left as it is", async () => {
  const entries = [
    "", "not json", "null", "[]", '"done"', "7",
    JSON.stringify({ v: 1 }),
    JSON.stringify({ v: 1, state: "later", at: "2026-12-15T10:00:00Z" }),
    done({ v: 2 }),
    done({ density: "huge" }),
    done({ mode: "sepia" }),
    done({ look: 7 }),
    done({ kit: undefined }),
    done({ look: "" }),
    done({ kit: "x".repeat(200) }),
    done({ way: 7 }),
    done({ way: "a\nb" }),
    JSON.stringify({ v: 1, state: "skipped", at: "2026-12-15T10:00:00Z" }),
  ];
  for (const entry of entries) {
    const { port, kept, loads } = fakeWelcome({ entry });
    const p = shellPorts(NO_SESSION, port);
    const page = run(placeAt("/"), p.shell);
    try {
      await until(`sign-in is drawn for the entry ${entry}`, () => page.host.dataset.step === "start");
      same(p.reads, [["identity/sign-in", undefined]], `${entry}: the view read`);
      same(page.host.dataset.mode, "auto", `${entry}: the mode drawn`);
      same(loads, [], `${entry}: loads of the welcome`);
      same(kept.writes, [], `${entry}: entries written`);
      same(kept.entry, entry, `${entry}: the entry afterwards`);
    } finally {
      page.stop();
    }
  }
});

test("welcome start: a browser whose storage cannot be read is not shown the welcome", async () => {
  const { port, loads } = fakeWelcome();
  port.keep.read = () => {
    throw new Error("no storage");
  };
  const p = shellPorts(NO_SESSION, port);
  const page = run(placeAt("/"), p.shell);
  try {
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(loads, [], "loads of the welcome");
    same(p.reads, [["identity/sign-in", undefined]], "the view read");
  } finally {
    page.stop();
  }
});

test("welcome start: a whole first visit, by clicks, ends at sign-in in the look picked", async () => {
  const doc = welcome.parseWelcome(await servedJSON());
  const { port, kept } = fakeWelcome();
  const p = shellPorts(NO_SESSION, port);
  p.clock.advance(Date.UTC(2026, 11, 15, 10, 0, 0));
  const page = run(placeAt("/"), p.shell);
  try {
    await until("the opening is drawn", () => opened(page.host));
    press(page.host, "Start");
    same(ids(page.host), doc.kits.map((k) => k.id), "the first step offers the colours");
    choices(page.host)[5]!.click();
    press(page.host, "Next →");
    const looks = ids(page.host);
    ok(looks.every((id) => doc.looks.some((l) => l.id === id)), `the second step offers styles: ${looks}`);
    choices(page.host)[1]!.click();
    press(page.host, "Next →");
    const ways = ids(page.host);
    choices(page.host)[0]!.click();
    press(page.host, "Next →");
    same(words(heading(page.host)), "That’s enough to start.", "the result came by itself after the third pick");
    same(kept.writes, [], "an entry was written before Continue");
    same(p.reads, [["identity/sign-in", undefined]], "views read before Continue");
    press(page.host, "Continue");

    same(kept.writes.length, 1, "entries written by Continue");
    const entry = JSON.parse(kept.entry!) as Record<string, any>;
    same(Object.keys(entry).sort(), FIELDS, "the entry's fields");
    same(
      [entry.v, entry.state, entry.kit, entry.look, entry.density, entry.mode, entry.at, entry.saved],
      [1, "done", doc.kits[5]!.id, looks[1], "normal", "auto", "2026-12-15T10:00:00Z", false],
      "the entry's values",
    );
    const signin = doc.kinds.find((k) => k.id === "signin")!;
    ok(signin.ways.some((w) => w.id === entry.way), `the entry's way is ${entry.way}`);
    same(Object.keys(entry.taste).sort(), ["looks", "traits", "v", "ways"], "the taste's fields");
    same(entry.taste.v, 1, "the taste's form");
    same(entry.picks.map((x: { step: string }) => x.step), ["colour", "style", "layout"], "the picks' steps");
    same(entry.picks.map((x: { chosen: string }) => x.chosen), [doc.kits[5]!.id, looks[1], ways[0]], "the picks' choices");
    same(entry.picks[2].shown, ways, "what the third step showed");
    if (entry.picks[2].kind === "signin") same(entry.way, ways[0], "the way picked for sign-in");
    same(kept.tab, "1", "the tab mark");

    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(p.reads.at(-1), ["identity/sign-in", { look: looks[1], kit: doc.kits[5]!.id, density: "normal", way: entry.way }], "sign-in is read in the look picked");
    same(p.reads.length, 2, "views read");
    same(page.host.dataset.mode, "auto", "the mode drawn");
    ok(!page.host.querySelector(".mw"), "the welcome is still shown");
    primaries(page.host)[0]!.click();
    await until("signedIn is called", () => page.ended.length === 1);
    same(kept.writes.length, 1, "entries written in all");
  } finally {
    page.stop();
  }
});

test("welcome start: I already have an account is kept as skipped, and the welcome does not come back", async () => {
  const { port, kept, loads } = fakeWelcome();
  const p = shellPorts(NO_SESSION, port);
  const first = run(placeAt("/"), p.shell);
  try {
    await until("the opening is drawn", () => opened(first.host));
    press(first.host, "I already have an account");
    same(kept.writes.length, 1, "entries written");
    same(JSON.parse(kept.entry!), { v: 1, state: "skipped", at: "1970-01-01T00:00:00Z" }, "the entry");
    same(kept.tab, null, "the tab mark");
    await until("sign-in is drawn", () => first.host.dataset.step === "start");
    same(p.reads, [["identity/sign-in", undefined]], "the views read");
    same(first.host.dataset.mode, "auto", "the mode drawn");
    ok(!first.host.querySelector(".mw"), "the welcome is still shown");
  } finally {
    first.stop();
  }
  const again = shellPorts(NO_SESSION, port);
  const second = run(placeAt("/"), again.shell);
  try {
    await until("sign-in is drawn after a reload", () => second.host.dataset.step === "start");
    same(loads.length, 3, "loads of the welcome, the reload among them");
    same(again.reads, [["identity/sign-in", undefined]], "the view read after a reload");
    same(kept.writes.length, 1, "entries written in all");
  } finally {
    second.stop();
  }
});

test("welcome start: a browser that cannot keep the entry still ends at sign-in in the look picked", async () => {
  const { port, kept } = fakeWelcome();
  port.keep.write = () => {
    throw new Error("the storage is full");
  };
  port.keep.mark = () => {
    throw new Error("the storage is full");
  };
  const p = shellPorts(NO_SESSION, port);
  const page = run(placeAt("/"), p.shell);
  try {
    await until("the opening is drawn", () => opened(page.host));
    press(page.host, "Start");
    for (let i = 0; i < 3; i++) {
      choices(page.host)[0]!.click();
      press(page.host, "Next →");
    }
    press(page.host, "Continue");
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(kept.entry, null, "the entry");
    same(Object.keys(p.reads.at(-1)![1] ?? {}), ["look", "kit", "density", "way"], "what sign-in was asked to wear");
  } finally {
    page.stop();
  }
});

/** Every address the page reads from now on, until the returned function is called, which gives them. */
function addressesRead(): () => URL[] {
  const from = performance.now();
  const seen: PerformanceEntry[] = [];
  const observer = new PerformanceObserver((list) => seen.push(...list.getEntries()));
  observer.observe({ type: "resource" });
  return () => {
    seen.push(...observer.takeRecords());
    observer.disconnect();
    return seen.filter((e) => e.startTime >= from).map((e) => new URL(e.name));
  };
}

/** The page's own welcome port over the browser, with the seed fixed and no motion. */
function overTheBrowser(): WelcomePort {
  return { ...browserWelcome(), seed: () => 7, reducedMotion: () => true };
}

/** Takes away what the tests below left in the browser. */
function forget(): void {
  localStorage.clear();
  sessionStorage.clear();
  for (const link of document.head.querySelectorAll('link[href="/welcome.css"]')) link.remove();
}

test("welcome start: after a whole visit the browser keeps one entry and a tab mark, and the page read only what it may", async () => {
  forget();
  const doc = welcome.parseWelcome(await servedJSON());
  const cookie = document.cookie;
  const read = addressesRead();
  const p = shellPorts(NO_SESSION, overTheBrowser());
  p.shell.views = httpViews("");
  const page = run(placeAt("/"), p.shell);
  try {
    await until("the opening is drawn", () => opened(page.host), 3000);
    same(localStorage.length + sessionStorage.length, 0, "things kept before the welcome ended");
    press(page.host, "Start");
    for (let i = 0; i < 3; i++) {
      const options = choices(page.host);
      options[Math.min(i + 1, options.length - 1)]!.click();
      press(page.host, "Next →");
    }
    press(page.host, "Continue");
    await until("sign-in is drawn", () => page.host.dataset.step === "start", 3000);

    same(Object.keys(localStorage), [ENTRY_KEY], "what localStorage holds");
    same(ENTRY_KEY, "memql.interface.welcome", "the entry's name");
    same(Object.keys(JSON.parse(localStorage.getItem(ENTRY_KEY)!) as object).sort(), FIELDS, "the entry's fields");
    same(Object.keys(sessionStorage), [TAB_KEY], "what sessionStorage holds");
    same([TAB_KEY, sessionStorage.getItem(TAB_KEY)], ["memql.interface.welcome.tab", "1"], "the tab mark");
    same(document.cookie, cookie, "the cookies");

    await idle();
    const addresses = read();
    const paths = addresses.map((u) => u.pathname);
    for (const load of ["/welcome.js", "/welcome.css", "/_interface/welcome"]) {
      ok(paths.includes(load), `${load} was not read: ${paths}`);
    }
    const lists: Record<string, readonly string[]> = {
      screen: ["identity/sign-in"],
      look: doc.looks.map((l) => l.id),
      kit: doc.kits.map((k) => k.id),
      density: DENSITIES,
      way: doc.kinds.find((k) => k.id === "signin")!.ways.map((w) => w.id),
    };
    let views = 0;
    for (const u of addresses) {
      same(u.origin, location.origin, `an address read: ${u}`);
      if (["/welcome.js", "/welcome.css", "/_interface/welcome"].includes(u.pathname)) {
        same(u.search, "", `${u.pathname} was read with a query`);
      } else if (u.pathname.startsWith("/skin/")) {
        ok(doc.looks.some((l) => u.pathname === `/skin/${l.id}.css`) && u.search === "", `a skin read: ${u}`);
      } else {
        same(u.pathname, "/_interface/view", `an address read: ${u}`);
        views++;
        for (const [name, value] of u.searchParams) ok(lists[name]?.includes(value), `a view was read with ${name}=${value}`);
      }
    }
    same(views, 2, "views read: the default one, then the one picked");
    const picked = addresses.filter((u) => u.pathname === "/_interface/view").at(-1)!;
    same([...picked.searchParams.keys()], ["screen", "look", "kit", "density", "way"], "what the last view was asked with");
  } finally {
    page.stop();
    forget();
  }
});

test("welcome start: after I already have an account the browser keeps one entry of three fields", async () => {
  forget();
  const cookie = document.cookie;
  const p = shellPorts(NO_SESSION, overTheBrowser());
  const page = run(placeAt("/"), p.shell);
  try {
    await until("the opening is drawn", () => opened(page.host), 3000);
    ok(button(page.host, "I already have an account"), "no way on for someone with an account");
    press(page.host, "I already have an account");
    await until("sign-in is drawn", () => page.host.dataset.step === "start", 3000);
    same(Object.keys(localStorage), [ENTRY_KEY], "what localStorage holds");
    const entry = JSON.parse(localStorage.getItem(ENTRY_KEY)!) as Record<string, unknown>;
    same(Object.keys(entry).sort(), ["at", "state", "v"], "the entry's fields");
    same([entry.v, entry.state], [1, "skipped"], "the entry's values");
    ok(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$/.test(String(entry.at)), `the entry's time is ${entry.at}`);
    same(sessionStorage.length, 0, "what sessionStorage holds");
    same(document.cookie, cookie, "the cookies");
  } finally {
    page.stop();
  }
  const again = shellPorts(NO_SESSION, overTheBrowser());
  const second = run(placeAt("/"), again.shell);
  try {
    await until("sign-in is drawn after a reload", () => second.host.dataset.step === "start", 3000);
    ok(!second.host.querySelector(".mw"), "the welcome came back after a reload");
    same(again.reads, [["identity/sign-in", undefined]], "the view read after a reload");
  } finally {
    second.stop();
    forget();
  }
});

test("views: a view is asked for in the look, kit, room and way given, and with none when none is", async () => {
  const read = addressesRead();
  await httpViews("").read("identity/sign-in");
  await httpViews("").read("identity/sign-in", { look: "paper", kit: "orchid", density: "roomy", way: "split" });
  await httpViews("").read("identity/signed-out", { look: "tidy", kit: "onyx", density: "compact" });
  await idle();
  same(
    read().filter((u) => u.pathname === "/_interface/view").map((u) => u.search),
    [
      "?screen=identity%2Fsign-in",
      "?screen=identity%2Fsign-in&look=paper&kit=orchid&density=roomy&way=split",
      "?screen=identity%2Fsigned-out&look=tidy&kit=onyx&density=compact",
    ],
    "the queries",
  );
});

test("sign-out and both sign-in methods use the latest saved browser look even without a page reload", async () => {
  const { port, kept } = fakeWelcome({ entry: done({saved:true}) });
  const { shell, reads } = shellPorts({ok:true,value:SESSION}, port);
  let active = true;
  shell.identity.refresh = async () => active ? {ok:true,value:SESSION} : NO_SESSION;
  shell.identity.email = async () => ({ok:true,value:true});
  const host = stage(390);
  let leave: (() => void) | undefined;
  const page = startShell(host,placeAt("/deployables"),shell,{signedIn:(_,out)=>{leave=out;}});
  try {
    await until("session started",()=>!!leave);
    active = false;
    const choice = {look:"tidy",kit:"lagoon",density:"compact"};
    kept.entry = done({...choice,mode:"light",saved:true});
    leave!();
    await until("signed out",()=>host.dataset.step==="start");
    same(reads.at(-1),["identity/signed-out",choice],"sign-out follows the session");
    same(host.dataset.mode,"light","the saved mode");
    kept.entry = done({...choice,mode:"dark",kit:"orchid",saved:true});
    primaries(host)[0]!.click();
    await until("email method offered",()=>host.dataset.step==="methods");
    same(reads.at(-2),["identity/sign-in",{...choice,kit:"orchid",way:"split"}],"another tab's change before sign-in");
    same(reads.at(-1),["identity/email-sign-in",{...choice,kit:"orchid",way:"split"}],"email method");
    same(host.dataset.mode,"dark","latest mode");
  } finally { page.stop(); unstage(); }
});

test("opening a sign-in email in a new tab uses the saved appearance before confirmation", async () => {
  const choice = { look: "tidy", kit: "lagoon", density: "normal", way: "split" };
  const { port, kept } = fakeWelcome({ entry: done({ ...choice, mode: "light", saved: true }) });
  const { shell, reads } = shellPorts(NO_SESSION, port);
  shell.identity.email = async () => ({ ok: true, value: true });
  const place = placeAt("/deployables");
  place.hash = "#signin=" + "x".repeat(43);
  const page = run(place, shell);
  try {
    await until("confirmation", () => !!page.host.textContent?.includes("Finish signing in"));
    same(reads.at(-1), ["identity/email-sign-in", choice], "email confirmation");
    same(page.host.dataset.mode, "light", "remembered colour mode");
    same(kept.writes, [], "no changes before confirmation");
  } finally { page.stop(); }
});

test("a signed-in mailbox can show a one-time code without replacing its own session", async () => {
  const { shell } = shellPorts({ ok:true, value:SESSION });
  const place = placeAt("/deployables");
  place.hash = "#signin=" + "x".repeat(43);
  const seen: string[] = [];
  shell.identity.email = async op => {
    seen.push(op);
    return {ok:true, value:{transfer:true, pending:false}};
  };
  shell.identity.generateEmailCode = async () => ({ok:true, value:{code:"12345678",seconds:300}});
  const page = run(place, shell);
  try {
    await until("different browser", () => page.host.dataset.step === "other-browser");
    primaries(page.host)[0]!.click();
    await until("digits", () => page.host.dataset.step === "show-code");
    same(page.host.querySelector('dd code')?.textContent, "1234 5678", "grouped selectable code");
    same(seen, ["methods"], "no login or cancellation");
    same(page.ended, [], "did not sign in");
  } finally { page.stop(); }
});

test("signed-out look changes are optional and start with the remembered sign-in style", async () => {
  const previous = done({look:"tidy",kit:"lagoon",density:"compact",saved:true});
  const { port, kept } = fakeWelcome({entry:previous});
  const { shell, reads } = shellPorts(NO_SESSION,port);
  const seen:string[] = [];
  shell.identity.email = async op => {seen.push(op);return {ok:true,value:true};};
  const page = run(placeAt("/deployables"), shell);
  try {
    await until("choices",()=>page.host.dataset.step==="methods");
    ok(button(page.host,"Change the look"),"missing signed-out action");
    press(page.host,"Email me a sign-in link");
    const field = page.host.querySelector("input")!;
    field.value = "draft@example.test";
    field.dispatchEvent(new Event("input",{bubbles:true}));
    press(page.host,"Change the look");
    await until("choose again",()=>!!button(page.host,"Back to sign-in"));
    ok(page.host.textContent?.includes("Sign-in on this browser only"),"scope of the choice");
    press(page.host,"Back to sign-in");
    await until("email",()=>page.host.dataset.step==="email");
    same(page.host.querySelector("input")?.value,"draft@example.test","draft retained");
    same(kept.writes,[],"no change on cancel");
    press(page.host,"Change the look");
    await until("try another",()=>!!button(page.host,"Edit look"));
    press(page.host,"Edit look");
    const dialog=document.querySelector("dialog.mw-editor")!;
    const pick=(name:string)=>dialog.querySelector<HTMLSelectElement>('select[name="'+name+'"]')!;
    same(pick("look").value,"tidy","existing style");
    same(pick("kit").value,"lagoon","existing colors");
    same(pick("density").value,"compact","existing spacing");
    pick("density").value="roomy";
    pick("density").dispatchEvent(new Event("change",{bubbles:true}));
    press(dialog as HTMLElement,"Save changes");
    await until("reopen email",()=>page.host.dataset.step==="email");
    same(kept.writes.length,1,"one browser entry");
    const entry=JSON.parse(kept.entry!);
    same([entry.look,entry.kit,entry.density,entry.mode],["tidy","lagoon","roomy","dark"],"remembered edit");
    ok(!kept.entry!.includes("draft@"),"no email saved");
    same(kept.tab,null,"never mark for account save");
    same(seen,["methods"],"no authentication calls");
    same(reads.at(-1)?.[1]?.density,"roomy","redrawn email view");
    same(page.ended,[],"no session");
  } finally { page.stop(); }
});

test("a signed-out passkey user can return from the picker without overwriting an entry",async()=>{
  const {port,kept}=fakeWelcome({entry:done()});
  const {shell}=shellPorts(NO_SESSION,port);
  const page=run(placeAt("/"),shell);
  try{
    await until("passkey",()=>page.host.dataset.step==="start");
    ok(button(page.host,"Change the look"),"missing passkey action");
    press(page.host,"Change the look");
    await until("guide",()=>choices(page.host).length>0);
    const tiles=page.host.querySelector<HTMLElement>(".mw-tiles")!;
    same(getComputedStyle(tiles).display,"flex","picker uses its own wrapping layout, separate from the editor grid");
    press(page.host,"Back to sign-in");
    await until("restored",()=>page.host.dataset.step==="start");
    same(kept.writes,[],"preserves selection");
  }finally{page.stop();}
});

test("sign-in stays usable when the appearance guide is unavailable", async () => {
  const {port,kept}=fakeWelcome({entry:done(),module:()=>Promise.reject(new Error("offline"))});
  const {shell}=shellPorts(NO_SESSION,port);
  shell.identity.email=async()=>({ok:true,value:true});
  const page=run(placeAt("/"),shell);
  try {
    await until("methods",()=>page.host.dataset.step==="methods");
    press(page.host,"Change the look");
    await until("notice",()=>!!page.host.textContent?.includes("Couldn’t open appearance settings"));
    press(page.host,"Email me a sign-in link");
    same(page.host.dataset.step,"email","can sign in after a load error");
    same(kept.writes,[],"no preference lost");
  } finally {page.stop();}
});

test("sign-in hides the look action without a picker",async()=>{
  const {shell}=shellPorts(NO_SESSION);
  const page=run(placeAt("/deployables"),shell);
  try {
    await until("start",()=>page.host.dataset.step==="start");
    ok(!button(page.host,"Change the look"),"no unavailable control");
  }finally{page.stop();}
});

test("sign-in hands the latest visible style to the account loading screen",async()=>{
  const {port}=fakeWelcome({entry:done({density:"compact",saved:true})});
  const {shell}=shellPorts(NO_SESSION,port);
  shell.views.read=async (_screen,wear)=>({ok:true,value:{...structuredClone(golden),density:wear?.density ?? "normal"}});
  const host=stage(390);
  let last:string|undefined;
  const page=startShell(host,placeAt("/deployables"),shell,{signedIn:(_session,_out,_place,view)=>{last=view?.density;}});
  try{
    await until("passkey",()=>host.dataset.step==="start");
    press(host,"Change the look");
    await until("guide",()=>!!button(host,"Edit look"));
    press(host,"Edit look");
    const editor=document.querySelector<HTMLElement>("dialog.mw-editor")!;
    const spacing=editor.querySelector<HTMLSelectElement>('select[name="density"]')!;
    spacing.value="roomy";
    spacing.dispatchEvent(new Event("change",{bubbles:true}));
    press(editor,"Save changes");
    await until("new spacing",()=>host.dataset.step==="start" && host.dataset.density==="roomy");
    primaries(host)[0]!.click();
    await until("signed in",()=>last!==undefined);
    same(last,"roomy","latest visible density on session handoff");
  }finally{page.stop();unstage();}
});

test("an active mailbox with an unrelated pending cookie still offers the incoming link", async () => {
  const {shell} = shellPorts({ok:true,value:SESSION});
  const place = placeAt("/deployables");
  place.hash = "#signin=" + "z".repeat(43);
  const seen:string[] = [];
  shell.identity.email = async op => {seen.push(op);return {ok:true,value:{transfer:true,pending:true}};};
  shell.identity.generateEmailCode = async () => ({ok:true,value:{code:"01234567",seconds:90}});
  const page = run(place,shell);
  try {
    await until("other browser",()=>!!button(page.host,"Generate code"));
    press(page.host,"Generate code");
    await until("copy",()=>!!button(page.host,"Copy code"));
    press(page.host,"Copy code");
    await until("manual copy",()=>!!page.host.textContent?.includes("Select the digits"));
    same(seen,["methods"],"no session changes");
    same(page.ended,[],"no redirect");
  } finally { page.stop(); }
});
