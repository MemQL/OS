// What the pages about who has the instance share where places decide: the
// calls, what a refusal shows, and going through questions one at a time.
import type { Clock, Failure, PasskeyPort, Result } from "../../ports";
import type { FlowState, Item } from "../../state";
import { noticeOf, type Core } from "../flow";
import { confirm, type Challenged } from "../touch";

/** Somebody, or a role. */
export interface Named {
  id: string;
  name: string;
}

/** What goes on in an app through somebody, in a sentence. */
export interface GoesOn {
  id: string;
  name: string;
  says: string;
}

/** Somebody as Identity names them. */
export interface PersonNamed {
  userId: string;
  name: string;
  suspended?: boolean;
  goesOn?: GoesOn[];
}

/** Somebody of the team, as the list of people has them. */
export interface TeamMate extends Named {
  email: string;
  role: string;
  me: boolean;
}

/** One of Identity's calls about the team. T is what it answers. */
export type TeamCall<T> = (body: Record<string, unknown>) => Promise<Result<T & Challenged>>;

/** What the pages of a signed-in person work with. */
export interface TeamPorts<T> {
  clock: Clock;
  passkey: PasskeyPort;
  call: TeamCall<T>;
  /** Everybody on the team, or undefined when that could not be read. */
  people(): Promise<TeamMate[] | undefined>;
  /** The roles that there are, or undefined when they could not be read. */
  roles(): Promise<Named[] | undefined>;
}

/** Where a refusal is shown: the step, whose notice has the name of the code, or another one. */
export type Refusals = Readonly<Record<string, string | readonly [step: string, notice: string]>>;

/** The step and the notice of a code, or undefined for one that has none. */
export function shownAt(refusals: Refusals, code: string): readonly [step: string, notice: string] | undefined {
  const at = Object.hasOwn(refusals, code) ? refusals[code] : undefined;
  return typeof at === "string" ? [at, code.replace(/_/g, "-")] : at;
}

/**
 * Shows why something was not done. sent says that the passkey's answer had
 * gone out: with no answer to it, or one that says nothing, it may have been
 * done, and the page says that.
 */
export function refuse(core: Core, refusals: Refusals, failure?: Failure, sent = false): void {
  let notice = sent ? "uncertain" : "server";
  if (failure?.kind === "refused") {
    const at = shownAt(refusals, failure.code);
    if (at) return core.go(at[0], noticeOf(at[1], failure));
    if (failure.status === 429) notice = "busy";
    else if (failure.status < 500) notice = "server";
  } else if (failure && !sent) notice = "unreachable";
  core.go("problem", noticeOf(notice, failure));
}

/**
 * Does what a passkey confirms, from the step that shows what it is for. What
 * did not happen on this device goes back there; done has Identity's answer.
 */
export function touch<T>(
  core: Core,
  ports: Pick<TeamPorts<T>, "call" | "passkey">,
  refused: (failure: Failure | undefined, sent: boolean, live: () => boolean) => void | Promise<void>,
  request: Record<string, unknown>,
  done: (answer: T) => void | Promise<void>,
  settled?: (answer: T) => boolean,
): Promise<void> {
  const form = core.state().step;
  return core.run(async ({ signal, live }) => {
    let sent = false;
    core.go("waiting");
    try {
      const answer = await confirm<T & Challenged>((body) => {
        sent = "credential" in body;
        return ports.call(body);
      }, ports.passkey, request, signal, settled);
      if (!live()) return;
      if (typeof answer === "string") core.go(form, { id: answer });
      else if (answer.ok) await done(answer.value);
      else await refused(answer.failure, sent, live);
    } catch (e) {
      reportError(e);
      if (live()) await refused(undefined, sent, live);
    }
  });
}

/** One question of several: what is shown with it, and what it offers to tick. */
export interface Page {
  ticks?: () => readonly Named[];
  /** What is ticked when the step comes for the first time, and the words beside each of it. */
  first?: (values: Values) => { ids: readonly string[]; says: string };
  /** The notice for nothing ticked, where one at least is needed. */
  need?: string;
  /** The notice for an answer that will not do, or undefined. */
  not?: (values: Values) => string | undefined;
  facts?: (values: Values) => Record<string, string>;
  /** Other items to show than what can be ticked. */
  items?: (values: Values) => Item[];
  off?: (values: Values) => string[];
}
export type Values = Record<string, string>;

/** The questions a person goes through, one at a time. */
export interface Questions {
  /** Shows the step, with the values when they are given and those that are there otherwise. */
  open(step: string, notice?: FlowState["notice"], values?: Values): void;
  next(values: Values): void;
  back(values: Values): void;
  tick(id: string | undefined): void;
  /** What is ticked at the step, of what is there. */
  ticked(step: string, values?: Values): Named[];
  /** Drops what was ticked at the steps. */
  forget(...steps: string[]): void;
}

