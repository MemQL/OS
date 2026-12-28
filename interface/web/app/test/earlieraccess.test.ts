// What a person is told once, after the sign-in that first showed that their
// email address is theirs: that every passkey, sign-in and connection from
// before has ended. It comes before what the path shows, offers a new passkey,
// and goes when they go on. The browser keeps the time they were told of, so
// neither a reload nor another tab tells them again; another time does.
import { test, ok, same } from "./harness";
import { SESSION, fakeApi, fakeOwnLook, fakePorts, refused, rows, settled, unreachable, type ApiAnswer, type Script } from "./fakes";
import { own, role, stage, unstage } from "./fixtures";
import type { Session } from "../src/ports";
import { plain } from "../src/draw/plain/plain";
import { browserTold, TOLD_KEY, type ToldKeep } from "../src/earlieraccess";
import { startSignedIn, type SignedInDeps } from "../src/signedin";
import { LOADING_DELAY_MS } from "../src/shell";
import type { WelcomePort } from "../src/firstvisit";
import * as welcome from "../src/welcome/main";
import { servedJSON } from "./welcome.stage";
import builtinViews from "../src/builtin/views.json";

const AT = "2026-12-24T05:30:00Z";
const TOLD: Session = { ...SESSION, earlierAccessEndedAt: AT };
const HOME: Record<string, ApiAnswer> = {
  currentUser: rows({ displayName: "Example Person", role: "user" }),
  myAccounts: rows({ accounts: [{ accountId: "self", name: "Example Organization", primary: true, role: "user" }], sessionAccountId: "self" }),
};

/** The welcome's loads as an instance serves them, for home's card. */
const WELCOME: WelcomePort = {
  keep: { read: () => null, write: () => {}, mark: () => {} },
  module: () => Promise.resolve(welcome),
  styles: () => Promise.resolve(),
  document: () => servedJSON(),
  seed: () => 7,
  reducedMotion: () => true,
};

async function until(what: string, holds: () => boolean): Promise<void> {
  for (let i = 0; i < 200; i++) {
    if (holds()) return;
    await settled();
  }
  throw new Error(`never: ${what}`);
}

/** A stand-in for what the browser keeps, in memory. */
function fakeTold(at: string | null = null): ToldKeep & { at: string | null } {
  return {
    at,
    read() {
      return this.at;
    },
    write(text) {
      this.at = text;
    },
  };
}

/** The signed-in part started on the path with the session, as the page starts it after a sign-in and after a reload. */
function startedAt(pathname: string, session: Session, told?: ToldKeep, o: { answers?: Record<string, ApiAnswer>; deps?: Partial<SignedInDeps>; script?: Partial<Script> } = {}) {
  const api = fakeApi({ ...HOME, ...o.answers });
  const host = stage(1280);
  const moves: string[] = [];
  const place = {
    pathname,
    hash: "",
    replace(to: string) {
      moves.push(to);
      place.pathname = to;
    },
  };
  const ports = fakePorts(o.script);
  /** What authorized each call about a passkey. */
  const authorized: string[] = [];
  const { registerBegin, registerFinish } = ports.identity;
  ports.identity.registerBegin = (authorization, label) => (authorized.push(authorization), registerBegin(authorization, label));
  ports.identity.registerFinish = (authorization, ...rest) => (authorized.push(authorization), registerFinish(authorization, ...rest));
  let signedOut = 0;
  const inner = startSignedIn(host, place, session, () => signedOut++, {
    identity: ports.identity,
    passkey: ports.passkey,
    api: () => api,
    way: plain,
    clock: ports.clock,
    ownHost: "os.example.test",
    leave: () => {},
    ...(told ? { told } : {}),
    ...o.deps,
  });
  return {
    host,
    api,
    ports,
    moves,
    authorized,
    signedOut: () => signedOut,
    step: () => host.dataset.step,
    /** The words of the step's title, lead and actions. */
    says: () => [role(host, "title")?.textContent, role(host, "lead")?.textContent, ...own<HTMLButtonElement>(host, "[data-action]").map((b) => b.textContent)],
    press: (action: string) => own<HTMLButtonElement>(host, `[data-action="${action}"]`)[0]!.click(),
    goOn: () => own<HTMLButtonElement>(host, '[data-action="continue"]')[0]!.click(),
    stop() {
      inner.stop();
      unstage();
    },
  };
}

