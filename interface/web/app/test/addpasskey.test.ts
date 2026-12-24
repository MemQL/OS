// The flow of adding a passkey with an enrolment link's code, run against
// fake ports.
import { test, ok, same } from "./harness";
import { fakePorts, later, refused, settled, unreachable, watched, type Script } from "./fakes";
import { contentsOf } from "./fixtures";
import type { Challenge, Failure, Result } from "../src/ports";
import type { Flow } from "../src/flow/flow";
import { ADD_PASSKEY_STEPS, addPasskeyFlow } from "../src/flow/addpasskey";
import { addPasskeyNotice } from "../src/flow/refusal";

/** An add-passkey flow for the code "abc" on the ports, and how often it sent the person to sign in. */
function adding(ports: ReturnType<typeof fakePorts>): { flow: Flow; signIns: () => number } {
  let signIns = 0;
  const flow = addPasskeyFlow(ports, "abc", { goSignIn: () => signIns++ });
  return { flow, signIns: () => signIns };
}

test("adds a passkey with the code and the name", async () => {
  const ports = fakePorts();
  const received: unknown[][] = [];
  const { registerBegin, registerFinish } = ports.identity;
  ports.identity.registerBegin = (...a) => (received.push(a), registerBegin(...a));
  ports.identity.registerFinish = (...a) => (received.push(a), registerFinish(...a));
  const { flow, signIns } = adding(ports);
  const { states, steps } = watched(flow);
  await flow.act("passkeyCreate", { label: "My Mac" });
  same(ports.calls, ["passkey.supported", "identity.registerBegin", "passkey.create", "identity.registerFinish"], "calls");
  same(received[0], ["Enrolment abc", "My Mac"], "registerBegin's arguments");
  same(received[1]?.slice(0, 3), ["Enrolment abc", "register-1", "My Mac"], "registerFinish's arguments");
  same(steps, ["waiting", "done"], "steps seen");
  ok(states.find((s) => s.step === "waiting")?.busy, "waiting is not busy");
  same(flow.state(), { step: "done", busy: false, held: false, values: { label: "My Mac" } }, "the last state");
  await flow.act("goSignIn");
  same(signIns(), 1, "calls of goSignIn");
});

test("an expired link is refused for good", async () => {
  const ports = fakePorts({ registerBegin: refused(410, "enrolment_expired", "r-1") });
  const { flow } = adding(ports);
  await flow.act("passkeyCreate", { label: "My Mac" });
  same(flow.state().step, "refused", "the step");
  same(flow.state().notice, { id: "link-expired", reference: "r-1" }, "the notice");
  const before = ports.calls.length;
  ports.clock.advance(1000);
  await flow.act("passkeyCreate", { label: "My Mac" });
  same(ports.calls.length, before, "calls after the refusal");
  same(flow.state().step, "refused", "the step after another press");
});

test("a link to an account that is not active, or could not be checked, is tried again on the same page", async () => {
  for (const [status, code, notice] of [
    [403, "account_not_active", "account-not-active"],
    [503, "account_check_unavailable", "account-check-unavailable"],
  ] as const) {
    const ports = fakePorts();
    const { registerBegin } = ports.identity;
    ports.identity.registerBegin = () => Promise.resolve(refused(status, code, "r-3"));
    const { flow } = adding(ports);
    await flow.act("passkeyCreate", { label: "My Mac" });
    same([flow.state().step, flow.state().notice], ["problem", { id: notice, reference: "r-3" }], code);
    ports.identity.registerBegin = registerBegin;
    ports.clock.advance(1000);
    await flow.act("passkeyCreate", {});
    same([flow.state().step, flow.state().values.label], ["done", "My Mac"], `the same link once ${code} is over`);
  }
});

test("a passkey this device already has is said so", async () => {
  const ports = fakePorts({ registerFinish: refused(409, "duplicate_credential", "r-2") });
  const { flow } = adding(ports);
  await flow.act("passkeyCreate", { label: "My Mac" });
  same(flow.state().step, "problem", "the step");
  same(flow.state().notice?.id, "duplicate", "the notice");
});

