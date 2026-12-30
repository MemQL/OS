// Naming a Manager and ending it, for the Owner, and taking the place, for
// whoever the letter went to. Identity says what each comes to before a
// passkey is asked for, and that is on the page where it is touched.
import type { Clock, Failure, PasskeyPort } from "../../ports";
import { makeFlow, noticeOf, type Flow } from "../flow";
import { goingOn, idsOf, leftFacts, listed, means, namesOf, namedPeople, questions, refuse, shownAt, staying, tooLong, touch, type Days, type GoesOn, type Left, type Named, type Page, type PersonNamed, type Questions, type Refusals, type TeamCall, type TeamMate, type TeamPorts, type Values } from "./common";

export const MANAGER_STEPS = ["reading", "choose", "confirm", "invited", "manager", "end", "roles", "keep", "people", "end-confirm", "ended", "waiting", "not-done", "problem"];
export const TAKE_PLACE_STEPS = ["reading", "new", "existing", "waiting", "accepted", "over", "problem"];

/** What Identity answers about the Manager. */
export interface ManagerIs extends Days {
  manager?: PersonNamed;
  invited?: string;
  until?: string;
  new?: boolean;
  name?: string;
  roles?: string[];
  permissions?: string[];
  /** The same permissions in words. */
  permissionsEnd?: { says: string; money?: boolean }[];
  broughtIn?: PersonNamed[];
  goesOn?: GoesOn[];
  daysToKeep?: number;
  revision?: string;
  done?: boolean;
}

/** What a Manager can and can't do, in five lines: both sides read the same. */
export const A_MANAGER: Record<string, string> = {
  people: "Invites them, gives roles, takes them off the team",
  apps: "Uses all of them and changes their settings",
  money: "Only where the Owner allows it",
  ownership: "Can’t hand the instance on or name a Manager",
  "way-back": "Can help the Owner back in, and ask to take over from one who is gone",
};

export const MANAGER_REFUSALS: Refusals = {
  manager_not_yours: "not-done",
  manager_address_missing: "choose",
  manager_no_letters: "not-done",
  manager_offer_open: "not-done",
  manager_offer_too_soon: "choose",
  manager_there: "not-done",
  manager_suspended: "choose",
  manager_own: "choose",
  manager_not_on_team: "choose",
  address_not_shown: "choose",
  invitation_not_sent: "choose",
  manager_none: "not-done",
  manager_offer_none: "not-done",
  manager_unavailable: "problem",
  person_session_required: "not-done",
  passkey_refused: "confirm",
  passkey_ended: "not-done",
  roles_look_again: "confirm",
};
/** Of ending it, where the same code is about something else. */
export const END_REFUSALS: Refusals = {
  ...MANAGER_REFUSALS,
  manager_suspended: "end",
  passkey_refused: "end-confirm",
  role_missing: ["end", "role-missing"],
  role_unknown: ["end", "roles-look-again"],
  removal_not_brought_in: ["end", "roles-look-again"],
  roles_look_again: "end",
};

/** The permissions that end, in words where Identity has them. whose is who reads it: their or your. */
const permissionsOf = (is: ManagerIs, whose = "their"): Values => {
  const said = is.permissionsEnd?.map((one) => one.says + (one.money ? " (money)" : "")).join(", ");
  return said ? { permissions: said } : is.permissions?.length ? { permissions: `${is.permissions.length} of ${whose} own` } : {};
};
/** What ends for somebody who becomes the Manager, where they have something. */
const giving = (is: ManagerIs, whose?: string): Values => ({
  ...(is.roles?.length ? { roles: is.roles.join(", ") } : {}),
  ...permissionsOf(is, whose),
});
const time = (at = "") => (Number.isNaN(Date.parse(at)) ? "" : new Date(at).toLocaleString());

