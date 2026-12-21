// What a signed-in person sees: the page started as the window would start it,
// signed in with fake ports, then home or the way into a sandbox, each drawn
// from the view the API reads or from the page's own.
import { test, ok, same } from "./harness";
import { LOOK_NAMES, SESSION, fakeApi, fakeOwnLook, fakePorts, fakeScreens, later, refused, rows, settled, unreachable, type ApiAnswer } from "./fakes";
import { drawnWhenSkinSettles, lookOf, menuItem, own, primaries, role, stage, unstage } from "./fixtures";
import type { ApiOutcome, ApiPort, Result, Session } from "../src/ports";
import { plain } from "../src/draw/plain/plain";
import { PAUSE_MS } from "../src/flow/gate";
import { LOADING_DELAY_MS } from "../src/shell";
import { VIEW_TIMEOUT_MS } from "../src/http/views";
import type { WayToDraw } from "../src/draw/way";
import { httpApi } from "../src/http/api";
import { startPage, type PageAddress } from "../src/entry";
import { startSignedIn, type SignedInDeps } from "../src/signedin";
import type { WelcomePort } from "../src/firstvisit";
import builtinViews from "../src/builtin/views.json";
import * as generated from "../src/flow/generated";

const OWN = "os.example.test";
const NO_SESSION = refused<Session>(401, "invalid_grant");
const USER = rows({ displayName: "Instance Owner", role: "owner" });
const ACCOUNTS = rows({ accounts: [{ accountId: "self", name: "Example Organization", primary: true, role: "owner" }], sessionAccountId: "self" });

/** The built-in view of the screen with another brand name, as the API would answer it. */
function viewNamed(screen: string, name: string, as = screen): ApiAnswer {
  const v = JSON.parse(JSON.stringify((builtinViews as Record<string, unknown>)[screen])) as Record<string, unknown>;
  v.brand = { name };
  (v.contents as Record<string, unknown>).screen = as;
  v.screen = as;
  (v.arrangement as Record<string, unknown>).screen = as;
  return rows(v);
}

/** An address at the path and hash, whose replace is listed in the log. */
function addressAt(pathname: string, hash: string, log: string[]): PageAddress {
  const address: PageAddress = {
    pathname,
    hash,
    replace(path) {
      log.push(`replace ${path}`);
      address.pathname = path;
      address.hash = "";
    },
  };
  return address;
}

/**
 * The window's own address, as the page's is: read from the browser and
 * changed in its history, starting at the path and its query.
 */
function windowAt(path: string, log: string[]): PageAddress {
  history.replaceState(null, "", path);
  return {
    get pathname() {
      return location.pathname;
    },
    get search() {
      return location.search;
    },
    get hash() {
      return location.hash;
    },
    replace(to) {
      log.push(`replace ${to}`);
      history.replaceState(null, "", to);
    },
  };
}

async function until(what: string, holds: () => boolean): Promise<void> {
  for (let i = 0; i < 200; i++) {
    if (holds()) return;
    await settled();
  }
  throw new Error(`never: ${what}`);
}

/**
 * Starts the page at the path and hash, with fake ports whose refreshes answer
 * in turn (and then with no session), views before sign-in that cannot be
 * read, and the API the test makes. With welcome, the page has the welcome's
 * loads before sign-in and after it, as the page's entry gives them.
 */
function pageAt(
  pathname: string,
  hash: string,
  refreshes: Result<Session>[],
  api: SignedInDeps["api"],
  o: { ownership?: SignedInDeps["identity"]["ownership"]; before?: (screen: string) => Result<unknown>; way?: WayToDraw; lookNames?: SignedInDeps["lookNames"]; loadGenerated?: SignedInDeps["loadGenerated"]; loadWorkspace?:SignedInDeps["loadWorkspace"]; loadBundle?: SignedInDeps["loadBundle"]; own?: boolean; welcome?: WelcomePort } = {},
) {
  const log: string[] = [];
  // With own, the page has the window's address, starting at the path.
  const address = o.own ? windowAt(pathname, log) : addressAt(pathname, hash, log);
  const ports = fakePorts();
  if (o.ownership) ports.identity.ownership=o.ownership;
  const answers = [...refreshes];
  ports.identity.refresh = () => {
    ports.calls.push("identity.refresh");
    return Promise.resolve(answers.shift() ?? NO_SESSION);
  };
  const reads: string[] = [];
  const left: string[] = [];
  const host = stage(1280);
  let inner: { stop(): void } | undefined;
  const deps: SignedInDeps = {
    identity: ports.identity,
    passkey: ports.passkey,
    api,
    way: o.way ?? plain,
    clock: ports.clock,
    ownHost: OWN,
    loadGenerated: o.loadGenerated,
    loadWorkspace:o.loadWorkspace,
    loadBundle: o.loadBundle,
    leave: (a) => left.push(a),
    lookNames: o.lookNames ?? (() => Promise.resolve(LOOK_NAMES.map((l) => ({ ...l })))),
    welcome: o.welcome,
  };
  const starting = startPage(
    host,
    address,
    () => Promise.resolve({ identity: "", api: "" }),
    () => ({ ...ports, views: { read: (screen) => (reads.push(screen), Promise.resolve(o.before ? o.before(screen) : unreachable())) }, way: plain, welcome: o.welcome }),
    { signedIn: (session, signOut, place, seen) => (inner = startSignedIn(host, place, session, signOut, deps, seen)) },
  );
  return {
    host,
    address,
    log,
    ports,
    reads,
    left,
    async stop() {
      (await starting).stop();
      inner?.stop();
      unstage();
    },
  };
}

const factsText = (host: HTMLElement) => role(host, "facts")?.textContent ?? "";

/**
 * The answers of an instance's screens, where the view the page reads for its
 * own screens (with no look) answers as given, and a preview's view (in a
 * look) as the instance does.
 */
function screensAnswers(instance: ReturnType<typeof fakeScreens>, own: (args: Record<string, string | number>) => ApiOutcome): Record<string, ApiAnswer> {
  const previews = instance.answers["interfaceViewRead"] as (args: Record<string, string | number>) => ApiOutcome;
  return { ...instance.answers, interfaceViewRead: (args) => (args["look"] === undefined ? own(args) : previews(args)) };
}

test("signing in on / shows home", async () => {
  const api = fakeApi({ ...screensAnswers(fakeScreens(), () => ({ kind: "failed", reference: "" })), currentUser: USER, myAccounts: ACCOUNTS });
  const page = pageAt("/", "", [NO_SESSION, { ok: true, value: SESSION }], () => api);
  try {
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    primaries(page.host)[0]!.click();
    await until("home is drawn", () => page.host.dataset.step === "home");
    for (const fact of ["Instance Owner", "Example Organization", "Owner"]) {
      ok(factsText(page.host).includes(fact), `the facts lack ${fact}: ${factsText(page.host)}`);
    }
    ok(api.calls.includes('builtin interfaceViewRead(accountId: "self", screen: "os/home")'), `the view read: ${api.calls}`);
    same(page.address.pathname, "/", "the address");
    ok(!own(page.host, '[data-action="screens"], [data-action="sign-out"]').length, "Home still has Screens or Sign out of its own");

    // The gallery is in the person's menu, beside Appearance.
    menuItem(page.host, "Screens")!.click();
    await until("the address is /screens", () => page.address.pathname === "/screens");
    await until("the Screens page is drawn", () => page.host.dataset.step === "manage");

    own<HTMLButtonElement>(page.host, '[data-action="sign-out"]')[0]!.click();
    await until("the signed-out screen is drawn", () => role(page.host, "title")?.textContent === "You're signed out");
    same(page.address.pathname, "/signed-out", "the address after signing out");
    same(page.ports.calls.filter((c) => c === "identity.logout").length, 1, "logouts");
    same(page.left, [], "pages left for");
  } finally {
    await page.stop();
  }
});

test("signing in on /sandbox with a link goes on to the sandbox", async () => {
  const site = "b".repeat(64);
  const challenge = "c".repeat(64);
  const ticket = "d".repeat(64);
  const host = "test--demo.example.test";
  const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS, siteSandboxAuthorizeBrowser: rows({ ticket }) });
  const page = pageAt("/sandbox", "#" + new URLSearchParams({ site, host, challenge }), [NO_SESSION, { ok: true, value: SESSION }], () => api);
  try {
    same(page.address.hash, "", "the hash at once");
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    primaries(page.host)[0]!.click();
    await until("the page leaves", () => page.left.length > 0);
    same(page.left, [`https://${host}/_memql/sandbox/enter#ticket=${ticket}`], "the address left for");
    ok(
      api.calls.includes(`builtin siteSandboxAuthorizeBrowser(siteId: "${site}", hostname: "${host}", challenge: "${challenge}")`),
      `the ticket asked for: ${api.calls}`,
    );
    same([page.address.pathname, page.address.hash], ["/sandbox", ""], "the address");
    ok(!document.title.includes(ticket) && !document.title.includes(challenge), "the title holds a secret");
  } finally {
    await page.stop();
  }
});

test("a signed-in screen falls back to its built-in view when the read fails", async () => {
  const cases: [string, ApiAnswer, string][] = [
    ["a refusal", { kind: "refused", code: "PermissionDenied", reference: "ERR-1" }, "MemQL OS"],
    ["no rows", rows(), "MemQL OS"],
    ["a view of another screen", viewNamed("os/sandbox", "Another Brand"), "MemQL OS"],
    ["a view that is not one", rows({ format: 2 }), "MemQL OS"],
    ["the view", viewNamed("os/home", "Example Brand"), "Example Brand"],
  ];
  for (const [what, view, brand] of cases) {
    const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS, interfaceViewRead: view });
    const page = pageAt("/", "", [{ ok: true, value: SESSION }], () => api);
    try {
      await until(`home is drawn for ${what}`, () => page.host.dataset.step === "home");
      same(role(page.host, "title")?.textContent, "You're signed in", `the title for ${what}`);
      same(role(page.host, "brand")?.textContent?.includes(brand), true, `the brand for ${what}`);
    } finally {
      await page.stop();
    }
  }
});

test("two tabs: a session ended elsewhere shows the signed-out screen, once", async () => {
  // The API refuses every token, and the sign-in node continues no session:
  // another tab signed out.
  const refusing: typeof fetch = () =>
    Promise.resolve(new Response(JSON.stringify({ code: "session_revoked", error_id: "ERR-1" }), { status: 401 }));
  const ports: ApiPort[] = [];
  const page = pageAt("/", "", [{ ok: true, value: SESSION }], (token, renew) => {
    const port = httpApi("https://api.example.test", token, renew, { fetch: refusing });
    ports.push(port);
    return port;
  });
  try {
    await until("the signed-out screen is drawn", () => role(page.host, "title")?.textContent === "You're signed out");
    for (let i = 0; i < 20; i++) await settled();
    same(page.address.pathname, "/signed-out", "the address");
    same(page.ports.calls.filter((c) => c === "identity.logout").length, 1, "logouts");
    same(page.reads.filter((r) => r === "identity/signed-out").length, 1, "the signed-out screen's reads");
    same(role(page.host, "title")?.textContent, "You're signed out", "the screen at the end");
    ok(ports.length > 0, "no API port was made");
  } finally {
    await page.stop();
  }
});

test("the page's title names the step and the brand", async () => {
  const answers: ApiAnswer[] = [{ kind: "unreachable" }, USER];
  const api = fakeApi({ currentUser: () => answers.shift() as never, myAccounts: ACCOUNTS, interfaceViewRead: viewNamed("os/home", "Example Brand") });
  const page = pageAt("/", "", [NO_SESSION, { ok: true, value: SESSION }], () => api);
  try {
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(document.title, "Sign in · MemQL OS", "the sign-in screen's title");
    primaries(page.host)[0]!.click();
    await until("home's problem is drawn", () => page.host.dataset.step === "problem");
    same(document.title, "That didn't work · Example Brand", "the problem's title");
    page.ports.clock.advance(PAUSE_MS);
    primaries(page.host)[0]!.click();
    await until("home is drawn", () => page.host.dataset.step === "home");
    same(document.title, "You're signed in · Example Brand", "home's title");
  } finally {
    await page.stop();
  }
});

test("signing in on /screens lands on the Screens page", async () => {
  const api = fakeApi({ ...screensAnswers(fakeScreens(), () => ({ kind: "failed", reference: "" })), currentUser: USER, myAccounts: ACCOUNTS });
  const page = pageAt("/screens", "", [NO_SESSION, { ok: true, value: SESSION }], () => api);
  try {
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    primaries(page.host)[0]!.click();
    await until("the Screens page is drawn", () => page.host.dataset.step === "manage");
    same(page.address.pathname, "/screens", "the address");
    same(document.title, "Screens · MemQL OS", "the title");
    ok(api.calls.includes('builtin interfaceViewRead(accountId: "self", screen: "os/screens")'), `the page's view read: ${api.calls}`);
    same(own(page.host, "li[data-item]").length, 3, "the versions drawn");

    page.ports.clock.advance(PAUSE_MS);
    own<HTMLButtonElement>(page.host, '[data-action="home"]')[0]!.click();
    await until("home is drawn", () => page.host.dataset.step === "home");
    same(page.address.pathname, "/", "the address after Home");
  } finally {
    await page.stop();
  }
});

test("the Screens page names its looks by its words and never asks for the looks' names", async () => {
  const api = fakeApi({ ...screensAnswers(fakeScreens(), () => ({ kind: "failed", reference: "" })), currentUser: USER, myAccounts: ACCOUNTS });
  let asked = 0;
  // Names that never arrive: a page waiting on them would never draw.
  const page = pageAt("/screens", "", [{ ok: true, value: SESSION }], () => api, { lookNames: () => (asked++, new Promise(() => {})) });
  try {
    await until("the Screens page is drawn", () => page.host.dataset.step === "manage");
    same(
      own<HTMLInputElement>(page.host, 'input[name="look"]').map((r) => r.labels?.[0]?.textContent?.trim()),
      ["Quiet", "Paper"],
      "the looks' labels",
    );
    same(asked, 0, "the looks' names asked for");
  } finally {
    await page.stop();
  }
});

test("Use this look draws the Screens page again in the new look, where the person was", async () => {
  const instance = fakeScreens();
  const brand = () => (instance.look() === "paper" ? "Paper Brand" : "Quiet Brand");
  const api = fakeApi({
    ...screensAnswers(instance, () => viewNamed("os/screens", brand()) as ApiOutcome),
    currentUser: USER,
    myAccounts: ACCOUNTS,
  });
  const page = pageAt("/screens", "", [{ ok: true, value: SESSION }], () => api);
  try {
    await until("the Screens page is drawn", () => page.host.dataset.step === "manage");
    ok(role(page.host, "brand")?.textContent?.includes("Quiet Brand"), "the brand before");
    page.ports.clock.advance(PAUSE_MS);
    own<HTMLInputElement>(page.host, 'input[name="look"][value="paper"]')[0]!.click();
    await until("the look is read", () => api.calls.some((c) => c.includes('look: "paper"')));
    await settled();
    page.ports.clock.advance(PAUSE_MS);
    const use = own<HTMLButtonElement>(page.host, '[data-action="use-look"]')[0]!;
    use.focus();
    use.click();
    await until("the page is drawn in the new look", () => !!role(page.host, "brand")?.textContent?.includes("Paper Brand"));
    same(instance.look(), "paper", "the look saved");
    same(api.calls.filter((c) => c === 'builtin interfaceViewRead(accountId: "self", screen: "os/screens")').length, 2, "the page's view reads");
    same(page.host.dataset.step, "manage", "the step");
    same(role(page.host, "notices")?.textContent, "Saved.", "the notice");
    same(own<HTMLInputElement>(page.host, 'input[name="look"]:checked')[0]?.value, "paper", "the look chosen");
    same(own(page.host, "li[data-item]").length, 3, "the versions drawn");
    const focused = document.activeElement as HTMLElement | null;
    same(focused?.dataset.action, "use-look", "the control with the focus");
    ok(focused && own(page.host, "[data-action]").includes(focused), "the focus is not on the page's own control");
    same(document.title, "Screens · Paper Brand", "the title");
  } finally {
    await page.stop();
  }
});

