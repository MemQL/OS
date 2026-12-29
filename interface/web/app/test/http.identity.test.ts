// The HTTP port to the sign-in node, against the stand-ins the harness starts,
// each on an address of its own.
import { test, ok, same } from "./harness";
import { DEFAULT_TIMEOUT_MS, httpIdentity, type RefreshLocks } from "../src/http/identity";
import { systemClock } from "../src/http/clock";
import { addPasskeyFlow } from "../src/flow/addpasskey";
import type { Result, Session } from "../src/ports";
import { fakePorts } from "./fakes";
import { contentsOf } from "./fixtures";

interface Config {
  standin: string;
  limited: string;
  closed: string;
  code: string;
  inactive: string;
  unchecked: string;
}

let loaded: Promise<Config> | undefined;

/** The addresses the harness serves, read once. */
function config(): Promise<Config> {
  loaded ??= fetch("/config.json").then((r) => r.json() as Promise<Config>);
  return loaded;
}

function refusal<T>(result: Result<T>): { status: number; code: string; reference: string } {
  ok(!result.ok, "the call succeeded");
  ok(result.failure.kind === "refused", `the call ended ${result.failure.kind}`);
  return result.failure;
}

/** Signs in with c1 on the stand-in. */
async function signIn(base: string): Promise<void> {
  const port = httpIdentity(base);
  const begun = await port.loginBegin();
  ok(begun.ok, "loginBegin");
  ok((await port.loginFinish(begun.value.challengeId, { id: "c1", type: "public-key" })).ok, "loginFinish");
}

test("the port signs in across addresses and continues the session", async () => {
  const port = httpIdentity((await config()).standin);
  const begun = await port.loginBegin();
  ok(begun.ok, "loginBegin");
  ok(begun.value.challengeId !== "", "no challengeId");
  const finished = await port.loginFinish(begun.value.challengeId, { id: "c1", type: "public-key" });
  ok(finished.ok, `loginFinish: ${JSON.stringify(finished)}`);
  const session = await port.refresh();
  ok(session.ok, `refresh: ${JSON.stringify(session)}`);
  same(session.value.expiresIn, 900, "expiresIn");
});

test("the port keeps the access token and drops the refresh token", async () => {
  const base = (await config()).standin;
  await signIn(base);
  const session = await httpIdentity(base).refresh();
  ok(session.ok, `refresh: ${JSON.stringify(session)}`);
  same(Object.keys(session.value).sort(), ["accessToken", "expiresIn"], "keys");
  ok(session.value.accessToken !== "", "no access token");
});

test("a refusal carries its code and its reference", async () => {
  const port = httpIdentity((await config()).standin);
  const begun = await port.loginBegin();
  ok(begun.ok, "loginBegin");
  const r = refusal(await port.loginFinish(begun.value.challengeId, { id: "nope" }));
  same([r.status, r.code], [401, "assertion_rejected"], "refusal");
  ok(r.reference !== "", "no reference");
});

test("a link whose account Identity refuses says what to do next", async () => {
  const { standin, inactive, unchecked } = await config();
  for (const [code, notice] of [[inactive, "account-not-active"], [unchecked, "account-check-unavailable"]] as const) {
    const flow = addPasskeyFlow({ ...fakePorts(), identity: httpIdentity(standin) }, code, { goSignIn() {} });
    await flow.act("passkeyCreate", { label: "My Mac" });
    const state = flow.state();
    same([state.step, state.notice?.id], ["problem", notice], "the step and the notice");
    ok(state.notice?.reference, `${notice} has no reference`);
    const words = contentsOf("add-passkey").steps.find((s) => s.id === "problem")!.notices!.find((n) => n.id === notice)!.text;
    ok(words.includes("try again") && words.includes("administrator"), `${notice} says: ${words}`);
  }
});