test("earlier access: the person is told before home, once, and goes on", async () => {
  const told = fakeTold();
  let page = startedAt("/", TOLD, told);
  try {
    await until("the person is told", () => page.step() === "access-ended");
    same(page.says(), ["Your email address is confirmed", "Every passkey, sign-in and connection from before has ended. Until you have a new passkey, sign in the way you just did.", "Add a passkey", "Continue"], "the words");
    ok(document.title.startsWith("Your email address is confirmed"), `the page's title: ${document.title}`);
    ok(!page.host.textContent!.includes("2026"), "the time is shown");
    same(told.at, null, "kept before the person went on");
    same(page.api.calls.filter((c) => c === "query currentUser"), [], "home read before the person went on");

    page.goOn();
    await until("home is drawn", () => page.step() === "home");
    same(told.at, AT, "the time kept");
    same(page.moves, [], "the address moved");
    ok(role(page.host, "title") === document.activeElement, "the focus is not on home's title");
  } finally {
    page.stop();
  }

  // A reload, and another tab, refresh the same session: the same answer.
  page = startedAt("/", TOLD, told);
  try {
    await until("home is drawn after a reload", () => page.step() === "home");
  } finally {
    page.stop();
  }
});

test("earlier access: a reload before the person went on tells them again", async () => {
  const told = fakeTold();
  for (const when of ["at first", "after a reload"]) {
    const page = startedAt("/", TOLD, told);
    try {
      await until(`the person is told ${when}`, () => page.step() === "access-ended");
    } finally {
      page.stop();
    }
  }
});

test("earlier access: another time is told, although the browser keeps an earlier one", async () => {
  const told = fakeTold("2026-11-01T08:00:00Z");
  const page = startedAt("/", TOLD, told);
  try {
    await until("the person is told", () => page.step() === "access-ended");
    page.goOn();
    await until("home is drawn", () => page.step() === "home");
    same(told.at, AT, "the time kept");
  } finally {
    page.stop();
  }
});

test("earlier access: with no time in the session nothing is told, and nothing kept", async () => {
  const told = fakeTold();
  const page = startedAt("/", SESSION, told);
  const steps = new Set<string | undefined>();
  try {
    await until("home is drawn", () => (steps.add(page.step()), page.step() === "home"));
    ok(!steps.has("access-ended"), "the step was drawn");
    same(told.at, null, "what is kept");
  } finally {
    page.stop();
  }
});

test("earlier access: it comes before the page the person came to, which follows", async () => {
  for (const path of ["/look", "/screens", "/deployables"]) {
    const page = startedAt(path, TOLD, fakeTold());
    try {
      await until(`the person is told on ${path}`, () => page.step() === "access-ended");
      page.goOn();
      await until(`${path} follows`, () => page.step() !== undefined && page.step() !== "access-ended" && page.step() !== "home");
      same(page.moves, [], `the address moved from ${path}`);
    } finally {
      page.stop();
    }
  }
});

test("earlier access: it comes before home's card, which follows", async () => {
  const look = fakeOwnLook({ card: "first" });
  const page = startedAt("/", TOLD, fakeTold(), { answers: look.answers, deps: { welcome: WELCOME } });
  try {
    await until("the person is told", () => page.step() === "access-ended");
    page.goOn();
    await until("the card follows", () => page.step() === "first");
    same(look.kept().card, "first", "home's card");
  } finally {
    page.stop();
  }
});

