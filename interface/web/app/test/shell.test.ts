// The page's shell: which screen an address shows, the session on return,
// signing in and out, the add-passkey link, and the views it draws when the
// one it reads cannot be drawn. Fake ports, the plain way to draw, and a
// place made by the test.
import { test, ok, same } from "./harness";
import { SESSION, fakePorts, later, refused, settled, unreachable, type FakeClock, type Script } from "./fakes";
import { contentsOf, drawnWhenSkinSettles, lookOf, own, ownerView, primaries, role, stage, teamView, unstage } from "./fixtures";
import type { Result, Session } from "../src/ports";
import { plain } from "../src/draw/plain/plain";
import { LOADING_DELAY_MS, startShell, type ShellPlace, type ShellPorts } from "../src/shell";
import golden from "./data/view.sign-in.json";
import builtinViews from "../src/builtin/views.json";

/** A place at the path and hash; replace is listed in the calls it is given. */
function placeAt(pathname: string, hash: string, calls: string[]): ShellPlace {
  const place: ShellPlace = {
    pathname,
    hash,
    replace(path) {
      calls.push(`place.replace ${path}`);
      place.pathname = path;
      place.hash = "";
    },
  };
  return place;
}

/**
 * Fake ports with the views port and plain. The first refresh answers as
 * first says, and every later one with a session. views answers each read.
 */
function shellPorts(
  first: Result<Session>,
  views: (screen: string) => Result<unknown> = () => unreachable(),
  script: Partial<Script> = {},
): ShellPorts & { calls: string[]; reads: string[]; clock: FakeClock } {
  const ports = fakePorts(script);
  const reads: string[] = [];
  let refreshes = 0;
  ports.identity.refresh = () => {
    ports.calls.push("identity.refresh");
    return Promise.resolve(refreshes++ === 0 ? first : { ok: true, value: SESSION });
  };
  return {
    ...ports,
    reads,
    views: {
      read(screen) {
        ports.calls.push("views.read");
        reads.push(screen);
        return Promise.resolve(views(screen));
      },
    },
    way: plain,
  };
}

const NO_SESSION = refused<Session>(401, "invalid_grant");

/** The view with its arrangement changed by the edit, as Go would send it. */
function goldenWith(edit: (a: Record<string, unknown>) => void): Result<unknown> {
  const v = JSON.parse(JSON.stringify(golden)) as { arrangement: Record<string, unknown> };
  edit(v.arrangement);
  return { ok: true, value: v };
}

/** Waits until the condition holds, failing with what when it never does. */
async function until(what: string, holds: () => boolean): Promise<void> {
  for (let i = 0; i < 200; i++) {
    if (holds()) return;
    await settled();
  }
  throw new Error(`never: ${what}`);
}

/** Starts a shell on a new stage, and gives what its signedIn end received. */
function run(place: ShellPlace, ports: ShellPorts) {
  const host = stage(1280);
  const ended: { session: Session; signOut: () => void }[] = [];
  const shell = startShell(host, place, ports, { signedIn: (session, signOut) => ended.push({ session, signOut }) });
  return {
    host,
    ended,
    stop() {
      shell.stop();
      unstage();
    },
  };
}

const title = (host: HTMLElement) => role(host, "title")?.textContent ?? "";

/** Presses the step's primary action once it is drawn. */
async function pressPrimary(host: HTMLElement): Promise<void> {
  await until("a primary action is drawn", () => primaries(host).length > 0);
  primaries(host)[0]!.click();
}

test("a returning person is not asked again", async () => {
  const ports = shellPorts({ ok: true, value: SESSION });
  const page = run(placeAt("/", "", ports.calls), ports);
  try {
    await until("signedIn is called", () => page.ended.length === 1);
    same(page.ended[0]!.session, SESSION, "the session");
    same(page.host.childElementCount, 0, "elements drawn");
    ok(!ports.calls.some((c) => c.startsWith("passkey.")), `a passkey call: ${ports.calls}`);
  } finally {
    page.stop();
  }
});

