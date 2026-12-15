// Reading a screen's view over HTTP, from the harness's own address and from
// one nothing listens on.
import { test, ok, same } from "./harness";
import { httpViews } from "../src/http/views";

test("views: a screen the address does not serve is refused with its status", async () => {
  const answer = await httpViews("").read("identity/sign-in");
  ok(!answer.ok, "the read succeeded");
  same(answer.failure.kind === "refused" && answer.failure.status, 404, "the status");
});

test("views: an address nothing listens on is unreachable", async () => {
  const { closed } = (await (await fetch("/config.json")).json()) as { closed: string };
  const answer = await httpViews(closed).read("identity/sign-in");
  ok(!answer.ok, "the read succeeded");
  same(answer.failure, { kind: "unreachable" }, "the failure");
});