test("earlier access: a new passkey is added with the person's own session, and the page they came for follows", async () => {
  const told = fakeTold();
  const { answers } = fakeOwnLook();
  let page = startedAt("/look", TOLD, told, { answers });
  try {
    await until("the person is told", () => page.step() === "access-ended");
    page.press("passkey");
    await until("the name is asked for", () => page.step() === "start");
    same(page.says(), ["Add a passkey", "A passkey lets you sign in with this device instead of a password.", "Create passkey", "Not now"], "the words");
    ok(role(page.host, "title") === document.activeElement, "the focus is not on the title");
    same(told.at, null, "kept before there is a passkey or the person went on");
    page.press("create");
    await until("the passkey is added", () => page.step() === "added");
    same(page.says(), ["Passkey added", "You can sign in with it from now on.", "Continue"], "the words at the end");
    same(page.authorized, ["Bearer access-1", "Bearer access-1"], "what authorized it");
    same(told.at, AT, "the time kept, now that they have a passkey");
    page.goOn();
    await until("Your look follows", () => page.step() === "look");
    same(page.moves, [], "the address moved");
  } finally {
    page.stop();
  }
  page = startedAt("/look", TOLD, told, { answers });
  try {
    await until("Your look is drawn after a reload", () => page.step() === "look");
  } finally {
    page.stop();
  }
});

test("earlier access: a reload before the passkey is there tells them again, and Not now goes on", async () => {
  const told = fakeTold();
  let page = startedAt("/", TOLD, told);
  try {
    await until("the person is told", () => page.step() === "access-ended");
    page.press("passkey");
    await until("the name is asked for", () => page.step() === "start");
  } finally {
    page.stop();
  }
  page = startedAt("/", TOLD, told);
  try {
    await until("the person is told again", () => page.step() === "access-ended");
    page.press("passkey");
    await until("the name is asked for", () => page.step() === "start");
    page.press("not-now");
    await until("home follows", () => page.step() === "home");
    same([told.at, page.authorized], [AT, []], "the time kept, and calls about a passkey");
  } finally {
    page.stop();
  }
});

test("earlier access: where no passkey can be added, the person reads why and goes on", async () => {
  const cases: [string, Partial<Script>, string, string, string][] = [
    ["a browser without passkeys", { supported: false }, "unsupported", "continue", "Open this page in a current version of Safari or Chrome."],
    ["a browser that cannot do it here", { create: { kind: "unsupported" } }, "unsupported", "continue", "Open this page in a current version of Safari or Chrome."],
    ["a refusal", { registerFinish: refused(400, "attestation_rejected", "r-1") }, "problem", "not-now", "That passkey couldn't be saved. Try again."],
    ["too many tries", { registerBegin: refused(429, "rate_limited") }, "problem", "not-now", "Too many tries. Wait a little, then try again."],
    ["a check that could not be made", { registerBegin: refused(503, "session_check_unavailable", "r-2") }, "problem", "not-now", "Something went wrong on our side. Try again in a moment."],
    ["a passkey added from elsewhere meanwhile", { registerBegin: refused(403, "fresh_sign_in_required", "r-3") }, "start", "not-now", "Your account already has a passkey, so you can go on without another one."],
    ["no connection", { registerBegin: unreachable() }, "problem", "not-now", "Can't reach the sign-in service. Check your connection, then try again."],
  ];
  for (const [what, script, step, on, words] of cases) {
    const told = fakeTold();
    const page = startedAt("/look", TOLD, told, { script, answers: fakeOwnLook().answers });
    try {
      await until(`${what}: the person is told`, () => page.step() === "access-ended");
      page.press("passkey");
      await until(`${what}: the next step`, () => page.step() === "start" || page.step() === "unsupported");
      if (page.step() === "start") page.press("create");
      await until(`${what}: ${step} with the words`, () => page.step() === step && page.host.textContent!.includes(words));
      same(told.at, null, `${what}: kept before the person went on`);
      page.press(on);
      await until(`${what}: the page they came for`, () => page.step() === "look");
      same(page.signedOut(), 0, `${what}: signed out`);
    } finally {
      page.stop();
    }
  }
});

test("earlier access: a token that ran out on the way is renewed once", async () => {
  const page = startedAt("/", TOLD, fakeTold(), { script: { refresh: { ok: true, value: { ...TOLD, accessToken: "access-2" } } } });
  const { registerBegin } = page.ports.identity;
  page.ports.identity.registerBegin = (authorization, label) =>
    authorization === "Bearer access-1" ? (page.authorized.push(authorization), Promise.resolve(refused(401, "unauthenticated"))) : registerBegin(authorization, label);
  try {
    await until("the person is told", () => page.step() === "access-ended");
    page.press("passkey");
    await until("the name is asked for", () => page.step() === "start");
    page.press("create");
    await until("the passkey is added", () => page.step() === "added");
    same(page.authorized, ["Bearer access-1", "Bearer access-2", "Bearer access-2"], "what authorized it");
    same(page.ports.calls.filter((c) => c === "identity.refresh").length, 1, "renewals");
  } finally {
    page.stop();
  }
});