test("a new person signs in and reaches the end", async () => {
  const ports = shellPorts(NO_SESSION);
  const page = run(placeAt("/somewhere/else", "", ports.calls), ports);
  try {
    await until("sign-in's start is drawn", () => page.host.dataset.step === "start");
    same(title(page.host), "Sign in", "the title");
    same(ports.reads, ["identity/sign-in"], "views read");
    await pressPrimary(page.host);
    await until("signedIn is called", () => page.ended.length === 1);
    same(page.ended[0]!.session, SESSION, "the session");
    ok(ports.calls.includes("passkey.get"), "no passkey.get");
  } finally {
    page.stop();
  }
});

test("the way out the shell hands over shows the signed-out screen", async () => {
  const ports = shellPorts({ ok: true, value: SESSION });
  const place = placeAt("/", "", ports.calls);
  const page = run(place, ports);
  try {
    await until("signedIn is called", () => page.ended.length === 1);
    page.ended[0]!.signOut();
    same(place.pathname, "/signed-out", "the address");
    await until("the signed-out screen is drawn", () => title(page.host) === "You're signed out");
    // The signed-in part asks the sign-in node; the shell only shows the screen.
    ok(!ports.calls.includes("identity.logout"), `a logout from the shell: ${ports.calls}`);
    // Its action goes back to what / shows: here, a session again.
    await pressPrimary(page.host);
    await until("signedIn is called again", () => page.ended.length === 2);
    same(place.pathname, "/", "the address after the action");
  } finally {
    page.stop();
  }
});

test("the code leaves the address at once", async () => {
  const ports = shellPorts(NO_SESSION);
  const authorizations: string[] = [];
  const { registerBegin } = ports.identity;
  ports.identity.registerBegin = (authorization, label) => (authorizations.push(authorization), registerBegin(authorization, label));
  const place = placeAt("/identity/enroll", "#code=abc", ports.calls);
  const page = run(place, ports);
  try {
    same(ports.calls[0], "place.replace /identity/enroll", "the first call");
    same(place.hash, "", "the hash");
    await until("add-passkey's start is drawn", () => page.host.dataset.step === "start");
    same(title(page.host), "Add a passkey", "the title");
    await pressPrimary(page.host);
    await until("the passkey is added", () => page.host.dataset.step === "done");
    same(authorizations, ["Enrolment abc"], "registerBegin's authorization");
    // Its end shows what / shows: the sign-in screen, there being no session.
    await pressPrimary(page.host);
    await until("sign-in is drawn", () => title(page.host) === "Sign in");
    same(place.pathname, "/", "the address after the end");
  } finally {
    page.stop();
  }
});

test("the page of a link offers no way on: whoever has only a link has no page to go on to", async () => {
  const cases: [string, (ports: ReturnType<typeof shellPorts>) => void][] = [
    ["start", () => {}],
    ["problem", (ports) => (ports.identity.registerBegin = () => Promise.resolve(unreachable()))],
    ["unsupported", (ports) => (ports.passkey.supported = () => false)],
    ["done", () => {}],
  ];
  for (const [step, change] of cases) {
    const ports = shellPorts(NO_SESSION);
    change(ports);
    const page = run(placeAt("/identity/enroll", "#code=abc", ports.calls), ports);
    try {
      await until("add-passkey's start is drawn", () => page.host.dataset.step === "start");
      if (step !== "start") await pressPrimary(page.host);
      await until(`${step} is drawn`, () => page.host.dataset.step === step);
      const offered = own(page.host, "[data-action]").map((b) => b.dataset.action);
      same(offered, { start: ["create"], problem: ["retry"], unsupported: [], done: ["signin"] }[step], `the actions of ${step}`);
    } finally {
      page.stop();
    }
  }
});

test("the page of a link keeps the instance's brand beside a node of the version before, which has no step added", async () => {
  const now = (builtinViews as Record<string, { contents: { steps: { id: string }[] } }>)["identity/add-passkey"]!;
  const before = { ...now, brand: { name: "Example Brand" }, contents: { ...now.contents, steps: now.contents.steps.filter((s) => s.id !== "added") } };
  const ports = shellPorts(NO_SESSION, () => ({ ok: true, value: before }));
  const page = run(placeAt("/identity/enroll", "#code=abc", ports.calls), ports);
  try {
    await until("add-passkey's start is drawn", () => page.host.dataset.step === "start");
    ok(role(page.host, "brand")?.textContent?.includes("Example Brand"), `the brand: ${role(page.host, "brand")?.textContent}`);
    await pressPrimary(page.host);
    await until("the passkey is added", () => page.host.dataset.step === "done");
  } finally {
    page.stop();
  }
});

