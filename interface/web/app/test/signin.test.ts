// The sign-in flow, run against fake ports.
import { test, ok, same } from "./harness";
import { SESSION, fakePorts, refused, settled, unreachable, watched } from "./fakes";
import { contentsOf } from "./fixtures";
import type { Failure, Session } from "../src/ports";
import type { Flow } from "../src/flow/flow";
import { SIGN_IN_STEPS, signInFlow } from "../src/flow/signin";
import { signInNotice } from "../src/flow/refusal";

/** A sign-in flow on the ports, and the sessions it ended with. */
function signIn(ports: ReturnType<typeof fakePorts>): { flow: Flow; sessions: Session[] } {
  const sessions: Session[] = [];
  return { flow: signInFlow(ports, { signedIn: (s) => sessions.push(s) }), sessions };
}

test("signs in with five calls in order", async () => {
  const ports = fakePorts();
  const { flow, sessions } = signIn(ports);
  same(flow.state(), { step: "start", busy: false, held: false, values: {} }, "the first state");
  const { states, steps } = watched(flow);
  await flow.act("passkeySignIn");
  same(ports.calls, ["passkey.supported", "identity.loginBegin", "passkey.get", "identity.loginFinish", "identity.refresh"], "calls");
  same(steps, ["waiting", "finishing"], "steps seen");
  ok(states.every((s) => s.busy), "a waiting step was not busy");
  same(sessions, [SESSION], "sessions");
});

test("two fast presses make one call", async () => {
  const ports = fakePorts();
  const { flow } = signIn(ports);
  await Promise.all([flow.act("passkeySignIn"), flow.act("passkeySignIn")]);
  same(ports.calls.filter((c) => c === "identity.loginBegin").length, 1, "calls of loginBegin");
});

test("cancel returns to the first step", async () => {
  const ports = fakePorts({ get: "wait" });
  const { flow } = signIn(ports);
  const running = flow.act("passkeySignIn");
  await settled();
  same(flow.state().step, "waiting", "the step while the prompt is open");
  ok(flow.state().busy, "waiting is not busy");
  await flow.act("cancel");
  await running;
  same(flow.state(), { step: "start", busy: false, held: false, values: {} }, "the state after cancel");
  ok(!ports.calls.includes("identity.loginFinish"), "loginFinish was called");
});

test("an unsupported browser is told so", async () => {
  const ports = fakePorts({ supported: false });
  const { flow } = signIn(ports);
  await flow.act("passkeySignIn");
  same(flow.state().step, "unsupported", "the step");
  same(ports.calls.filter((c) => c.startsWith("identity.")), [], "identity calls");
});

test("a rejected passkey shows why, with its reference", async () => {
  const ports = fakePorts({ loginFinish: refused(401, "assertion_rejected", "r-1") });
  const { flow } = signIn(ports);
  await flow.act("passkeySignIn");
  same(flow.state().step, "problem", "the step");
  same(flow.state().notice, { id: "rejected", reference: "r-1" }, "the notice");
  ok(!flow.state().busy, "problem is busy");
});

test("a browser error the page does not know shows the server notice", async () => {
  const ports = fakePorts({ get: { kind: "failed" } });
  const { flow } = signIn(ports);
  await flow.act("passkeySignIn");
  same(flow.state().step, "problem", "the step");
  same(flow.state().notice, { id: "server" }, "the notice");
  ok(!ports.calls.includes("identity.loginFinish"), "loginFinish was called");
});

test("too many tries holds the action for 30 seconds", async () => {
  const ports = fakePorts({ loginBegin: refused(429, "rate_limited", "r-2") });
  const { flow } = signIn(ports);
  const { states } = watched(flow);
  await flow.act("passkeySignIn");
  same(flow.state().notice?.id, "busy", "the notice");
  ok(flow.state().held, "the action is not held");
  const before = ports.calls.length;
  await flow.act("passkeySignIn");
  same(ports.calls.length, before, "calls while held");
  ports.clock.advance(30000);
  ok(!flow.state().held, "the action is held after 30 seconds");
  ok(!states[states.length - 1]!.held, "the end of the hold was not shown");
  await flow.act("passkeySignIn");
  ok(ports.calls.length > before, "no call once the hold ended");
});

test("too many tries at the finish also holds the action", async () => {
  const ports = fakePorts({ loginFinish: refused(429, "rate_limited", "r-3") });
  const { flow } = signIn(ports);
  await flow.act("passkeySignIn");
  same(flow.state().notice?.id, "busy", "the notice");
  ok(flow.state().held, "the action is not held");
});

test("an unreachable sign-in node is said to be unreachable", async () => {
  const ports = fakePorts({ loginBegin: unreachable() });
  const { flow } = signIn(ports);
  await flow.act("passkeySignIn");
  same(flow.state().step, "problem", "the step");
  same(flow.state().notice, { id: "unreachable" }, "the notice");
});

test("a session that cannot be continued shows the server notice", async () => {
  const ports = fakePorts({ refresh: refused(401, "invalid_grant") });
  const { flow, sessions } = signIn(ports);
  await flow.act("passkeySignIn");
  same(flow.state().step, "problem", "the step");
  same(flow.state().notice?.id, "server", "the notice");
  same(sessions, [], "sessions");
});

test("the flow and the screen name the same steps and notices", () => {
  const contents = contentsOf("sign-in");
  same([...SIGN_IN_STEPS], contents.steps.map((s) => s.id), "steps");
  const table: [Failure, string][] = [
    [{ kind: "unreachable" }, "unreachable"],
    ...(
      [
        ["rate_limited", "busy"],
        ["assertion_rejected", "rejected"],
        ["user_verification_required", "rejected"],
        ["sign_count_regression", "rejected"],
        ["challenge_expired", "expired"],
        ["challenge_not_found", "expired"],
        ["bad_request", "server"],
      ] as const
    ).map(([code, notice]): [Failure, string] => [{ kind: "refused", status: 400, code, reference: "" }, notice]),
  ];
  for (const [failure, notice] of table) {
    same(signInNotice(failure), notice, `the notice for ${JSON.stringify(failure)}`);
  }
  const returned = new Set<string>(table.map(([f]) => signInNotice(f)));
  const shown = contents.steps.find((s) => s.id === "problem")!.notices!.map((n) => n.id);
  for (const id of returned) ok(shown.includes(id), `problem has no notice ${id}`);
  for (const id of shown) ok(returned.has(id), `no failure gives the notice ${id}`);
});

test("a reset while the prompt is open starts again and frees the action", async () => {
  const ports = fakePorts({ get: "wait" });
  const { flow, sessions } = signIn(ports);
  const running = flow.act("passkeySignIn");
  await settled();
  same(flow.state().step, "waiting", "the step while the prompt is open");
  flow.reset();
  await running;
  same(flow.state(), { step: "start", busy: false, held: false, values: {} }, "the state after reset");
  ports.clock.advance(500);
  const again = flow.act("passkeySignIn");
  await settled();
  same(ports.calls.filter((c) => c === "identity.loginBegin").length, 2, "calls of loginBegin after reset");
  same(flow.state().step, "waiting", "the step of the new run");
  flow.reset();
  await again;
  same(sessions, [], "sessions");
});

test("a port that throws shows the server notice", async () => {
  const ports = fakePorts();
  ports.identity.loginBegin = () => Promise.reject(new Error("a broken port"));
  const { flow } = signIn(ports);
  await flow.act("passkeySignIn");
  same(flow.state().step, "problem", "the step");
  same(flow.state().notice, { id: "server" }, "the notice");
});
