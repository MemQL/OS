// Handing the instance on where one person owns it: the Owner chooses whom,
// and who is their own team, and whoever accepts says what becomes of the
// former Owner and of the Manager. Each question is a step, none is answered
// beforehand, and the last step shows all that the passkey signs.
import type { Clock, Failure, PasskeyPort } from "../../ports";
import { makeFlow, noticeOf, type Flow } from "../flow";
import type { Ownership } from "../ownership";
import { goingOn, idsOf, leftFacts, listed, means, namesOf, namedPeople, questions, refuse, shownAt, staying, tooLong, touch, type Days, type Left, type Named, type Page, type PersonNamed, type Refusals, type TeamCall, type TeamMate, type TeamPorts, type Values } from "./common";

export const HAND_ON_STEPS = ["reading", "both", "transfer-instance", "team", "confirm", "pending", "waiting", "problem"];
export const TAKE_ON_STEPS = [
  "reading", "offer", "former", "former-roles", "manager", "manager-roles", "keep", "people",
  "new", "existing", "waiting", "accepted", "unavailable", "account", "uncertain", "again",
];

export const HAND_ON_REFUSALS: Refusals = {
  account_suspended: "transfer-instance",
  address_in_use: "transfer-instance",
  address_not_shown: "transfer-instance",
  ownership_not_changed: ["problem", "not-read"],
  invitation_not_sent: "transfer-instance",
  handover_own_team: "team",
  owners_several: "problem",
};

/** What the Owner reads and does. manager opens the page about the Manager. */
export function handOnFlow(ports: Omit<TeamPorts<Ownership>, "roles">, ends: { home(): void; manager(): void }): Flow {
  let team: TeamMate[] = [];
  const pages: Record<string, Page> = {
    team: { ticks: () => team },
    confirm: { facts: (values) => ({ recipient: values.email ?? "", team: namesOf(q.ticked("team"), "Nobody") }) },
  };
  let q: ReturnType<typeof questions>;
  return makeFlow(ports.clock, "reading", ["reading", "waiting"], async (core, action, typed, item) => {
    q ??= questions(core, () => ["transfer-instance", ...(team.length ? ["team"] : []), "confirm"], pages);
    const show = (v: Ownership) => {
      core.show({ facts: { instance: v.instanceName ?? "", recipient: v.recipient ?? "" }, items: [], off: [] });
      core.go(v.pending ? "pending" : v.instance ? "both" : "problem", v.pending || v.instance ? undefined : { id: "not-yours" }, v.recipient ? { email: v.recipient } : {});
    };
    const { step } = core.state();
    switch (action) {
      case "home":
        return ends.home();
      case "manager":
        return ends.manager();
      case "technical":
        return q.open("transfer-instance");
      case "tick":
        return q.tick(item);
      case "back":
        return q.back(typed);
      case "read":
      case "cancel":
        return core.run(async ({ live }) => {
          if (action === "read") core.go("reading");
          const answer = await ports.call({ action });
          if (!live()) return;
          if (answer.ok) return show(answer.value);
          if (answer.failure.kind === "refused" && answer.failure.status === 403 && answer.failure.code !== "owners_several") return core.go("problem", noticeOf("not-yours", answer.failure));
          refuse(core, HAND_ON_REFUSALS, answer.failure, action === "cancel");
        });
      case "next":
        if (step !== "transfer-instance") return q.next(typed);
        return core.run(async ({ live }) => {
          const email = (typed.email ?? "").trim();
          const people = await ports.people();
          if (!live()) return;
          if (!people) return core.go(step, { id: "people" }, { ...typed, email });
          team = people.filter((one) => one.role === "member" && !one.me && one.email.toLowerCase() !== email.toLowerCase());
          q.next({ ...typed, email });
        });
      case "send":
        if (step !== "confirm") return;
        return touch(core, ports, (failure, sent) => {
          const at = failure?.kind === "refused" ? shownAt(HAND_ON_REFUSALS, failure.code) : undefined;
          if (at) q.open(at[0], noticeOf(at[1], failure));
          else refuse(core, {}, failure, sent);
        }, { action: "invite", scope: "instance", email: core.state().values.email, team: idsOf(q.ticked("team")) }, show);
    }
  }, "read");
}

/** What whoever accepts reads of the hand-over. */
export interface HandOver extends Days {
  scope?: string;
  create?: boolean;
  former?: PersonNamed;
  /** The Manager, where there is one who is somebody else. */
  manager?: PersonNamed;
  /** Whom the former Owner ticked as their own team. */
  team?: PersonNamed[];
  /** Whom the Manager brought in. */
  broughtIn?: PersonNamed[];
  roles?: Named[];
  daysToKeep?: number;
  revision?: string;
  accepted?: boolean;
}

