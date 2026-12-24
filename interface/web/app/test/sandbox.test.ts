// The way into a sandbox: the link the sandbox's gate sends a browser with,
// read only when it names this instance, and the ticket asked for it.
import { test, ok, same } from "./harness";
import { fakeApi, fakePorts, later, rows, settled, type ApiAnswer } from "./fakes";
import type { ApiOutcome } from "../src/ports";
import { readSandboxLink, sandboxFlow, type SandboxLink } from "../src/flow/sandbox";

const OWN = "os.example.test";
const SITE = "a".repeat(64);
const CHALLENGE = "0123456789abcdef".repeat(4);
const TICKET = "fedcba9876543210".repeat(4);
const HOST = "test--demo.example.test";

function hashOf(parts: Record<string, string>): string {
  return "#" + new URLSearchParams(parts).toString();
}

const LINK: SandboxLink = { site: SITE, host: HOST, challenge: CHALLENGE };

/** The sandbox flow on a fake API for the link, with its ends listed. */
function sandboxWith(link: SandboxLink | "invalid", answer?: ApiAnswer) {
  const api = fakeApi(answer === undefined ? {} : { siteSandboxAuthorizeBrowser: answer });
  const ended: string[] = [];
  const flow = sandboxFlow(
    api,
    link,
    { leave: (address) => ended.push(`leave ${address}`), openHome: () => ended.push("openHome"), signOut: () => ended.push("signOut") },
    { clock: fakePorts().clock },
  );
  return { api, ended, flow };
}

test("a sandbox link is read only when it names this instance", () => {
  same(readSandboxLink(hashOf({ site: SITE, host: HOST, challenge: CHALLENGE }), OWN), LINK, "a link with the #");
  same(readSandboxLink(hashOf({ site: SITE, host: HOST, challenge: CHALLENGE }).slice(1), OWN), LINK, "a link without the #");
  same(
    readSandboxLink(hashOf({ site: SITE, host: "test--blog.shop.example.test", challenge: CHALLENGE }), OWN),
    { site: SITE, host: "test--blog.shop.example.test", challenge: CHALLENGE },
    "a host of more labels",
  );
  same(readSandboxLink("", OWN), null, "no hash");
  same(readSandboxLink("#", OWN), null, "an empty hash");
  const invalid: Record<string, Record<string, string>> = {
    "another domain": { site: SITE, host: "test--demo.example.org", challenge: CHALLENGE },
    "a domain that only ends like this one": { site: SITE, host: "test--demo.badexample.test", challenge: CHALLENGE },
    "this instance's domain inside another": { site: SITE, host: "test--demo.example.test.evil.test", challenge: CHALLENGE },
    "no test-- prefix": { site: SITE, host: "demo.example.test", challenge: CHALLENGE },
    "the prefix alone": { site: SITE, host: "test--.example.test", challenge: CHALLENGE },
    "the page's own host": { site: SITE, host: OWN, challenge: CHALLENGE },
    "an upper-case host": { site: SITE, host: "test--Demo.example.test", challenge: CHALLENGE },
    "an upper-case site": { site: "A".repeat(64), host: HOST, challenge: CHALLENGE },
    "an upper-case challenge": { site: SITE, host: HOST, challenge: CHALLENGE.toUpperCase() },
    "a short challenge": { site: SITE, host: HOST, challenge: CHALLENGE.slice(1) },
    "a long site": { site: SITE + "a", host: HOST, challenge: CHALLENGE },
    "a host with a port": { site: SITE, host: HOST + ":8443", challenge: CHALLENGE },
    "a host with a path": { site: SITE, host: "test--demo.example.test/x", challenge: CHALLENGE },
    "a missing challenge": { site: SITE, host: HOST },
    "a missing site": { host: HOST, challenge: CHALLENGE },
    "a missing host": { site: SITE, challenge: CHALLENGE },
    "something else": { code: "abc" },
  };
  for (const [what, parts] of Object.entries(invalid)) {
    same(readSandboxLink(hashOf(parts), OWN), "invalid", what);
  }
  same(readSandboxLink(hashOf({ site: SITE, host: HOST, challenge: CHALLENGE }), "localhost"), "invalid", "a page on a host of one label");
  // The API takes a text of 128 characters at most.
  const longest = "test--" + "a".repeat(57) + "." + "b".repeat(51) + ".example.test";
  same(longest.length, 128, "the longest host's length");
  same(readSandboxLink(hashOf({ site: SITE, host: longest, challenge: CHALLENGE }), OWN), { site: SITE, host: longest, challenge: CHALLENGE }, "a host of 128 characters");
  const longer = "test--" + "a".repeat(57) + "." + "b".repeat(52) + ".example.test";
  same(readSandboxLink(hashOf({ site: SITE, host: longer, challenge: CHALLENGE }), OWN), "invalid", "a host of 129 characters");
});