test("earlier access: a session that is over shows the signed-out screen, not a word about a link", async () => {
  const told = fakeTold();
  const page = startedAt("/", TOLD, told, { script: { registerBegin: refused(401, "session_revoked"), refresh: refused(401, "invalid_grant") } });
  try {
    await until("the person is told", () => page.step() === "access-ended");
    page.press("passkey");
    await until("the name is asked for", () => page.step() === "start");
    page.press("create");
    await until("the session is over", () => page.signedOut() === 1);
    await settled();
    same([page.host.childElementCount, told.at], [0, null], "what is drawn and kept");
  } finally {
    page.stop();
  }
});

test("earlier access: a session that ends while the browser asks closes its prompt and adds nothing", async () => {
  let closed = false;
  const page = startedAt("/", TOLD, fakeTold());
  page.ports.passkey.create = (_options, signal) =>
    new Promise((resolve) => signal.addEventListener("abort", () => ((closed = true), resolve({ kind: "credential", credential: { id: "late" } }))));
  try {
    await until("the person is told", () => page.step() === "access-ended");
    page.press("passkey");
    await until("the name is asked for", () => page.step() === "start");
    page.press("create");
    await until("the browser asks", () => page.step() === "waiting" && page.authorized.length === 1);
    await settled();
  } finally {
    page.stop();
  }
  await settled();
  same([closed, page.authorized.length], [true, 1], "the prompt closed, and calls about a passkey");
});

/** The person's session, and with whom it is somebody else's by the time it is renewed: they signed in in another tab. */
const MINE: Session = { ...TOLD, person: "person-a" };
const ANOTHERS: [string, Session, Session?][] = [
  ["somebody who was told nothing", { accessToken: "access-b", expiresIn: 900, person: "person-b" }],
  ["somebody whose own access ended at another time", { accessToken: "access-b", expiresIn: 900, person: "person-b", earlierAccessEndedAt: "2026-12-24T05:31:00Z" }],
  ["somebody whose own access ended in the same second", { accessToken: "access-b", expiresIn: 900, person: "person-b", earlierAccessEndedAt: AT }],
  ["somebody, where the tokens name nobody", { accessToken: "access-b", expiresIn: 900 }, TOLD],
];

/** The API whose read of the screen's view meets a token that ran out: it renews as the real one does, and answers with the new one. */
function renewsAtTheViewOf(screen: string): SignedInDeps["api"] {
  const api = fakeApi(HOME);
  return (_token, renew) => ({
    query: (name) => api.query(name),
    call: async (name, args) => {
      if (name === "interfaceViewRead" && args?.["screen"] === screen && !(await renew()).ok) return { kind: "unreachable" };
      return api.call(name, args);
    },
  });
}

