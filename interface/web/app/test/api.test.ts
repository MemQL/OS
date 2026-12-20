// The port to the instance's API: what it sends, how it reads each shape of
// answer the API gives (research r6, section B4), and how it renews a session
// once. A fetch made by the test answers, except where a test needs a real
// call that never answers.
import { test, ok, same } from "./harness";
import { API_TIMEOUT_MS, httpApi, render } from "../src/http/api";
import { httpIdentity } from "../src/http/identity";
import type { Result, Session } from "../src/ports";
import { INVALID_BODY, LOST_RACE_BODY } from "./fakes";

const BASE = "https://api.example.test";

/** A JSON answer with the status. */
function json(status: number, body: unknown): Response {
  return new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });
}

/** A fetch that gives the answers in order, and lists what was sent. An Error is a call that fails. */
function answering(...answers: (Response | Error)[]) {
  const sent: { url: string; init: RequestInit | undefined }[] = [];
  const fetch: typeof globalThis.fetch = (input, init) => {
    sent.push({ url: String(input), init });
    const next = answers.shift();
    if (!next) return Promise.reject(new Error("no answer left"));
    return next instanceof Error ? Promise.reject(next) : Promise.resolve(next);
  };
  return { fetch, sent };
}

/** The sign-in node's answers to a refresh: a session continued, and one it refuses with a status. */
const RENEWED: Result<Session> = { ok: true, value: { accessToken: "new", expiresIn: 900 } };
function refusedWith(status: number, reference = ""): Result<Session> {
  return { ok: false, failure: { kind: "refused", status, code: status === 401 ? "invalid_grant" : "server", reference } };
}

/** A port with the token, a renew the sign-in node refuses, and the fetch. */
function portWith(fetch: typeof globalThis.fetch, token = "token-1") {
  return httpApi(BASE, () => token, () => Promise.resolve(refusedWith(401)), { fetch });
}

const NO_ROWS = { result: {} };

test("the API port sends a bearer token and no credentials", async () => {
  const { fetch, sent } = answering(json(200, NO_ROWS));
  same(await portWith(fetch).query("currentUser"), { kind: "rows", rows: [] }, "the outcome");
  same(sent.length, 1, "requests");
  const { url, init } = sent[0]!;
  same(url, BASE + "/memql/query", "the address");
  same(init?.method, "POST", "the method");
  same(init?.credentials, "omit", "credentials");
  const headers = new Headers(init?.headers);
  same(headers.get("Authorization"), "Bearer token-1", "Authorization");
  same(headers.get("Content-Type"), "application/json", "Content-Type");
  same(JSON.parse(String(init?.body)), { query: "query currentUser()", variables: {} }, "the body");
});

test("the API port renders a call with its arguments, and one with none", async () => {
  same(
    render("builtin", "interfaceVersionList", { accountId: "self", screen: "identity/sign-in" }),
    'builtin interfaceVersionList(accountId: "self", screen: "identity/sign-in")',
    "with arguments",
  );
  same(render("builtin", "myAccounts"), "builtin myAccounts()", "with none");
  same(render("builtin", "myAccounts", {}), "builtin myAccounts()", "with an empty set");
  same(render("query", "currentUser"), "query currentUser()", "a query");
  for (const key of ["look", "kit", "density", "mode"]) {
    same(render("builtin", "interfaceLookSet", { accountId: "self", [key]: "" }), `builtin interfaceLookSet(accountId: "self", ${key}: "")`, `an empty ${key}, which clears it`);
  }
  for (const key of ["accountId", "screen", "versionId", "kits"]) {
    let threw = false;
    try {
      render("builtin", "interfaceLookSet", { [key]: "" });
    } catch {
      threw = true;
    }
    ok(threw, `render took an empty ${key}`);
  }
  same(render("builtin", "interfaceVoteList", { limit: 40, first: 0 }), "builtin interfaceVoteList(limit: 40, first: 0)", "numbers");
  same(render("builtin", "fleetPause", { id: "mine", paused: true }), 'builtin fleetPause(id: "mine", paused: true)', "true");
  same(render("builtin", "fleetPause", { id: "mine", paused: false }), 'builtin fleetPause(id: "mine", paused: false)', "false");
  same(
    render("builtin", "siteSandboxAuthorizeBrowser", { siteId: "ab12", hostname: "test--demo.example.test", challenge: "cd34" }),
    'builtin siteSandboxAuthorizeBrowser(siteId: "ab12", hostname: "test--demo.example.test", challenge: "cd34")',
    "in the order given",
  );
  const { fetch, sent } = answering(json(200, NO_ROWS));
  await portWith(fetch).call("interfaceViewRead", { accountId: "v1:accounts:account:self", screen: "os/home" });
  same(
    JSON.parse(String(sent[0]!.init?.body)).query,
    'builtin interfaceViewRead(accountId: "v1:accounts:account:self", screen: "os/home")',
    "the text sent",
  );
});

