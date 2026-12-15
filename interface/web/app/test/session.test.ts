// Continuing a session on return, and signing out.
import { test, same } from "./harness";
import { SESSION, fakePorts, refused, unreachable } from "./fakes";
import { resume, signOut } from "../src/flow/session";

test("returning continues the session", async () => {
  const ports = fakePorts();
  same(await resume(ports.identity), SESSION, "the session");
  same(ports.calls, ["identity.refresh"], "calls");
});

test("returning with no session asks to sign in", async () => {
  same(await resume(fakePorts({ refresh: refused(401, "invalid_grant") }).identity), null, "after a refusal");
  same(await resume(fakePorts({ refresh: unreachable() }).identity), null, "when unreachable");
});

test("signing out gives the sign-in node's answer", async () => {
  const ended = fakePorts();
  same(await signOut(ended.identity), { ok: true, value: null }, "when the node ends the session");
  same(ended.calls, ["identity.logout"], "calls");
  same(await signOut(fakePorts({ logout: unreachable() }).identity), unreachable(), "when the node cannot be reached");
  same(await signOut(fakePorts({ logout: refused(503, "server") }).identity), refused(503, "server"), "when the node could not end it");
});