/** When the person's token turns out to have run out, and the call or the screen that meets it. */
const TIMINGS: [string, "told" | "view" | "begin" | "finish"][] = [
  ["while they are told", "told"],
  ["at the view of the passkey's screen", "view"],
  ["before the first call about the passkey", "begin"],
  ["while the browser asks for the passkey", "finish"],
];
for (const [when, at] of TIMINGS) {
  test(`earlier access: a session that has become somebody else's ${when} ends the page, adds nothing to it and leaves it to them`, async () => {
    for (const [who, theirs, mine = MINE] of ANOTHERS) {
      const told = fakeTold();
      const screen = at === "told" ? "os/home" : at === "view" ? "identity/add-passkey" : undefined;
      const page = startedAt("/", mine, told, { script: { refresh: { ok: true, value: theirs } }, ...(screen ? { deps: { api: renewsAtTheViewOf(screen) } } : {}) });
      const { identity } = page.ports;
      const { registerBegin, registerFinish } = identity;
      const ranOut = (authorization: string) => (page.authorized.push(authorization), Promise.resolve(refused<never>(401, "session_revoked")));
      identity.registerBegin = (authorization, label) => (at === "begin" && authorization === "Bearer access-1" ? ranOut(authorization) : registerBegin(authorization, label));
      identity.registerFinish = (authorization, ...rest) => (at === "finish" && authorization === "Bearer access-1" ? ranOut(authorization) : registerFinish(authorization, ...rest));
      try {
        if (at !== "told") {
          await until(`${who}: the person is told`, () => page.step() === "access-ended");
          page.press("passkey");
        }
        if (at === "begin" || at === "finish") {
          await until(`${who}: the name is asked for`, () => page.step() === "start");
          page.press("create");
        }
        await until(`${who}: the signed-out screen`, () => page.signedOut() === 1);
        await settled();
        same(page.authorized, { told: [], view: [], begin: ["Bearer access-1"], finish: ["Bearer access-1", "Bearer access-1"] }[at], `${who}: what the calls about a passkey were sent with`);
        same(page.ports.calls.filter((c) => c === "passkey.create").length, at === "finish" ? 1 : 0, `${who}: times the browser asked`);
        same(page.ports.calls.filter((c) => c === "identity.logout"), [], `${who}: they were signed out`);
        same([page.host.childElementCount, told.at], [0, null], `${who}: what is drawn and kept`);
      } finally {
        page.stop();
      }
    }
  });
}

test("earlier access: the person's own renewed session goes on, and once they have gone on, any does as before", async () => {
  const told = fakeTold();
  const page = startedAt("/", MINE, told, { script: { refresh: { ok: true, value: { ...MINE, accessToken: "access-2" } } }, deps: { api: renewsAtTheViewOf("identity/add-passkey") } });
  try {
    await until("the person is told", () => page.step() === "access-ended");
    page.press("passkey");
    await until("the name is asked for", () => page.step() === "start");
    page.press("create");
    await until("the passkey is added", () => page.step() === "added");
    same([page.authorized, page.signedOut()], [["Bearer access-2", "Bearer access-2"], 0], "what authorized it, and times signed out");
  } finally {
    page.stop();
  }
  const later = startedAt("/", MINE, fakeTold(AT), { script: { refresh: { ok: true, value: ANOTHERS[0]![1] } }, deps: { api: renewsAtTheViewOf("os/home") } });
  try {
    await until("home is drawn", () => later.step() === "home");
    same([later.ports.calls.filter((c) => c === "identity.refresh").length, later.signedOut()], [1, 0], "renewals, and times signed out");
  } finally {
    later.stop();
  }
});

test("earlier access: the person who signed in again themselves, in another tab, gets the passkey on their own account and goes on", async () => {
  // That sign-in ended nothing, so the new session names the same person and no time.
  const again: Session = { accessToken: "access-2", expiresIn: 900, person: "person-a" };
  for (const [when, screen] of [["while they are told", "os/home"], ["at the view of the passkey's screen", "identity/add-passkey"]]) {
    const told = fakeTold();
    const page = startedAt("/screens", MINE, told, { script: { refresh: { ok: true, value: again } }, deps: { api: renewsAtTheViewOf(screen!) } });
    try {
      await until(`${when}: the person is told`, () => page.step() === "access-ended");
      page.press("passkey");
      await until(`${when}: the name is asked for`, () => page.step() === "start");
      page.press("create");
      await until(`${when}: the passkey is added`, () => page.step() === "added");
      same([page.authorized, page.signedOut()], [["Bearer access-2", "Bearer access-2"], 0], `${when}: what authorized it, and times signed out`);
      page.goOn();
      await until(`${when}: the page they came for`, () => !["added", "access-ended", "home", undefined].includes(page.step()));
      same(page.moves, [], `${when}: the address moved`);
      same(told.at, AT, `${when}: the time kept`);
    } finally {
      page.stop();
    }
  }
});

test("earlier access: a page that was given no passkeys offers only to go on", async () => {
  const page = startedAt("/", TOLD, fakeTold(), { deps: { passkey: undefined } });
  try {
    await until("the person is told", () => page.step() === "access-ended");
    same(page.says().slice(2), ["Continue"], "the actions");
    page.goOn();
    await until("home follows", () => page.step() === "home");
  } finally {
    page.stop();
  }
});

