// Leaving the team by oneself: what ends, what goes on in the apps and what
// becomes of the data is read first, and a passkey confirms exactly that.
import type { Result } from "../../ports";
import { makeFlow, noticeOf, type Core, type Flow } from "../flow";
import type { Challenged } from "../touch";
import { goingOn, listed, refuse, touch, type GoesOn, type Refusals, type TeamPorts, type Values } from "./common";

export const LEAVE_STEPS = ["loading", "leave", "no-passkey", "owner", "waiting", "left", "problem"];

/** What Identity answers about leaving. */
export interface Leaving extends Challenged {
  place?: string;
  roles?: string[];
  goesOn?: GoesOn[];
  broughtIn?: string[];
  daysToKeep?: number;
  daysToBringBack?: number;
  signInKeys?: number;
  sessions?: number;
  connections?: number;
  invitations?: number;
  erasedAfterDays?: number;
  revision?: string;
  hasPasskey?: boolean;
  left?: boolean;
}

export const LEAVE_REFUSALS: Refusals = {
  leaving_owner: "owner",
  leaving_not_on_team: "problem",
  leaving_unavailable: "problem",
  person_session_required: "problem",
  passkey_ended: "problem",
  passkey_refused: "leave",
  roles_look_again: "leave",
};

const count = (n: number | undefined, one: string, more: string) => (n ? [`${n} ${n === 1 ? one : more}`] : []);

/** What it comes to, in facts. What there is none of is not said. */
function comesTo(is: Leaving): Values {
  const ends = [
    ...count(is.signInKeys, "passkey or token", "passkeys and tokens"),
    ...count(is.sessions, "sign-in", "sign-ins"),
    ...count(is.connections, "connection of an agent provider", "connections of agent providers"),
    ...count(is.invitations, "open invitation of yours", "open invitations of yours"),
  ].join(", ");
  const whom = is.place === "manager" ? "The Owner" : "The Owner or the Manager";
  return {
    ...(is.place === "manager" ? { place: "The Manager" } : is.roles?.length ? { place: is.roles.join(", ") } : {}),
    ...(ends ? { ends } : {}),
    ...(is.broughtIn?.length ? { people: `${is.broughtIn.join(", ")}. They leave after ${is.daysToKeep} days, unless the Owner keeps them.` } : {}),
    ...(is.daysToBringBack ? { back: `${whom} can bring you back within ${is.daysToBringBack} days` } : {}),
    data: is.erasedAfterDays
      ? `Erased after ${is.erasedAfterDays} days, and that can’t be undone. Your name stays, with what you did for the organization.`
      : "Stays here. This instance erases nothing by itself.",
    ask: whom,
  };
}

export function leaveFlow(ports: Pick<TeamPorts<Leaving>, "clock" | "passkey" | "call">, to: { home(): void; ownership(): void; left(): void }): Flow {
  let is: Leaving = {};
  /** Shows what it comes to now. */
  const show = (core: Core, now: Leaving, notice?: { id: string; reference?: string }) => {
    is = now;
    const items = goingOn([{ userId: "me", name: "You", goesOn: is.goesOn }]);
    core.show({ facts: { ...comesTo(is), ...listed(items) }, items });
    core.go(is.hasPasskey ? "leave" : "no-passkey", notice);
  };
  return makeFlow(ports.clock, "loading", ["loading", "waiting"], async (core, action) => {
    const read = async (live: () => boolean, notice?: { id: string; reference?: string }) => {
      core.go("loading");
      const answer = await ports.call({});
      if (!live()) return;
      if (answer.ok) show(core, answer.value, notice);
      else refuse(core, LEAVE_REFUSALS, answer.failure);
    };
    /** The challenge is for what it comes to at that moment, so that has to be what the page shows. */
    const call = async (body: Record<string, unknown>): Promise<Result<Leaving>> => {
      if (body.credential) return ports.call(body);
      const now = await ports.call({});
      if (now.ok && now.value.revision !== is.revision) return { ok: false, failure: { kind: "refused", status: 403, code: "roles_look_again", reference: "" } };
      return now;
    };
    switch (action) {
      case "home":
        return to.home();
      case "ownership":
        return to.ownership();
      case "out":
        return to.left();
      case "read":
        return core.run(({ live }) => read(live));
      case "leave":
        if (core.state().step !== "leave") return;
        return touch(core, { passkey: ports.passkey, call }, (failure, sent, live) => {
          if (failure?.kind === "refused" && failure.code === "roles_look_again") return read(live, noticeOf("roles-look-again", failure));
          refuse(core, LEAVE_REFUSALS, failure, sent);
        }, { revision: is.revision }, (done) => {
          if (!done.left) return refuse(core, LEAVE_REFUSALS, undefined, true);
          core.show({ facts: { data: comesTo(is).data ?? "" }, items: [] });
          core.go("left");
        });
    }
  }, "read");
}