test("the API port refuses to send a name or a value it would have to escape", async () => {
  const names = ["", "1abc", "a-b", "a b", 'a"b', "a".repeat(65), "é"];
  const values: (string | number)[] = ['say "hi"', "a\\b", "", "x".repeat(129), "é", "a b", "a\nb", "a)b", -1, 1001, 1.5, NaN, Infinity];
  const { fetch, sent } = answering();
  const port = portWith(fetch);
  for (const name of names) {
    let threw = false;
    try {
      render("builtin", name);
    } catch {
      threw = true;
    }
    ok(threw, `render took the name ${JSON.stringify(name)}`);
    let rejected = false;
    await port.call(name).catch(() => (rejected = true));
    ok(rejected, `call took the name ${JSON.stringify(name)}`);
  }
  for (const value of values) {
    let message = "";
    try {
      render("builtin", "op", { key: value });
    } catch (e) {
      message = e instanceof Error ? e.message : String(e);
    }
    ok(message !== "", `render took the value ${JSON.stringify(value)}`);
    ok(typeof value !== "string" || value === "" || !message.includes(value), `the error quotes the value: ${message}`);
    let rejected = false;
    await port.call("op", { key: value }).catch(() => (rejected = true));
    ok(rejected, `call took the value ${JSON.stringify(value)}`);
  }
  let threw = false;
  try {
    render("builtin", "op", { "bad key": "x" });
  } catch {
    threw = true;
  }
  ok(threw, "render took an argument name with a space");
  same(sent.length, 0, "requests made");
});

test("the API port writes a taste and picks as JSON text, and only those two arguments", async () => {
  // A quote, a backslash and a brace, as a JSON text may hold them.
  const text = '{"v":1,"ways":{"list":"rows"},"note":"a \\"b\\" c\\\\d"}';
  for (const key of ["taste", "picks"]) {
    const rendered = render("builtin", "interfaceLookSaveWelcome", { accountId: "self", [key]: text, mode: "auto" });
    same(rendered, `builtin interfaceLookSaveWelcome(accountId: "self", ${key}: ${JSON.stringify(text)}, mode: "auto")`, `the ${key} written`);
    const literal = rendered.slice(rendered.indexOf(`${key}: `) + key.length + 2, rendered.lastIndexOf(", mode"));
    same(JSON.parse(literal), text, `the ${key} as it arrives`);
  }
  same(render("builtin", "op", { picks: "x".repeat(8192) }).length, 'builtin op(picks: "")'.length + 8192, "8,192 bytes, the most");

  const { fetch, sent } = answering(json(200, NO_ROWS));
  const port = portWith(fetch);
  await port.call("interfaceLookSaveWelcome", { accountId: "self", taste: text });
  same(JSON.parse(String(sent[0]!.init?.body)).query, `builtin interfaceLookSaveWelcome(accountId: "self", taste: ${JSON.stringify(text)})`, "the text sent");

  for (const [what, value] of [
    ["a control character", '{"a":"\u0001"}'],
    ["a tab", '{"a":\t1}'],
    ["a line break", '{"a":\n1}'],
    ["a letter that is not ASCII", '{"a":"é"}'],
    ["8,193 bytes", "x".repeat(8193)],
    ["nothing", ""],
  ] as const) {
    for (const key of ["taste", "picks"]) {
      let threw = false;
      try {
        render("builtin", "interfaceLookSaveWelcome", { [key]: value });
      } catch {
        threw = true;
      }
      ok(threw, `render took ${what} in ${key}`);
      let rejected = false;
      await port.call("interfaceLookSaveWelcome", { [key]: value }).catch(() => (rejected = true));
      ok(rejected, `call took ${what} in ${key}`);
    }
  }
  for (const key of ["look", "kit", "accountId", "tastes", "pick", "value"]) {
    let threw = false;
    try {
      render("builtin", "op", { [key]: '{"v":1}' });
    } catch {
      threw = true;
    }
    ok(threw, `render wrote ${key} as JSON text: every other argument keeps the plain rule`);
  }
  same(sent.length, 1, "requests made");
});