/** The sign-in screen's view before sign-in, in the brand the person sees first. */
function seenBefore(screen: string): Result<unknown> {
  const answer = viewNamed(screen, "Seen Brand") as { kind: "rows"; rows: unknown[] };
  return { ok: true, value: answer.rows[0] };
}

/** The view of home in the brand, laid out in the frame top with its column centred, as the API would answer it; the page's own has its column at the start. */
function homeOnTop(name: string): ApiOutcome {
  const answer = viewNamed("os/home", name) as { kind: "rows"; rows: Record<string, unknown>[] };
  const arrangement = answer.rows[0]!["arrangement"] as Record<string, unknown>;
  const main = (arrangement["regions"] as Record<string, string[]>)["main"]!;
  arrangement["frame"] = "top";
  arrangement["regions"] = { bar: ["brand"], main: main.filter((r) => r !== "brand") };
  (arrangement["options"] as Record<string, string>)["align"] = "center";
  return answer;
}

/** plain, with each mount it is asked for listed: the screen, the brand and the step. */
function counted(): { way: WayToDraw; mounts: string[] } {
  const mounts: string[] = [];
  const way: WayToDraw = {
    ...plain,
    mount(host, view, state, act, options) {
      mounts.push(`${view.screen} ${view.brand.name} ${state.step}`);
      return plain.mount(host, view, state, act, options);
    },
  };
  return { way, mounts };
}

/** Starts the page on /, signs in on its sign-in screen in the brand Seen Brand, and waits for the view's read. */
async function signedInWaiting(answers: Record<string, ApiAnswer>) {
  const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS, ...answers });
  const drawing = counted();
  const page = pageAt("/", "", [NO_SESSION, { ok: true, value: SESSION }], () => api, { before: seenBefore, way: drawing.way });
  await until("sign-in is drawn", () => page.host.dataset.step === "start");
  same(document.title, "Sign in · Seen Brand", "the sign-in screen's title");
  primaries(page.host)[0]!.click();
  await until("the view is asked for", () => api.calls.some((c) => c.startsWith("builtin interfaceViewRead")));
  await settled();
  same(page.host.childElementCount, 0, "elements drawn before the moment has passed");
  return { api, page, mounts: drawing.mounts };
}

test("a view that comes after a moment draws the screen, with Loading in the brand last seen until then", async () => {
  const slow = later<ApiOutcome>();
  const { page, mounts } = await signedInWaiting({ interfaceViewRead: () => slow.call() });
  try {
    page.ports.clock.advance(LOADING_DELAY_MS);
    await until("Loading is drawn", () => page.host.dataset.step === "loading");
    ok(role(page.host, "brand")?.textContent?.includes("Seen Brand"), `the brand while loading: ${role(page.host, "brand")?.textContent}`);
    same(document.title, "Loading · Seen Brand", "the title while loading");
    same(own(page.host, "button").length, 0, "controls while loading");
    page.ports.clock.advance(500);
    await settled();
    same(page.host.dataset.step, "loading", "the step before the view comes");
    slow.answer(homeOnTop("Example Brand"));
    await until("home is drawn", () => page.host.dataset.step === "home");
    ok(role(page.host, "brand")?.textContent?.includes("Example Brand"), "the brand of the view read");
    same([page.host.dataset.frame, page.host.dataset.align], ["top", "center"], "the arrangement of the view read");
    same(document.title, "You're signed in · Example Brand", "the title");
    page.ports.clock.advance(VIEW_TIMEOUT_MS);
    await settled();
    same(mounts, ["os/home Seen Brand loading", "os/home Example Brand home"], "the mounts: Loading, then the screen once");
  } finally {
    await page.stop();
  }
});

test("a view read that fails after two seconds leaves the page's own view in the brand last seen", async () => {
  const slow = later<ApiOutcome>();
  const { page, mounts } = await signedInWaiting({ interfaceViewRead: () => slow.call() });
  try {
    page.ports.clock.advance(2000);
    await until("Loading is drawn", () => page.host.dataset.step === "loading");
    slow.answer({ kind: "failed", reference: "ERR-1" });
    await until("home is drawn", () => page.host.dataset.step === "home");
    ok(role(page.host, "brand")?.textContent?.includes("Seen Brand"), "the brand last seen");
    same(page.host.dataset.frame, "center", "the page's own arrangement");
    same(document.title, "You're signed in · Seen Brand", "the title");
    same(mounts, ["os/home Seen Brand loading", "os/home Seen Brand home"], "the mounts");
  } finally {
    await page.stop();
  }
});

test("a view read that never answers ends with the page's own view at its time limit", async () => {
  const slow = later<ApiOutcome>();
  const { page, mounts } = await signedInWaiting({ interfaceViewRead: () => slow.call() });
  try {
    page.ports.clock.advance(VIEW_TIMEOUT_MS - 1);
    await settled();
    same(page.host.dataset.step, "loading", "the step before the time limit");
    page.ports.clock.advance(1);
    await until("home is drawn", () => page.host.dataset.step === "home");
    ok(role(page.host, "brand")?.textContent?.includes("Seen Brand"), "the brand last seen");
    slow.answer(homeOnTop("Example Brand"));
    for (let i = 0; i < 5; i++) await settled();
    ok(role(page.host, "brand")?.textContent?.includes("Seen Brand"), "the brand once the late view comes");
    same([page.host.dataset.frame, page.host.dataset.align], ["center", "start"], "the arrangement once the late view comes");
    same(mounts, ["os/home Seen Brand loading", "os/home Seen Brand home"], "the mounts");
  } finally {
    await page.stop();
  }
});

test("a session that ends while the view is awaited signs out once", async () => {
  const slow = later<ApiOutcome>();
  const user = later<ApiOutcome>();
  const { page } = await signedInWaiting({ interfaceViewRead: () => slow.call(), currentUser: () => user.call() });
  try {
    page.ports.clock.advance(LOADING_DELAY_MS);
    await until("Loading is drawn", () => page.host.dataset.step === "loading");
    user.answer({ kind: "signedOut" });
    await until("the signed-out screen is drawn", () => role(page.host, "title")?.textContent === "You're signed out");
    slow.answer({ kind: "signedOut" });
    for (let i = 0; i < 10; i++) await settled();
    page.ports.clock.advance(VIEW_TIMEOUT_MS);
    await settled();
    same(page.ports.calls.filter((c) => c === "identity.logout").length, 1, "logouts");
    same(page.reads.filter((r) => r === "identity/signed-out").length, 1, "the signed-out screen's reads");
    same(role(page.host, "title")?.textContent, "You're signed out", "the screen at the end");
  } finally {
    await page.stop();
  }
});

test("the signed-in part forgets the token when it stops", async () => {
  const tokens: (() => string | undefined)[] = [];
  const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS });
  const page = pageAt("/", "", [{ ok: true, value: SESSION }], (token) => (tokens.push(token), api));
  try {
    await until("home is drawn", () => page.host.dataset.step === "home");
    ok(tokens.length > 0, "no API port was made");
    same(tokens.map((t) => t()), tokens.map(() => SESSION.accessToken), "the tokens while signed in");
    menuItem(page.host, "Sign out")!.click();
    await until("the signed-out screen is drawn", () => role(page.host, "title")?.textContent === "You're signed out");
    same(tokens.map((t) => t()), tokens.map(() => undefined), "the tokens after signing out");
  } finally {
    await page.stop();
  }
});

/** Counts the errors reported and the rejections nobody listened to, keeping both out of the console. */
function unheard(): { errors(): number; rejections(): number; stop(): void } {
  let errors = 0;
  let rejections = 0;
  const error = (e: ErrorEvent) => (errors++, e.preventDefault());
  const rejection = (e: PromiseRejectionEvent) => (rejections++, e.preventDefault());
  window.addEventListener("error", error);
  window.addEventListener("unhandledrejection", rejection);
  return {
    errors: () => errors,
    rejections: () => rejections,
    stop() {
      window.removeEventListener("error", error);
      window.removeEventListener("unhandledrejection", rejection);
    },
  };
}

test("a drawing or a sign-out that fails is reported, not left to reject", async () => {
  const seen = unheard();
  try {
    const breaking: WayToDraw = {
      ...plain,
      mount() {
        throw new Error("the way cannot draw");
      },
    };
    const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS });
    const page = pageAt("/", "", [{ ok: true, value: SESSION }], () => api, { way: breaking });
    try {
      await until("the drawing's failure is reported", () => seen.errors() === 1);
      await new Promise((resolve) => setTimeout(resolve, 50));
      same([seen.errors(), seen.rejections()], [1, 0], "errors and lone rejections after a drawing fails");
    } finally {
      await page.stop();
    }

    const host = stage(1280);
    const place = { pathname: "/", hash: "", replace: () => {} };
    const ended = fakeApi({ currentUser: { kind: "signedOut" }, myAccounts: { kind: "signedOut" } });
    const ports = fakePorts();
    ports.identity.logout = () => Promise.reject(new Error("the sign-in node's port broke"));
    const inner = startSignedIn(host, place, SESSION, () => {
      throw new Error("the shell could not show the signed-out screen");
    }, {
      identity: ports.identity,
      api: () => ended,
      way: plain,
      clock: ports.clock,
      ownHost: OWN,
      leave: () => {},
    });
    try {
      await until("the sign-out's failures are reported", () => seen.errors() === 3);
      await new Promise((resolve) => setTimeout(resolve, 50));
      same([seen.errors(), seen.rejections()], [3, 0], "errors and lone rejections after a sign-out fails");
    } finally {
      inner.stop();
      unstage();
    }
  } finally {
    seen.stop();
  }
});

/** The words of the notice on the screen's step, as the page's own view has them. */
function noticeText(screen: string, step: string, id: string): string {
  const contents = (builtinViews as Record<string, { contents: { steps: { id: string; notices?: { id: string; text: string }[] }[] } }>)[screen]!.contents;
  return contents.steps.find((s) => s.id === step)!.notices!.find((n) => n.id === id)!.text;
}

const noticeOn = (host: HTMLElement) => role(host, "notices")?.querySelector("p")?.textContent ?? "";
const logouts = (page: { ports: { calls: string[] } }) => page.ports.calls.filter((c) => c === "identity.logout").length;
const refreshes = (page: { ports: { calls: string[] } }) => page.ports.calls.filter((c) => c === "identity.refresh").length;

/** The sign-in node's logout answers each call in turn, as listed. */
function logoutAnswers(page: { ports: ReturnType<typeof fakePorts> }, ...answers: (Result<null> | Promise<Result<null>>)[]) {
  page.ports.identity.logout = () => {
    page.ports.calls.push("identity.logout");
    return Promise.resolve(answers.shift() ?? { ok: true, value: null });
  };
}

/**
 * A fetch for the API that answers home's calls as an instance would, and
 * 401 to a token refuses names; every token sent is listed in sent.
 */
function homeFetch(refuses: (token: string) => boolean, sent: string[]): typeof fetch {
  return (_input, init) => {
    const token = (new Headers(init?.headers).get("Authorization") ?? "").replace(/^Bearer /, "");
    sent.push(token);
    if (refuses(token)) return Promise.resolve(new Response(JSON.stringify({ code: "unauthenticated" }), { status: 401 }));
    const query = (JSON.parse(String(init?.body)) as { query: string }).query;
    const data =
      query === "query currentUser()"
        ? [{ displayName: "Instance Owner", role: "owner" }]
        : query === "builtin myAccounts()"
          ? [{ myAccounts: { payload: (ACCOUNTS as { rows: unknown[] }).rows[0] } }]
          : undefined;
    return Promise.resolve(new Response(JSON.stringify({ result: data ? { data } : {} }), { status: 200 }));
  };
}

const API_BASE = "https://api.example.test";

test("a sign-out the sign-in node confirms shows the signed-out screen once and leaves no token", async () => {
  const tokens: (() => string | undefined)[] = [];
  const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS });
  const page = pageAt("/", "", [{ ok: true, value: SESSION }], (token) => (tokens.push(token), api));
  try {
    await until("home is drawn", () => page.host.dataset.step === "home");
    menuItem(page.host, "Sign out")!.click();
    await until("the signed-out screen is drawn", () => role(page.host, "title")?.textContent === "You're signed out");
    for (let i = 0; i < 10; i++) await settled();
    same(logouts(page), 1, "logouts");
    same(page.reads.filter((r) => r === "identity/signed-out").length, 1, "the signed-out screen's reads");
    same(page.address.pathname, "/signed-out", "the address");
    ok(tokens.every((t) => t() === undefined), "the page holds a token after signing out");
  } finally {
    await page.stop();
  }
});

test("a sign-out the sign-in node cannot be reached for leaves the person on home, signed in", async () => {
  const sent: string[] = [];
  const page = pageAt("/", "", [{ ok: true, value: SESSION }], (token, renew) => httpApi(API_BASE, token, renew, { fetch: homeFetch(() => false, sent) }));
  logoutAnswers(page, unreachable(), { ok: true, value: null });
  try {
    await until("home is drawn", () => page.host.dataset.step === "home");
    menuItem(page.host, "Sign out")!.click();
    await until("home's problem is drawn", () => page.host.dataset.step === "problem");
    for (let i = 0; i < 10; i++) await settled();
    same(noticeOn(page.host), noticeText("os/home", "problem", "unreachable"), "the notice");
    same(role(page.host, "title")?.textContent, "That didn't work", "the screen");
    same(page.address.pathname, "/", "the address");
    same(page.log, [], "the address's changes");
    same(logouts(page), 1, "logouts");

    page.ports.clock.advance(PAUSE_MS);
    const before = sent.length;
    primaries(page.host)[0]!.click();
    await until("home is drawn again", () => page.host.dataset.step === "home");
    ok(sent.length > before, "no call was made after the failed sign-out");
    ok(sent.slice(before).every((t) => t === SESSION.accessToken), "a call after the failed sign-out carried another token, or none");

    menuItem(page.host, "Sign out")!.click();
    await until("the signed-out screen is drawn", () => role(page.host, "title")?.textContent === "You're signed out");
    same(logouts(page), 2, "logouts after the second press");
    same(page.address.pathname, "/signed-out", "the address after the second press");
  } finally {
    await page.stop();
  }
});