test("a code with escaped characters is read back exactly", async () => {
  const ports = shellPorts(NO_SESSION);
  const authorizations: string[] = [];
  const { registerBegin } = ports.identity;
  ports.identity.registerBegin = (authorization, label) => (authorizations.push(authorization), registerBegin(authorization, label));
  const page = run(placeAt("/identity/enroll", "#code=a%2Bb%2Fc%3D", ports.calls), ports);
  try {
    await pressPrimary(page.host);
    await until("the passkey is added", () => page.host.dataset.step === "done");
    same(authorizations, ["Enrolment a+b/c="], "registerBegin's authorization");
  } finally {
    page.stop();
  }
});

test("a link with no code is refused", async () => {
  for (const hash of ["", "#code=", "#other=abc"]) {
    const ports = shellPorts(NO_SESSION);
    const page = run(placeAt("/identity/enroll", hash, ports.calls), ports);
    try {
      await until(`the refusal is drawn for "${hash}"`, () => page.host.dataset.step === "refused");
      same(title(page.host), "This link can't be used", "the title");
      const notice = contentsOf("add-passkey").steps.find((s) => s.id === "refused")!.notices!.find((n) => n.id === "link-invalid")!;
      same(role(page.host, "notices")?.textContent?.includes(notice.text), true, "the notice link-invalid");
      ok(!ports.calls.some((c) => c.startsWith("identity.")), `a call to the sign-in node: ${ports.calls}`);
    } finally {
      page.stop();
    }
  }
});

test("the page keeps the session in memory only", async () => {
  localStorage.clear();
  sessionStorage.clear();
  const check = (when: string) => {
    same(localStorage.length, 0, `localStorage ${when}`);
    same(sessionStorage.length, 0, `sessionStorage ${when}`);
    ok(!document.cookie.includes(SESSION.accessToken), `the cookie holds the access token ${when}`);
    ok(!document.cookie.includes("abc"), `the cookie holds the code ${when}`);
  };
  const signingIn = shellPorts(NO_SESSION);
  const first = run(placeAt("/", "", signingIn.calls), signingIn);
  try {
    await pressPrimary(first.host);
    await until("signedIn is called", () => first.ended.length === 1);
    check("after signing in");
  } finally {
    first.stop();
  }
  const adding = shellPorts(NO_SESSION);
  const second = run(placeAt("/identity/enroll", "#code=abc", adding.calls), adding);
  try {
    await pressPrimary(second.host);
    await until("the passkey is added", () => second.host.dataset.step === "done");
    check("after adding a passkey");
  } finally {
    second.stop();
  }
});

test("the page draws the view it reads", async () => {
  const ports = shellPorts(NO_SESSION, () => ({ ok: true, value: JSON.parse(JSON.stringify(golden)) }));
  const page = run(placeAt("/", "", ports.calls), ports);
  try {
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(page.host.dataset.frame, "split", "data-frame");
  } finally {
    page.stop();
  }
});

test("the page draws its built-in screen when the view cannot be read", async () => {
  const ports = shellPorts(NO_SESSION, () => unreachable());
  const page = run(placeAt("/", "", ports.calls), ports);
  try {
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(title(page.host), "Sign in", "the title");
    same(page.host.dataset.frame, "center", "data-frame");
    await pressPrimary(page.host);
    await until("signedIn is called", () => page.ended.length === 1);
  } finally {
    page.stop();
  }
});

test("the page draws its built-in screen when the view is not one it can read", async () => {
  const ports = shellPorts(NO_SESSION, () => ({ ok: true, value: { format: 2 } }));
  const page = run(placeAt("/", "", ports.calls), ports);
  try {
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(title(page.host), "Sign in", "the title");
    same(page.host.dataset.frame, "center", "data-frame");
  } finally {
    page.stop();
  }
});

test("the page draws the built-in arrangement for a view from a newer instance", async () => {
  const ports = shellPorts(NO_SESSION, () => goldenWith((a) => (a.frame = "spiral")));
  const page = run(placeAt("/", "", ports.calls), ports);
  try {
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(page.host.dataset.frame, "center", "data-frame");
    same(title(page.host), "Sign in", "the title");
  } finally {
    page.stop();
  }
});