test("the API port reads a builtin's rows, a query's rows, and no rows", async () => {
  const builtin = {
    result: {
      data: [
        {
          "my-accounts:516adfd8": {
            concept: "account:session",
            id: "my-accounts:516adfd8",
            payload: { accounts: [{ accountId: "self", name: "Example Organization", primary: true, role: "owner" }], sessionAccountId: "self" },
            provenance: null,
            type: "object",
          },
        },
      ],
    },
  };
  const query = { result: { data: [{ displayName: "Instance Owner", role: "owner", preferences: {} }] } };
  const { fetch } = answering(json(200, builtin), json(200, query), json(200, NO_ROWS));
  const port = portWith(fetch);
  same(
    await port.call("myAccounts"),
    { kind: "rows", rows: [{ accounts: [{ accountId: "self", name: "Example Organization", primary: true, role: "owner" }], sessionAccountId: "self" }] },
    "a builtin's rows",
  );
  same(await port.query("currentUser"), { kind: "rows", rows: [{ displayName: "Instance Owner", role: "owner", preferences: {} }] }, "a query's rows");
  same(await port.query("accounts"), { kind: "rows", rows: [] }, "no rows");
});

test("the API port reports an operation's refusal with its code and reference", async () => {
  const { fetch } = answering(
    json(200, {
      errors: [
        { code: "PermissionDenied", message: "Something went wrong.", metadata: { code: "capability_not_held", errorId: "ERR-371e" } },
        { code: "Internal", metadata: { errorId: "ERR-other" } },
      ],
    }),
    json(200, { errors: [{ code: "Internal", message: "Something went wrong." }] }),
  );
  const port = portWith(fetch);
  same(await port.call("brandKitList", { accountId: "nobody" }), { kind: "refused", code: "PermissionDenied", reference: "ERR-371e" }, "the first refusal");
  same(await port.call("noSuchThing"), { kind: "refused", code: "Internal", reference: "" }, "a refusal with no reference");
});

test("the API port carries a refusal's protocol code from a closed list, and nothing else of it", async () => {
  const hostile: unknown[] = ["VALIDATION_FAILED", ["VALIDATION_FAILED"], 7, { code: { value: "VALIDATION_FAILED" } }, { code: "V".repeat(10_000) }, { code: "NOT_FOUND" }, { code: 7 }, null];
  const { fetch } = answering(
    json(200, LOST_RACE_BODY),
    json(200, INVALID_BODY),
    ...hostile.map((metadata) => json(200, { errors: [{ code: "InvalidArgument", message: "free text", metadata, details: { reason: "changed" } }] })),
  );
  const port = portWith(fetch);
  const call = () => port.call("interfaceLookSet", { accountId: "self", mode: "dark" });
  same(await call(), { kind: "refused", code: "InvalidArgument", reference: "ERR-RACE", protocol: "VALIDATION_FAILED" }, "a lost race");
  same(await call(), { kind: "refused", code: "InvalidArgument", reference: "ERR-INVALID" }, "another refusal");
  for (const metadata of hostile) {
    const got = await call();
    same(got.kind === "refused" ? Object.keys(got).sort() : got.kind, ["code", "kind", "reference"], `the outcome for metadata ${JSON.stringify(metadata).slice(0, 60)}`);
  }
});

