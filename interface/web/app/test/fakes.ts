// Fake ports for the flow tests: each call answers as a script says, every
// call is listed in order, and time moves only when a test advances it.
import type { ApiOutcome, ApiPort, Challenge, Clock, PasskeyOutcome, Ports, Result, Session } from "../src/ports";
import type { FlowState } from "../src/state";
import type { Flow } from "../src/flow/flow";
import { render } from "../src/http/api";

/** What each port call answers; a call left out succeeds. */
export interface Script {
  supported: boolean;
  loginBegin: Result<Challenge>;
  loginFinish: Result<{ redirectTo: string }>;
  registerBegin: Result<Challenge>;
  registerFinish: Result<{ label: string }>;
  refresh: Result<Session>;
  logout: Result<null>;
  /** "wait": no answer until its signal aborts, then cancelled. */
  get: PasskeyOutcome | "wait";
  create: PasskeyOutcome | "wait";
}

/** A clock whose time moves only by advance, which runs what has come due. */
export type FakeClock = Clock & { advance(ms: number): void };

/** The session the fakes give when the script names none. */
export const SESSION: Session = { accessToken: "access-1", expiresIn: 900 };

/** A refusal with the status and code, and the reference when one is given. */
export function refused<T>(status: number, code: string, reference = ""): Result<T> {
  return { ok: false, failure: { kind: "refused", status, code, reference } };
}

/** Resolves once every answer the fakes have given has been taken up. */
export function settled(): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, 0));
}

/**
 * A call that answers only when the test says: call gives a promise, and
 * answer resolves the promise of the latest call.
 */
export function later<T>(): { call(): Promise<T>; answer(value: T): void } {
  let resolve: (value: T) => void = () => {};
  return {
    call: () => new Promise<T>((r) => (resolve = r)),
    answer: (value) => resolve(value),
  };
}

/** The sign-in node could not be reached. */
export function unreachable<T>(): Result<T> {
  return { ok: false, failure: { kind: "unreachable" } };
}

function fakeClock(): FakeClock {
  let now = 0;
  let next = 0;
  const due: { at: number; order: number; run: () => void }[] = [];
  return {
    now: () => now,
    after(ms, run) {
      const timer = { at: now + ms, order: next++, run };
      due.push(timer);
      return () => {
        const at = due.indexOf(timer);
        if (at >= 0) due.splice(at, 1);
      };
    },
    advance(ms) {
      const until = now + ms;
      for (;;) {
        due.sort((a, b) => a.at - b.at || a.order - b.order);
        const first = due[0];
        if (!first || first.at > until) break;
        due.shift();
        now = first.at;
        first.run();
      }
      now = until;
    },
  };
}

/** The passkey prompt's answer: the script's, or none until the signal aborts. */
function prompt(outcome: PasskeyOutcome | "wait", signal: AbortSignal): Promise<PasskeyOutcome> {
  if (outcome !== "wait") return Promise.resolve(outcome);
  return new Promise((resolve) => {
    if (signal.aborted) {
      resolve({ kind: "cancelled" });
      return;
    }
    signal.addEventListener("abort", () => resolve({ kind: "cancelled" }), { once: true });
  });
}

/**
 * Ports that answer as the script says. calls lists every port call in
 * order, as "identity.loginBegin", "passkey.get" and so on.
 */
export function fakePorts(script: Partial<Script> = {}): Ports & { calls: string[]; clock: FakeClock } {
  const calls: string[] = [];
  const answer = <T>(name: string, value: Result<T>): Promise<Result<T>> => {
    calls.push(`identity.${name}`);
    return Promise.resolve(value);
  };
  return {
    calls,
    clock: fakeClock(),
    identity: {
      loginBegin: () => answer("loginBegin", script.loginBegin ?? { ok: true, value: { challengeId: "login-1", publicKey: {} } }),
      loginFinish: () => answer("loginFinish", script.loginFinish ?? { ok: true, value: { redirectTo: "/" } }),
      registerBegin: () => answer("registerBegin", script.registerBegin ?? { ok: true, value: { challengeId: "register-1", publicKey: {} } }),
      registerFinish: (_authorization, _challengeId, label) =>
        answer("registerFinish", script.registerFinish ?? { ok: true, value: { label } }),
      refresh: () => answer("refresh", script.refresh ?? { ok: true, value: SESSION }),
      logout: () => answer("logout", script.logout ?? { ok: true, value: null }),
    },
    passkey: {
      supported() {
        calls.push("passkey.supported");
        return script.supported ?? true;
      },
      get(_publicKey, signal) {
        calls.push("passkey.get");
        return prompt(script.get ?? { kind: "credential", credential: { id: "key-1" } }, signal);
      },
      create(_publicKey, signal) {
        calls.push("passkey.create");
        return prompt(script.create ?? { kind: "credential", credential: { id: "key-2" } }, signal);
      },
    },
  };
}

/** The API's answer of the rows. */
export function rows(...list: Record<string, unknown>[]): ApiOutcome {
  return { kind: "rows", rows: list };
}

/** What a fake API answers an operation: an outcome, or a function that gives one when asked. */
export type ApiAnswer = ApiOutcome | (() => ApiOutcome | Promise<ApiOutcome>);

/**
 * An API port that answers each operation by its name as the answers say; a
 * name left out has no rows. calls lists the text of each call, as the real
 * port would send it.
 */
export function fakeApi(answers: Record<string, ApiAnswer> = {}): ApiPort & { calls: string[] } {
  const calls: string[] = [];
  const answer = (name: string, text: string): Promise<ApiOutcome> => {
    calls.push(text);
    const a = Object.hasOwn(answers, name) ? answers[name]! : rows();
    return Promise.resolve(typeof a === "function" ? a() : a);
  };
  return {
    calls,
    call: (name, args) => answer(name, render("builtin", name, args)),
    query: (name) => answer(name, render("query", name)),
  };
}

/** Every state the flow shows from now on, and its steps in order without repeats. */
export function watched(flow: Flow): { states: FlowState[]; steps: string[] } {
  const states: FlowState[] = [];
  const steps: string[] = [];
  flow.watch((s) => {
    states.push(s);
    if (steps[steps.length - 1] !== s.step) steps.push(s.step);
  });
  return { states, steps };
}