test("the sandbox flow asks for a ticket and leaves for the sandbox's own address", async () => {
  const s = sandboxWith(LINK, rows({ ticket: TICKET, expiresAt: "later" }));
  same(s.flow.state().step, "opening", "the first step");
  await settled();
  same(
    s.api.calls,
    [`builtin siteSandboxAuthorizeBrowser(siteId: "${SITE}", hostname: "${HOST}", challenge: "${CHALLENGE}")`],
    "the calls",
  );
  same(s.ended, [`leave https://${HOST}/_memql/sandbox/enter#ticket=${TICKET}`], "the ends");
  same(s.flow.state().step, "opening", "the step while leaving");

  for (const answer of [rows({ ticket: TICKET.toUpperCase() }), rows({ ticket: "x@evil.test/" }), rows({}), rows()]) {
    const bad = sandboxWith(LINK, answer);
    await settled();
    same(bad.ended, [], `the ends for ${JSON.stringify(answer)}`);
    same([bad.flow.state().step, bad.flow.state().notice], ["problem", { id: "server" }], `the step for ${JSON.stringify(answer)}`);
  }
});

test("the sandbox flow asks for nothing when the link is not valid", async () => {
  const s = sandboxWith("invalid", rows({ ticket: TICKET }));
  await settled();
  same(s.api.calls, [], "the calls");
  same([s.flow.state().step, s.flow.state().notice], ["problem", { id: "invalid" }], "the step");
  same(s.ended, [], "the ends");
  await s.flow.act("openHome");
  await s.flow.act("signOut");
  same(s.ended, ["openHome", "signOut"], "the ends of its actions");
});

test("the sandbox flow says when the account can't open the sandbox", async () => {
  const s = sandboxWith(LINK, { kind: "refused", code: "PermissionDenied", reference: "ERR-9" });
  await settled();
  same([s.flow.state().step, s.flow.state().notice], ["problem", { id: "refused", reference: "ERR-9" }], "PermissionDenied");
  ok(!s.ended.some((e) => e.startsWith("leave")), "left");
});

test("the sandbox flow tells every other answer apart", async () => {
  const cases: [ApiAnswer, unknown][] = [
    [{ kind: "refused", code: "InvalidArgument", reference: "ERR-1" }, { id: "invalid", reference: "ERR-1" }],
    [{ kind: "unreachable" }, { id: "unreachable" }],
    [{ kind: "failed", reference: "ERR-2" }, { id: "server", reference: "ERR-2" }],
    // None of these is about the link or the person.
    [{ kind: "refused", code: "Unavailable", reference: "ERR-3" }, { id: "server", reference: "ERR-3" }],
    [{ kind: "refused", code: "Internal", reference: "ERR-4" }, { id: "server", reference: "ERR-4" }],
    [{ kind: "refused", code: "Unauthenticated", reference: "ERR-5" }, { id: "server", reference: "ERR-5" }],
  ];
  for (const [answer, notice] of cases) {
    const s = sandboxWith(LINK, answer);
    await settled();
    same([s.flow.state().step, s.flow.state().notice], ["problem", notice], JSON.stringify(answer));
    same(s.ended, [], `the ends for ${JSON.stringify(answer)}`);
  }
  const ended = sandboxWith(LINK, { kind: "signedOut" });
  await settled();
  same(ended.ended, ["signOut"], "the ends when the session has ended");
});

test("the sandbox flow asks again after a reset while its first call is still running", async () => {
  const first = later<ApiOutcome>();
  const answers: (() => Promise<ApiOutcome> | ApiOutcome)[] = [() => first.call(), () => rows({ ticket: TICKET })];
  const s = sandboxWith(LINK, () => answers.shift()!());
  await settled();
  same(s.ended, [], "the ends while the first call runs");
  s.flow.reset();
  await settled();
  same(s.ended, [`leave https://${HOST}/_memql/sandbox/enter#ticket=${TICKET}`], "the ends after the reset");
  first.answer({ kind: "refused", code: "PermissionDenied", reference: "ERR-1" });
  await settled();
  same([s.flow.state().step, s.flow.state().notice], ["opening", undefined], "after the stopped call answers");
  same(s.ended.length, 1, "the ends at the end");
});

test("the sandbox flow asks again after a reset within the gate's pause", async () => {
  const answers: ApiOutcome[] = [{ kind: "unreachable" }, rows({ ticket: TICKET })];
  const s = sandboxWith(LINK, () => answers.shift()!);
  await settled();
  same(s.flow.state().step, "problem", "the first call's step");
  s.flow.reset();
  await settled();
  same(s.ended, [`leave https://${HOST}/_memql/sandbox/enter#ticket=${TICKET}`], "the ends after the reset");
  same(s.api.calls.length, 2, "calls");
});
