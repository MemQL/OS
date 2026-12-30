// What a signed-in person sees: the page started as the window would start it,
// signed in with fake ports, then home or the way into a sandbox, each drawn
// from the view the API reads or from the page's own.
import { test, ok, same } from "./harness";
import { LOOK_NAMES, SESSION, fakeApi, fakeOwnLook, fakePorts, fakeScreens, later, refused, rows, settled, unreachable, type ApiAnswer } from "./fakes";
import { drawnWhenSkinSettles, lookOf, own, ownerView, primaries, role, stage, teamView, unstage } from "./fixtures";
import type { ApiOutcome, ApiPort, IdentityPort, Result, Session } from "../src/ports";
import type { Reply } from "../src/flow/ownership";
import { plain } from "../src/draw/plain/plain";
import { PAUSE_MS } from "../src/flow/gate";
import { LOADING_DELAY_MS } from "../src/shell";
import { VIEW_TIMEOUT_MS } from "../src/http/views";
import type { WayToDraw } from "../src/draw/way";
import { httpApi } from "../src/http/api";
import { startPage, type PageAddress } from "../src/entry";
import { startSignedIn, type SignedInDeps } from "../src/signedin";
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
  o: {
    before?: (screen: string) => Result<unknown>;
    way?: WayToDraw;
    lookNames?: SignedInDeps["lookNames"];
    loadGenerated?: SignedInDeps["loadGenerated"];
    /** What Identity answers about the owner roles, on an instance that invites its owners. */
    ownership?: IdentityPort["ownership"];
    oneOwner?: boolean;
    loadOwnership?: SignedInDeps["loadOwnership"];
    loadTeam?: SignedInDeps["loadTeam"];
  } = {},
) {
  const log: string[] = [];
  const address = addressAt(pathname, hash, log);
  const ports = fakePorts();
  const answers = [...refreshes];
  ports.identity.refresh = () => {
    ports.calls.push("identity.refresh");
    return Promise.resolve(answers.shift() ?? NO_SESSION);
  };
  if (o.ownership) ports.identity.ownership = o.ownership;
  if (o.oneOwner) {
    ports.identity.oneOwner = true;
    ports.identity.team = (path, body, token) => (path === "ownership" ? o.ownership!(body, token) as Promise<Result<Record<string, unknown>>> : Promise.resolve({ ok: true, value: {} }));
  }
  const reads: string[] = [];
  const left: string[] = [];
  const host = stage(1280);
  let inner: { stop(): void } | undefined;
  const deps: SignedInDeps = {
    identity: ports.identity,
    api,
    way: o.way ?? plain,
    clock: ports.clock,
    ownHost: OWN,
    loadGenerated: o.loadGenerated,
    loadOwnership: o.loadOwnership,
    loadTeam: o.loadTeam,
    ...(o.ownership ? { passkey: ports.passkey, views: { read: async (screen: string) => ({ ok: true, value: o.oneOwner ? teamView(screen) : ownerView("ownership") }) } } : {}),
    leave: (a) => left.push(a),
    lookNames: o.lookNames ?? (() => Promise.resolve(LOOK_NAMES.map((l) => ({ ...l })))),
  };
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

test("the sign-in that ended earlier access says so first, then goes on to home", async () => {
  const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS });
  const page = pageAt("/", "", [NO_SESSION, { ok: true, value: { ...SESSION, earlierAccessEndedAt: "2026-12-24T05:30:00Z" } }], () => api);
  try {
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    primaries(page.host)[0]!.click();
    await until("the person is told", () => page.host.dataset.step === "access-ended");
    own<HTMLButtonElement>(page.host, '[data-action="continue"]')[0]!.click();
    await until("home is drawn", () => page.host.dataset.step === "home");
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

test("a sandbox's link waits behind what the person is told about their earlier access", async () => {
  const site = "b".repeat(64);
  const challenge = "c".repeat(64);
  const ticket = "d".repeat(64);
  const host = "test--demo.example.test";
  const api = fakeApi({ currentUser: USER, myAccounts: ACCOUNTS, siteSandboxAuthorizeBrowser: rows({ ticket }) });
  const page = pageAt("/sandbox", "#" + new URLSearchParams({ site, host, challenge }), [NO_SESSION, { ok: true, value: { ...SESSION, earlierAccessEndedAt: "2026-12-24T05:30:00Z" } }], () => api);
  try {
    same(page.address.hash, "", "the hash at once");
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    primaries(page.host)[0]!.click();
    await until("the person is told", () => page.host.dataset.step === "access-ended");
    same([page.left, api.calls.filter((c) => c.includes("siteSandboxAuthorizeBrowser"))], [[], []], "pages left for and tickets asked for before the person went on");
    own<HTMLButtonElement>(page.host, '[data-action="continue"]')[0]!.click();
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
    own<HTMLButtonElement>(page.host, '[data-action="sign-out"]')[0]!.click();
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
    own<HTMLButtonElement>(page.host, '[data-action="sign-out"]')[0]!.click();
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

    own<HTMLButtonElement>(page.host, '[data-action="sign-out"]')[0]!.click();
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
    own<HTMLButtonElement>(page.host, '[data-action="sign-out"]')[0]!.click();
    for (let i = 0; i < 5; i++) await settled();
    same(page.host.dataset.step, "home", "the step while the call is out");
    same(role(page.host, "title")?.textContent, "You're signed in", "the title while the call is out");
    same(own(page.host, "main")[0]?.getAttribute("aria-busy"), "true", "busy while the call is out");
    own<HTMLButtonElement>(page.host, '[data-action="screens"]')[0]!.click();
    own<HTMLButtonElement>(page.host, '[data-action="sign-out"]')[0]!.click();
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
    primaries(page.host)[0]!.click();
    await until("the Screens page is drawn", () => page.host.dataset.step === "manage");
    ok(document.activeElement === title(), `on the Screens page the focus is on ${document.activeElement?.outerHTML.slice(0, 60)}`);
    page.ports.clock.advance(PAUSE_MS);
    own<HTMLButtonElement>(page.host, '[data-action="home"]')[0]!.click();
    await until("home is drawn again", () => page.host.dataset.step === "home");
    ok(document.activeElement === title(), `back on home the focus is on ${document.activeElement?.outerHTML.slice(0, 60)}`);
    own<HTMLButtonElement>(page.host, '[data-action="sign-out"]')[0]!.click();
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

test("home's Your look opens /look, whose Home goes back", async () => {
  const api = fakeApi(lookAnswers(fakeOwnLook()));
  const page = pageAt("/", "", [{ ok: true, value: SESSION }], () => api);
  try {
    await until("home is drawn", () => page.host.dataset.step === "home");
    const action = own<HTMLButtonElement>(page.host, '[data-action="look"]')[0];
    ok(action, "home has no Your look");
    same([action.textContent, action.dataset.weight], ["Your look", "secondary"], "the action");
    page.ports.clock.advance(PAUSE_MS);
    action.click();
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
    own<HTMLButtonElement>(page.host, '[data-action="screens"]')[0]!.click();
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
    own<HTMLButtonElement>(page.host, '[data-action="screens"]')[0]!.click();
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

test("home hides the app from whoever gets only a list of parts", async () => {
  for (const records of [[], [{id:"first",label:"shop.example.test",note:"",sections:["reviews"]}]]) {
    const api = fakeApi({currentUser:USER, myAccounts:ACCOUNTS, deployableInventory:rows({records, onlyParts:true})});
    const page = pageAt("/", "", [{ok:true,value:SESSION}], () => api);
    try {
      await until("home", () => page.host.dataset.step === "home");
      ok(api.calls.some(c => c.includes("deployableInventory")),"the list is asked for");
      for (let i = 0; i < 10; i++) await settled();
      same(own(page.host,'[data-action="deployables"]').length,0,"an app whose page refuses them");
    } finally { await page.stop(); }
  }
});

test("home shows the app to whoever gets only a list of parts and adds repositories", async () => {
  const api = fakeApi({currentUser:USER, myAccounts:ACCOUNTS, deployableInventory:rows({records:[], onlyParts:true, canRegister:true})});
  const page = pageAt("/", "", [{ok:true,value:SESSION}], () => api);
  try {
    await until("home", () => page.host.dataset.step === "home");
    await until("the app", () => own(page.host,'[data-action="deployables"]').length === 1);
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

test("an app whose view can't be read is drawn whole, by the one that came with its code", async () => {
  const api = fakeApi({
    currentUser: USER, myAccounts: ACCOUNTS, interfaceViewRead: { kind: "unreachable" },
    deployableInventory: rows({ records: [{ id: "shop", label: "Shop" }] }),
  });
  const page = pageAt("/deployables", "", [{ ok: true, value: SESSION }], () => api);
  try {
    await until("the list", () => page.host.dataset.step === "inventory");
    same(own(page.host, '[data-item-action="inspect"]').length, 1, "what the list offers");
    same(page.host.textContent.includes("All websites"), true, "its filter");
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

const HOME = () => fakeApi({ currentUser: USER, myAccounts: ACCOUNTS });
const RENEWED: Result<Session> = { ok: true, value: { accessToken: "access-2", expiresIn: 900 } };
const pressAction = (host: HTMLElement, id: string) => own<HTMLButtonElement>(host, `[data-action="${id}"]`)[0]!.click();

test("the one Owner invites the next although the token ran out while the form was open", async () => {
  let good = SESSION.accessToken;
  const calls: [unknown, string | undefined][] = [];
  const people = rows({ people: [{ id: "me", name: "Olga", email: "olga@example.test", role: "owner", me: true }], next: "" });
  const page = pageAt("/", "", [{ ok: true, value: SESSION }, RENEWED], () => fakeApi({ currentUser: USER, myAccounts: ACCOUNTS, peopleList: people }), {
    oneOwner: true,
    ownership: async (body, token) => {
      calls.push([body.credential ? "confirm" : body.action, token]);
      if (token !== good) return refused<Reply>(401, "invalid_token");
      if (body.action !== "invite") return { ok: true, value: { instance: true, organization: true } };
      return { ok: true, value: body.credential ? { instance: true, organization: true, pending: "instance", recipient: String(body.email) } : { challenge: "challenge", options: { publicKey: {} } } };
    },
  });
  try {
    await until("home is drawn", () => page.host.dataset.step === "home");
    ok(factsText(page.host).includes("Owner") && !factsText(page.host).includes("Organization Owner"), `the facts: ${factsText(page.host)}`);
    pressAction(page.host, "ownership");
    await until("Ownership is drawn", () => page.host.dataset.step === "both");
    pressAction(page.host, "technical");
    await until("the form is drawn", () => page.host.dataset.step === "transfer-instance");
    const box = page.host.querySelector<HTMLInputElement>('input[type="email"]')!;
    box.value = "next@example.test";
    box.dispatchEvent(new Event("input", { bubbles: true }));
    good = "access-2";
    page.ports.clock.advance(600);
    pressAction(page.host, "next");
    await until("what is signed is drawn", () => page.host.dataset.step === "confirm");
    page.ports.clock.advance(600);
    pressAction(page.host, "send");
    await until("the invitation is pending", () => page.host.dataset.step === "pending");
    same(page.address.pathname, "/identity/ownership", "the address");
    same(calls, [["home", "access-1"], ["read", "access-1"], ["invite", "access-1"], ["invite", "access-2"], ["confirm", "access-2"]], "the calls and their tokens");
    same(page.ports.calls.filter((c) => c === "identity.refresh").length, 2, "sessions asked for: at the start and once more");
  } finally {
    await page.stop();
  }
});

test("an ownership call after the session has ended shows the signed-out screen, and one that could not renew does not", async () => {
  for (const [refreshes, ends] of [
    [[NO_SESSION], true],
    // Renewed, and still refused: ended all the same.
    [[RENEWED], true],
    [[unreachable<Session>()], false],
  ] as const) {
    let ended = false;
    const page = pageAt("/", "", [{ ok: true, value: SESSION }, ...refreshes], HOME, {
      ownership: async () => (ended ? refused<Reply>(401, "session_revoked") : { ok: true, value: { instance: true, organization: true } }),
    });
    try {
      await until("home is drawn", () => page.host.dataset.step === "home");
      pressAction(page.host, "ownership");
      await until("Ownership is drawn", () => page.host.dataset.step === "both");
      ended = true;
      pressAction(page.host, "enable");
      await until("the call's end is drawn", () => (ends ? role(page.host, "title")?.textContent === "You're signed out" : page.host.dataset.step === "problem"));
      same(page.address.pathname, ends ? "/signed-out" : "/", "the address");
    } finally {
      await page.stop();
    }
  }
});

test("a page about who has the instance opens at its address, and says when it has not come", async () => {
  const loads: string[] = [];
  const page = pageAt("/identity/ownership", "", [{ ok: true, value: SESSION }], HOME, {
    oneOwner: true,
    ownership: async () => ({ ok: true, value: { instance: true } }),
    loadTeam: (address) => (loads.push(address), loads.length === 1 ? Promise.reject(new Error("offline")) : import(address)),
  });
  try {
    await until("a way to try again is there", () => page.host.textContent === "This page has not come. Try again");
    page.host.querySelector("button")!.click();
    await until("the page is drawn", () => page.host.dataset.step === "both");
    ok(loads[0] !== loads[1] && loads.every((l) => l.startsWith("/team.js")), `the addresses: ${loads}`);
    pressAction(page.host, "home");
    await until("home is drawn", () => page.host.dataset.step === "home");
    same(page.address.pathname, "/", "the address");
  } finally {
    await page.stop();
  }
});

test("Ownership that did not load opens when it is pressed again", async () => {
  const loads: string[] = [];
  const page = pageAt("/", "", [{ ok: true, value: SESSION }], HOME, {
    ownership: async () => ({ ok: true, value: { instance: true, organization: true } }),
    loadOwnership: (address) => (loads.push(address), loads.length === 1 ? Promise.reject(new Error("offline")) : import(address)),
  });
  try {
    await until("home is drawn", () => page.host.dataset.step === "home");
    pressAction(page.host, "ownership");
    await until("the code was asked for", () => loads.length === 1);
    for (let i = 0; i < 5; i++) await settled();
    same(page.host.dataset.step, "home", "the step after a failed load");
    pressAction(page.host, "ownership");
    await until("Ownership is drawn", () => page.host.dataset.step === "both");
    ok(loads[0] !== loads[1] && loads.every((l) => l.startsWith("/ownership.js")), `the addresses: ${loads}`);
  } finally {
    await page.stop();
  }
});