test("a refusal for too many tries carries no wait the page can read", async () => {
  const base = (await config()).limited;
  const port = httpIdentity(base);
  ok((await port.loginBegin()).ok, "the first loginBegin");
  const r = refusal(await port.loginBegin());
  same([r.status, r.code], [429, "rate_limited"], "refusal");
  const plain = await fetch(base + "/auth/webauthn/login/begin", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ firstParty: true }),
  });
  same(plain.status, 429, "status");
  same(plain.headers.get("Retry-After"), null, "Retry-After");
});

/** What refresh gives for the answer of a sign-in node, with the fields laid over an ordinary one. */
async function refreshedWith(fields: Record<string, unknown>): Promise<Result<Session>> {
  const real = window.fetch;
  window.fetch = async () => new Response(JSON.stringify({ access_token: "access-1", expires_in: 900, ...fields }), { status: 200 });
  try {
    return await httpIdentity("https://identity.example.test").refresh();
  } finally {
    window.fetch = real;
  }
}

test("refresh hands on when earlier access ended", async () => {
  for (const at of ["2026-12-24T05:30:00Z", "2026-12-24T05:30:00.25Z", "2026-12-24T07:30:00+02:00"]) {
    same(await refreshedWith({ earlier_access_ended_at: at }), { ok: true, value: { accessToken: "access-1", expiresIn: 900, earlierAccessEndedAt: at } }, at);
  }
});

test("refresh answers as before when earlier access ended is missing or no time", async () => {
  const plain = { ok: true, value: { accessToken: "access-1", expiresIn: 900 } };
  same(await refreshedWith({}), plain, "no field");
  for (const at of [null, "", true, 1, 1798090200, "1", "soon", "2026-12-24", "2026-13-45T99:99:99Z", "0001-01-01T00:00:00Z", "1970-01-01T00:00:00Z", "2026-12-24T05:30:00Z and more", ["2026-12-24T05:30:00Z"], { at: "2026-12-24T05:30:00Z" }]) {
    same(await refreshedWith({ earlier_access_ended_at: at }), plain, JSON.stringify(at));
  }
});

/** An access token as the sign-in node writes one: its claims in the middle, in base64url without padding. */
function tokenOf(claims: unknown): string {
  const bytes = new TextEncoder().encode(JSON.stringify(claims));
  return ["e30", btoa(String.fromCharCode(...bytes)).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, ""), "signature"].join(".");
}

test("refresh hands on whose session it is, as the token names them", async () => {
  // Names of every length, and with signs whose base64 has - and _ in it.
  for (const claims of [{ sub: "person-a" }, { sub: "person-a", name: "Zoë" }, { name: "Ünsal ÿÿÿ???>>>", sub: "person-a" }, { sub: "person-a", sid: "session-12" }]) {
    const access_token = tokenOf(claims);
    same(await refreshedWith({ access_token }), { ok: true, value: { accessToken: access_token, expiresIn: 900, person: "person-a" } }, JSON.stringify(claims));
  }
});

test("refresh answers as before when the token names nobody", async () => {
  for (const access_token of ["access-1", "a.b.c", "e30.!!!.x", "..", tokenOf({}), tokenOf({ sub: "" }), tokenOf({ sub: 7 }), tokenOf({ sub: ["person-a"] }), tokenOf(null), tokenOf("person-a")]) {
    same(await refreshedWith({ access_token }), { ok: true, value: { accessToken: access_token, expiresIn: 900 } }, access_token);
  }
});

test("refresh with no session is a refusal, not an outage", async () => {
  const base = (await config()).standin;
  await signIn(base);
  const port = httpIdentity(base);
  ok((await port.logout()).ok, "logout");
  const r = refusal(await port.refresh());
  same([r.status, r.code], [401, "invalid_grant"], "refusal");
});

test("an address nothing answers on is unreachable", async () => {
  same(await httpIdentity((await config()).closed).refresh(), { ok: false, failure: { kind: "unreachable" } }, "refresh");
});