export const namesOf = (list: readonly Named[], none = ""): string => list.map((one) => one.name).join(", ") || none;
/** People to name or to choose from. */
export const namedPeople = (people: readonly PersonNamed[] = []): Named[] => people.map((one) => ({ id: one.userId, name: one.name + (one.suspended ? " (suspended)" : "") }));
export const idsOf = (list: readonly Named[]): string[] => list.map((one) => one.id);

/** path is which steps come, by what was answered so far. What was ticked at a step stays while the page is open. */
export function questions(core: Core, path: (values: Values) => string[], pages: Readonly<Record<string, Page>>): Questions {
  const chosen = new Map<string, Set<string>>();
  const at = (step: string, values: Values) => chosen.get(step) ?? chosen.set(step, new Set(pages[step]?.first?.(values).ids)).get(step)!;
  const ticked = (step: string, values = core.state().values) => (pages[step]?.ticks?.() ?? []).filter((one) => at(step, values).has(one.id));
  const show = (step: string, values: Values) => {
    const page = pages[step];
    const first = page?.first?.(values);
    core.show({
      facts: page?.facts?.(values) ?? {},
      off: page?.off?.(values) ?? [],
      items: page?.items?.(values) ?? (page?.ticks?.() ?? []).map((one) => {
        const on = at(step, values).has(one.id);
        return { id: one.id, label: one.name, marks: on ? [first?.ids.includes(one.id) ? first.says : "Chosen"] : [], says: { tick: on ? "Take out" : "Choose" } };
      }),
    });
  };
  const open: Questions["open"] = (step, notice, values = core.state().values) => {
    show(step, values);
    core.go(step, notice, values);
  };
  const go = (by: 1 | -1, typed: Values) => {
    const values = { ...core.state().values, ...typed };
    const { step } = core.state();
    const page = pages[step];
    if (by === 1) {
      const not = page?.need && !ticked(step, values).length ? page.need : page?.not?.(values);
      if (not) return core.go(step, { id: not }, values);
    }
    const steps = path(values);
    const to = steps[steps.indexOf(step) + by];
    if (to) open(to, undefined, values);
  };
  return {
    open,
    next: (values) => go(1, values),
    back: (values) => go(-1, values),
    ticked,
    forget: (...steps) => steps.forEach((step) => chosen.delete(step)),
    tick(id) {
      const { step, values } = core.state();
      if (id === undefined || !pages[step]?.ticks?.().some((one) => one.id === id)) return;
      const set = at(step, values);
      if (!set.delete(id)) set.add(id);
      show(step, values);
    },
  };
}

/** Whom a Manager who stops brought in, and what becomes of them: the steps keep and people ask it. */
export interface Left {
  people: Named[];
  days: number;
  /** Of them, whom the former Owner has as their own team: they are named as that where they stay. */
  own?: readonly string[];
}

/** Whoever stays, or undefined where that is decided later. */
export function staying(values: Values, left: Left, q: Questions): Named[] | undefined {
  if (!left.people.length || values.keep === "later") return undefined;
  return values.keep === "all" ? left.people : q.ticked("people", values);
}

/** What the confirmation says of them. */
export function leftFacts(values: Values, left: Left, q: Questions): Record<string, string> {
  if (!left.people.length) return {};
  const stay = staying(values, left, q);
  const others = (list: readonly Named[]) => list.filter((one) => !left.own?.includes(one.id));
  if (!stay) {
    const later = namesOf(others(left.people));
    return later ? { later: `${later}. They leave after ${left.days} days, unless you keep them.` } : {};
  }
  return { stay: namesOf(others(stay), "Nobody"), go: namesOf(left.people.filter((one) => !stay.some((stays) => stays.id === one.id)), "Nobody") };
}

/** What Identity says of the days after somebody lost their place. */
export interface Days {
  daysToBringBack?: number;
  erasedAfterDays?: number;
}
/** The fact that says what losing the place means, where Identity says it. */
export const means = (is: Days): Record<string, string> =>
  is.daysToBringBack ? { means: `They can be brought back within ${is.daysToBringBack} days. ${is.erasedAfterDays ? `Their data is erased after ${is.erasedAfterDays} days, and that can’t be undone.` : "This instance erases nothing by itself."}` } : {};

/** The longest name that Identity takes. */
export const tooLong = (name: string): boolean => [...name].length > 120;

/** What goes on through these people, for a list that says it before their access ends. */
export function goingOn(people: readonly (PersonNamed | undefined)[]): Item[] {
  return people.flatMap((one) => (one?.goesOn ?? []).map((thing, i) => ({ id: `${one!.userId}-${i}`, label: thing.name || one!.name, note: thing.says, marks: [one!.name] })));
}

/** The fact that names such a list, which has no heading of its own. */
export const listed = (items: readonly Item[]): Record<string, string> => (items.length ? { "goes-on": `${items.length}, listed below` } : {});