test("the API port renews once after a 401 and tries again", async () => {
  const { fetch, sent } = answering(json(401, { code: "unauthenticated", error_id: "ERR-1" }), json(200, NO_ROWS));
  let token = "old";
  let renewals = 0;
  const port = httpApi(BASE, () => token, async () => {
    renewals++;
    token = "new";
    return RENEWED;
  }, { fetch });
  same(await port.query("currentUser"), { kind: "rows", rows: [] }, "the outcome");
  same(renewals, 1, "renewals");
  same(sent.map((s) => new Headers(s.init?.headers).get("Authorization")), ["Bearer old", "Bearer new"], "the tokens sent");
  same(sent.map((s) => JSON.parse(String(s.init?.body)).query), ["query currentUser()", "query currentUser()"], "the calls sent");
});

test("the API port reports a session that ended after a second 401", async () => {
  const twice = answering(json(401, { code: "session_revoked" }), json(401, { code: "session_revoked" }));
  let renewals = 0;
  const port = httpApi(BASE, () => "t", async () => (renewals++, RENEWED), { fetch: twice.fetch });
  same(await port.query("currentUser"), { kind: "signedOut" }, "after a second 401");
  same([renewals, twice.sent.length], [1, 2], "renewals and requests");
});

test("the API port ends the session only when the sign-in node refuses the renewal", async () => {
  const cases: [string, () => Promise<Result<Session>>, unknown][] = [
    ["a refusal with status 401", () => Promise.resolve(refusedWith(401)), { kind: "signedOut" }],
    ["no answer", () => Promise.resolve({ ok: false, failure: { kind: "unreachable" } }), { kind: "unreachable" }],
    ["a renewal that throws", () => Promise.reject(new Error("the lock failed")), { kind: "unreachable" }],
    ["status 500", () => Promise.resolve(refusedWith(500, "ERR-500")), { kind: "failed", reference: "ERR-500" }],
    ["status 429", () => Promise.resolve(refusedWith(429)), { kind: "failed", reference: "" }],
    ["status 200 with no token", () => Promise.resolve(refusedWith(200)), { kind: "failed", reference: "" }],
  ];
  for (const [what, renew, outcome] of cases) {
    const once = answering(json(401, { code: "unauthenticated" }));
    same(await httpApi(BASE, () => "t", renew, { fetch: once.fetch }).query("currentUser"), outcome, `the outcome after ${what}`);
    same(once.sent.length, 1, `requests after ${what}`);
  }
});

test("the API port gives up after 30 seconds", async () => {
  same(API_TIMEOUT_MS, 30_000, "the time limit");
  const started = performance.now();
  const port = httpApi(location.origin + "/_slow", () => "t", () => Promise.resolve(refusedWith(401)), { timeoutMs: 50 });
  same(await port.query("currentUser"), { kind: "unreachable" }, "a call that never answers");
  ok(performance.now() - started < 1000, "took a second or more");
  const { fetch } = answering(new TypeError("Failed to fetch"));
  same(await portWith(fetch).query("currentUser"), { kind: "unreachable" }, "no connection");
});

test("the API port reports any other answer as failed, with its reference", async () => {
  const { fetch } = answering(
    json(400, { error: "Something went wrong.", error_id: "ERR-400" }),
    json(403, { code: "forbidden", error_id: "ERR-403" }),
    new Response("oops", { status: 500 }),
    new Response("not json", { status: 200 }),
    json(200, { result: { data: "rows" } }),
    json(200, [1, 2]),
  );
  const port = portWith(fetch);
  same(await port.query("currentUser"), { kind: "failed", reference: "ERR-400" }, "400");
  same(await port.query("currentUser"), { kind: "failed", reference: "ERR-403" }, "403");
  same(await port.query("currentUser"), { kind: "failed", reference: "" }, "500 with text");
  same(await port.query("currentUser"), { kind: "failed", reference: "" }, "200 with text");
  same(await port.query("currentUser"), { kind: "failed", reference: "" }, "200 with data not a list");
  same(await port.query("currentUser"), { kind: "failed", reference: "" }, "200 with a list");
});

