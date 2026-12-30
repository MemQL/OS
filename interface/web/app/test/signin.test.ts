// The sign-in flow, run against fake ports.
import { test, ok, same } from "./harness";
import { SESSION, fakePorts, later, refused, settled, unreachable, watched } from "./fakes";
import { contentsOf } from "./fixtures";
import type { Challenge, Failure, Result, Session } from "../src/ports";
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
        ["account_not_active", "account-not-active"],
        ["person_removed", "person-removed"],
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

test("a late answer from before a reset leaves the new run alone", async () => {
  const ports = fakePorts({ get: "wait" });
  const begin = later<Result<Challenge>>();
  const loginBegin = ports.identity.loginBegin;
  let first = true;
  ports.identity.loginBegin = () => {
    if (!first) return loginBegin();
    first = false;
    ports.calls.push("identity.loginBegin");
    return begin.call();
  };
  const { flow, sessions } = signIn(ports);
  const old = flow.act("passkeySignIn");
  await settled();
  flow.reset();
  await old;
  same(flow.state(), { step: "start", busy: false, held: false, values: {} }, "the state after reset");
  ports.clock.advance(500);
  const again = flow.act("passkeySignIn");
  await settled();
  same(flow.state().step, "waiting", "the new run's step");
  begin.answer({ ok: true, value: { challengeId: "login-old", publicKey: {} } });
  await settled();
  same(flow.state().step, "waiting", "the new run's step after the late answer");
  ok(flow.state().busy, "the new run is not busy");
  same(ports.calls.filter((c) => c === "passkey.get").length, 1, "calls of get");
  flow.reset();
  await again;
  same(sessions, [], "sessions");
});

test("an answer past the prompt after a reset changes nothing", async () => {
  const ports = fakePorts();
  const finish = later<Result<{ redirectTo: string }>>();
  ports.identity.loginFinish = () => (ports.calls.push("identity.loginFinish"), finish.call());
  const { flow, sessions } = signIn(ports);
  const running = flow.act("passkeySignIn");
  await settled();
  same(flow.state().step, "finishing", "the step while loginFinish has not answered");
  flow.reset();
  await running;
  finish.answer({ ok: true, value: { redirectTo: "/" } });
  await settled();
  same(flow.state(), { step: "start", busy: false, held: false, values: {} }, "the state");
  ok(!ports.calls.includes("identity.refresh"), "refresh was called");
  same(sessions, [], "sessions");
});

test("a refusal after cancel returns to the first step", async () => {
  const ports = fakePorts();
  const begin = later<Result<Challenge>>();
  ports.identity.loginBegin = () => (ports.calls.push("identity.loginBegin"), begin.call());
  const { flow } = signIn(ports);
  const running = flow.act("passkeySignIn");
  await settled();
  same(flow.state().step, "waiting", "the step while loginBegin has not answered");
  await flow.act("cancel");
  begin.answer(refused(401, "challenge_expired", "r-9"));
  await running;
  same(flow.state(), { step: "start", busy: false, held: false, values: {} }, "the state");
  ok(!ports.calls.includes("passkey.get"), "get was called");
});

test("too many tries after cancel holds at the first step", async () => {
  const ports = fakePorts();
  const begin = later<Result<Challenge>>();
  ports.identity.loginBegin = () => (ports.calls.push("identity.loginBegin"), begin.call());
  const { flow } = signIn(ports);
  const running = flow.act("passkeySignIn");
  await settled();
  await flow.act("cancel");
  begin.answer(refused(429, "rate_limited", "r-10"));
  await running;
  same(flow.state(), { step: "start", busy: false, held: true, values: {} }, "the state");
});

test("a page that fails after sign-in shows the server notice and is not left waiting", async () => {
  const ports = fakePorts();
  const flow = signInFlow(ports, {
    signedIn() {
      throw new Error("a broken page");
    },
  });
  const reported: unknown[] = [];
  const listen = (e: ErrorEvent) => {
    reported.push(e.error);
    e.preventDefault();
  };
  window.addEventListener("error", listen);
  try {
    let rejected: unknown;
    await flow.act("passkeySignIn").catch((e: unknown) => (rejected = e));
    same(rejected, undefined, "act rejected");
    same(flow.state(), { step: "problem", busy: false, notice: { id: "server" }, held: false, values: {} }, "the state");
    same(reported.length, 1, "errors reported");
    same((reported[0] as Error | undefined)?.message, "a broken page", "the error reported");
  } finally {
    window.removeEventListener("error", listen);
  }
});

test("email sign-in requires an explicit choice, clears the address and confirms once",async()=>{
 const p=fakePorts(),seen:string[]=[];
 const ports={...p,identity:{...p.identity,email:async(op:string)=>{seen.push(op);return {ok:true as const,value:true}}}};
 const sessions:Session[]=[];
 const ends={signedIn:(s:Session)=>sessions.push(s)};
 const f=signInFlow(ports,ends,{enabled:true});
 same(f.state().step,"methods","available");
 await f.act("emailSignIn"); await f.act("sendLink",{email:"user@example.org"});
 same(f.state().step,"sent","pending"); same(f.state().values,{},"no retained address");
 p.clock.advance(500);await f.act("cancelEmail");same(f.state().step,"methods","cancelled");
 const g=signInFlow(ports,ends,{enabled:true,token:"x".repeat(43)});
 same(g.state().step,"confirm","no automatic redemption");
 same(seen,["request","cancel"],"no implicit post");
 await Promise.all([g.act("completeEmail"),g.act("completeEmail")]);
 same(seen,["request","cancel","complete"],"one completion");same(sessions,[SESSION],"session");
});