test("a sign-out the sign-in node cannot be reached for leaves the person on the Screens page with its list", async () => {
  const tokens: (() => string | undefined)[] = [];
  const api = fakeApi({ ...screensAnswers(fakeScreens(), () => ({ kind: "failed", reference: "" })), currentUser: USER, myAccounts: ACCOUNTS });
  const page = pageAt("/screens", "", [{ ok: true, value: SESSION }], (token) => (tokens.push(token), api));
  logoutAnswers(page, unreachable(), refused(503, "server"), { ok: true, value: null });
  try {
    await until("the Screens page is drawn", () => page.host.dataset.step === "manage");
    for (const [press, notice] of [[1, "unreachable"], [2, "server"]] as [number, string][]) {
      own<HTMLButtonElement>(page.host, '[data-action="sign-out"]')[0]!.click();
      await until(`the notice after press ${press} is drawn`, () => noticeOn(page.host) === noticeText("os/screens", "manage", notice));
      same(page.host.dataset.step, "manage", `the step after press ${press}`);
      same(own(page.host, "li[data-item]").length, 3, `the versions drawn after press ${press}`);
      same(page.address.pathname, "/screens", `the address after press ${press}`);
      ok(tokens.every((t) => t() === SESSION.accessToken), `the token was not kept after press ${press}`);
    }
    own<HTMLButtonElement>(page.host, '[data-action="sign-out"]')[0]!.click();
    await until("the signed-out screen is drawn", () => role(page.host, "title")?.textContent === "You're signed out");
    same(logouts(page), 3, "logouts");
  } finally {
    await page.stop();
  }
});

test("while the logout call is out the screen stays drawn and busy", async () => {
  const answer = later<Result<null>>();
  const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS });
  const page = pageAt("/", "", [{ ok: true, value: SESSION }], () => api);
  logoutAnswers(page, answer.call());
  try {
    await until("home is drawn", () => page.host.dataset.step === "home");
    menuItem(page.host, "Sign out")!.click();
    for (let i = 0; i < 5; i++) await settled();
    same(page.host.dataset.step, "home", "the step while the call is out");
    same(role(page.host, "title")?.textContent, "You're signed in", "the title while the call is out");
    same(own(page.host, "main")[0]?.getAttribute("aria-busy"), "true", "busy while the call is out");
    same(page.host.getAttribute("aria-busy"), "true", "the page, shell and all, busy while the call is out");
    // The person's menu does nothing either while the call is out, and says so.
    const held = [...page.host.querySelectorAll<HTMLElement>('nav a, [role="menuitem"]')];
    ok(held.length >= 4, "the shell's controls: " + held.length);
    for (const c of held) same(c.getAttribute("aria-disabled"), "true", `${c.textContent} while the call is out`);
    menuItem(page.host, "Screens")!.click();
    menuItem(page.host, "Appearance")!.click();
    menuItem(page.host, "Sign out")!.click();
    for (let i = 0; i < 5; i++) await settled();
    same(page.address.pathname, "/", "the address after a press while the call is out");
    same(logouts(page), 1, "logouts while the call is out");
    answer.answer({ ok: true, value: null });
    await until("the signed-out screen is drawn", () => role(page.host, "title")?.textContent === "You're signed out");
  } finally {
    await page.stop();
  }
});

test("a renewal that cannot be had leaves the person signed in, with the notice", async () => {
  const cases: [string, Result<Session>, string][] = [
    ["no answer", unreachable(), "unreachable"],
    ["status 500", refused(500, "server"), "server"],
    ["status 429", refused(429, "rate_limited"), "server"],
  ];
  for (const [what, trouble, notice] of cases) {
    const sent: string[] = [];
    let up = false;
    const page = pageAt("/", "", [], (token, renew) => httpApi(API_BASE, token, renew, { fetch: homeFetch((t) => t === SESSION.accessToken, sent) }));
    let first = true;
    page.ports.identity.refresh = () => {
      page.ports.calls.push("identity.refresh");
      const answer: Result<Session> = first ? { ok: true, value: SESSION } : up ? { ok: true, value: { accessToken: "access-2", expiresIn: 900 } } : trouble;
      first = false;
      return Promise.resolve(answer);
    };
    try {
      await until(`home's problem is drawn after ${what}`, () => page.host.dataset.step === "problem");
      for (let i = 0; i < 10; i++) await settled();
      same(noticeOn(page.host), noticeText("os/home", "problem", notice), `the notice after ${what}`);
      same([page.address.pathname, logouts(page)], ["/", 0], `the address and logouts after ${what}`);
      up = true;
      page.ports.clock.advance(PAUSE_MS);
      primaries(page.host)[0]!.click();
      await until(`home is drawn once the node is back after ${what}`, () => page.host.dataset.step === "home");
      ok(factsText(page.host).includes("Instance Owner"), `the facts after ${what}: ${factsText(page.host)}`);
      ok(sent[sent.length - 1] === "access-2", `the last call after ${what} did not carry the renewed token`);
    } finally {
      await page.stop();
    }
  }
});

test("after the signed-in part has stopped a 401 asks for no renewal", async () => {
  let refusing = false;
  let port: ApiPort | undefined;
  const page = pageAt("/", "", [{ ok: true, value: SESSION }], (token, renew) => (port = httpApi(API_BASE, token, renew, { fetch: homeFetch(() => refusing, []) })));
  await until("home is drawn", () => page.host.dataset.step === "home");
  await page.stop();
  const before = refreshes(page);
  refusing = true;
  await port!.query("currentUser");
  same(refreshes(page), before, "refreshes after the stop");
});

test("after sign-in each new screen's title takes the focus", async () => {
  const api = fakeApi({ ...screensAnswers(fakeScreens(), () => ({ kind: "failed", reference: "" })), currentUser: USER, myAccounts: ACCOUNTS });
  const page = pageAt("/", "", [NO_SESSION, { ok: true, value: SESSION }], () => api);
  const title = () => role(page.host, "title");
  try {
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    ok(document.activeElement !== title(), "the first drawing took the focus");
    primaries(page.host)[0]!.click();
    await until("home is drawn", () => page.host.dataset.step === "home");
    ok(document.activeElement === title(), `after sign-in the focus is on ${document.activeElement?.outerHTML.slice(0, 60)}`);
    menuItem(page.host, "Screens")!.click();
    await until("the Screens page is drawn", () => page.host.dataset.step === "manage");
    ok(document.activeElement === title(), `on the Screens page the focus is on ${document.activeElement?.outerHTML.slice(0, 60)}`);
    page.ports.clock.advance(PAUSE_MS);
    own<HTMLButtonElement>(page.host, '[data-action="home"]')[0]!.click();
    await until("home is drawn again", () => page.host.dataset.step === "home");
    ok(document.activeElement === title(), `back on home the focus is on ${document.activeElement?.outerHTML.slice(0, 60)}`);
    menuItem(page.host, "Sign out")!.click();
    await until("the signed-out screen is drawn", () => title()?.textContent === "You're signed out");
    ok(document.activeElement === title(), `on the signed-out screen the focus is on ${document.activeElement?.outerHTML.slice(0, 60)}`);
  } finally {
    await page.stop();
  }
});

test("the first drawing after a load leaves the focus where the browser put it", async () => {
  const outside = document.createElement("button");
  document.body.append(outside);
  try {
    for (const [what, refreshes] of [["on return", [{ ok: true, value: SESSION }]], ["before sign-in", [NO_SESSION]]] as [string, Result<Session>[]][]) {
      outside.focus();
      const page = pageAt("/", "", refreshes, () => fakeApi({ currentUser: USER, myAccounts: ACCOUNTS }));
      try {
        await until(`a screen is drawn ${what}`, () => page.host.dataset.step === "home" || page.host.dataset.step === "start");
        await settled();
        ok(document.activeElement === outside, `${what} the focus is on ${document.activeElement?.outerHTML.slice(0, 60)}`);
      } finally {
        await page.stop();
      }
    }
  } finally {
    outside.remove();
  }
});

test("Loading and the screen after it each take the focus after sign-in", async () => {
  const slow = later<ApiOutcome>();
  const { page } = await signedInWaiting({ interfaceViewRead: () => slow.call() });
  try {
    page.ports.clock.advance(LOADING_DELAY_MS);
    await until("Loading is drawn", () => page.host.dataset.step === "loading");
    ok(document.activeElement === role(page.host, "title"), `while loading the focus is on ${document.activeElement?.outerHTML.slice(0, 60)}`);
    slow.answer(homeOnTop("Example Brand"));
    await until("home is drawn", () => page.host.dataset.step === "home");
    ok(document.activeElement === role(page.host, "title"), `on home the focus is on ${document.activeElement?.outerHTML.slice(0, 60)}`);
  } finally {
    await page.stop();
  }
});

test("a look saved whose page cannot be read again leaves the drawing as it stands", async () => {
  const instance = fakeScreens();
  const ownReads: ApiOutcome[] = [viewNamed("os/screens", "Quiet Brand") as ApiOutcome, { kind: "failed", reference: "ERR-1" }];
  const api = fakeApi({ ...screensAnswers(instance, () => ownReads.shift() ?? { kind: "unreachable" }), currentUser: USER, myAccounts: ACCOUNTS });
  const drawing = counted();
  const page = pageAt("/screens", "", [{ ok: true, value: SESSION }], () => api, { way: drawing.way });
  try {
    await until("the Screens page is drawn", () => page.host.dataset.step === "manage");
    page.ports.clock.advance(PAUSE_MS);
    own<HTMLInputElement>(page.host, 'input[name="look"][value="paper"]')[0]!.click();
    await until("the look is read", () => api.calls.some((c) => c.includes('look: "paper"')));
    await settled();
    page.ports.clock.advance(PAUSE_MS);
    const style = page.host.getAttribute("style");
    const mounts = drawing.mounts.length;
    const titled = document.title;
    const use = own<HTMLButtonElement>(page.host, '[data-action="use-look"]')[0]!;
    use.focus();
    use.click();
    await until("the page's view is read again", () => api.calls.filter((c) => c === 'builtin interfaceViewRead(accountId: "self", screen: "os/screens")').length === 2);
    for (let i = 0; i < 10; i++) await settled();
    same(instance.look(), "paper", "the look saved");
    ok(role(page.host, "brand")?.textContent?.includes("Quiet Brand"), `the brand: ${role(page.host, "brand")?.textContent}`);
    same(page.host.getAttribute("style"), style, "the colours");
    same(document.title, titled, "the title");
    same(drawing.mounts.length, mounts, "the mounts");
    ok(document.activeElement === use, `the focus is on ${document.activeElement?.outerHTML.slice(0, 60)}`);
    same(role(page.host, "notices")?.textContent, "Saved.", "the notice");
  } finally {
    await page.stop();
  }
});

/** The view of the screen as the API would answer it, in a look with a skin of the id the server does not have. */
function viewInAbsentSkin(screen: string, id: string): ApiOutcome {
  const answer = viewNamed(screen, "Skinned Brand") as { kind: "rows"; rows: Record<string, unknown>[] };
  answer.rows[0]!["look"] = { ...lookOf("tidy"), id };
  return answer;
}

test("a signed-in screen in a look with a skin is drawn once the skin has loaded or failed", async () => {
  const api = fakeApi({ ...screensAnswers(fakeScreens(), () => viewInAbsentSkin("os/home", "absent-home")), currentUser: USER, myAccounts: ACCOUNTS });
  let host: HTMLElement | undefined;
  const drawn = drawnWhenSkinSettles("/skin/absent-home.css", () => host?.dataset.step === "home");
  const page = pageAt("/", "", [{ ok: true, value: SESSION }], () => api);
  host = page.host;
  try {
    same(await drawn, false, "home drawn before its skin had loaded or failed");
    await until("home is drawn", () => page.host.dataset.step === "home");
    same(page.host.dataset.look, "absent-home", "the look drawn");
  } finally {
    await page.stop();
  }
});

test("Use this look draws the Screens page again once the new look's skin has loaded or failed", async () => {
  const instance = fakeScreens();
  const api = fakeApi({
    ...screensAnswers(instance, () => (instance.look() === "paper" ? viewInAbsentSkin("os/screens", "absent-screens") : (viewNamed("os/screens", "Quiet Brand") as ApiOutcome))),
    currentUser: USER,
    myAccounts: ACCOUNTS,
  });
  const page = pageAt("/screens", "", [{ ok: true, value: SESSION }], () => api);
  try {
    await until("the Screens page is drawn", () => page.host.dataset.step === "manage");
    page.ports.clock.advance(PAUSE_MS);
    own<HTMLInputElement>(page.host, 'input[name="look"][value="paper"]')[0]!.click();
    await until("the look is read", () => api.calls.some((c) => c.includes('look: "paper"')));
    await settled();
    page.ports.clock.advance(PAUSE_MS);
    const drawn = drawnWhenSkinSettles("/skin/absent-screens.css", () => page.host.dataset.look === "absent-screens");
    own<HTMLButtonElement>(page.host, '[data-action="use-look"]')[0]!.click();
    same(await drawn, false, "the page drawn in the new look before its skin had loaded or failed");
    await until("the page is drawn in the new look", () => page.host.dataset.look === "absent-screens");
    same(page.host.dataset.step, "manage", "the step");
  } finally {
    await page.stop();
  }
});

/** The built-in view of the screen in the mode, as the API would answer it for a signed-in person; no mode when mode is undefined. */
function viewInMode(screen: string, mode: unknown, name = "Example Brand"): ApiOutcome {
  const answer = viewNamed(screen, name) as { kind: "rows"; rows: Record<string, unknown>[] };
  if (mode !== undefined) answer.rows[0]!["mode"] = mode;
  return answer;
}

test("a signed-in screen is drawn in the view's mode, auto when it has none, and a view with another mode is not drawn", async () => {
  const cases: [string, unknown, string, string][] = [
    ["dark", "dark", "dark", "Example Brand"],
    ["light", "light", "light", "Example Brand"],
    ["no mode", undefined, "auto", "Example Brand"],
    ["the mode dim", "dim", "auto", "MemQL OS"],
  ];
  for (const [what, mode, drawn, brand] of cases) {
    const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS, interfaceViewRead: viewInMode("os/home", mode) });
    const page = pageAt("/", "", [{ ok: true, value: SESSION }], () => api);
    try {
      await until(`home is drawn for ${what}`, () => page.host.dataset.step === "home");
      same(page.host.dataset.mode, drawn, `the mode drawn for ${what}`);
      ok(role(page.host, "brand")?.textContent?.includes(brand), `the brand for ${what}`);
    } finally {
      await page.stop();
    }
  }
});

/** The answers of an instance where the person's look is kept, and each screen's view is drawn in the person's mode. */
function lookAnswers(instance: ReturnType<typeof fakeOwnLook>): Record<string, ApiAnswer> {
  return {
    ...instance.answers,
    currentUser: USER,
    myAccounts: ACCOUNTS,
    interfaceViewRead: (args) => viewInMode(String(args["screen"]), instance.own().mode || "auto", instance.own().mode === "dark" ? "Dark Brand" : "Example Brand"),
  };
}

test("the person's menu's Appearance opens /look, whose Home goes back", async () => {
  const api = fakeApi(lookAnswers(fakeOwnLook()));
  const page = pageAt("/", "", [{ ok: true, value: SESSION }], () => api);
  try {
    await until("home is drawn", () => page.host.dataset.step === "home");
    same(own(page.host, '[data-action="look"]').length, 0, "Home's own Your look");
    const item = menuItem(page.host, "Appearance");
    ok(item, "the person's menu has no Appearance");
    same([item!.tagName, item!.getAttribute("role"), item!.getAttribute("href")], ["A", "menuitem", "/look"], "Appearance, a link to /look");
    page.ports.clock.advance(PAUSE_MS);
    item!.click();
    await until("the address is /look", () => page.address.pathname === "/look");
    await until("Your look is drawn", () => page.host.dataset.step === "look");
    same(document.title, "Your look · Example Brand", "the title");
    ok(api.calls.includes('builtin interfaceViewRead(accountId: "self", screen: "os/look")'), `the view read: ${api.calls}`);
    page.ports.clock.advance(PAUSE_MS);
    own<HTMLButtonElement>(page.host, '[data-action="home"]')[0]!.click();
    await until("home is drawn again", () => page.host.dataset.step === "home");
    same(page.address.pathname, "/", "the address after Home");
  } finally {
    await page.stop();
  }
});