test("a device that already holds a passkey is said so before any call", async () => {
  const ports = fakePorts({ create: { kind: "duplicate" } });
  const { flow } = adding(ports);
  await flow.act("passkeyCreate", { label: "My Mac" });
  same(flow.state().step, "problem", "the step");
  same(flow.state().notice, { id: "duplicate" }, "the notice");
  ok(!ports.calls.includes("identity.registerFinish"), "registerFinish was called");
  same(flow.state().values.label, "My Mac", "the name");
});

test("adding a passkey: a browser error the page does not know shows the server notice", async () => {
  const ports = fakePorts({ create: { kind: "failed" } });
  const { flow } = adding(ports);
  await flow.act("passkeyCreate", { label: "My Mac" });
  same(flow.state().step, "problem", "the step");
  same(flow.state().notice, { id: "server" }, "the notice");
});

test("cancel returns to the first step and keeps the name", async () => {
  const ports = fakePorts({ create: "wait" });
  const { flow } = adding(ports);
  const running = flow.act("passkeyCreate", { label: "My Mac" });
  await settled();
  same(flow.state().step, "waiting", "the step while the prompt is open");
  same(flow.state().values.label, "My Mac", "the name while waiting");
  await flow.act("cancel", {});
  await running;
  same(flow.state().step, "start", "the step after cancel");
  same(flow.state().values.label, "My Mac", "the name after cancel");
  ok(!ports.calls.includes("identity.registerFinish"), "registerFinish was called");
});

test("too many tries holds adding a passkey", async () => {
  const ports = fakePorts({ registerFinish: refused(429, "rate_limited") });
  const { flow } = adding(ports);
  await flow.act("passkeyCreate", { label: "My Mac" });
  same(flow.state().step, "problem", "the step");
  same(flow.state().notice?.id, "busy", "the notice");
  ok(flow.state().held, "the action is not held");
});

test("the code never reaches the state", async () => {
  const scripts: Partial<Script>[] = [
    {},
    { registerBegin: refused(401, "unauthenticated") },
    { registerFinish: unreachable() },
    { create: "wait" },
  ];
  for (const script of scripts) {
    const ports = fakePorts(script);
    const { flow } = adding(ports);
    const { states } = watched(flow);
    const running = flow.act("passkeyCreate", { label: "My Mac" });
    await settled();
    await flow.act("cancel", {});
    await running;
    for (const s of [...states, flow.state()]) {
      ok(!JSON.stringify(s).includes("abc"), `a state holds the code: ${JSON.stringify(s)}`);
    }
  }
});

test("adding a passkey: the flow and the screen name the same steps and notices", () => {
  const contents = contentsOf("add-passkey");
  same([...ADD_PASSKEY_STEPS], contents.steps.map((s) => s.id), "steps");
  const table: [Failure, { step: string; id: string }][] = [
    [{ kind: "unreachable" }, { step: "problem", id: "unreachable" }],
    ...(
      [
        ["enrolment_expired", "refused", "link-expired"],
        ["enrolment_already_used", "refused", "link-used"],
        ["enrolment_revoked", "refused", "link-invalid"],
        ["enrolment_invalid", "refused", "link-invalid"],
        ["unauthenticated", "refused", "link-invalid"],
        ["duplicate_credential", "problem", "duplicate"],
        ["attestation_rejected", "problem", "rejected"],
        ["user_verification_required", "problem", "rejected"],
        ["challenge_user_mismatch", "problem", "rejected"],
        ["challenge_expired", "problem", "expired"],
        ["challenge_not_found", "problem", "expired"],
        ["rate_limited", "problem", "busy"],
        ["account_not_active", "problem", "account-not-active"],
        ["account_check_unavailable", "problem", "account-check-unavailable"],
        ["bad_request", "problem", "server"],
      ] as const
    ).map(([code, step, id]): [Failure, { step: string; id: string }] => [
      { kind: "refused", status: 400, code, reference: "" },
      { step, id },
    ]),
  ];
  for (const [failure, notice] of table) {
    same(addPasskeyNotice(failure), notice, `the step and notice for ${JSON.stringify(failure)}`);
  }
  for (const step of ["problem", "refused"]) {
    const returned = new Set(table.map(([f]) => addPasskeyNotice(f)).filter((n) => n.step === step).map((n) => n.id));
    const shown = contents.steps.find((s) => s.id === step)!.notices!.map((n) => n.id);
    for (const id of returned) ok(shown.includes(id), `${step} has no notice ${id}`);
    for (const id of shown) ok(returned.has(id), `no failure gives the notice ${id} at ${step}`);
  }
});