/** The Owner's page about the Manager. */
export function managerFlow(ports: TeamPorts<ManagerIs>, to: { home(): void }): Flow {
  let now: ManagerIs = {};
  /** What an invitation or an end comes to, as Identity said last. */
  let is: ManagerIs = {};
  let team: TeamMate[] = [];
  let roles: Named[] = [];
  let q: Questions;
  const left = (): Left => ({ people: namedPeople(is.broughtIn), days: is.daysToKeep ?? 0 });
  const path = (v: Values) => [
    "end",
    ...(v.end === "member" ? ["roles"] : []),
    ...(is.broughtIn?.length ? ["keep", ...(v.keep === "some" ? ["people"] : [])] : []),
    "end-confirm",
  ];
  const ending = (v: Values) => {
    const kept = staying(v, left(), q);
    return goingOn([{ userId: "manager", name: is.name ?? "", goesOn: is.goesOn }, ...(is.broughtIn ?? []).filter((one) => !kept?.some((stays) => stays.id === one.userId))]);
  };
  const name = () => ({ manager: is.name ?? now.manager?.name ?? "" });
  const pages: Record<string, Page> = {
    choose: { items: () => team.map((one) => ({ id: one.id, label: one.name, ...(one.email !== one.name ? { note: one.email } : {}) })) },
    confirm: { facts: (v) => ({ recipient: is.name ? `${is.name}, ${v.email}` : v.email ?? "", ...A_MANAGER, ...giving(is) }) },
    invited: { facts: () => ({ recipient: now.invited ?? "", until: time(now.until) }) },
    manager: { facts: () => ({ ...name(), ...A_MANAGER }) },
    end: { facts: () => ({ ...name(), ...means(is) }) },
    roles: { ticks: () => roles, need: "role-missing", facts: name },
    keep: { facts: () => ({ people: namesOf(left().people), days: `${left().days} days` }) },
    people: { ticks: () => left().people, facts: () => means(is) },
    "end-confirm": {
      facts: (v) => ({
        "manager-is": `${is.name}: ${v.end === "member" ? `member with ${namesOf(q.ticked("roles"))}` : "not on the team any more"}`,
        ...permissionsOf(is),
        ...leftFacts(v, left(), q),
        ...(v.end === "gone" || (is.broughtIn?.length && staying(v, left(), q)?.length !== is.broughtIn.length) ? means(is) : {}),
        ...listed(ending(v)),
      }),
      items: ending,
    },
  };
  return makeFlow(ports.clock, "reading", ["reading", "waiting"], async (core, action, typed, item) => {
    q ??= questions(core, path, pages);
    const { step } = core.state();
    const read = async (live: () => boolean, notice?: { id: string; reference?: string }) => {
      core.go("reading");
      const [answer, people] = await Promise.all([ports.call({ action: "read" }), ports.people()]);
      if (!live()) return;
      if (!answer.ok) return refuse(core, MANAGER_REFUSALS, answer.failure);
      now = answer.value;
      is = {};
      team = (people ?? []).filter((one) => one.role === "member");
      q.open(now.manager ? "manager" : now.invited ? "invited" : "choose", people ? notice : { id: "people" }, {});
    };
    /** Asks what it comes to, and shows the step then. */
    const look = async (live: () => boolean, request: Record<string, unknown>, refusals: Refusals, to: string, values: Values, notice?: { id: string; reference?: string }) => {
      core.go("reading");
      const answer = await ports.call(request);
      if (!live()) return;
      if (!answer.ok) return no(refusals, answer.failure, false, values);
      is = answer.value;
      q.open(to, notice, values);
    };
    /** Shows a refusal beside what it is about, with what was typed and chosen. */
    const no = (refusals: Refusals, failure: Failure | undefined, sent: boolean, values: Values): void => {
      const at = failure?.kind === "refused" ? shownAt(refusals, failure.code) : undefined;
      if (at && pages[at[0]]) q.open(at[0], noticeOf(at[1], failure), values);
      else refuse(core, refusals, failure, sent);
    };
    const invite = (email: string) => core.run(({ live }) => look(live, { action: "invite", email }, MANAGER_REFUSALS, "confirm", { email }));
    switch (action) {
      case "home":
        return to.home();
      case "read":
        return core.run(({ live }) => read(live));
      case "pick": {
        const one = team.find((mate) => mate.id === item);
        return one && invite(one.email);
      }
      case "address":
        return invite((typed.email ?? "").trim());
      case "again":
        return q.open("choose");
      case "send": {
        const { email } = core.state().values;
        return touch(core, ports, (failure, sent, live) => {
          if (failure?.kind === "refused" && failure.code === "roles_look_again") return look(live, { action: "invite", email }, MANAGER_REFUSALS, "confirm", { email: email ?? "" }, noticeOf("roles-look-again", failure));
          no(MANAGER_REFUSALS, failure, sent, { email: email ?? "" });
        }, { action: "invite", email, revision: is.revision }, (done) => {
          now = done;
          q.open("invited");
        });
      }
      case "withdraw":
        return core.run(async ({ live }) => {
          core.go("reading");
          const answer = await ports.call({ action: "withdraw" });
          if (!live()) return;
          if (!answer.ok) return refuse(core, MANAGER_REFUSALS, answer.failure);
          return read(live);
        });
      case "end":
        // Taking them off the team is asked about: that is possible always, and says who they brought in.
        return core.run(async ({ live }) => {
          core.go("reading");
          const all = await ports.roles();
          if (!live()) return;
          if (!all) return q.open("manager", { id: "roles" });
          roles = all;
          return look(live, { action: "end", remove: true }, END_REFUSALS, "end", {});
        });
      case "tick":
        return q.tick(item);
      case "next":
        return q.next(typed);
      case "back":
        return q.back(typed);
      case "stop": {
        if (step !== "end-confirm") return;
        const { values } = core.state();
        const keep = staying(values, left(), q);
        const says = { ...(values.end === "member" ? { roles: idsOf(q.ticked("roles")) } : { remove: true }), ...(keep ? { keep: idsOf(keep) } : {}) };
        return touch(core, ports, async (failure, sent, live) => {
          // What it comes to is read again, and what was answered stays, unless it was about somebody else.
          const at = failure?.kind === "refused" ? shownAt(END_REFUSALS, failure.code) : undefined;
          if (at?.[1] === "roles-look-again") {
            core.go("reading");
            const by = await ports.call({ action: "read" });
            if (!live()) return;
            if (by.ok && by.value.manager && by.value.manager.userId !== now.manager?.userId) {
              q.forget("roles", "people");
              return read(live, noticeOf("manager-changed", failure));
            }
            return look(live, { action: "end", remove: true }, END_REFUSALS, "end", values, noticeOf(at[1], failure));
          }
          no(END_REFUSALS, failure, sent, values);
        }, { action: "end", ...says, revision: is.revision }, () => q.open("ended", undefined, {}));
      }
    }
  }, "read");
}

