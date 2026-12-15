// What a signed-in person sees: the page started as the window would start it,
// signed in with fake ports, then home or the way into a sandbox, each drawn
// from the view the API reads or from the page's own.
import { test, ok, same } from "./harness";
import { SESSION, fakeApi, fakePorts, fakeScreens, later, refused, rows, settled, unreachable, type ApiAnswer } from "./fakes";
import { own, primaries, role, stage, unstage } from "./fixtures";
import type { ApiOutcome, ApiPort, Result, Session } from "../src/ports";
import { plain } from "../src/draw/plain/plain";
import { PAUSE_MS } from "../src/flow/gate";
import { LOADING_DELAY_MS } from "../src/shell";
import { VIEW_TIMEOUT_MS } from "../src/http/views";
import type { WayToDraw } from "../src/draw/way";
import { httpApi } from "../src/http/api";
import { startPage, type PageAddress } from "../src/entry";
import { startSignedIn, type SignedInDeps } from "../src/signedin";
import builtinViews from "../src/builtin/views.json";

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
 * read, and the API the test makes.
 */
function pageAt(
  pathname: string,
  hash: string,
  refreshes: Result<Session>[],
  api: SignedInDeps["api"],
  o: { before?: (screen: string) => Result<unknown>; way?: WayToDraw } = {},
) {
  const log: string[] = [];
  const address = addressAt(pathname, hash, log);
  const ports = fakePorts();
  const answers = [...refreshes];
  ports.identity.refresh = () => {
    ports.calls.push("identity.refresh");
    return Promise.resolve(answers.shift() ?? NO_SESSION);
  };
  const reads: string[] = [];
  const left: string[] = [];
  const host = stage(1280);
  let inner: { stop(): void } | undefined;
  const deps: SignedInDeps = { identity: ports.identity, api, way: o.way ?? plain, clock: ports.clock, ownHost: OWN, leave: (a) => left.push(a) };
  const starting = startPage(
    host,
    address,
    () => Promise.resolve({ identity: "", api: "" }),
    () => ({ ...ports, views: { read: (screen) => (reads.push(screen), Promise.resolve(o.before ? o.before(screen) : unreachable())) }, way: plain }),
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

    primaries(page.host)[0]!.click();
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

/** The view of home in the brand, laid out in the frame top, as the API would answer it. */
function homeOnTop(name: string): ApiOutcome {
  const answer = viewNamed("os/home", name) as { kind: "rows"; rows: Record<string, unknown>[] };
  const arrangement = answer.rows[0]!["arrangement"] as Record<string, unknown>;
  const main = (arrangement["regions"] as Record<string, string[]>)["main"]!;
  arrangement["frame"] = "top";
  arrangement["regions"] = { bar: ["brand"], main: main.filter((r) => r !== "brand") };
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
    same(page.host.dataset.frame, "top", "the arrangement of the view read");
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
    same(page.host.dataset.frame, "center", "the arrangement once the late view comes");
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
    own<HTMLButtonElement>(page.host, '[data-action="sign-out"]')[0]!.click();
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
    const inner = startSignedIn(host, place, SESSION, () => Promise.reject(new Error("the shell could not sign out")), {
      identity: ports.identity,
      api: () => ended,
      way: plain,
      clock: ports.clock,
      ownHost: OWN,
      leave: () => {},
    });
    try {
      await until("the sign-out's failure is reported", () => seen.errors() === 2);
      await new Promise((resolve) => setTimeout(resolve, 50));
      same([seen.errors(), seen.rejections()], [2, 0], "errors and lone rejections after a sign-out fails");
    } finally {
      inner.stop();
      unstage();
    }
  } finally {
    seen.stop();
  }
});