test("invalid email input never starts a request or replaces the email step",async()=>{
 const p=fakePorts(),seen:string[]=[];
 const f=signInFlow({...p,identity:{...p.identity,email:async(op:string)=>{seen.push(op);return {ok:true as const,value:true}}}},{signedIn(){}},{enabled:true});
 await f.act("emailSignIn");
 for(const email of ["","  ","@","person@@example.org","email"]){
   await f.act("sendLink",{email});
   same(f.state().step,"email","field can be corrected");
   same(seen,[],"no request");
 }
 await f.act("sendLink",{email:"user@example.org"});
 same(seen,["request"],"no cooldown from input errors");
});

test("only the requesting browser can enter a code, and the other one must explicitly generate it", async () => {
  const p = fakePorts(), seen: string[] = [], sessions: Session[] = [];
  const ports = { ...p, identity: { ...p.identity,
    email: async (op: string, input?: string) => {
      seen.push(op);
      if (op === "redeem") same(input, "01234567", "leading zero and pasted spaces");
      return { ok: true as const, value: true };
    },
    generateEmailCode: async () => {
      seen.push("generate");
      return { ok: true as const, value: { code: "01234567", seconds: 60 } };
    },
  }};
  const ends = { signedIn: (s: Session) => sessions.push(s) };
  const mail = signInFlow(ports, ends, { enabled: true, token: "x".repeat(43), transfer: true, pending: false });
  same(mail.state().step, "other-browser", "a different browser");
  same(seen, [], "opening does not spend the link");
  await mail.act("generateCode");
  same(mail.state().facts?.code, "0123 4567", "readable");
  same(sessions, [], "no login here");
  p.clock.advance(60001);
  same(mail.state().facts?.code, undefined, "expired code hidden");
  const request = signInFlow(ports, ends, { enabled: true, transfer: true, pending: true });
  same(request.state().step, "sent", "pending after reopening");
  await request.act("enterCode");
  same(request.state().step, "await-code", "code form available");
  for(const code of ["","123","0abc4567","123456789"]) await request.act("redeemCode", {code});
  same(seen, ["generate"], "no invalid requests");
  await request.act("redeemCode", {code:"0123 4567"});
  same(seen, ["generate","redeem"], "redeemed once");
  same(sessions, [SESSION], "requester signed in");
});

test("an immediate correction is accepted as soon as the code form reappears", async () => {
  const p = fakePorts();
  let attempts = 0, signedIn = false;
  const f = signInFlow({ ...p, identity: { ...p.identity,
    email: async () => ++attempts === 1 ? refused<boolean>(401, "invalid") : {ok:true as const, value:true},
    generateEmailCode: async () => refused(401, "invalid"),
  }}, {signedIn(){ signedIn = true; }}, {enabled:true, transfer:true, pending:true});
  await f.act("enterCode");
  const wrong = f.act("redeemCode", {code:"00000000"});
  await settled();
  same(f.state().step, "finishing", "stay busy until a new action is possible");
  p.clock.advance(500);
  await wrong;
  same(f.state().step, "await-code", "retry available");
  await f.act("redeemCode", {code:"00009999"});
  same([attempts, signedIn], [2,true], "pasting the correction works at once");
});

test("a same-browser sign-in never asks for a required code", async () => {
  const p = fakePorts();
  const f = signInFlow({ ...p, identity: { ...p.identity,
    email: async () => ({ok:true as const, value:true}),
    generateEmailCode: async () => refused(401, "invalid"),
  }}, {signedIn(){}}, {enabled:true, transfer:true});
  await f.act("emailSignIn");
  await f.act("sendLink", {email:"reader@example.test"});
  same(f.state().step, "sent", "a code is an option");
  await f.act("enterCode");
  same(f.state().step, "await-code", "the browser that started can enter a code");
  await f.act("backToLink");
  same(f.state().step, "sent", "return without cancelling the link");
});

test("a pending cookie can belong to a different link, copy is explicit and expires",async()=>{
  const p=fakePorts(), writes:string[]=[];
  const ports={...p,copyText:async(value:string)=>{writes.push(value);},identity:{...p.identity,
    email:async()=>({ok:true as const,value:true}),
    generateEmailCode:async()=>({ok:true as const,value:{code:"00781234",seconds:10}}),
  }};
  const f=signInFlow(ports,{signedIn(){}},{enabled:true,transfer:true,pending:true,token:"x".repeat(43)});
  same(f.state().step,"confirm","direct confirmation is available");
  await f.act("useAnotherBrowser");
  same(f.state().step,"other-browser","can switch before submitting");
  await f.act("generateCode");
  same(writes,[],"no automatic clipboard write");
  await f.act("copyCode");
  same(writes,["00781234"],"digits with leading zeroes");
  same(f.state().notice?.id,"copied","copy confirmation");
  p.clock.advance(10001);
  await f.act("copyCode");
  same(writes.length,1,"no expired copy");
  same(f.state().facts?.code,undefined,"cleared");
});