test("adding a passkey: a refusal after cancel returns to the first step", async () => {
  const ports = fakePorts();
  const begin = later<Result<Challenge>>();
  ports.identity.registerBegin = () => (ports.calls.push("identity.registerBegin"), begin.call());
  const { flow } = adding(ports);
  const running = flow.act("passkeyCreate", { label: "My Mac" });
  await settled();
  same(flow.state().step, "waiting", "the step while registerBegin has not answered");
  await flow.act("cancel", {});
  begin.answer(refused(410, "enrolment_expired", "r-9"));
  await running;
  same(flow.state(), { step: "start", busy: false, held: false, values: { label: "My Mac" } }, "the state");
  ok(!ports.calls.includes("passkey.create"), "create was called");
});

test("adding a passkey: too many tries after cancel holds at the first step", async () => {
  const ports = fakePorts();
  const finish = later<Result<{ label: string }>>();
  ports.identity.registerFinish = () => (ports.calls.push("identity.registerFinish"), finish.call());
  const { flow } = adding(ports);
  const running = flow.act("passkeyCreate", { label: "My Mac" });
  await settled();
  same(ports.calls[ports.calls.length - 1], "identity.registerFinish", "the last call");
  same(flow.state().step, "waiting", "the step while registerFinish has not answered");
  await flow.act("cancel", {});
  finish.answer(refused(429, "rate_limited", "r-10"));
  await running;
  same(flow.state(), { step: "start", busy: false, held: true, values: { label: "My Mac" } }, "the state");
});

test("adding a passkey: an end that throws leaves the flow where it is", async () => {
  const ports = fakePorts();
  const flow = addPasskeyFlow(ports, "abc", {
    goSignIn() {
      throw new Error("a broken end");
    },
  });
  await flow.act("passkeyCreate", { label: "My Mac" });
  same(flow.state().step, "done", "the step before goSignIn");
  let rejected: unknown;
  await flow.act("goSignIn").catch((e: unknown) => (rejected = e));
  same(rejected, undefined, "act rejected");
  same(flow.state(), { step: "done", busy: false, held: false, values: { label: "My Mac" } }, "the state");
});

/** An add-passkey flow cancelled while registerFinish has not answered, then answered. */
async function cancelAtFinish(answer: Result<{ label: string }>): Promise<Flow> {
  const ports = fakePorts();
  const finish = later<Result<{ label: string }>>();
  ports.identity.registerFinish = () => (ports.calls.push("identity.registerFinish"), finish.call());
  const { flow } = adding(ports);
  const running = flow.act("passkeyCreate", { label: "My Mac" });
  await settled();
  same(ports.calls, ["passkey.supported", "identity.registerBegin", "passkey.create", "identity.registerFinish"], "calls");
  same(flow.state().step, "waiting", "the step while registerFinish has not answered");
  await flow.act("cancel", {});
  finish.answer(answer);
  await running;
  return flow;
}

test("adding a passkey: a passkey the node kept after a cancel is shown as added", async () => {
  const flow = await cancelAtFinish({ ok: true, value: { label: "My Mac" } });
  same(flow.state(), { step: "done", busy: false, held: false, values: { label: "My Mac" } }, "the state");
});

test("adding a passkey: a refusal after a cancel at the finish returns to the first step", async () => {
  let flow = await cancelAtFinish(refused(401, "enrolment_invalid", "r-11"));
  same(flow.state(), { step: "start", busy: false, held: false, values: { label: "My Mac" } }, "the state after enrolment_invalid");
  flow = await cancelAtFinish(refused(429, "rate_limited", "r-12"));
  same(flow.state(), { step: "start", busy: false, held: true, values: { label: "My Mac" } }, "the state after rate_limited");
});