test("the page falls back when the way to draw cannot draw the frame", async () => {
  const ports = shellPorts(NO_SESSION, () =>
    goldenWith((a) => {
      const regions = a.regions as Record<string, unknown>;
      a.frame = "rail";
      a.regions = { rail: regions.aside, main: regions.main };
    }),
  );
  const page = run(placeAt("/", "", ports.calls), ports);
  try {
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(page.host.dataset.frame, "center", "data-frame");
  } finally {
    page.stop();
  }
});

test("a page restored from the back-forward cache starts at the first step", async () => {
  const ports = shellPorts(NO_SESSION, () => unreachable(), { get: "wait" });
  const page = run(placeAt("/", "", ports.calls), ports);
  try {
    await pressPrimary(page.host);
    await until("the prompt waits", () => page.host.dataset.step === "waiting");
    window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true }));
    same(page.host.dataset.step, "start", "data-step");
    await settled();
    same(page.host.dataset.step, "start", "data-step once the prompt is let go");
  } finally {
    page.stop();
  }
});

/** A shell whose first refresh answers only when the test says, with the views read as given. */
function slowResume(views: (screen: string) => Result<unknown>) {
  const ports = shellPorts(NO_SESSION, views);
  const resumed = later<Result<Session>>();
  ports.identity.refresh = () => (ports.calls.push("identity.refresh"), resumed.call());
  return { ports, resumed };
}

/** Every step the host shows from now on, in order, as data-step changes. */
function stepsSeen(host: HTMLElement): { steps: string[]; stop(): void } {
  const steps: string[] = [];
  const observer = new MutationObserver(() => {
    const step = host.dataset.step;
    if (step && steps[steps.length - 1] !== step) steps.push(step);
  });
  observer.observe(host, { attributes: true, attributeFilter: ["data-step"] });
  return { steps, stop: () => observer.disconnect() };
}

test("a slow resume shows Loading after a moment, then the sign-in screen", async () => {
  same(LOADING_DELAY_MS, 1000, "the delay");
  const { ports, resumed } = slowResume(() => ({ ok: true, value: JSON.parse(JSON.stringify(golden)) }));
  const page = run(placeAt("/", "", ports.calls), ports);
  try {
    await settled();
    ports.clock.advance(LOADING_DELAY_MS - 1);
    await settled();
    same(page.host.childElementCount, 0, "elements drawn before the moment has passed");
    ports.clock.advance(1);
    await until("Loading is drawn", () => page.host.dataset.step === "loading");
    same(title(page.host), "Loading", "the title");
    ok(role(page.host, "brand")?.textContent?.includes("Example"), `the sign-in view's brand: ${role(page.host, "brand")?.textContent}`);
    same(document.title, "Loading · Example", "the page's title");
    resumed.answer(NO_SESSION);
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(title(page.host), "Sign in", "the title after resume");
    same(document.title, "Sign in · Example", "the page's title after resume");
  } finally {
    page.stop();
  }
});

test("a quick resume draws nothing before the sign-in screen", async () => {
  const { ports, resumed } = slowResume(() => unreachable());
  const page = run(placeAt("/", "", ports.calls), ports);
  const seen = stepsSeen(page.host);
  try {
    await settled();
    ports.clock.advance(LOADING_DELAY_MS - 1);
    resumed.answer(NO_SESSION);
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    ports.clock.advance(LOADING_DELAY_MS);
    await settled();
    same(seen.steps, ["start"], "the steps drawn");
  } finally {
    seen.stop();
    page.stop();
  }
});

test("a slow resume that finds a session hands it over after Loading", async () => {
  const { ports, resumed } = slowResume(() => unreachable());
  const page = run(placeAt("/", "", ports.calls), ports);
  try {
    await settled();
    ports.clock.advance(LOADING_DELAY_MS);
    await until("Loading is drawn", () => page.host.dataset.step === "loading");
    same(document.title, "Loading · MemQL OS", "the page's title with the built-in brand");
    resumed.answer({ ok: true, value: SESSION });
    await until("signedIn is called", () => page.ended.length === 1);
    same(page.host.childElementCount, 0, "elements left drawn");
  } finally {
    page.stop();
  }
});