export const TAKE_ON_REFUSALS: Refusals = {
  handover_answer_missing: "former",
  role_missing: ["former", "roles"],
  role_unknown: ["offer", "roles-look-again"],
  role_not_yours_to_give: ["former", "roles"],
  handover_manager_missing: "manager",
  manager_there: "manager",
  manager_suspended: "manager",
  removal_not_brought_in: ["offer", "roles-look-again"],
  roles_look_again: "offer",
  account_suspended: "account",
  address_in_use: "account",
  address_not_shown: "account",
  ownership_not_changed: ["account", "not-changed"],
  ownership_uncertain: ["uncertain", "uncertain"],
  owners_several: "account",
};

/**
 * What whoever has the link of the letter reads and says. The proof stays in
 * this closure, and reading it changes nothing. A page that was reloaded has none.
 */
export function takeOnFlow(ports: { clock: Clock; passkey: PasskeyPort; call: TeamCall<HandOver> }, proof: string, leave: () => void): Flow {
  let is: HandOver = {};
  let q: ReturnType<typeof questions>;
  /** What becomes of the Manager. There is one at most, so with the former Owner as the Manager they are asked about without that. */
  const managerIs = (v: Values) => (!is.manager ? "" : (v.former === "manager" ? v["manager-else"] : v.manager) ?? "");
  const stops = (v: Values) => ["member", "gone"].includes(managerIs(v));
  /** The former Owner's own team, which there is where they become the Manager. */
  const own = (v: Values) => (v.former === "manager" ? idsOf(namedPeople(is.team)) : []);
  const left = (v: Values): Left => ({ people: namedPeople(is.broughtIn), days: is.daysToKeep ?? 0, own: own(v) });
  /** Whoever of the Manager's people leaves at once. */
  const leaves = (v: Values, id: string) => {
    const kept = stops(v) ? staying(v, left(v), q) : undefined;
    return !!kept && !!is.broughtIn?.some((one) => one.userId === id) && !kept.some((stays) => stays.id === id);
  };
  const path = (v: Values) => [
    "offer", "former",
    ...(v.former === "member" ? ["former-roles"] : []),
    ...(is.manager ? ["manager"] : []),
    ...(managerIs(v) === "member" ? ["manager-roles"] : []),
    ...(stops(v) && is.broughtIn?.length ? ["keep", ...(v.keep === "some" ? ["people"] : [])] : []),
    is.create ? "new" : "existing",
  ];
  const becomes = (who: PersonNamed | undefined, as: string, roles: string) => {
    if (!who) return "";
    if (as === "member") return `${who.name}: member with ${namesOf(q.ticked(roles))}`;
    return `${who.name}: ${as === "manager" ? "the Manager" : "not on the team any more"}`;
  };
  const theirTeam = (v: Values): Values => (v.former === "manager" ? { team: namesOf(namedPeople(is.team).filter((one) => !leaves(v, one.id)), "Nobody") } : {});
  /** What goes on in the apps through whoever loses their place. */
  const ending = (v: Values) => {
    const later = v.keep === "later";
    return goingOn([
      v.former === "manager" ? undefined : is.former,
      ...(stops(v) ? [is.manager, ...(is.broughtIn ?? []).filter((one) => (later ? !own(v).includes(one.userId) : leaves(v, one.userId)))] : []),
    ]);
  };
  /** Whether anybody loses their place by this, now or later. */
  const goes = (v: Values) => {
    const { go = "Nobody", later } = stops(v) ? leftFacts(v, left(v), q) : {};
    return v.former === "gone" || managerIs(v) === "gone" || go !== "Nobody" || !!later;
  };
  /** Everything that is signed, on the page where the passkey is touched. */
  const all: Page = {
    facts: (v) => ({
      "former-is": becomes(is.former, v.former ?? "", "former-roles"),
      ...theirTeam(v),
      "manager-is": becomes(is.manager, managerIs(v), "manager-roles"),
      ...(stops(v) ? leftFacts(v, left(v), q) : {}),
      ...(goes(v) ? means(is) : {}),
      ...listed(ending(v)),
    }),
    items: (v) => ending(v),
  };
  const roles = () => is.roles ?? [];
  const pages: Record<string, Page> = {
    offer: { facts: () => ({ former: is.former?.name ?? "", manager: is.manager?.name ?? "" }) },
    former: { facts: () => ({ former: is.former?.name ?? "", team: namesOf(namedPeople(is.team)), ...means(is) }) },
    "former-roles": { ticks: roles, need: "role-missing", facts: () => ({ former: is.former?.name ?? "" }) },
    manager: {
      facts: () => ({ manager: namesOf(is.manager ? namedPeople([is.manager]) : []), ...means(is) }),
      off: (v) => ["field." + (v.former === "manager" ? "manager" : "manager-else")],
      not: (v) => (managerIs(v) === "member" && is.manager?.suspended ? "manager-suspended" : undefined),
    },
    "manager-roles": { ticks: roles, need: "role-missing", facts: () => ({ manager: is.manager?.name ?? "" }) },
    keep: { facts: (v) => ({ people: namesOf(left(v).people), days: `${left(v).days} days` }) },
    people: { ticks: () => namedPeople(is.broughtIn), first: (v) => ({ ids: own(v), says: `Stays, ${is.former?.name ?? "the former Owner"}’s own team` }), facts: () => means(is) },
    new: all,
    existing: all,
  };
  /** The answer as Identity takes it. */
  const answer = (v: Values) => {
    const keep = stops(v) ? staying(v, left(v), q) : undefined;
    const says = (as: string, step: string) => ({ is: as, ...(as === "member" ? { roles: idsOf(q.ticked(step)) } : {}) });
    return {
      former: says(v.former ?? "", "former-roles"),
      ...(is.manager ? { manager: { ...says(managerIs(v), "manager-roles"), ...(keep ? { keep: idsOf(keep) } : {}) } } : {}),
    };
  };
  return makeFlow(ports.clock, proof ? "reading" : "again", ["reading", "waiting"], async (core, action, typed, item) => {
    q ??= questions(core, path, pages);
    const read = async (live: () => boolean, notice?: { id: string; reference?: string }) => {
      core.go("reading");
      const review = await ports.call({ action: "review", proof });
      if (!live()) return;
      if (!review.ok) return notGiven(review.failure, false);
      const before = is.manager?.userId;
      is = review.value;
      const values = { ...core.state().values };
      if (before && before !== is.manager?.userId) {
        // What was said of the Manager was about somebody else.
        for (const said of ["manager", "manager-else", "keep"]) delete values[said];
        q.forget("manager-roles", "people");
      }
      q.open("offer", notice, values);
    };
    /**
     * Shows that the instance is not theirs, and why. With no answer to the
     * passkey, or one that says nothing, that stays open, and the page says so.
     */
    const notGiven = (failure: Failure | undefined, sent: boolean, live?: () => boolean): void | Promise<void> => {
      const said = failure?.kind === "refused" ? failure : undefined;
      const at = said && shownAt(TAKE_ON_REFUSALS, said.code);
      // What it is about is read again, and what was answered stays.
      if (at?.[0] === "offer" && live) return read(live, noticeOf(at[1], said));
      if (at) return pages[at[0]] ? q.open(at[0], noticeOf(at[1], said)) : core.go(at[0], noticeOf(at[1], said));
      if (said && said.status === 429) return core.go("account", noticeOf("busy", said));
      if (said && said.status < 500) return core.go("unavailable", sent ? noticeOf("sent", said) : undefined);
      core.go(sent ? "uncertain" : "account", noticeOf(sent ? "uncertain" : "not-changed", said));
    };
    const { step } = core.state();
    switch (action) {
      case "leave":
        proof = "";
        return leave();
      case "review":
        return core.run(({ live }) => read(live));
      case "tick":
        return q.tick(item);
      case "next":
        if (step === "former" && typed.former !== core.state().values.former) q.forget("people");
        return q.next(typed);
      case "back":
        return q.back(typed);
      case "accept": {
        if (step !== "new" && step !== "existing") return;
        const values = { ...core.state().values, ...typed };
        core.go(step, undefined, values);
        const name = step === "new" ? { name: (values.name ?? "").trim() } : {};
        if (tooLong(name.name ?? "")) return core.go(step, { id: "name-missing" });
        return touch(core, ports, notGiven, { action, proof, ...name, revision: is.revision, ...answer(values) }, (done) => {
          if (!done.accepted) return notGiven(undefined, true);
          proof = "";
          core.show({ facts: {}, items: [], off: [] });
          core.go("accepted", undefined, {});
        });
      }
    }
  }, proof ? "review" : undefined);
}