test("signing in on /look lands on Your look, and signed out it shows sign-in", async () => {
  const api = fakeApi(lookAnswers(fakeOwnLook()));
  const page = pageAt("/look", "", [NO_SESSION, { ok: true, value: SESSION }], () => api);
  try {
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(page.address.pathname, "/look", "the address while signed out");
    primaries(page.host)[0]!.click();
    await until("Your look is drawn", () => page.host.dataset.step === "look");
    same(page.address.pathname, "/look", "the address");
  } finally {
    await page.stop();
  }
});

test("a change on Your look saves it, draws the screen again in the new look, and the field keeps the focus", async () => {
  const instance = fakeOwnLook({ kits: [{ id: "evergreen", name: "Evergreen" }, { id: "harbour", name: "Harbour" }] });
  const api = fakeApi(lookAnswers(instance));
  const page = pageAt("/look", "", [{ ok: true, value: SESSION }], () => api);
  try {
    await until("Your look is drawn", () => page.host.dataset.step === "look");
    same(page.host.dataset.mode, "auto", "the mode before");
    ok(own(page.host, 'input[name="kit"]').length > 0, "the colour field is not drawn with two kits");
    const dark = own<HTMLInputElement>(page.host, 'input[name="mode"][value="dark"]')[0]!;
    dark.focus();
    dark.click();
    await until("the screen is drawn dark", () => page.host.dataset.mode === "dark");
    same(instance.own().mode, "dark", "the mode saved");
    ok(api.calls.includes('builtin interfaceLookSet(accountId: "self", mode: "dark")'), `the save: ${api.calls}`);
    same(api.calls.filter((c) => c === 'builtin interfaceViewRead(accountId: "self", screen: "os/look")').length, 2, "the view reads");
    ok(role(page.host, "brand")?.textContent?.includes("Dark Brand"), "the screen is not drawn with the view read again");
    const focused = document.activeElement as HTMLInputElement | null;
    same([focused?.name, focused?.value], ["mode", "dark"], "the control with the focus");
    ok(focused && own(page.host, "input").includes(focused), "the focus is not in the new drawing");
    same(own<HTMLInputElement>(page.host, 'input[name="mode"]:checked')[0]?.value, "dark", "the pick shown");

    const select = own<HTMLSelectElement>(page.host, 'select[name="look"]')[0];
    ok(!select, "a select for three looks");
    const paper = own<HTMLInputElement>(page.host, 'input[name="look"][value="paper"]')[0]!;
    paper.focus();
    paper.click();
    await until("the look is saved", () => instance.own().look === "paper");
    await until("the view is read again", () => api.calls.filter((c) => c === 'builtin interfaceViewRead(accountId: "self", screen: "os/look")').length === 3);
    await until("the focus is back", () => (document.activeElement as HTMLInputElement | null)?.name === "look");
    same((document.activeElement as HTMLInputElement).value, "paper", "the radio with the focus");
  } finally {
    await page.stop();
  }
});

test("on Your look with more than eight looks the style is a select that keeps the focus across the redraw", async () => {
  const many = Array.from({ length: 16 }, (_, i) => ({ id: i < 3 ? LOOK_NAMES[i]!.id : `look-${i}`, name: `Look ${i}`, label: "A label", family: "plain" }));
  const instance = fakeOwnLook();
  const api = fakeApi(lookAnswers(instance));
  const log: string[] = [];
  const address = addressAt("/look", "", log);
  const ports = fakePorts();
  const host = stage(1280);
  const inner = startSignedIn(host, address, SESSION, () => {}, {
    identity: ports.identity,
    api: () => api,
    way: plain,
    clock: ports.clock,
    ownHost: OWN,
    leave: () => {},
    lookNames: () => Promise.resolve(many),
  });
  try {
    await until("Your look is drawn", () => host.dataset.step === "look");
    same(own(host, 'input[name="kit"]').length + own(host, 'select[name="kit"]').length, 0, "the colour field with one kit");
    const select = own<HTMLSelectElement>(host, 'select[name="look"]')[0];
    ok(select, "no select for sixteen looks");
    same(select.options.length, 17, "the options");
    select.focus();
    select.value = "paper";
    select.dispatchEvent(new Event("change", { bubbles: true }));
    await until("the look is saved", () => instance.own().look === "paper");
    await until("the view is read again", () => api.calls.filter((c) => c === 'builtin interfaceViewRead(accountId: "self", screen: "os/look")').length === 2);
    await until("the select has the focus again", () => (document.activeElement as HTMLSelectElement | null)?.name === "look" && document.activeElement !== select);
    same((document.activeElement as HTMLSelectElement).value, "paper", "the select's pick");
  } finally {
    inner.stop();
    unstage();
  }
});

test("the Screens page's previews start in the person's light or dark, as last seen", async () => {
  // The person's mode is the one the device does not say, so the test tells the two apart.
  const person = window.matchMedia("(prefers-color-scheme: dark)").matches ? "light" : "dark";
  const instance = fakeScreens();
  const api = fakeApi({ ...screensAnswers(instance, (args) => viewInMode(String(args["screen"]), person)), currentUser: USER, myAccounts: ACCOUNTS });
  const page = pageAt("/", "", [{ ok: true, value: SESSION }], () => api);
  try {
    await until("home is drawn", () => page.host.dataset.step === "home");
    same(page.host.dataset.mode, person, "home's mode");
    page.ports.clock.advance(PAUSE_MS);
    menuItem(page.host, "Screens")!.click();
    await until("the Screens page is drawn", () => page.host.dataset.step === "manage");
    same(own<HTMLInputElement>(page.host, 'input[name="mode"]:checked')[0]?.value, person, "Preview in");
    const previews = [...page.host.querySelectorAll<HTMLElement>(".mi-preview .mi")];
    ok(previews.length > 0 && previews.every((p) => p.dataset.mode === person), `the previews' modes: ${previews.map((p) => p.dataset.mode)}`);
  } finally {
    await page.stop();
  }
});

test("Loading is drawn in the light or dark last seen", async () => {
  const slow = later<ApiOutcome>();
  const api = fakeApi({
    ...screensAnswers(fakeScreens(), (args) => (args["screen"] === "os/screens" ? (slow.call() as never) : viewInMode(String(args["screen"]), "dark"))),
    currentUser: USER,
    myAccounts: ACCOUNTS,
  });
  const page = pageAt("/", "", [{ ok: true, value: SESSION }], () => api);
  try {
    await until("home is drawn", () => page.host.dataset.step === "home");
    same(page.host.dataset.mode, "dark", "home's mode");
    page.ports.clock.advance(PAUSE_MS);
    menuItem(page.host, "Screens")!.click();
    await until("the view of the Screens page is asked for", () => api.calls.includes('builtin interfaceViewRead(accountId: "self", screen: "os/screens")'));
    page.ports.clock.advance(LOADING_DELAY_MS);
    await until("Loading is drawn", () => page.host.dataset.step === "loading");
    same(page.host.dataset.mode, "dark", "the mode while loading");
  } finally {
    await page.stop();
  }
});

test("of two reads after two saves on Your look, only the later one draws, whichever answers last", async () => {
  const instance = fakeOwnLook();
  const reads: ReturnType<typeof later<ApiOutcome>>[] = [];
  const answers = lookAnswers(instance);
  const first = answers["interfaceViewRead"] as (args: Record<string, string | number>) => ApiOutcome;
  let n = 0;
  const api = fakeApi({
    ...answers,
    interfaceViewRead: (args) => {
      if (n++ === 0) return first(args);
      const read = later<ApiOutcome>();
      reads.push(read);
      return read.call();
    },
  });
  const page = pageAt("/look", "", [{ ok: true, value: SESSION }], () => api);
  try {
    await until("Your look is drawn", () => page.host.dataset.step === "look");
    own<HTMLInputElement>(page.host, 'input[name="mode"][value="dark"]')[0]!.click();
    await until("the first read is asked for", () => reads.length === 1);
    own<HTMLInputElement>(page.host, 'input[name="density"][value="compact"]')[0]!.click();
    await until("the second read is asked for", () => reads.length === 2);
    reads[1]!.answer(viewInMode("os/look", "dark", "Newer Brand"));
    await until("the later read is drawn", () => !!role(page.host, "brand")?.textContent?.includes("Newer Brand"));
    reads[0]!.answer(viewInMode("os/look", "light", "Older Brand"));
    for (let i = 0; i < 10; i++) await settled();
    ok(role(page.host, "brand")?.textContent?.includes("Newer Brand"), `the brand after the older read answers: ${role(page.host, "brand")?.textContent}`);
    same(page.host.dataset.mode, "dark", "the mode after the older read answers");
  } finally {
    await page.stop();
  }
});

test("home lists an authorized generated app and opens the selected website", async () => {
  const api = fakeApi({currentUser:USER, myAccounts:ACCOUNTS,
    deployableInventory:rows({records:[{id:"first",label:"Storefront"}]}),
    deployableDetails:rows({id:"first",hostname:"shop.example.test",status:"live"})});
  const page = pageAt("/", "", [{ok:true,value:SESSION}], () => api);
  try {
    await until("home", () => page.host.dataset.step === "home");
    own<HTMLButtonElement>(page.host,'[data-action="deployables"]')[0]!.click();
    await until("inventory", () => page.host.dataset.step === "inventory");
    same(page.address.pathname,"/deployables","path");
    page.ports.clock.advance(PAUSE_MS);
    own<HTMLButtonElement>(page.host,'[data-item-action="inspect"]')[0]!.click();
    await until("details", () => page.host.dataset.step === "details");
    ok(factsText(page.host).includes("shop.example.test"),"authorized record missing");
  } finally { await page.stop(); }
});

test("home hides a generated app if its read is denied", async () => {
  const api = fakeApi({currentUser:USER, myAccounts:ACCOUNTS,
    deployableInventory:{kind:"refused",code:"PermissionDenied",reference:""}});
  const page = pageAt("/", "", [{ok:true,value:SESSION}], () => api);
  try {
    await until("home", () => page.host.dataset.step === "home");
    same(own(page.host,'[data-action="deployables"]').length,0,"unavailable app");
  } finally { await page.stop(); }
});

test("a restricted member sees generated visitor graphs and loses them when the active account changes", async () => {
  let account = "team";
  const series = {
    id: "visitors", label: "Visitors",
    points: [{at: "Mon", value: 3}, {at: "Tue", value: 5}],
    before: [{at: "Mon", value: 1}, {at: "Tue", value: 2}],
  };
  const summary = {windows: [{
    interval: "week", measures: [series], totals: [{id: "visitors", label: "Visitors", value: 8, before: 3}],
    ranks: {pages: [{label: "/catalogue", count: 8, trend: [3, 5], before: [1, 2]}]},
  }]};
  const api = fakeApi({
    currentUser: rows({displayName: "Reader", role: "viewer"}),
    myAccounts: () => rows({sessionAccountId: account, accounts: [
      {accountId: "team", role: "viewer"}, {accountId: "second", role: "owner"},
    ]}),
    deployableInventory: rows({records: [{id: "shop", label: "Shop"}]}),
    deployableDetails: rows({id: "shop", sections: ["release"], healthAllowed: false, historyAllowed: false}),
    deployableSection: rows({id: "shop", section: "release", revision: "current", facts: [{id: "status", label: "Status", note: "live"}]}),
    deployableHealth: rows({id: "shop", summary, healthAllowed: false, historyAllowed: false}),
  });
  const page = pageAt("/", "", [{ok: true, value: SESSION}], () => api);
  const click = async (name: string, step: string) => {
    page.ports.clock.advance(PAUSE_MS);
    const button = own<HTMLButtonElement>(page.host, `[data-action="${name}"],[data-item-action="${name}"]`)[0];
    ok(button, "missing " + name);
    button.click();
    await until(step, () => page.host.dataset.step === step);
  };
  const graphs = async () => {
    await until("current and previous periods", () =>
      !!page.host.querySelector('path[data-mark="line"]') && !!page.host.querySelector('path[data-mark="ref"]'));
  };
  try {
    await until("home", () => page.host.dataset.step === "home");
    await click("deployables", "inventory");
    await click("inspect", "details");
    same(own(page.host, '[data-action="report"]').length, 0, "sales hidden");
    same(own(page.host, '[data-item-action="explore"]').length, 1, "release only");
    await click("explore", "section");
    same(own(page.host, '[data-item-action="choose"]').length, 0, "no management actions");
    await click("parent", "details");
    await click("measure", "audience");
    same(own(page.host, '[data-action="health"],[name="source"]').length, 0, "health and archive hidden");
    await graphs();
    await click("drill", "trend");
    await graphs();
    ok(factsText(page.host).includes("/catalogue"), "selected page");
    account = "second";
    await click("breakdowns", "problem");
    same(page.host.querySelector(".mi-chart"), null, "old chart cleared");
    same(page.host.textContent?.includes("/catalogue"), false, "old ranking cleared");
    same(api.calls.filter(c => c.startsWith("builtin deployableHealth(")), [
      'builtin deployableHealth(accountId: "team", siteId: "shop", metric: "visitors")',
    ], "never read the old website under a different account");
    same(api.calls.some(c => /commerceStatistics|deployableChange/.test(c)), false, "no sales or writes");
  } finally { await page.stop(); }
});

test("only an authenticated app visit requests its code, with an explicit retry and a fresh permission check", async () => {
  const asked: string[] = [];
  let allowed = true;
  const api = fakeApi({
    currentUser: USER, myAccounts: ACCOUNTS,
    deployableInventory: () => allowed ? rows({records: [{id: "shop", label: "Shop"}]}) :
      {kind: "refused", code: "PermissionDenied", reference: ""},
  });
  const page = pageAt("/", "", [NO_SESSION, {ok: true, value: SESSION}], () => api, {
    loadGenerated: async address => {
      asked.push(address);
      if (asked.length === 1) throw new Error("offline");
      return generated;
    },
  });
  const button = (name: string) => own<HTMLButtonElement>(page.host, `[data-action="${name}"]`)[0]!;
  try {
    await until("sign-in", () => page.host.dataset.step === "start");
    same(asked, [], "no app code before sign-in");
    primaries(page.host)[0]!.click();
    await until("home", () => page.host.dataset.step === "home");
    same(asked, [], "no app code on home");
    button("deployables").click();
    await until("retry", () => page.host.dataset.step === "problem");
    page.ports.clock.advance(VIEW_TIMEOUT_MS * 2);
    same(asked, ["/generated.js"], "load only on request");
    same(api.calls.filter(c => c.includes("deployableInventory")).length, 1, "only the home permission probe");
    allowed = false;
    button("load").click();
    await until("permission recheck", () => api.calls.filter(c => c.includes("deployableInventory")).length === 2);
    await until("access refused", () => page.host.dataset.step === "problem");
    same(asked, ["/generated.js", "/generated.js?retry=1"], "fresh URL after failed import");
    same(own(page.host, '[data-item-action="inspect"]').length, 0, "old home permission did not open records");
    page.ports.clock.advance(PAUSE_MS);
    button("home").click();
    await until("back on home", () => page.host.dataset.step === "home");
    same(own(page.host, '[data-action="deployables"]').length, 0, "revoked app hidden");
  } finally { await page.stop(); }
});