test("a call that never answers ends as unreachable", async () => {
  same(DEFAULT_TIMEOUT_MS, 30_000, "the default timeout");
  same(httpIdentity(location.origin).timeoutMs, 30_000, "the port's timeout with no option");
  const started = performance.now();
  const result = await httpIdentity(location.origin + "/_slow", { timeoutMs: 50 }).refresh();
  same(result, { ok: false, failure: { kind: "unreachable" } }, "refresh");
  ok(performance.now() - started < 1000, "took a second or more");
});

test("refresh and logout are sent without a body or a content type", async () => {
  const base = (await config()).standin;
  const sent: { url: string; init: RequestInit | undefined }[] = [];
  const real = globalThis.fetch;
  globalThis.fetch = (input, init) => {
    sent.push({ url: String(input), init });
    return real(input, init);
  };
  try {
    const port = httpIdentity(base, { locks: null });
    await port.refresh();
    await port.logout();
  } finally {
    globalThis.fetch = real;
  }
  same(sent.map((s) => s.url), [base + "/auth/refresh", base + "/auth/logout"], "calls");
  for (const s of sent) {
    same(s.init?.method, "POST", `${s.url}: method`);
    same(s.init?.body, undefined, `${s.url}: body`);
    same(new Headers(s.init?.headers).has("Content-Type"), false, `${s.url}: Content-Type`);
    same(s.init?.credentials, "include", `${s.url}: credentials`);
  }
});

test("refresh waits for its turn among the browser's tabs", async () => {
  const base = (await config()).standin;
  await signIn(base);
  const asked: string[] = [];
  let release = () => {};
  const held = new Promise<void>((resolve) => (release = resolve));
  const locks: RefreshLocks = {
    async request(name, run) {
      asked.push(name);
      await held;
      return run();
    },
  };
  let answered = false;
  const pending = httpIdentity(base, { locks, timeoutMs: 2_000 }).refresh().then((r) => {
    answered = true;
    return r;
  });
  await new Promise((resolve) => setTimeout(resolve, 100));
  same(answered, false, "answered while another tab held the lock");
  release();
  const result = await pending;
  ok(result.ok, `refresh: ${JSON.stringify(result)}`);
  same(asked, ["memql-interface-refresh"], "the lock asked for");

  const manager = navigator.locks;
  const real = manager.request;
  let asks = 0;
  manager.request = ((...args: Parameters<typeof real>) => {
    asks++;
    return (real as (...a: unknown[]) => Promise<unknown>).apply(manager, args);
  }) as typeof real;
  try {
    ok((await httpIdentity(base, { locks: null }).refresh()).ok, "refresh with locks: null");
    same(asks, 0, "asks of the browser's locks with locks: null");
    ok((await httpIdentity(base).refresh()).ok, "refresh with the browser's locks");
    same(asks, 1, "asks of the browser's locks by default");
  } finally {
    delete (manager as { request?: unknown }).request;
  }
});

test("a refresh that never gets the lock ends as unreachable", async () => {
  const base = (await config()).standin;
  let release = () => {};
  const held = new Promise<void>((resolve) => (release = resolve));
  let granted!: () => void;
  const holding = new Promise<void>((resolve) => (granted = resolve));
  // Another tab holds the browser's lock and does not let go.
  const other = navigator.locks.request("memql-interface-refresh", () => (granted(), held));
  await holding;
  try {
    const started = performance.now();
    same(await httpIdentity(base, { timeoutMs: 50 }).refresh(), { ok: false, failure: { kind: "unreachable" } }, "with the browser's locks");
    ok(performance.now() - started < 1000, "took a second or more");
    const ignoring: RefreshLocks = { request: (_name, run, signal) => new Promise((resolve, reject) => {
      signal?.addEventListener("abort", () => reject(signal.reason), { once: true });
      void held.then(() => resolve(run()));
    }) };
    same(await httpIdentity(base, { timeoutMs: 50, locks: ignoring }).refresh(), { ok: false, failure: { kind: "unreachable" } }, "with locks of the page's own");
  } finally {
    release();
    await other;
  }
});