test("two calls that both meet a 401 renew once each and both go on", async () => {
  // Two tabs on the same session, against the stand-in for the sign-in node,
  // whose refresh takes a value replaced less than 30 seconds ago. The API
  // takes any token but the one both tabs started with.
  const { standin } = (await fetch("/config.json").then((r) => r.json())) as { standin: string };
  const identity = httpIdentity(standin);
  const begun = await identity.loginBegin();
  ok(begun.ok, "loginBegin");
  ok((await identity.loginFinish(begun.value.challengeId, { id: "c1", type: "public-key" })).ok, "loginFinish");
  const first = await identity.refresh();
  ok(first.ok, "the first refresh");
  const stale = first.value.accessToken;
  const api: typeof globalThis.fetch = (_input, init) => {
    const authorization = new Headers(init?.headers).get("Authorization") ?? "";
    return Promise.resolve(authorization === "Bearer " + stale || authorization === "Bearer "
      ? json(401, { code: "unauthenticated", error_id: "ERR-1" })
      : json(200, { result: { data: [{ displayName: "Instance Owner" }] } }));
  };
  const tab = () => {
    let token = stale;
    let renewals = 0;
    const renew = async () => {
      renewals++;
      const renewed = await httpIdentity(standin).refresh();
      if (renewed.ok) token = renewed.value.accessToken;
      return renewed;
    };
    return { port: httpApi(BASE, () => token, renew, { fetch: api }), renewals: () => renewals, token: () => token };
  };
  const a = tab();
  const b = tab();
  const outcomes = await Promise.all([a.port.query("currentUser"), b.port.query("currentUser")]);
  same(outcomes, [{ kind: "rows", rows: [{ displayName: "Instance Owner" }] }, { kind: "rows", rows: [{ displayName: "Instance Owner" }] }], "both outcomes");
  same([a.renewals(), b.renewals()], [1, 1], "renewals");
  ok(a.token() !== stale && b.token() !== stale && a.token() !== "" && b.token() !== "", "a tab kept the old token");
  ok((await httpIdentity(standin).refresh()).ok, "the session after both");
});

test("only the appearance instruction accepts a bounded long UTF-8 encoding", () => {
  const instruction = "m".repeat(683);
  same(
    render("builtin", "interfaceLookPreview", { instruction }),
    `builtin interfaceLookPreview(instruction: "${instruction}")`,
    "largest instruction",
  );
  for (const [name, value] of [
    ["interfaceLookPreview", instruction + "a"],
    ["interfaceLookPreview", 'x")'],
    ["interfaceLookSet", instruction],
  ] as const) {
    let refused = false;
    try {
      render("builtin", name, { instruction: value });
    } catch {
      refused = true;
    }
    ok(refused, "unbounded or misplaced instruction accepted");
  }
});