test("a timed-out generated module cannot reopen an app after leaving", async () => {
  const pending = later<typeof generated>();
  let asked = false;
  const api = fakeApi({currentUser: USER, myAccounts: ACCOUNTS, deployableInventory: rows({records: []})});
  const page = pageAt("/deployables", "", [{ok: true, value: SESSION}], () => api, {
    loadGenerated: () => { asked = true; return pending.call(); },
  });
  try {
    await until("module requested", () => asked);
    page.ports.clock.advance(VIEW_TIMEOUT_MS);
    await until("load failure", () => page.host.dataset.step === "problem");
    own<HTMLButtonElement>(page.host, '[data-action="home"]')[0]!.click();
    await until("home", () => page.host.dataset.step === "home");
    const n = api.calls.length;
    pending.answer(generated);
    await settled();
    same(api.calls.length, n, "late load issued no data requests");
    same(page.host.dataset.step, "home", "screen unchanged");
  } finally { await page.stop(); }
});

test("a delayed generated app never reads records after its session stops", async () => {
  const pending = later<typeof generated>();
  let asked = false;
  const api = fakeApi({myAccounts: ACCOUNTS, deployableInventory: rows({records: []})});
  const page = pageAt("/deployables", "", [{ok: true, value: SESSION}], () => api, {
    loadGenerated: () => { asked = true; return pending.call(); },
  });
  try {
    await until("module requested", () => asked);
  } finally { await page.stop(); }
  pending.answer(generated);
  await settled();
  same(api.calls.some(c => c.includes("deployableInventory")), false, "stopped before module loaded");
});

export const stamp = "a".repeat(64);
const summary = (id: string, name: string) => ({ id, name, purpose: "Explore " + name + ".", resource: "app:" + id });
const campaigns = summary("campaigns", "Campaigns");
const listTask = {
  id: "templatesForAccount.list",
  subject: "template",
  intent: "list",
  channel: "query",
  operation: "templatesForAccount",
  effect: "List templates.",
  inputs: [{ name: "accountId", source: "account" }],
};
const offer = (intent: string, subject = "template") => ({
  id: "change." + intent,
  operation: "change",
  channel: "adapter",
  subject,
  intent,
  effect: "Choose " + intent + ".",
  confirm: true,
  inputs: [],
});
const catalogue = (apps: object[], scope = stamp) => rows({ version: 1, scope, revision: stamp, apps });
// The kinds the apps here declare, by the subject of their tasks: each
// kind's identifier and plural, and the list it is drawn from.
const kindsBySubject: Record<string, [string, string, string]> = {
  template: ["template", "templates", "templatesForAccount.list"],
  audience: ["audience", "audiences", "audiences.list"],
  sender: ["sender", "senders", "senderIdentitiesForAccount.list"],
  journey: ["journey", "journeys", "journeys.list"],
  machine: ["machine", "machines", "fleetMachines.list"],
  "brand kit": ["kit", "brand kits", "brandKitList.list"],
  website: ["website", "websites", "deployableInventory.list"],
};
type Declared = { id: string; name: string; plural?: string; list?: string; create?: string[]; facts?: string[]; tasks?: string[] };
/**
 * What an answer declares beside its tasks, as an app would: a kind for each
 * subject above, holding its list and the subject's other tasks, and a page
 * named by each other subject. Its workflows are on no page. An app that
 * brings its own kinds or pages keeps them.
 */
function declared(app: object, tasks: object[]) {
  if ("kinds" in app || "pages" in app) return {};
  const kinds = new Map<string, Declared>(),
    pages = new Map<string, Declared>();
  for (const t of tasks as { id: string; subject: string; intent: string }[]) {
    const k = kindsBySubject[t.subject];
    const id = k?.[0] ?? t.subject.replace(/ (\w)/g, (_, c: string) => c.toUpperCase());
    const place =
      (k ? kinds : pages).get(id) ??
      (k ? kinds : pages)
        .set(id, k ? { id, name: t.subject, plural: k[1], create: [], facts: [] } : { id, name: t.subject[0]!.toUpperCase() + t.subject.slice(1), tasks: [] })
        .get(id)!;
    if (!k) place.tasks!.push(t.id);
    else if (t.id === k[2]) place.list = t.id;
    else (t.intent === "create" ? place.create : place.facts)!.push(t.id);
  }
  return { kinds: [...kinds.values()], pages: [...pages.values()] };
}
const described = (app: object, tasks: object[], workflows: object[] = [], scope = stamp) =>
  rows({ version: 1, scope, revision: stamp, app: { ...app, ...declared(app, tasks), tasks, workflows } });
/**
 * The signed-in page with the answers, on /. With start, the page has the
 * window's own address and starts there; with refreshes, the sign-in node
 * answers them in turn; with welcome, the page has the welcome's loads; with
 * loadBundle, the workspace loads its later bundles through it.
 */
function navigatorAt(
  answers: Record<string, ApiAnswer>,
  ownership?: SignedInDeps["identity"]["ownership"],
  start?: string,
  refreshes: Result<Session>[] = [{ ok: true, value: SESSION }],
  welcome?: WelcomePort,
  loadBundle?: SignedInDeps["loadBundle"],
) {
  const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS, ...answers });
  const page = pageAt(start ?? "/", "", refreshes, () => api, { ownership, own: start !== undefined, welcome, loadBundle });
  const find = (label: string) => {
    const buttons = [...page.host.querySelectorAll<HTMLButtonElement>("button")];
    return (
      buttons.find((b) => b.getAttribute("aria-label")?.endsWith(": " + label)) ??
      buttons.find((b) => b.textContent === label)
    );
  };
  const press = async (label: string) => {
    await until(label, () => !!find(label) && !find(label)!.disabled);
    const b = find(label)!;
    b.focus();
    b.click();
  };
  const at = (step: string) => until(step, () => page.host.dataset.step === step);
  return { ...page, find, press, at, api };
}

test("MI3 shared navigation restores a selected row, filter, page and focus through both Back controls", async () => {
  const records = Array.from({ length: 18 }, (_, i) => ({
    id: "v1:campaigns:template:ref" + i,
    name: "Letter " + i,
    status: "draft",
    body: "hidden payload",
  }));
  const page = navigatorAt({
    myApps: catalogue([campaigns]),
    appForMe: (args) =>
      args.recordId
        ? described(campaigns, [listTask, offer("publish"), offer("archive")])
        : described(campaigns, [listTask, offer("create")]),
    templatesForAccount: rows(...records),
  });
  try {
    await page.press("Campaigns");
    await page.press("Templates");
    await page.at("records");
    const field = page.host.querySelector<HTMLInputElement>('input[name="filter"]')!;
    field.value = "Letter";
    await page.press("Filter");
    await page.press("Next");
    await page.press("Letter 10");
    await page.at("record");
    ok(page.host.textContent?.includes("Letter 10"), "lost selected record name");
    ok(page.host.textContent?.includes("Choose archive."), "missing selected action");
    ok(!page.host.textContent?.includes("Choose create."), "global action on record");
    ok(!page.host.textContent?.includes("hidden payload"), "private data in page");
    // The record has its own address, by identifiers only: never the filter,
    // the page of the list, a record's name or its data.
    same(location.pathname + location.search, "/apps/campaigns/template/ref10?account=self", "address");
    ok(!/Letter|hidden|filter|draft|cursor|offset/i.test(location.href), "address carried typed or private data");
    ok(
      !/Letter|campaigns|ref10|template|hidden|filter/.test(JSON.stringify(history.state)),
      "history carried app data",
    );
    await page.press("Back");
    await page.at("records");
    same(page.host.querySelector<HTMLInputElement>('input[name="filter"]')!.value, "Letter", "filter restored");
    same(document.activeElement, page.find("Letter 10"), "focus restored to row");
    history.forward();
    await page.at("record");
    history.back();
    await page.at("records");
    same(document.activeElement, page.find("Letter 10"), "browser back restores row");
    ok(page.api.calls.includes('query templatesForAccount(accountId: "self")'), "list out of scope");
    ok(
      page.api.calls.some((c) => c.includes('recordId: "ref10"') && c.includes('recordType: "template"')),
      "record lookup",
    );
    ok(!page.api.calls.some((c) => c.startsWith("builtin change")), "navigation executed an edit");
  } finally {
    await page.stop();
  }
});

test("MI3 groups alternatives and keeps protected and destructive actions distinct for unfamiliar apps", async () => {
  const app = summary("notes", "Notes"),
    tasks = [offer("read", "entry"), offer("edit", "entry"), offer("delete", "entry"), offer("rename", "entry")];
  const page = navigatorAt({
    myApps: catalogue([app]),
    appForMe: described(app, tasks, [{ id: "notes.sealed", title: "Private export" }]),
  });
  try {
    await until("apps heading", () => page.host.querySelector("h2")?.textContent === "Your apps");
    await page.press("Notes");
    await page.at("app");
    ok(page.find("Protected workflows"), "missing safe handler group");
    await page.press("Entry");
    await page.at("actions");
    ok(page.find("Edit") && page.find("Rename"), "alternatives scattered");
    ok(!page.find("Delete"), "destructive action among ordinary actions");
    await page.press("Changes with consequences");
    await page.press("Delete");
    await page.at("task");
    ok(page.host.textContent?.includes("Choose delete."), "consequence missing");
    await page.press("Back");
    await page.press("Back");
    await page.press("Back");
    await page.press("Protected workflows");
    await page.press("Private export");
    await page.at("workflow");
    ok(!page.host.textContent?.includes("notes.sealed"), "raw workflow identifier");
    ok(!page.api.calls.some((c) => /sealed|builtin change/.test(c)), "navigation invoked protected action");
  } finally {
    await page.stop();
  }
});

test("MI3 Back revalidates scope and ignores a late destination after leaving", async () => {
  const pending = later<ApiOutcome>();
  let delayed = true,
    scope = stamp;
  const page = navigatorAt({
    myApps: () => catalogue(scope === stamp ? [campaigns] : [], scope),
    appForMe: () => (delayed ? pending.call() : described(campaigns, [listTask], [], scope)),
  });
  try {
    await page.press("Campaigns");
    await until("in flight", () => page.api.calls.some((c) => c.includes("appForMe")));
    history.back();
    await page.at("home");
    delayed = false;
    pending.answer(described(campaigns, [listTask]));
    await settled();
    same(page.host.dataset.step, "home", "stale response");
    await page.press("Campaigns");
    await page.press("Templates");
    await page.at("records");
    scope = "b".repeat(64);
    history.back();
    await until("access reset", () => page.host.dataset.step === "home" && !page.find("Campaigns"));
    history.forward();
    await settled();
    ok(!page.find("Templates") && !page.find("Create"), "forward resurrected revoked scope");
  } finally {
    await page.stop();
  }
});

test("MI3 scopes an existing website picker and can return without treating site access as sales access", async () => {
  const shop = summary("deployables", "Deployables"),
    sales = summary("commerce", "Commerce");
  const page = navigatorAt({
    myApps: catalogue([shop, sales]),
    appForMe: (args) =>
      args.app === "commerce"
        ? described(sales, [])
        : described(shop, [
            {
              ...listTask,
              id: "deployableInventory.list",
              subject: "website",
              operation: "deployableInventory",
              channel: "builtin",
              effect: "List websites.",
            },
          ]),
    deployableInventory: rows({ records: [{ id: "site", label: "Example website" }] }),
  });
  try {
    await page.press("Commerce");
    await page.press("Choose website");
    await page.at("inventory");
    history.back();
    await page.at("app");
    ok(page.find("Choose website"), "lost the originating app");
    ok(!page.api.calls.some((c) => c.includes("commerceStatistics")), "accidental statistics read");
  } finally {
    await page.stop();
  }
});

test("MI3 never offers a missing dependency or runs a task supplied as a list", async () => {
  const app = summary("commerce", "Commerce");
  const page = navigatorAt({ myApps: catalogue([app]), appForMe: described(app, []) });
  try {
    await page.press("Commerce");
    await page.at("app");
    ok(!page.find("Choose website"), "unavailable apps must remain unavailable");
    ok(page.host.textContent?.includes("selection"), "explain the missing context");
  } finally {
    await page.stop();
  }
  const other = navigatorAt({
    myApps: catalogue([campaigns]),
    appForMe: described(campaigns, [{ ...listTask, channel: "builtin", operation: "campaignSaveTemplate" }]),
  });
  try {
    await other.press("Campaigns");
    await other.press("Templates");
    await other.at("actions");
    await other.press("List templates");
    await other.at("task");
    ok(!other.api.calls.some((c) => c.includes("campaignSaveTemplate")), "invented list operation");
    ok(!!other.find("Back"), "unhandled task stranded user");
  } finally {
    await other.stop();
  }
});

test("MI3 restores the actual row and scroll offset after reordering and hides stale actions", async () => {
  let selected = true;
  const record = { id: "a", name: "Summer feature" };
  const page = navigatorAt({
    myApps: catalogue([campaigns]),
    appForMe: (args) => described(campaigns, args.recordId && selected ? [listTask, offer("publish")] : [listTask]),
    templatesForAccount: () =>
      selected ? rows(record, { id: "b", name: "Winter" }) : rows({ id: "b", name: "Winter" }, record),
  });
  try {
    await page.press("Campaigns");
    await page.press("Templates");
    await page.at("records");
    const select = page.find("Summer feature")!;
    ok(!!select, "record missing");
    select.focus();
    const older = page.host.style.cssText;
    page.host.style.height = "220px";
    page.host.style.overflow = "auto";
    page.host.scrollTop = 50;
    const top = page.host.scrollTop;
    ok(top > 0, "fixture must scroll");
    select.click();
    await page.at("record");
    await page.press("Publish");
    await page.at("task");
    selected = false;
    history.go(-2);
    await page.at("records");
    same(document.activeElement, page.find("Summer feature"), "focus must follow identity, not index");
    same(page.host.scrollTop, top, "scroll offset restored");
    page.host.style.cssText = older;
    history.go(2);
    await page.at("problem");
    ok(!page.host.textContent?.includes("Choose publish."), "stale action survived forward");
  } finally {
    await page.stop();
  }
});

test("MI3 discards permission changes during an outstanding read and on a restored browser page", async () => {
  let allowed = true,
    first = true;
  const pending = later<ApiOutcome>();
  const page = navigatorAt({
    myApps: () => catalogue(allowed ? [campaigns] : [], allowed ? stamp : "b".repeat(64)),
    appForMe: () => (first ? pending.call() : described(campaigns, [listTask])),
  });
  try {
    await page.press("Campaigns");
    await until("outstanding read", () => page.api.calls.some((c) => c.includes("appForMe")));
    allowed = first = false;
    pending.answer(described(campaigns, [listTask]));
    await until("late response discarded", () => page.host.dataset.step === "home" && !page.find("Campaigns"));
    allowed = true;
    window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true }));
    await page.press("Campaigns");
    await page.at("app");
    ok(page.find("Templates"), "the app's kind");
    allowed = false;
    window.dispatchEvent(new PageTransitionEvent("pagehide", { persisted: true }));
    window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true }));
    await until("fresh Home", () => page.host.dataset.step === "home" && !page.find("Campaigns"));
    ok(!page.find("Templates"), "cached app survived restoration");
  } finally {
    await page.stop();
  }
});