test("the shell draws a screen in a look with a skin once the skin has loaded or failed", async () => {
  // A look with a skin the server does not have: its link fails.
  const v = JSON.parse(JSON.stringify(golden)) as Record<string, unknown>;
  v["look"] = { ...lookOf("tidy"), id: "absent-shell" };
  const ports = shellPorts(NO_SESSION, () => ({ ok: true, value: v }));
  let host: HTMLElement | undefined;
  const drawn = drawnWhenSkinSettles("/skin/absent-shell.css", () => !!host?.hasChildNodes());
  const page = run(placeAt("/", "", []), ports);
  host = page.host;
  try {
    same(await drawn, false, "the screen drawn before its skin had loaded or failed");
    await until("sign-in is drawn", () => page.host.dataset.step === "start");
    same(page.host.dataset.look, "absent-shell", "the look drawn");
  } finally {
    page.stop();
  }
});

/** An owner's page as the instance answers it, or no answer. */
const ownerViews = (screen: string): Result<unknown> =>
  screen === "identity/accept-owner" ? { ok: true, value: ownerView("acceptOwner") }
  : screen === "identity/first-owner" ? { ok: true, value: ownerView("firstOwner") }
  : unreachable();

/** The ports of an instance that invites its owners. state is what Identity says of its setup; asked lists the ownership calls. */
function ownerPorts(state: () => Promise<string>, first: Result<Session> = NO_SESSION, views = ownerViews) {
  const ports = shellPorts(first, views);
  const asked: Record<string, unknown>[] = [];
  ports.identity.firstOwner = (op) => (op === "status" ? state() : Promise.resolve("error"));
  ports.identity.ownership = (body) => (asked.push(body), Promise.resolve({ ok: true, value: { scope: "organization", create: true } }));
  return { ...ports, asked };
}

test("an owner's invitation opens with the token of its link, and nothing is accepted by opening it", async () => {
  const ports = ownerPorts(async () => "claimed");
  const page = run(placeAt("/identity/setup", "#handoff=proof", ports.calls), ports);
  try {
    await until("the invitation is drawn", () => page.host.dataset.step === "new");
    same(title(page.host), "Accept ownership", "the title");
    same(ports.asked, [{ action: "review", proof: "proof" }], "the calls");
    ok(!page.host.innerHTML.includes("proof"), "the token is on the page");
  } finally {
    page.stop();
  }
});

test("where one person owns the instance its link opens the questions of whoever accepts", async () => {
  const ports = ownerPorts(async () => "claimed", NO_SESSION, (screen) => ({ ok: true, value: teamView(screen) }));
  ports.identity.oneOwner = true;
  ports.identity.team = async () => ({ ok: true, value: { former: { userId: "olga", name: "Olga" }, revision: "r1" } });
  const page = run(placeAt("/identity/setup", "#handoff=proof", ports.calls), ports);
  try {
    await until("what they get is drawn", () => page.host.dataset.step === "offer");
    same(title(page.host), "Become the Owner", "the title");
    ok(!page.host.innerHTML.includes("proof"), "the token is on the page");
  } finally {
    page.stop();
  }
});

test("where one person owns the instance the letter to a Manager opens what one can do, also with no setup by invitation", async () => {
  const ports = ownerPorts(async () => "claimed", NO_SESSION, (screen) => ({ ok: true, value: teamView(screen) }));
  delete ports.identity.firstOwner;
  const asked: unknown[] = [];
  ports.identity.oneOwner = true;
  ports.identity.team = async (path, body) => (asked.push([path, body]), { ok: true, value: { new: true, revision: "r1" } });
  const page = run(placeAt("/identity/setup", "#manager=the-key", ports.calls), ports);
  try {
    await until("the question is drawn", () => page.host.dataset.step === "new");
    same([title(page.host), asked], ["Become the Manager?", [["manager", { action: "accept", key: "the-key" }]]], "the page and the call");
    ok(!page.host.innerHTML.includes("the-key"), "the key is on the page");
  } finally {
    page.stop();
  }
});

test("the page of a letter that was reloaded says to open the link of the letter again", async () => {
  for (const byInvitation of [true, false]) {
    const ports = ownerPorts(async () => "claimed", NO_SESSION, (screen) => ({ ok: true, value: teamView(screen) }));
    if (!byInvitation) delete ports.identity.firstOwner;
    ports.identity.oneOwner = true;
    ports.identity.team = async () => ({ ok: false, failure: { kind: "unreachable" } });
    const page = run(placeAt("/identity/setup", "", ports.calls), ports);
    try {
      await until("the page is drawn", () => page.host.dataset.step === "again");
      same(title(page.host), "Open the link of the letter again", "the title");
    } finally {
      page.stop();
    }
  }
});