test("earlier access: a browser that keeps nothing still tells it and goes on", async () => {
  const refusing: ToldKeep = {
    read() {
      throw new Error("no storage");
    },
    write() {
      throw new Error("no storage");
    },
  };
  let errors = 0;
  const seen = (e: ErrorEvent) => {
    errors++;
    e.preventDefault();
  };
  window.addEventListener("error", seen);
  try {
    for (const told of [refusing, undefined]) {
      const page = startedAt("/", TOLD, told);
      try {
        await until("the person is told", () => page.step() === "access-ended");
        page.goOn();
        await until("home is drawn", () => page.step() === "home");
      } finally {
        page.stop();
      }
    }
    same(errors, 0, "errors reported");
  } finally {
    window.removeEventListener("error", seen);
  }
});

test("earlier access: it is told in the instance's view, and in the page's own when that lacks the step or cannot be read", async () => {
  const old = structuredClone((builtinViews as Record<string, { contents: { steps: { id: string }[] } }>)["os/home"]!);
  old.contents.steps = old.contents.steps.filter((s) => s.id !== "access-ended");
  const branded = { ...structuredClone((builtinViews as Record<string, object>)["os/home"]!), brand: { name: "Example Brand" } };
  const cases: [string, ApiAnswer, string][] = [
    ["the instance's view", rows(branded), "Example Brand"],
    ["an older view", rows({ ...old, brand: { name: "Example Brand" } }), "MemQL OS"],
    ["no view", { kind: "failed", reference: "" }, "MemQL OS"],
  ];
  for (const [what, view, brand] of cases) {
    const page = startedAt("/", TOLD, fakeTold(), { answers: { interfaceViewRead: view } });
    try {
      await until(`the person is told with ${what}`, () => page.step() === "access-ended");
      ok(role(page.host, "brand")?.textContent?.includes(brand), `the brand with ${what}: ${role(page.host, "brand")?.textContent}`);
      page.goOn();
      await until(`home is drawn with ${what}`, () => page.step() === "home");
    } finally {
      page.stop();
    }
  }
});

test("earlier access: while its view is read, Loading is shown, and a page that has stopped tells nothing", async () => {
  const told = fakeTold();
  const page = startedAt("/", TOLD, told, { answers: { interfaceViewRead: () => new Promise(() => {}) } });
  try {
    await settled();
    page.ports.clock.advance(LOADING_DELAY_MS);
    await until("Loading is drawn", () => page.step() === "loading");
  } finally {
    page.stop();
  }
  await settled();
  same([told.at, page.step()], [null, undefined], "what is kept and drawn after the page stopped");
});

test("earlier access: a renewed session of the page does not interrupt it", async () => {
  const told = fakeTold();
  let renew: (() => Promise<unknown>) | undefined;
  const ports = fakePorts({ refresh: { ok: true, value: TOLD } });
  const page = startedAt("/", SESSION, told, {
    deps: {
      identity: ports.identity,
      api: (_token, again) => {
        renew = again;
        return fakeApi(HOME);
      },
    },
  });
  try {
    await until("home is drawn", () => page.step() === "home");
    await renew!();
    await settled();
    same([page.step(), told.at], ["home", null], "the step and what is kept after the session was renewed");
  } finally {
    page.stop();
  }
});

test("earlier access: the browser keeps the time under one name, and nothing else", () => {
  window.localStorage.removeItem(TOLD_KEY);
  const before = [Object.keys(window.localStorage).sort(), Object.keys(window.sessionStorage).sort(), document.cookie];
  const told = browserTold();
  try {
    same(told.read(), null, "before");
    told.write(AT);
    same([browserTold().read(), window.localStorage.getItem(TOLD_KEY)], [AT, AT], "after");
    same(Object.keys(window.localStorage).sort(), [...(before[0] as string[]), TOLD_KEY].sort(), "the keys in localStorage");
    same([Object.keys(window.sessionStorage).sort(), document.cookie], before.slice(1), "sessionStorage and the cookies");
  } finally {
    window.localStorage.removeItem(TOLD_KEY);
  }
});