test("MI3 names distinct reads and restores the server cursor without storing it in history", async () => {
  const shop = summary("deployables", "Deployables");
  const list = {
    ...listTask,
    id: "deployableInventory.list",
    operation: "deployableInventory",
    channel: "builtin",
    subject: "website",
    effect: "List websites.",
  };
  const details = { ...offer("read", "website"), id: "details.read", confirm: false, effect: "Review placement." };
  const report = { ...details, id: "report.read", subject: "website reports", effect: "Review reports." };
  // Home lists Deployables once, by its page of its own: its screen in the
  // workspace opens from its address.
  const page = navigatorAt(
    {
      myApps: catalogue([shop]),
      appForMe: (args) => described(shop, args.recordId ? [list, details, report] : [list]),
      deployableInventory: (args) =>
        args.after === "cursor2"
          ? rows({ records: [{ id: "sample", label: "Second site" }] })
          : rows({ records: [{ id: "one", label: "First site" }], next: "cursor2" }),
    },
    undefined,
    "/apps/deployables?account=self",
  );
  try {
    await page.at("app");
    await page.press("Websites");
    await page.at("records");
    await page.press("Next");
    await page.press("Second site");
    await page.at("record");
    ok(page.find("View website") && page.find("View website reports"), "ambiguous read actions");
    ok(!JSON.stringify(history.state).includes("cursor2"), "cursor leaked to history");
    await page.press("Back");
    await page.at("records");
    same(document.activeElement, page.find("Second site"), "lost server page");
    await page.press("Previous");
    await page.at("records");
    ok(page.find("First site") && !page.find("Second site"), "previous server page");
  } finally {
    await page.stop();
  }
});

test("MI3 requires the inventory offer to launch a website flow from either app", async () => {
  const shop = summary("deployables", "Deployables");
  const sales = summary("commerce", "Commerce");
  const answers: Record<string, ApiAnswer> = {
    myApps: catalogue([shop, sales]),
    appForMe: (args) => described(args.app === shop.id ? shop : sales, []),
  };
  const page = navigatorAt(answers);
  try {
    await page.press("Commerce");
    await page.at("app");
    ok(!page.find("Choose website"), "missing inventory offer");
    await page.press("Back");
    await page.at("home");
  } finally {
    await page.stop();
  }
  // Home lists Deployables once, by its page of its own: its screen in the
  // workspace opens from its address.
  const own = navigatorAt(answers, undefined, "/apps/deployables?account=self");
  try {
    await own.at("app");
    ok(!own.find("Open Deployables"), "site launch without inventory");
  } finally {
    await own.stop();
  }
});

test("MI3 selects only the reviewed record fields for other campaign, branding and fleet reads", async () => {
  const name = "Visible name";
  const hidden = "private attribute";
  const ordinary = rows({ id: "chosen", name, hidden });
  for (const [appID, operation, kind, answer] of [
    ["campaigns", "audiences", "audience", ordinary],
    ["campaigns", "journeys", "journey", ordinary],
    ["campaigns", "senderIdentitiesForAccount", "sender", rows({ id: "chosen", fromName: name, email: hidden })],
    ["branding", "brandKitList", "kit", rows({ kitId: "chosen", name, revision: hidden })],
    ["fleet", "fleetMachines", "machine", rows({ machines: [{ agent: { ID: "chosen" }, name, owner: hidden }] })],
  ] as const) {
    const list = {
      ...listTask,
      id: operation + ".list",
      operation,
      subject: "item",
      effect: "List items.",
      channel: appID === "campaigns" ? "query" : "builtin",
    };
    // A kind of the app's whose list is the reviewed list of these records.
    const app = { ...summary(appID, "Tools"), kinds: [{ id: kind, name: "item", plural: "items", list: list.id }] };
    const page = navigatorAt({
      myApps: catalogue([app]),
      appForMe: (args) => described(app, args.recordId ? [list, offer("edit", kind)] : [list]),
      [operation]: answer,
    });
    try {
      await page.press("Tools");
      await page.press("Items");
      await page.at("records");
      ok(!page.host.textContent?.includes(hidden), "unreviewed fields for " + operation);
      await page.press(name);
      await page.at("record");
      ok(page.find("Edit"), "missing selection for " + operation);
      ok(
        page.api.calls.some((c) => c.includes('recordId: "chosen"') && c.includes('recordType: "' + kind + '"')),
        "wrong reference",
      );
      ok(!page.api.calls.some((c) => c.includes(hidden)), "private attribute in call");
    } finally {
      await page.stop();
    }
  }
});

const fieldInput = (name: string, source = "input", required = true, extra: object = {}) => ({
  name,
  source,
  required,
  type: "string",
  ...extra,
});
const versionInput = (value: string) => fieldInput("expectedVersion", "fixed", false, { value });
const audienceList = {
  ...listTask,
  id: "audiences.list",
  operation: "audiences",
  subject: "audience",
  effect: "List audiences.",
};
const audienceRead = { ...audienceList, id: "audienceById.read", operation: "audienceById", intent: "read" };
function audienceTask(version: string) {
  const create = version === "new",
    intent = create ? "create" : "edit";
  return {
    id: "campaignSaveAudience." + intent,
    subject: "audience",
    operation: "campaignSaveAudience",
    channel: "builtin",
    shape: "one",
    intent,
    effect: "Save audience settings.",
    confirm: true,
    outputs: ["audienceId", "status", "saved"],
    inputs: [
      versionInput(version),
      fieldInput("audienceId", create ? "generated" : "record"),
      fieldInput("accountId", "account"),
      fieldInput("name"),
      fieldInput("description", "input", false),
      fieldInput("confirmation", "input", false, { choices: ["none", "required"] }),
      fieldInput("status", "input", false, { choices: ["active", "archived"] }),
    ],
  };
}
function formSite(options: { save?: ApiAnswer; change?: (task: ReturnType<typeof audienceTask>) => object; start?: string } = {}) {
  const data = { name: "Summer", description: "A note", status: "active", confirmation: "required", id: "chosen" };
  let version = stamp,
    scope = stamp;
  const saved: Record<string, string | number>[] = [];
  const task = (v: string) => options.change?.(audienceTask(v)) ?? audienceTask(v);
  const page = navigatorAt({
    myApps: () => catalogue([campaigns], scope),
    appForMe: (args) =>
      described(
        campaigns,
        [audienceList, task("new"), ...(args.recordId ? [audienceRead, task(version)] : [])],
        [],
        scope,
      ),
    audiences: () => rows({ ...data }),
    audienceById: () => rows({ ...data }),
    campaignSaveAudience: (args) => {
      saved.push({ ...args });
      if (options.save) return typeof options.save === "function" ? options.save(args) : options.save;
      Object.assign(data, { ...args, id: args.audienceId });
      version = "d".repeat(64);
      return rows({ audienceId: args.audienceId, status: args.status, saved: true });
    },
  }, undefined, options.start);
  const enter = async (edit = false) => {
    await page.press("Campaigns");
    await page.press("Audiences");
    await page.at("records");
    if (edit) await page.press(data.name);
    await page.press(edit ? "Edit" : "Create");
  };
  const field = (name: string) =>
    page.host.querySelector<HTMLInputElement | HTMLTextAreaElement>('[name="' + name + '"]')!;
  return {
    ...page,
    saved,
    data,
    enter,
    field,
    stale() {
      version = "c".repeat(64);
    },
    switch() {
      scope = "b".repeat(64);
    },
  };
}

test("MI3 new form validates locally, keeps safe drafts across both Back controls and discards on Cancel", async () => {
  const p = formSite();
  try {
    await p.enter();
    await p.at("edit");
    same(p.host.querySelectorAll(".mi-field,.mi-choice").length, 4, "only person fields");
    const name = p.field("name");
    await p.press("Review");
    same(document.activeElement, name, "first invalid control");
    same(name.getAttribute("aria-invalid"), "true", "inline validation");
    name.value = "a".repeat(201);
    await p.press("Review");
    same(p.host.dataset.step, "edit", "length limit");
    name.value = "Local readers";
    p.field("description").value = "First\nSecond";
    history.back();
    await p.at("records");
    await p.press("Create");
    await p.at("edit");
    same(p.field("name").value, "Local readers", "browser back lost draft");
    await p.press("Review");
    await p.at("review");
    ok(p.host.textContent?.includes("Local readers"), "missing summary");
    // A review keeps the address of its form, which names the app and the task only.
    ok(!/Local readers|First|campaign|draft/.test(JSON.stringify(history.state)), "draft in history");
    same(location.pathname + location.search, "/apps/campaigns/audience/campaignSaveAudience.create?account=self", "review address");
    ok(!/Local readers|First|draft/i.test(location.href), "draft in address");
    await p.press("Back");
    await p.at("edit");
    same(p.field("description").value, "First\nSecond", "lost notes");
    await p.press("Review");
    await p.at("review");
    await p.press("Cancel");
    await p.at("records");
    await p.press("Create");
    await p.at("edit");
    same(p.field("name").value, "", "cancelled draft restored");
    same(p.saved.length, 0, "unconfirmed write");
  } finally {
    await p.stop();
  }
});

test("MI3 edit preloads current fields, reviews consequences and returns to the fresh selected record", async () => {
  const p = formSite();
  try {
    await p.enter(true);
    await p.at("edit");
    same(p.field("name").value, "Summer", "prefill");
    p.field("name").value = 'Café "evening"';
    p.field("description").value = "";
    p.host.querySelector<HTMLInputElement>('input[value="archived"]')!.click();
    await p.press("Review");
    await p.at("review");
    ok(
      p.host.textContent?.includes("Summer") &&
        p.host.textContent?.includes("Archived") &&
        p.host.textContent?.includes("Clear"),
      "missing effects",
    );
    same(p.saved.length, 0, "review wrote data");
    await p.press("Confirm");
    await p.at("record");
    same(p.saved.length, 1, "one save");
    const args = p.saved[0]!;
    same(args.expectedVersion, stamp, "wrong precondition");
    same(args.accountId, "self", "wrong account");
    same(args.audienceId, "chosen", "lost target");
    same(args.confirmation, "required", "changed untouched value");
    same(args.description, "", "clear description");
    ok(p.host.textContent?.includes('Café "evening"'), "record title not refreshed");
    ok(p.host.querySelector('[role="status"]')?.textContent?.includes("saved"), "success not announced");
    await p.press("Back");
    await p.at("records");
    ok(p.find('Café "evening"'), "list stale");
    history.forward();
    await p.at("record");
    history.forward();
    await settled();
    same(p.saved.length, 1, "replayed write");
  } finally {
    await p.stop();
  }
});

test("MI3 create generates one identifier, ignores repeat confirmation and routes to that record", async () => {
  const wait = later<ApiOutcome>();
  const p = formSite({ save: () => wait.call() });
  try {
    await p.enter();
    await p.at("edit");
    p.field("name").value = "New audience";
    await p.press("Review");
    await p.at("review");
    const confirm = p.find("Confirm")!;
    confirm.click();
    confirm.click();
    await until("save", () => p.saved.length === 1);
    const args = p.saved[0]!;
    same(args.expectedVersion, "new", "creation marker");
    ok(!!args.audienceId, "generated ID");
    wait.answer(rows({ audienceId: args.audienceId, status: "active", saved: true }));
    await p.at("record");
    same(p.saved.length, 1, "duplicate submission");
    ok(
      p.api.calls.some((c) => c.includes("appForMe") && c.includes(String(args.audienceId))),
      "no scoped return",
    );
    await p.press("Back");
    await p.at("records");
  } finally {
    await p.stop();
  }
});

test("MI3 recovery preserves fields, requires a fresh review and never replays uncertain writes", async () => {
  let count = 0;
  const p = formSite({
    save: () =>
      ++count === 1
        ? { kind: "refused", code: "InvalidArgument", reference: "", protocol: "VALIDATION_FAILED" }
        : { kind: "unreachable" },
  });
  try {
    await p.enter(true);
    await p.at("edit");
    p.field("name").value = "Draft";
    await p.press("Review");
    await p.press("Confirm");
    await p.at("recovery");
    await p.press("Back");
    await p.at("edit");
    same(p.field("name").value, "Draft", "lost refused value");
    p.field("name").value = "Revised";
    await p.press("Review");
    await p.press("Confirm");
    await p.at("recovery");
    same(p.saved.length, 2, "no implicit retry");
    ok(!p.find("Confirm"), "unsafe retry");
    p.data.name = "Revised";
    p.stale();
    await p.press("Check result");
    await p.at("record");
    same(p.saved.length, 2, "replayed after checking");
  } finally {
    await p.stop();
  }
});

test("MI3 checks the version and scope again on Confirm and invalidates obsolete reviews", async () => {
  const p = formSite();
  try {
    await p.enter(true);
    await p.at("edit");
    p.field("name").value = "Older";
    await p.press("Review");
    await p.at("review");
    p.data.name = "Newer";
    p.stale();
    await p.press("Confirm");
    await p.at("conflict");
    same(p.saved.length, 0, "stale overwrite");
    ok(p.host.textContent?.includes("Older"), "conflict lost draft");
    await p.press("Reload current");
    await p.at("edit");
    same(p.field("name").value, "Newer", "reload stale");
    p.field("name").value = "Revised";
    await p.press("Review");
    await p.at("review");
    p.switch();
    await p.press("Confirm");
    await p.at("home");
    same(p.saved.length, 0, "changed scope wrote");
    await p.enter();
    await p.at("edit");
    same(p.field("name").value, "", "draft crossed account");
  } finally {
    await p.stop();
  }
});

test("MI3 will not render unknown operands, extra fields or an altered task as an editor", async () => {
  for (const change of [
    (t: ReturnType<typeof audienceTask>) => ({ ...t, inputs: [...t.inputs, fieldInput("secret")] }),
    (t: ReturnType<typeof audienceTask>) => ({
      ...t,
      inputs: t.inputs.map((f) => (f.name === "accountId" ? fieldInput("accountId") : f)),
    }),
    (t: ReturnType<typeof audienceTask>) => ({ ...t, operation: "packageRegisterSource" }),
    (t: ReturnType<typeof audienceTask>) => ({ ...t, confirm: false }),
  ]) {
    const p = formSite({ change });
    try {
      await p.enter();
      await p.at("task");
      ok(!p.find("Review"), "unexpected editor");
      same(p.saved.length, 0, "unapproved operation");
    } finally {
      await p.stop();
    }
  }
});

test("MI3 Fleet rename uses the same form lifecycle with byte limits and no account input", async () => {
  const fleet = summary("fleet", "Fleet");
  const list = {
    ...listTask,
    subject: "machine",
    id: "fleetMachines.list",
    operation: "fleetMachines",
    channel: "builtin",
    effect: "List machines.",
  };
  const rename = {
    id: "fleetRename.rename",
    subject: "machine",
    intent: "rename",
    shape: "one",
    operation: "fleetRename",
    channel: "builtin",
    confirm: true,
    effect: "Rename the selected machine.",
    inputs: [versionInput(stamp), fieldInput("id", "record"), fieldInput("name")],
    outputs: ["ok"],
  };
  let sent: Record<string, string | number> | undefined;
  const p = navigatorAt({
    myApps: catalogue([fleet]),
    appForMe: (args) => described(fleet, args.recordId ? [list, rename] : [list]),
    fleetMachines: () =>
      rows({ machines: [{ agent: { ID: "mine" }, name: sent?.name ?? "Current label", owner: "hidden" }] }),
    fleetRename: (args) => {
      sent = args;
      return rows({ ok: true });
    },
  });
  try {
    await p.press("Fleet");
    await p.press("Machines");
    await p.at("records");
    await p.press("Current label");
    await p.press("Rename");
    await p.at("edit");
    const input = p.host.querySelector<HTMLInputElement>('[name="name"]')!;
    same(input.value, "Current label", "fleet prefill");
    input.value = "é".repeat(61);
    await p.press("Review");
    same(input.getAttribute("aria-invalid"), "true", "UTF-8 limit");
    input.value = "Lab computer";
    await p.press("Review");
    await p.press("Confirm");
    await p.at("record");
    same(sent?.id, "mine", "machine ID");
    same(sent?.expectedVersion, stamp, "version");
    ok(!sent?.accountId, "unexpected explicit account");
    ok(p.host.textContent?.includes("Lab computer") && !p.host.textContent?.includes("hidden"), "wrong projection");
  } finally {
    await p.stop();
  }
});