test("MI3 form text uses a literal only for reviewed operands and a 401 cannot replay a submission", async () => {
  const text = 'Letters "with quotes" · new';
  same(
    render("builtin", "campaignSaveAudience", { name: text, description: "One\nTwo" }),
    "builtin campaignSaveAudience(name: " + JSON.stringify(text) + ', description: "One\\nTwo")',
    "typed text",
  );
  for (const [kind, name, field] of [
    ["query", "campaignSaveAudience", "name"],
    ["builtin", "other", "description"],
    ["builtin", "fleetRename", "id"],
    ["builtin", "fleetRename", "description"],
  ] as const) {
    let rejected = false;
    try {
      render(kind, name, { [field]: text });
    } catch {
      rejected = true;
    }
    ok(rejected, "unexpected human text channel");
  }
  // A change sent once is never sent again after a renewed session.
  const once: [string, Record<string, string | boolean>][] = [
    ["campaignSaveAudience", { name: text }],
    ["fleetRename", { name: text }],
    ...["accountSwitch", "brandKitSelectDefault", "brandKitDelete", "fleetPrivate", "fleetRevoke", "fleetManageRevoke", "fleetPairCode"].map(
      (name): [string, Record<string, string>] => [name, { id: "mine" }],
    ),
    ["fleetPause", { id: "mine", paused: true }],
    ["campaignSetJourneyState", { journeyId: "welcome", action: "pause", expectedRevision: "2026-12-20T17:00:00Z" }],
  ];
  for (const [name, args] of once) {
    const { fetch, sent } = answering(json(401, {}), json(200, NO_ROWS));
    const port = httpApi(
      BASE,
      () => "first",
      async () => RENEWED,
      { fetch },
    );
    const reply = await port.call(name, args);
    ok(reply.kind === "refused" && reply.code === "SessionChanged", "a fresh review is required");
    same(sent.length, 1, "replayed change");
  }
});

test("MI3 cursor round trips as transport state and never enters a call", async () => {
  const cursor = "A-_1".repeat(61);
  const requests: Record<string, unknown>[] = [];
  const port = httpApi(
    BASE,
    () => undefined,
    async () => RENEWED,
    {
      fetch: async (_, options) => {
        requests.push(JSON.parse(String(options?.body)));
        return json(200, { result: { data: [{ id: "row" }], meta: { cursor, hasMore: true, serverId: "discard" } } });
      },
    },
  );
  const first = await port.query("audiences");
  same(first, { kind: "rows", rows: [{ id: "row" }], cursor }, "keep only continuation");
  await port.query("audiences", {}, undefined, cursor);
  same(requests[1], { query: "query audiences()", variables: {}, cursor }, "cursor on envelope");
  for (const meta of [{ hasMore: true }, { cursor: "!bad" }, { cursor: "a".repeat(4097) }]) {
    const bad = httpApi(
      BASE,
      () => undefined,
      async () => RENEWED,
      { fetch: async () => json(200, { result: { data: [], meta } }) },
    );
    same((await bad.query("audiences")).kind, "failed", "incomplete or invalid continuation");
  }
});

test("MI3 cursor scoped read fails closed on a 401 followed by an unavailable renewal", async () => {
  for (const renew of [
    async () => ({ ok: false as const, failure: { kind: "unreachable" as const } }),
    async () => {
      throw Error();
    },
  ]) {
    const { fetch, sent } = answering(json(401, {}));
    const api = httpApi(BASE, () => undefined, renew, { fetch });
    const answer = await api.call("appForMe", { app: "campaigns" }, new AbortController().signal);
    ok(
      answer.kind === "refused" && answer.code === "Unauthenticated",
      "authorization loss must not look like connectivity loss",
    );
    same(sent.length, 1, "no retry");
  }
});

test("section searches use quoted text and scoped long continuations only on the list read",()=>{
 const filter='A "Title" %_ café';
 const cursor="f."+"a".repeat(64)+"."+"x".repeat(128);
 same(render("builtin","deployableSection",{searchKey:filter,after:cursor}),
  'builtin deployableSection(searchKey: '+JSON.stringify(filter)+', after: "'+cursor+'")',"literal quoted term");
 for(const [name,args] of [
  ["deployableSection",{searchKey:"x".repeat(81)}],
  ["deployableSection",{searchKey:"line\nbreak"}],
  ["deployableSection",{searchKey:"allowed",after:cursor+"x"}],
  ["deployableSection",{after:cursor}],
  ["deployableChange",{searchKey:filter}],
  ["deployableChange",{searchKey:"indigo"}],
  ["deployableSection",{searchKey:"line\u2028break"}],
 ] as const){
  let refused=false;
  try{render("builtin",name,args)}catch(e){refused=true;ok(!String(e).includes(filter),"term omitted from error")}
  ok(refused,"unsafe transport");
 }
});