test("an instance with no owner yet shows its setup on every address, and one that has its owner shows sign-in", async () => {
  for (const [path, hash, state, step] of [
    ["/", "", "locked", "locked"],
    ["/screens", "", "sent", "sent"],
    ["/", "", "finishing", "finishing"],
    ["/", "", "claimed", "start"],
    ["/identity/setup", "#invite=proof", "locked", "invite"],
    ["/identity/setup", "#verify=proof", "sent", "verify"],
    ["/identity/setup", "#verify=proof", "locked", "expired"],
    ["/identity/setup", "", "claimed", "claimed"],
    ["/identity/setup", "", "error", "error"],
  ] as const) {
    const ports = ownerPorts(async () => state);
    const page = run(placeAt(path, hash, ports.calls), ports);
    try {
      await until(`${path}${hash} is drawn while ${state}`, () => page.host.dataset.step !== undefined);
      same(page.host.dataset.step, step, `${path}${hash} while ${state}`);
      same(ports.reads.includes("identity/first-owner"), step !== "start", `the setup's view for ${path}${hash} while ${state}`);
    } finally {
      page.stop();
    }
  }
});

test("a state that Identity did not give keeps nobody from signing in", async () => {
  for (const state of [async () => "error", () => Promise.reject(new Error("no answer"))]) {
    const ports = ownerPorts(state);
    const page = run(placeAt("/", "", ports.calls), ports);
    try {
      await until("sign-in's start is drawn", () => page.host.dataset.step === "start");
      same(title(page.host), "Sign in", "the title");
    } finally {
      page.stop();
    }
  }
});

test("nobody who can go on waits for the state of the setup", async () => {
  const never = () => new Promise<string>(() => {});
  const signedIn = ownerPorts(never, { ok: true, value: SESSION });
  const page = run(placeAt("/", "", signedIn.calls), signedIn);
  try {
    await until("signedIn is called", () => page.ended.length === 1);
  } finally {
    page.stop();
  }
  for (const [path, hash, shown] of [["/signed-out", "", "You're signed out"], ["/identity/enroll", "#code=abc", "Add a passkey"]] as const) {
    const ports = ownerPorts(never);
    const other = run(placeAt(path, hash, ports.calls), ports);
    try {
      await until(`${path} is drawn`, () => title(other.host) === shown);
    } finally {
      other.stop();
    }
  }
});

test("an owner's page that did not load says so and tries again with the same link", async () => {
  const quiet = (e: ErrorEvent) => e.preventDefault();
  window.addEventListener("error", quiet);
  try {
    for (const [hash, words, step] of [
      ["#handoff=proof", "Invitation unavailable", "new"],
      ["#invite=proof", "Setup unavailable", "invite"],
    ] as const) {
      for (const failing of ["the view", "the code"]) {
        let reads = 0;
        const ports = ownerPorts(async () => "locked", NO_SESSION, (screen) => (failing === "the view" && reads++ === 0 ? unreachable() : ownerViews(screen)));
        const loads: string[] = [];
        ports.loadOwnership = (address) => (loads.push(address), failing === "the code" && loads.length === 1 ? Promise.reject(new Error("offline")) : import(address));
        const page = run(placeAt("/identity/setup", hash, ports.calls), ports);
        try {
          await until(`${words}, without ${failing}`, () => page.host.textContent!.includes(words));
          same(page.host.querySelectorAll("button").length, 1, "buttons");
          same(page.host.querySelector("button")!.textContent, "Try again", "the button");
          page.host.querySelector("button")!.click();
          await until(`${step} is drawn after ${failing} came`, () => page.host.dataset.step === step);
          ok(!page.host.textContent!.includes(words), "the words are still there");
          if (step === "new") same(ports.asked, [{ action: "review", proof: "proof" }], "the link's token");
          ok(loads.every((l) => l.startsWith("/ownership.js")), `the addresses: ${loads}`);
          // A browser keeps an import that failed, so its address is not asked again.
          if (failing === "the code") ok(new Set(loads).size === loads.length, `an address asked twice: ${loads}`);
        } finally {
          page.stop();
        }
      }
    }
  } finally {
    window.removeEventListener("error", quiet);
  }
});