test("MI3 form keeps unfinished input exactly as typed until review and supports keyboard submission", async () => {
  const p = formSite();
  try {
    await p.enter();
    await p.at("edit");
    const name = p.field("name");
    name.value = "In progress ";
    p.field("description").value = "One\n";
    await p.press("Back");
    await p.at("records");
    await p.press("Create");
    await p.at("edit");
    same(p.field("name").value, "In progress ", "trailing space lost");
    same(p.field("description").value, "One\n", "line break lost");
    p.field("name").dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
    await p.at("review");
    same(p.saved.length, 0, "keyboard bypassed review");
    history.back();
    await p.at("edit");
    p.field("name").value = "Changed";
    history.forward();
    await until("old review invalid", () => p.host.dataset.step === "recovery" || p.host.dataset.step === "edit");
    ok(!p.find("Confirm"), "stale confirmation enabled");
  } finally {
    await p.stop();
  }
});

test("MI3 stale form can compare and keep edits without overwriting other changed fields", async () => {
  const p = formSite();
  try {
    await p.enter(true);
    await p.at("edit");
    p.field("name").value = "My label";
    await p.press("Review");
    await p.at("review");
    p.data.name = "Server label";
    p.data.description = "Another edit";
    p.stale();
    await p.press("Confirm");
    await p.at("conflict");
    ok(p.host.textContent?.includes("Server label") && p.host.textContent.includes("My label"), "missing comparison");
    await p.press("Keep my edits");
    await p.at("edit");
    same(p.field("name").value, "My label", "lost draft");
    same(p.field("description").value, "Another edit", "clobbered server change");
    same(p.saved.length, 0, "rebasing wrote data");
    await p.press("Review");
    await p.press("Confirm");
    await p.at("record");
    same(p.saved[0]?.expectedVersion, "c".repeat(64), "wrong reviewed version");
    same(p.saved[0]?.description, "Another edit", "lost concurrent edit");
  } finally {
    await p.stop();
  }
});

test("MI3 leaving during a save does not redirect a later page or enable duplicate submission", async () => {
  const pending = later<ApiOutcome>();
  const p = formSite({ save: () => pending.call() });
  try {
    await p.enter(true);
    await p.at("edit");
    p.field("name").value = "Sent label";
    await p.press("Review");
    await p.press("Confirm");
    await until("in flight", () => p.saved.length === 1);
    history.go(-2);
    await p.at("record");
    p.data.name = "Sent label";
    p.stale();
    pending.answer(rows({ audienceId: "chosen", status: "active", saved: true }));
    await settled();
    same(p.host.dataset.step, "record", "late redirect");
    await p.press("Edit");
    await p.at("recovery");
    ok(!p.find("Confirm"), "submission still armed");
    await p.press("Check result");
    await p.at("record");
    same(p.saved.length, 1, "replayed save");
    ok(p.host.textContent?.includes("Sent label"), "lost verified result");
  } finally {
    await p.stop();
  }
});

test("MI3 a mismatched receipt cannot redirect to another record or trigger a second create", async () => {
  const p = formSite({ save: rows({ saved: true, status: "active", audienceId: "wrong" }) });
  try {
    await p.enter();
    await p.at("edit");
    p.field("name").value = "First";
    await p.press("Review");
    await p.press("Confirm");
    await p.at("recovery");
    ok(!p.api.calls.some((c) => c.includes("wrong")), "used foreign receipt");
    await p.press("Check result");
    await p.at("recovery");
    same(p.saved.length, 1, "retried create");
    await p.press("Back");
    await p.at("edit");
    same(p.field("name").value, "First", "missing draft");
    await p.press("Review");
    await p.at("review");
    await p.press("Confirm");
    await p.at("recovery");
    same(p.saved[1]?.audienceId, p.saved[0]?.audienceId, "retry generated duplicate ID");
  } finally {
    await p.stop();
  }
});

test("MI3 late refusal after an access change cannot expose the previous draft", async () => {
  const pending = later<ApiOutcome>();
  const p = formSite({ save: () => pending.call() });
  try {
    await p.enter();
    await p.at("edit");
    p.field("name").value = "Previous draft";
    await p.press("Review");
    await p.press("Confirm");
    await until("sent", () => p.saved.length === 1);
    p.switch();
    pending.answer({ kind: "refused", code: "InvalidArgument", reference: "" });
    await p.at("home");
    ok(!p.host.textContent?.includes("Previous draft"), "previous content shown");
    await p.enter();
    await p.at("edit");
    same(p.field("name").value, "", "draft survived permission change");
  } finally {
    await p.stop();
  }
});

// Fixtures for the shared data lifecycle tests.
export { navigatorAt, pageAt, catalogue, campaigns, described, declared, listTask, until, formSite, audienceList, audienceTask, summary, fieldInput, appOffer, noticeText, NO_SESSION, USER };

test("MI5 apps compact choices present the declaration guidance", async () => {
  const p = formSite({
    change: (t) => ({
      ...t,
      inputs: t.inputs.map((f) =>
        f.name === "confirmation" ? { ...f, description: "Confirm the address first." } : f,
      ),
    }),
  });
  try {
    await p.enter();
    await p.at("edit");
    const set = p.host.querySelector('input[name="confirmation"]')?.closest("fieldset");
    const hint = set?.querySelector(".mi-hint");
    ok(
      hint?.textContent === "Confirm the address first." &&
        hint.id &&
        set?.getAttribute("aria-describedby") === hint.id,
      "missing choice guidance",
    );
  } finally {
    await p.stop();
  }
});

const appOffer = (
  operation: string,
  subject: string,
  intent: string,
  outputs: string,
  inputs: object[] = [],
  channel = "builtin",
  shape = "one",
) => ({
  id: operation + "." + intent,
  operation,
  subject,
  intent,
  channel,
  shape,
  inputs,
  outputs: outputs.split(" "),
  effect: "Review this selection.",
});
const platform = summary("pipelines", "Pipelines");
const repositories = appOffer("listPlatformRepositories", "repository", "list", "repositories", [], "builtin", "many");
for (const width of [390, 1160]) {
  test("MI5 apps permitted repositories show only safe platform details at " + width, async () => {
    const page = navigatorAt({
      myApps: catalogue([platform]),
      appForMe: described(platform, [repositories]),
      listPlatformRepositories: rows({
        repositories: [{ name: "Engine", version: "v1", repoUrl: "private-url", secret: "hidden" }],
      }),
    });
    try {
      page.host.style.width = width + "px";
      await page.press("Pipelines");
      await page.press("Repository");
      await page.press("Review this selection");
      await until(
        "platform details",
        () => page.host.textContent!.includes("Engine") && page.host.textContent!.includes("v1"),
      );
      ok(
        !/private-url|hidden/.test(page.host.textContent!) && page.host.scrollWidth <= page.host.clientWidth,
        "unreviewed data or overflow",
      );
      await page.press("Back");
      await page.at("actions");
      same(page.api.calls.filter((c) => c.includes("listPlatformRepositories")).length, 1, "one explicit read");
    } finally {
      await page.stop();
    }
  });
  test("MI5 apps personal sign-in records, independent page and revocation at " + width, async () => {
    const app = summary("identity", "Identity");
    const keys = appOffer("passkeysForSelf", "passkeys", "read", "label active createdAt", [], "query", "many");
    let removed = false;
    const page = navigatorAt({
      myApps: catalogue([app]),
      appForMe: () => described(app, removed ? [] : [keys]),
      passkeysForSelf: rows(
        ...Array.from({ length: 10 }, (_, i) => ({
          label: "Personal key " + i,
          active: true,
          credentialId: "private-material",
        })),
      ),
    });
    try {
      page.host.style.width = width + "px";
      await page.press("Identity");
      await page.press("Passkeys");
      await page.press("View passkeys");
      await until("projected page", () => !!page.find("Next"));
      ok(
        page.host.textContent?.includes("Personal key 0") && !page.host.textContent?.includes("private-material"),
        "unexpected projection",
      );
      ok(!JSON.stringify(history.state).includes("Personal key"), "history retained result");
      await page.press("Next");
      await until("next", () => page.host.textContent!.includes("Personal key 9"));
      removed = true;
      await page.press("Refresh");
      await page.at("home");
      ok(!page.host.textContent?.includes("Personal key"), "stale list");
    } finally {
      await page.stop();
    }
  });
}
test("MI5 apps changed projections never execute a discovered name", async () => {
  for (const spec of [
    { ...repositories, channel: "query" },
    { ...repositories, outputs: ["repositories", "secret"] },
    { ...repositories, inputs: [fieldInput("owner")] },
    { ...repositories, operation: "sourceCredentialCreate" },
  ]) {
    const page = navigatorAt({ myApps: catalogue([platform]), appForMe: described(platform, [spec]) });
    try {
      await page.press("Pipelines");
      await page.press("Repository");
      await page.press("Review this selection");
      await page.at("task");
      ok(!page.api.calls.some((c) => c.includes(spec.operation)), "unknown operation dispatched");
    } finally {
      await page.stop();
    }
  }
});

test("MI5 apps Interface routes into the existing personal look screen", async () => {
  const app = summary("interface", "Interface");
  const look = appOffer("interfaceLookRead", "preferences", "read", "look kit density mode snoozedAt", [
    fieldInput("accountId", "account"),
  ]);
  const page = navigatorAt({ myApps: catalogue([app]), appForMe: described(app, [look]) });
  try {
    await page.press("Interface");
    await page.press("Preferences");
    await page.press("View preferences");
    await page.press("Open Your look");
    await until("look page", () => page.address.pathname === "/look");
  } finally {
    await page.stop();
  }
});

test("MI5 apps Email directs the owner to the protected setup without credentials", async () => {
  const app = summary("email", "Email");
  const page = navigatorAt({
    myApps: catalogue([app]),
    appForMe: described(app, [], [{ id: "email.connection", title: "Connect delivery" }]),
  });
  try {
    await page.press("Email");
    await page.press("Protected workflows");
    await page.press("Connect delivery");
    await page.at("workflow");
    ok(page.host.textContent!.includes("email-connection"), "missing protected route");
    ok(
      !page.host.querySelector("input") && !page.api.calls.some((c) => c.includes("emailSetConnection")),
      "credential collection",
    );
  } finally {
    await page.stop();
  }
});

const kitApp = summary("branding", "Branding");
const accountField = fieldInput("accountId", "account");
const kitList = {
  ...appOffer("brandKitList", "brand kit", "list", "kitId name", [accountField], "builtin", "many"),
  effect: "List active kits.",
};
const chooseKit = {
  ...appOffer("brandKitSelectDefault", "brand kit", "default", "kitId isDefault", [
    accountField,
    fieldInput("kitId", "record"),
    fieldInput("expectedDefaultId", "fixed", true, { value: "starter" }),
  ]),
  confirm: true,
};
for (const lost of [false, true])
  test("MI5 apps kit confirmation binds the current default and checks the pending grant " + lost, async () => {
    let permit = true,
      written = false;
    const page = navigatorAt({
      myApps: catalogue([kitApp]),
      appForMe: (args) => described(kitApp, [kitList, ...(args.recordId && permit ? [chooseKit] : [])]),
      brandKitList: rows({ kitId: "good", name: "Ocean" }),
      brandKitResolve: rows({ kitId: "good", name: "Ocean", revision: stamp, isDefault: false }),
      brandKitSelectDefault: (args) => {
        same(args, { accountId: "self", kitId: "good", expectedDefaultId: "starter" }, "scoped change");
        written = true;
        permit = false;
        return rows({ kitId: "good", isDefault: true });
      },
    });
    try {
      await page.press("Branding");
      await page.press("Brand kits");
      await page.at("records");
      await page.press("Ocean");
      await page.press("Default");
      await until("confirm", () => !!page.find("Confirm"));
      ok(!written, "write before confirmation");
      if (lost) permit = false;
      await page.press("Confirm");
      await page.at(lost ? "home" : "record");
      same(written, !lost, "grant changed");
      same(
        page.api.calls.filter((c) => c.includes("brandKitSelectDefault")).length,
        lost ? 0 : 1,
        "unexpected write count",
      );
    } finally {
      await page.stop();
    }
  });

const identityApp = summary("identity", "Identity");
const accountChange = {
  ...appOffer(
    "accountSwitch",
    "account",
    "switch",
    "accountId setBy",
    [fieldInput("accountId", "previous")],
    "session",
  ),
  id: "accounts.switch",
};
for (const revoked of [false, true])
  test("MI5 apps account change rechecks current membership " + revoked, async () => {
    let available = true;
    const page = navigatorAt({
      myApps: catalogue([identityApp]),
      appForMe: described(identityApp, [accountChange]),
      myAccounts: () =>
        rows({
          sessionAccountId: "self",
          accounts: [
            { accountId: "self", name: "First" },
            ...(available ? [{ accountId: "second", name: "Second" }] : []),
          ],
        }),
      accountSwitch: rows({ accountId: "second", setBy: "chosen" }),
    });
    try {
      await page.press("Identity");
      await page.press("Account");
      await page.press("Switch");
      await page.at("edit");
      const option = page.host.querySelector<HTMLInputElement>('input[name="accountId"]');
      ok(option && option.value === "second", "only an existing membership");
      option.click();
      await page.press("Review");
      await page.at("review");
      ok(!JSON.stringify(history.state).includes("second"), "private selection");
      if (revoked) available = false;
      await page.press("Confirm");
      await page.at("home");
      same(
        page.api.calls.filter((c) => c.includes("accountSwitch")),
        revoked ? [] : ['builtin accountSwitch(accountId: "second")'],
        "membership recheck",
      );
    } finally {
      await page.stop();
    }
  });

test("MI5 apps name changes use only the authenticated self route", async () => {
  const task = appOffer(
    "updateMyName",
    "profile",
    "edit",
    "firstName lastName displayName",
    [fieldInput("firstName"), fieldInput("lastName", "input", false), fieldInput("displayName")],
    "mutation",
  );
  const user = appOffer(
    "currentUser",
    "profile",
    "read",
    "displayName firstName lastName primaryEmail avatar",
    [],
    "query",
  );
  const page = navigatorAt({
    myApps: catalogue([identityApp]),
    appForMe: described(identityApp, [task, user]),
    currentUser: rows({ firstName: "First", lastName: "Initial", displayName: "Before", unrelated: "untouched" }),
  });
  try {
    await page.press("Identity");
    await page.press("Profile");
    await page.press("Edit");
    await page.at("edit");
    const input = page.host.querySelector<HTMLInputElement>('[name="displayName"]');
    ok(input && input.value === "Before", "current values");
    input.value = "After";
    await page.press("Review");
    await page.at("review");
    ok(
      !page.host.textContent?.includes("untouched") && !JSON.stringify(history.state).includes("After"),
      "unrelated field or history",
    );
    await page.press("Back");
    await page.at("edit");
    same(page.host.querySelector<HTMLInputElement>('[name="displayName"]')?.value, "After", "draft");
    await page.press("Cancel");
    await page.at("actions");
    ok(!page.api.calls.some((c) => c.includes("updateMyName")), "cancel wrote");
  } finally {
    await page.stop();
  }
});