export const TAKE_PLACE_REFUSALS: Refusals = {
  manager_offer_over: "over",
  manager_address_in_use: "over",
  manager_there: "over",
  manager_not_on_team: "over",
  manager_own: "over",
  manager_suspended: "problem",
  address_not_shown: "problem",
  manager_name_missing: "new",
  manager_unavailable: "problem",
  passkey_refused: "problem",
  passkey_ended: "existing",
  roles_look_again: "existing",
};

/** What whoever has the link of the letter reads and accepts. The key stays in this closure. */
export function takePlaceFlow(ports: { clock: Clock; passkey: PasskeyPort; call: TeamCall<ManagerIs> }, key: string, leave: () => void): Flow {
  let is: ManagerIs = {};
  return makeFlow(ports.clock, "reading", ["reading", "waiting"], async (core, action, typed) => {
    const read = async (live: () => boolean, notice?: { id: string; reference?: string }) => {
      core.go("reading");
      const answer = await ports.call({ action: "accept", key });
      if (!live()) return;
      if (!answer.ok) return refuse(core, TAKE_PLACE_REFUSALS, answer.failure);
      is = answer.value;
      core.show({ facts: { ...A_MANAGER, ...giving(is, "your") } });
      core.go(is.new ? "new" : "existing", notice);
    };
    switch (action) {
      case "leave":
        key = "";
        return leave();
      case "read":
        return core.run(({ live }) => read(live));
      case "accept": {
        const { step } = core.state();
        if (step !== "new" && step !== "existing") return;
        core.go(step, undefined, typed);
        const name = step === "new" ? { name: (typed.name ?? "").trim() } : {};
        if (tooLong(name.name ?? "")) return core.go(step, { id: "manager-name-missing" });
        return touch(core, ports, (failure, sent, live) => {
          if (failure?.kind === "refused" && failure.code === "roles_look_again") return read(live, noticeOf("roles-look-again", failure));
          refuse(core, TAKE_PLACE_REFUSALS, failure, sent);
        }, { action, key, ...name, revision: is.revision }, (done) => {
          if (!done.done) return refuse(core, TAKE_PLACE_REFUSALS, undefined, true);
          key = "";
          core.go("accepted", undefined, {});
        });
      }
    }
  }, "read");
}