test("a lock that refuses ends as unreachable", async () => {
  const base = (await config()).standin;
  const refusing: RefreshLocks = { request: () => Promise.reject(new DOMException("no", "InvalidStateError")) };
  same(await httpIdentity(base, { locks: refusing }).refresh(), { ok: false, failure: { kind: "unreachable" } }, "a lock that rejects");
  const throwing: RefreshLocks = {
    request: () => {
      throw new Error("no");
    },
  };
  same(await httpIdentity(base, { locks: throwing }).refresh(), { ok: false, failure: { kind: "unreachable" } }, "a lock that throws");
});

test("the system clock runs a while later, and can be cancelled", async () => {
  const before = systemClock.now();
  const ran: string[] = [];
  systemClock.after(10, () => ran.push("kept"));
  const cancel = systemClock.after(10, () => ran.push("cancelled"));
  cancel();
  await new Promise((resolve) => setTimeout(resolve, 50));
  same(ran, ["kept"], "ran");
  ok(systemClock.now() - before >= 10, "time did not move");
});

/** Runs the work with every request answered as the answer says; gives the requests sent. */
async function answering(answer: () => Response, work: () => Promise<void>): Promise<{ url: string; init: RequestInit }[]> {
  const sent: { url: string; init: RequestInit }[] = [];
  const own = globalThis.fetch;
  globalThis.fetch = (url, init) => (sent.push({ url: String(url), init: init ?? {} }), Promise.resolve(answer()));
  try {
    await work();
  } finally {
    globalThis.fetch = own;
  }
  return sent;
}

test("where one person owns the instance there are the calls about who has it, each at its path", async () => {
  const port = httpIdentity("https://identity.example.test", { oneOwner: true });
  const sent = await answering(() => Response.json({ done: true }), async () => {
    same(await port.team!("manager", { action: "read" }, "token-1"), { ok: true, value: { done: true } }, "the answer");
    await port.team!("way-back", {});
  });
  same(sent.map((s) => s.url), ["https://identity.example.test/auth/manager", "https://identity.example.test/auth/way-back"], "the addresses");
  same(sent.map((s) => new Headers(s.init.headers).get("Authorization")), ["Bearer token-1", null], "the tokens");
  ok(!("team" in httpIdentity("")), "such calls where roles decide");
});

test("an ownership call carries the person's token, and a refusal keeps its status and code", async () => {
  const port = httpIdentity("https://identity.example.test", { firstOwner: true });
  const sent = await answering(() => Response.json({ instance: true }), async () => {
    same(await port.ownership!({ action: "read" }, "token-1"), { ok: true, value: { instance: true } }, "the answer");
    await port.ownership!({ action: "review", proof: "proof" });
  });
  same(sent.map((s) => s.url), Array(2).fill("https://identity.example.test/auth/ownership"), "the addresses");
  same(sent.map((s) => new Headers(s.init.headers).get("Authorization")), ["Bearer token-1", null], "the tokens");
  same(sent.map((s) => JSON.parse(String(s.init.body))), [{ action: "read" }, { action: "review", proof: "proof" }], "the bodies");
  await answering(() => Response.json({ errorCode: "invitation_not_sent", errorId: "ERR-1" }, { status: 503 }), async () => {
    same(refusal(await port.ownership!({ action: "invite" }, "token-1")), { kind: "refused", status: 503, code: "invitation_not_sent", reference: "ERR-1" } as never, "the refusal");
  });
  ok(!("ownership" in httpIdentity("")) && !("firstOwner" in httpIdentity("")), "calls about the owners where no owner is invited");
});

test("only Identity's own answer names the state of a setup; a refused step says what to do", async () => {
  const port = httpIdentity("https://identity.example.test", { firstOwner: true });
  await answering(() => Response.json({ state: "claimed" }), async () => {
    same(await port.firstOwner!("status"), "claimed", "the state");
  });
  for (const [status, step] of [[400, "check"], [403, "expired"], [429, "busy"], [503, "error"]] as const) {
    await answering(() => new Response("", { status }), async () => {
      same([await port.firstOwner!("status"), await port.firstOwner!("send")], ["error", step], `status ${status}`);
    });
  }
});