test("MI5 apps the protected handoffs stay out of general calls", async () => {
  for (const [id, route, expected] of [
    ["identity", "passkeys", "passkey"],
    ["identity", "audit", "audit"],
    ["branding", "assets", "asset"],
    ["pipelines", "credentials", "credential"],
    ["email", "connection", "email-connection"],
    ["wholesale", "reveal", "wholesale-application"],
    ["wholesale", "intake", "wholesale-settings"],
  ] as const) {
    const app = summary(id, "Workspace");
    const page = navigatorAt({
      myApps: catalogue([app]),
      appForMe: described(app, [], [{ id: id + "." + route, title: "Private action" }]),
    });
    try {
      await page.press("Workspace");
      await page.press("Protected workflows");
      await page.press("Private action");
      await page.at("workflow");
      ok(page.host.textContent!.toLowerCase().includes(expected), "missing route for " + id + "." + route);
      ok(!page.host.querySelector("input,textarea,select"), "no private input");
      ok(
        page.api.calls.every((c) => !c.includes("Private action") && !c.includes(id + "." + route)),
        "workflow became an operation",
      );
    } finally {
      await page.stop();
    }
  }
});

test("MI5 apps personal edits reject unknown fields and never retry a change after renewal", async () => {
  let calls = 0;
  const api = httpApi(
    "",
    () => undefined,
    async () => ({ ok: true, value: {} }),
    {
      fetch: async (_, init) => {
        calls++;
        same(
          JSON.parse(String(init?.body)).query,
          'mutation updateMyPreferences(language: "en", notifications: false, timezone: "Etc/UTC")',
          "typed operands",
        );
        return new Response("", { status: 401 });
      },
    },
  );
  const original = { language: "en", notifications: "no", timezone: "Etc/UTC" };
  for (const bad of [
    { ...original, userId: "other" },
    { ...original, notifications: "true" },
    { ...original, timezone: "Mars/Olympus" },
    { ...original, language: 'en")' },
  ]) {
    let caught = false;
    try {
      await api.changeSelf!("updateMyPreferences", bad);
    } catch {
      caught = true;
    }
    ok(caught, "unreviewed profile field");
  }
  same(calls, 0, "no invalid submission");
  same((await api.changeSelf!("updateMyPreferences", original)).kind, "refused", "reauthorization");
  same(calls, 1, "submitted once");
});

test("MI5 apps stale branding list rows cannot cross accounts", async () => {
  const page = navigatorAt({
    myApps: catalogue([kitApp]),
    appForMe: described(kitApp, [kitList]),
    brandKitList: rows({ accountId: "other", kitId: "not-yours", name: "Private kit" }),
  });
  try {
    await page.press("Branding");
    await page.press("Brand kits");
    await until("private rows excluded", () => ["problem", "records"].includes(page.host.dataset.step ?? ""));
    ok(!page.host.textContent!.includes("Private kit"), "disclosed another account's kit");
  } finally {
    await page.stop();
  }
});

test("MI5 apps Home cannot label an unlisted active account as the primary owner", async () => {
  const { factsOf } = await import("../src/flow/home");
  for (const other of [[], [{ accountId: "chosen", name: "", role: "viewer" }]]) {
    const facts = factsOf(
      [],
      [
        {
          sessionAccountId: "chosen",
          accounts: [{ primary: true, name: "Primary", accountId: "self", role: "owner" }, ...other],
        },
      ],
      {},
    );
    same(facts.account, "chosen", "show the verified session selection when the name is missing");
    ok(facts.role !== "owner", "primary role retained after switch");
  }
});

// The directory uses the same personal preferences as the signed-in screens.
for (const width of [390, 1160]) {
  test("MI6 signed-in density, colour and local time reach directory details at " + width, async () => {
    const identity = summary("identity", "Identity");
    const keys = appOffer("passkeysForSelf", "passkeys", "read", "label active createdAt", [], "query", "many");
    const home = JSON.parse(JSON.stringify(builtinViews["os/home"]));
    home.density = "compact";
    home.mode = "dark";
    Object.assign(home.arrangement.options, { surface: "panel", actions: "end", brand: "name", collection: "tiles" });
    const page = navigatorAt({
      currentUser: rows({ displayName: "Example", preferences: { language: "de-DE", timezone: "America/Denver" } }),
      interfaceViewRead: rows(home),
      myApps: catalogue([identity]),
      appForMe: described(identity, [keys]),
      passkeysForSelf: rows({ label: "Browser", active: true, createdAt: "2026-06-04T01:30:00Z" }),
    });
    try {
      page.host.style.width = width + "px";
      await page.press("Identity");
      await page.press("Passkeys");
      await page.press("View passkeys");
      await page.at("details");
      same(page.host.dataset.density, "compact", "personal density");
      same(page.host.dataset.mode, "dark", "personal mode");
      same(page.host.dataset.surface, "panel", "panel style");
      same(page.host.dataset.actions, "end", "action alignment");
      same(page.host.dataset.brand, "name", "brand style");
      ok(
        page.host.textContent?.includes("19:30") && page.host.textContent.includes("America/Denver"),
        "apply timezone, including DST",
      );
      ok(!page.host.textContent?.includes("01:30:00Z"), "raw timestamp");
    } finally {
      await page.stop();
    }
  });
}

test("MI6 signed-in screen fallback keeps the last density and mode", async () => {
  const app = summary("interface", "Interface");
  const look = appOffer("interfaceLookRead", "preferences", "read", "look kit density mode snoozedAt", [
    { name: "accountId", source: "account", type: "string", required: true },
  ]);
  const home = JSON.parse(JSON.stringify(builtinViews["os/home"]));
  home.density = "roomy";
  home.mode = "dark";
  const page = navigatorAt({
    myApps: catalogue([app]),
    appForMe: described(app, [look]),
    interfaceViewRead: (a) => (a.screen === "os/home" ? rows(home) : rows()),
  });
  try {
    await page.at("home");
    menuItem(page.host, "Appearance")!.click();
    await until(
      "look",
      () =>
        page.address.pathname === "/look" &&
        !!page.host.dataset.step &&
        page.host.dataset.step !== "loading" &&
        page.host.dataset.step !== "home",
    );
    same(page.host.dataset.mode, "dark", "fallback mode");
    same(page.host.dataset.density, "roomy", "fallback density");
  } finally {
    await page.stop();
  }
});

import { Visit, formats } from "../src/flow/preferences";
import { reportFacts, rankValue } from "../src/flow/statistics";

test("MI6 formatting ignores unsupported inputs independently, keeps cents and labels report time", () => {
  const prefs = formats({ language: "de-DE", timezone: "America/Denver", notifications: false, secret: "unused" });
  same(Object.keys(prefs).sort(), ["language", "timezone"], "only presentation settings");
  same(formats({ language: "garbage!", timezone: "Mars/Olympus" }), {}, "ignore invalid settings");
  same(formats({ language: "de", timezone: "Mars/Olympus" }), { language: "de" }, "independent fallbacks");
  same(rankValue(123456, "currency:EUR:2", prefs.language), "EUR 1.234,56", "exact cents");
  const facts = reportFacts(
    [{ interval: "day", start: "2026-06-04T01:30:00Z", through: "2026-06-04T02:30:00Z" }],
    "day",
    false,
    "Europe/Berlin",
    "",
    prefs,
  );
  ok(
    facts.range?.includes("19:30") && facts.range.includes("America/Denver") && facts.range.includes("Europe/Berlin"),
    "display and reporting time zones",
  );
  same(reportFacts([], "day", false, "UTC", "", prefs), {}, "missing observations");
});
test("MI6 report choices are scoped and untrusted data does not become a period", () => {
  const scope = "a".repeat(64),
    other = "b".repeat(64);
  const visit = new Visit();
  const one = visit.reports("sites");
  one.remember("day");
  same(one.period(), null, "ignore the unscoped selection");
  visit.bind(scope);
  const report = visit.reports("sites");
  report.remember("month");
  report.remember("private-value");
  same(report.period(), "month", "closed choices");
  same(visit.reports("other").period(), null, "screen isolation");
  visit.bind(other);
  same(visit.reports("sites").period(), null, "session isolation");
  report.remember("year");
  same(visit.reports("sites").period(), null, "no stale write");
  visit.reset();
  same(report.period(), null, "closed lease");
});

for (const width of [390, 1160])
  test("MI6 private opt-in, validation, Back, completion and erase at " + width, async () => {
    const p = formSite();
    try {
      p.host.style.width = width + "px";
      const measure = async () => {
        await p.press("Usage measurement");
        await p.at("measurement");
      };
      const leave = async () => {
        await p.press("Back");
        await p.at("home");
      };
      await measure();
      ok(p.find("Turn on for this visit"), "default off");
      await p.press("Turn on for this visit");
      await until("on", () => !!p.find("Turn off and erase"));
      ok(!p.host.textContent?.includes("Audience · Create"), "no historical data");
      await leave();
      await p.enter();
      await p.at("edit");
      await p.press("Review");
      p.field("name").value = "Private fixture name";
      await p.press("Review");
      await p.at("review");
      await p.press("Back");
      await p.at("edit");
      await p.press("Review");
      await p.at("review");
      history.back();
      await p.at("edit");
      await p.press("Cancel");
      await p.at("records");
      await p.press("Create");
      await p.at("edit");
      p.field("name").value = "Second fixture name";
      await p.press("Review");
      await p.at("review");
      await p.press("Confirm");
      await p.at("record");
      for (let i = 0; i < 7 && p.host.dataset.step !== "home"; i++) {
        const n = history.state.at;
        await p.press("Back");
        await until("return", () => (history.state.at !== n && !!p.find("Back")) || p.host.dataset.step === "home");
      }
      await measure();
      const shown = p.host.textContent!;
      for (const part of ["Started 2", "Completed 1", "Cancelled 1", "Missing 1", "Recovered 1", "Repeated Back 1"])
        ok(shown.includes(part), part);
      ok(
        !/fixture name|chosen|@|Summer|private-value/.test(shown + JSON.stringify(history.state)),
        "sensitive content in counters",
      );
      ok(p.host.scrollWidth <= p.host.clientWidth + 1, "phone width");
      await p.press("Turn off and erase");
      await until("off", () => !!p.find("Turn on for this visit"));
      await p.press("Turn on for this visit");
      await until("reopened", () => !!p.find("Turn off and erase"));
      ok(!p.host.textContent?.includes("Started 2"), "prior counts remain");
    } finally {
      await p.stop();
    }
  });

import { Pilot } from "../src/flow/measurement";
test("MI6 opt-in has fixed dimensions, rejects sensitive workflows and expires", () => {
  let time = 0;
  const pilot = new Pilot(() => time);
  const begin = () => pilot.begin("fleet.fleetRename.rename");
  begin();
  pilot.finish();
  same(pilot.summary(), [], "off");
  pilot.enable();
  for (const key of [
    "__proto__",
    "passDigestKey",
    "person@sample.test",
    "identity.ownership",
    "commerceapp.commerceStatistics",
    "deployables.siteAccess",
    "fleet.fleetRename.rename.user",
  ]) {
    pilot.begin(key);
    pilot.finish();
  }
  same(pilot.summary(), [], "closed task list");
  for (const delay of [3000, 28000, 121000]) {
    begin();
    begin();
    pilot.invalid(false);
    pilot.ready();
    time += delay;
    pilot.finish();
    pilot.finish();
  }
  const stats = JSON.stringify(pilot.summary());
  for (const count of [
    "Started 3",
    "Completed 3",
    "Invalid 3",
    "Recovered 3",
    "Under 10 s 1",
    "10–59 s 1",
    "1 min or more 1",
  ])
    ok(stats.includes(count), count);
  ok(!stats.includes("121000"), "coarse duration only");
  time += 1800001;
  begin();
  same(pilot.summary(), [], "expired");
  ok(!pilot.enabled(), "expires without another interaction");
  pilot.enable();
  begin();
  pilot.disable();
  pilot.finish();
  same(pilot.summary(), [], "discard interrupted outcome");
});
test("MI6 scope changes erase observations and require a new decision", () => {
  const visit = new Visit();
  visit.bind("a".repeat(64));
  visit.pilot.enable();
  visit.pilot.begin("fleet.fleetRename.rename");
  visit.bind("b".repeat(64));
  visit.pilot.finish();
  same(visit.pilot.summary(), [], "cross-account data");
  ok(!visit.pilot.enabled(), "consent leaked");
  visit.reset();
});
test("MI6 signed-in workspace failure offers retry before opening app choices", async () => {
  const calls: string[] = [];
  const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS, myApps: catalogue([campaigns]) });
  const page = pageAt("/", "", [{ ok: true, value: SESSION }], () => api, {
    loadWorkspace: async (path) => {
      calls.push(path);
      if (calls.length === 1) throw Error();
      return import("../src/flow/navigation");
    },
  });
  try {
    await until("workspace unavailable", () => page.host.dataset.step === "problem");
    page.ports.clock.advance(PAUSE_MS);
    page.host.querySelector<HTMLButtonElement>('[data-action="retry"]')!.click();
    await until("workspace retry", () => page.host.textContent?.includes("Campaigns") === true);
    same(calls, ["/workspace.js", "/workspace.js?retry=1"], "fresh URL");
  } finally {
    await page.stop();
  }
});

test("MI6 usage controls require a verified scope and reset when access changes", async () => {
  let scope = "";
  const page = navigatorAt({ myApps: () => catalogue([], scope) });
  try {
    await until("directory unavailable", () => !!page.find("Try again"));
    ok(!page.find("Usage measurement"), "offered without a scope");
    scope = stamp;
    await page.press("Try again");
    await page.press("Usage measurement");
    await page.press("Turn on for this visit");
    await until("enabled", () => !!page.find("Turn off and erase"));
    scope = "b".repeat(64);
    await page.press("Back");
    await page.at("home");
    await page.press("Usage measurement");
    await page.at("measurement");
    ok(page.find("Turn on for this visit"), "carried consent to another scope");
  } finally {
    await page.stop();
  }
});

test("MI6 denied tab storage keeps period choices usable and measurement entirely in memory", () => {
  const { getItem, setItem } = Storage.prototype;
  let attempts = 0;
  const visit = new Visit();
  try {
    Storage.prototype.getItem = Storage.prototype.setItem = () => {
      attempts++;
      throw new DOMException("Storage blocked", "SecurityError");
    };
    visit.bind("a".repeat(64));
    const prefs = visit.reports("sites");
    same(prefs.period(), null, "safe default");
    prefs.remember("week");
    same(visit.reports("sites").period(), "week", "visit fallback");
    same(attempts, 2, "storage blocked on read and write");
    visit.pilot.enable();
    visit.pilot.begin("fleet.fleetRename.rename");
    visit.pilot.finish();
    same(visit.pilot.summary().length, 1, "in memory");
    visit.pilot.clear();
    same(visit.pilot.summary(), [], "counts erased");
    ok(visit.pilot.enabled(), "clear should keep the current opt-in");
    visit.reset();
    same(attempts, 2, "no storage touches from measurement");
  } finally {
    Storage.prototype.getItem = getItem;
    Storage.prototype.setItem = setItem;
    visit.reset();
  }
});
