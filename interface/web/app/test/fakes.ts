// Fake ports for the flow tests: each call answers as a script says, every
// call is listed in order, and time moves only when a test advances it.
import type { ApiOutcome, ApiPort, Challenge, Clock, PasskeyOutcome, Ports, Result, Session } from "../src/ports";
import type { FlowState } from "../src/state";
import type { Flow } from "../src/flow/flow";
import { render } from "../src/http/api";
import builtinViews from "../src/builtin/views.json";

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

/** What a fake API answers an operation: an outcome, or a function of the call's arguments that gives one when asked. */
export type ApiAnswer = ApiOutcome | ((args: Record<string, string | number>) => ApiOutcome | Promise<ApiOutcome>);

/**
 * An API port that answers each operation by its name as the answers say; a
 * name left out has no rows. calls lists the text of each call, as the real
 * port would send it.
 */
export function fakeApi(answers: Record<string, ApiAnswer> = {}): ApiPort & { calls: string[] } {
  const calls: string[] = [];
  // Answers see the operands as sent. Only a reviewed change sends true or false.
  const answer = (name: string, text: string, args: Record<string, string | number | boolean> = {}): Promise<ApiOutcome> => {
    calls.push(text);
    const a = Object.hasOwn(answers, name) ? answers[name]! : rows();
    return Promise.resolve(typeof a === "function" ? a(args as Record<string, string | number>) : a);
  };
  return {
    calls,
    call: (name, args) => answer(name, render("builtin", name, args), args),
    query: (name, args) => answer(name, render("query", name, args), args),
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

/** The screens of the catalogue, in its order, as a list of versions names them. */
export const CATALOGUE: readonly { name: string; label: string }[] = [
  { name: "identity/sign-in", label: "Sign in" },
  { name: "identity/add-passkey", label: "Add a passkey" },
  { name: "identity/signed-out", label: "Signed out" },
  { name: "os/home", label: "Home" },
  { name: "os/screens", label: "Screens" },
  { name: "os/sandbox", label: "Sandbox" },
  { name: "os/look", label: "Your look" },
];

/** A version as a fake instance holds it, and as its list answers it. */
export interface FakeVersion {
  id: string;
  arrangement: Record<string, unknown>;
  made: "starter" | "rules";
  name: string;
  likes: number;
  dislikes: number;
  mine: string;
}

const VIEWS = builtinViews as Record<string, Record<string, unknown>>;
const COLLECTIONS = ["cards", "tiles", "rows"];

/**
 * An instance's screens as the interface's operations keep them, for one
 * person in the account self: each screen has its starters, then its
 * generated versions, with the page's own arrangement drawing a list in a
 * way of its own; the first starter is the default until another is chosen.
 * A vote, a default, a generate, a look and a room are kept as the node
 * keeps them, and a person who may not manage is refused as the node refuses
 * them. answers holds the operations, for fakeApi; a view read is the page's
 * own view of the screen in the look asked for, else the saved one, in the
 * saved room.
 */
export function fakeScreens(o: { starters?: number; generated?: number; limit?: number; mayManage?: boolean; density?: string } = {}) {
  const limit = o.limit ?? 40;
  const mayManage = o.mayManage ?? true;
  const lists = new Map<string, { default: string; versions: FakeVersion[]; generated: number; mine: string }>();
  let look = "quiet";
  let density = o.density ?? "normal";

  const listOf = (screen: string) => {
    let list = lists.get(screen);
    if (list) return list;
    const at = CATALOGUE.findIndex((s) => s.name === screen);
    const base = VIEWS[screen]!["arrangement"] as Record<string, unknown>;
    const made = (i: number, rules: boolean): FakeVersion => ({
      id: `${at}${rules ? "f" : "0"}${i.toString(16).padStart(6, "0")}`.padEnd(64, "a"),
      arrangement: { ...base, options: { ...(base["options"] as object), collection: COLLECTIONS[i % 3] } },
      made: rules ? "rules" : "starter",
      name: rules ? "" : `starter-${i + 1}`,
      likes: 0,
      dislikes: 0,
      mine: "",
    });
    const versions = Array.from({ length: o.starters ?? 3 }, (_, i) => made(i, false));
    for (let i = 0; i < (o.generated ?? 0); i++) versions.push(made(i, true));
    list = { default: versions[0]!.id, versions, generated: o.generated ?? 0, mine: "" };
    lists.set(screen, list);
    return list;
  };

  const listing = (screen: string): ApiOutcome => {
    const l = listOf(screen);
    return rows({
      accountId: "self",
      screen,
      label: CATALOGUE.find((s) => s.name === screen)!.label,
      shape: "shape-1",
      default: l.default,
      chosen: l.default,
      mayManage,
      limit,
      generated: l.generated,
      versions: l.versions.map((v) => ({ ...v })),
      screens: CATALOGUE.map((s) => ({ ...s })),
      mine: l.mine,
    });
  };
  const denied: ApiOutcome = { kind: "refused", code: "PermissionDenied", reference: "ERR-DENIED" };
  const appearance = () => rows({ accountId: "self", look, draw: "plain", density, looks: ["quiet", "paper"], draws: ["plain"], mayManage });
  const screenOf = (args: Record<string, string | number>) => String(args["screen"]);

  const answers: Record<string, ApiAnswer> = {
    interfaceAppearanceRead: appearance,
    interfaceAppearanceSet(args) {
      if (!mayManage) return denied;
      look = String(args["look"]);
      if (args["density"] !== undefined) density = String(args["density"]);
      return appearance();
    },
    interfaceVersionList: (args) => listing(screenOf(args)),
    interfaceVersionVote(args) {
      const v = listOf(screenOf(args)).versions.find((x) => x.id === args["versionId"]);
      if (!v) return { kind: "refused", code: "InvalidArgument", reference: "ERR-VOTE" };
      if (v.mine === "like") v.likes--;
      if (v.mine === "dislike") v.dislikes--;
      v.mine = args["value"] === "none" ? "" : String(args["value"]);
      if (v.mine === "like") v.likes++;
      if (v.mine === "dislike") v.dislikes++;
      return listing(screenOf(args));
    },
    interfaceDefaultSelect(args) {
      if (!mayManage) return denied;
      listOf(screenOf(args)).default = String(args["versionId"]);
      return listing(screenOf(args));
    },
    interfaceVersionGenerate(args) {
      if (!mayManage) return denied;
      const l = listOf(screenOf(args));
      if (l.generated >= limit) return { kind: "refused", code: "InvalidArgument", reference: "ERR-FULL" };
      const base = l.versions[0]!;
      for (let i = 0; i < 2 && l.generated < limit; i++) {
        const n = l.generated++;
        l.versions.push({ ...base, id: `${screenOf(args).length % 10}e${n.toString(16).padStart(6, "0")}`.padEnd(64, "b"), made: "rules", name: "", likes: 0, dislikes: 0, mine: "" });
      }
      return listing(screenOf(args));
    },
    interfaceOwnChoiceSet(args) {
      const l = listOf(screenOf(args));
      if (!l.versions.some((v) => v.id === args["versionId"])) return { kind: "refused", code: "InvalidArgument", reference: "ERR-MINE" };
      l.mine = String(args["versionId"]);
      return listing(screenOf(args));
    },
    interfaceOwnChoiceClear(args) {
      listOf(screenOf(args)).mine = "";
      return listing(screenOf(args));
    },
    interfaceViewRead(args) {
      const view = JSON.parse(JSON.stringify(VIEWS[screenOf(args)])) as Record<string, unknown>;
      view["look"] = { ...(view["look"] as object), id: args["look"] ?? look };
      view["density"] = density;
      return rows(view);
    },
  };

  return {
    answers,
    /** The screen's versions as the instance holds them now; a test may change them. */
    versions: (screen: string) => listOf(screen).versions,
    /** The look saved for the account. */
    look: () => look,
    /** The room saved for the account. */
    density: () => density,
    /** The person's own choice of a version of the screen, or "". */
    mine: (screen: string) => listOf(screen).mine,
  };
}

/** The looks of the instance as the welcome's document names them: three, in order. */
export const LOOK_NAMES: readonly { id: string; name: string; label: string; family: string }[] = [
  { id: "quiet", name: "Quiet", label: "Calm and plain", family: "plain" },
  { id: "tidy", name: "Tidy", label: "Neat and light", family: "plain" },
  { id: "paper", name: "Paper", label: "Warm and printed", family: "plain" },
];

/** A person's look as the instance keeps it: their own values, "" for "as the account". */
export interface FakeOwnLook {
  look: string;
  kit: string;
  density: string;
  mode: string;
}

/** A taste with nothing in it, as the instance answers one. */
export const EMPTY_TASTE = { v: 1, looks: {}, traits: {}, ways: {} };

/**
 * The person's look as interfaceLookRead, interfaceLookSet,
 * interfaceLookSaveWelcome and interfaceLookSnooze keep and answer it, with
 * the kits the account offers. A value not on its list is refused, as the
 * instance refuses it, and nothing is saved; "" is "as the account". has is
 * true once a value or a welcome is saved; card is as given until the person
 * picks or puts it off, then none. The sign-in way is the taste's, else panel.
 */
export function fakeOwnLook(
  o: {
    kits?: { id: string; name: string }[];
    own?: Partial<FakeOwnLook>;
    has?: boolean;
    card?: string;
    taste?: object;
    picks?: readonly object[];
  } = {},
) {
  const kits = o.kits ?? [{ id: "evergreen", name: "Evergreen" }];
  const own: FakeOwnLook = { look: "", kit: "", density: "", mode: "", ...o.own };
  const kept = {
    has: o.has ?? Object.values(own).some((v) => v !== ""),
    card: o.card ?? "none",
    taste: structuredClone(o.taste ?? EMPTY_TASTE) as Record<string, unknown>,
    picks: structuredClone(o.picks ?? []) as Record<string, unknown>[],
    pickedAt: "",
    snoozedAt: "",
  };
  const allowed: Record<keyof FakeOwnLook, string[]> = {
    look: ["", ...LOOK_NAMES.map((l) => l.id)],
    kit: ["", ...kits.map((k) => k.id)],
    density: ["", "compact", "normal", "roomy"],
    mode: ["", "auto", "light", "dark"],
  };
  const keys = Object.keys(allowed) as (keyof FakeOwnLook)[];
  const refusal: ApiOutcome = { kind: "refused", code: "InvalidArgument", reference: "ERR-LOOK" };
  const answer = (): ApiOutcome =>
    rows({
      has: kept.has,
      ...own,
      effective: {
        look: own.look || "quiet",
        kit: own.kit || kits[0]!.id,
        density: own.density || "normal",
        mode: own.mode || "auto",
        signInWay: String((kept.taste["ways"] as Record<string, unknown> | undefined)?.["signin"] ?? "panel"),
      },
      taste: structuredClone(kept.taste),
      picks: structuredClone(kept.picks),
      pickedAt: kept.pickedAt,
      snoozedAt: kept.snoozedAt,
      card: kept.card,
      kits: kits.map((k) => ({ ...k })),
    });
  const answers: Record<string, ApiAnswer> = {
    interfaceLookRead: answer,
    interfaceLookSet(args) {
      for (const key of keys) {
        if (args[key] !== undefined && !allowed[key].includes(String(args[key]))) return refusal;
      }
      for (const key of keys) if (args[key] !== undefined) own[key] = String(args[key]);
      if (keys.some((key) => args[key] !== undefined)) kept.has = true;
      return answer();
    },
    interfaceLookSaveWelcome(args) {
      for (const key of keys) {
        if (args[key] === undefined || !allowed[key].includes(String(args[key]))) return refusal;
      }
      let taste: unknown;
      let picks: unknown;
      try {
        taste = JSON.parse(String(args["taste"]));
        picks = JSON.parse(String(args["picks"]));
      } catch {
        return refusal;
      }
      if (typeof taste !== "object" || taste === null || Array.isArray(taste) || !Array.isArray(picks) || picks.length > 22) return refusal;
      for (const key of keys) own[key] = String(args[key]);
      kept.taste = { ...EMPTY_TASTE, ...(taste as Record<string, unknown>) };
      kept.picks = picks as Record<string, unknown>[];
      kept.has = true;
      kept.card = "none";
      kept.pickedAt = "2026-12-15T10:00:00Z";
      return answer();
    },
    interfaceLookSnooze() {
      kept.card = "none";
      kept.snoozedAt = "2026-12-15T10:00:00Z";
      return answer();
    },
  };
  return { answers, own: () => ({ ...own }), kept: () => structuredClone(kept) };
}

/** The two refusals the instance's look operations send, as captured on the wire: a lost race, and any other. */
export const LOST_RACE_BODY = { errors: [{ code: "InvalidArgument", message: "Something went wrong. Contact an administrator with this reference.", metadata: { code: "VALIDATION_FAILED", errorId: "ERR-RACE" } }] };
export const INVALID_BODY = { errors: [{ code: "InvalidArgument", message: "Something went wrong. Contact an administrator with this reference.", metadata: { errorId: "ERR-INVALID" } }] };
