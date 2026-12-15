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

test("signing out ends the session even when the call fails", async () => {
  const ports = fakePorts({ logout: unreachable() });
  await signOut(ports.identity);
  same(ports.calls, ["identity.logout"], "calls");
});
