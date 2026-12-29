// The way back: the Manager starts a link for an Owner who can't sign in, or
// asks for the instance when the Owner is gone. Either of the two reads on
// which day what happens and can end it.
import { makeFlow, noticeOf, type Core, type Flow } from "../flow";
import { refuse, touch, type Refusals, type TeamPorts, type Values } from "./common";

export const WAY_BACK_STEPS = ["loading", "manager", "owner", "link", "link-on", "instance", "instance-on", "ready", "end", "taken", "not-yours", "waiting", "problem"];

type Kind = "link" | "instance";
/** A way back that stands, as Identity shows it to the Owner and the Manager. */
export interface Way {
  kind: Kind;
  askedAt?: string;
  letterAt?: string;
  letterOwed?: boolean;
  linkAt?: string;
  linkSent?: boolean;
  linkEndsAt?: string;
  days?: number;
  needed?: number;
  ready?: boolean;
  readyUntil?: string;
}
export interface Ways {
  waysBack?: Way[];
  taken?: boolean;
}

export const WAY_BACK_REFUSALS: Refusals = {
  manager_required: "not-yours",
  person_session_required: "not-yours",
  way_back_no_letters: "manager",
  way_back_too_soon: "manager",
  way_back_older_node: "manager",
  way_back_too_early: "manager",
  way_back_owner_returns: "manager",
  way_back_over: "manager",
  way_back_unavailable: "problem",
  passkey_ended: "problem",
  passkey_refused: "problem",
  ownership_uncertain: ["problem", "ownership-uncertain"],
};

const DAY = 24 * 60 * 60 * 1000;
/** How many days have to count for the instance, before Identity has said it. */
const NEEDED = 30;

const time = (at: string | number | undefined) => (at === undefined || Number.isNaN(new Date(at).getTime()) ? "" : new Date(at).toLocaleString());
const day = (at: number) => new Date(at).toLocaleDateString(undefined, { day: "numeric", month: "long", year: "numeric" });

export function wayBackFlow(ports: Omit<TeamPorts<Ways>, "roles">, home: () => void): Flow {
  let ways: Way[] = [];
  let owner = false;
  /** Which of the two the page is about, once one was chosen. */
  let kind: Kind = "link";
  const way = (of: Kind) => ways.find((one) => one.kind === of);
  const letter = (one: Way) => (one.letterOwed ? "Has not gone out yet. Nothing goes on before it does." : one.letterAt ? `Went out on ${time(one.letterAt)}` : "Goes out now");
  /** From when the instance can be taken at the earliest: a day without a letter doesn't count. */
  const earliest = (one?: Way) => day(ports.clock.now() + Math.max(0, (one?.needed ?? NEEDED) - (one?.days ?? 0)) * DAY);
  /** Each way in a line, for whoever chooses one. */
  const lines = (): Values => {
    const link = way("link");
    const instance = way("instance");
    const says: Values = {};
    if (link) says.link = link.letterOwed ? "Waits for the first letter" : link.linkSent ? `Sent, and works until ${time(link.linkEndsAt)}` : `Goes out on ${time(link.linkAt)}`;
    if (instance) says.instance = instance.ready ? `Can be taken over until ${time(instance.readyUntil)}` : instance.letterOwed ? "Waits for a letter, and no day counts" : `${instance.days ?? 0} of ${instance.needed ?? NEEDED} days have counted`;
    return says;
  };
  const facts: Record<string, () => Values> = {
    manager: lines,
    owner: () => (ways.length ? lines() : { none: "Nothing is under way" }),
    link: () => ({ opens: `${time(ports.clock.now() + DAY)}, at the earliest` }),
    "link-on": () => {
      const one = way("link")!;
      return { asked: time(one.askedAt), letter: letter(one), ...(one.letterOwed ? {} : { link: lines().link! }) };
    },
    instance: () => ({ opens: `${earliest()}, at the earliest` }),
    "instance-on": () => {
      const one = way("instance")!;
      return { asked: time(one.askedAt), letter: letter(one), days: `${one.days ?? 0} of ${one.needed ?? NEEDED}`, ...(one.letterOwed ? {} : { opens: `${earliest(one)}, at the earliest` }) };
    },
    ready: () => ({ until: time(way("instance")?.readyUntil) }),
    end: () => ({ which: kind === "link" ? "The link for the Owner" : "Taking over the instance" }),
  };
  const open = (core: Core, step: string, notice?: { id: string; reference?: string }) => {
    core.show({ facts: facts[step]?.() ?? {}, off: step === "owner" ? ways.length ? (["link", "instance"] as const).filter((of) => !way(of)).map((of) => `end-${of}`) : ["end-link", "end-instance"] : [] });
    core.go(step, notice);
  };
  /** The step about one of the two, by how it stands. */
  const about = (of: Kind) => {
    kind = of;
    const one = way(of);
    return !one ? of : one.ready ? "ready" : `${of}-on`;
  };
  return makeFlow(ports.clock, "loading", ["loading", "waiting"], async (core, action) => {
    const { step } = core.state();
    const refused = (failure: Parameters<typeof refuse>[2], sent = false) => {
      const at = failure?.kind === "refused" ? WAY_BACK_REFUSALS[failure.code] : undefined;
      if (at === "manager" && failure?.kind === "refused") return open(core, owner ? "owner" : "manager", noticeOf(failure.code.replace(/_/g, "-"), failure));
      refuse(core, WAY_BACK_REFUSALS, failure, sent);
    };
    /** Makes a call that needs no passkey, and shows a step by what stands then. */
    const ask = (body: Record<string, unknown>, then: () => string) =>
      core.run(async ({ live }) => {
        core.go("loading");
        const answer = await ports.call(body);
        if (!live()) return;
        if (!answer.ok) return refused(answer.failure, body.action !== "read" && answer.failure.kind !== "refused");
        ways = answer.value.waysBack ?? [];
        open(core, then());
      });
    const touched = (act: "start" | "finish", then: () => string) =>
      touch(core, ports, refused, { action: act, kind: "instance" }, (done) => {
        ways = done.waysBack ?? [];
        if (act === "finish" && !done.taken) return refuse(core, WAY_BACK_REFUSALS, undefined, true);
        open(core, then());
      });
    switch (action) {
      case "home":
        return home();
      case "read":
        return core.run(async ({ live }) => {
          core.go("loading");
          const [answer, people] = await Promise.all([ports.call({ action: "read" }), ports.people()]);
          if (!live()) return;
          if (!answer.ok) return refused(answer.failure);
          if (!people) return core.go("problem", { id: "way-back-unavailable" });
          const role = people.find((one) => one.me)?.role;
          if (role !== "owner" && role !== "manager") return core.go("not-yours", { id: "manager-required" });
          owner = role === "owner";
          ways = answer.value.waysBack ?? [];
          open(core, role);
        });
      case "back":
        return open(core, owner ? "owner" : step === "end" ? about(kind) : "manager");
      case "link":
      case "instance":
        return open(core, about(action));
      case "startLink":
        return ask({ action: "start", kind: "link" }, () => about("link"));
      case "startInstance":
        if (step === "instance") return touched("start", () => about("instance"));
        return;
      case "take":
        if (step === "ready") return touched("finish", () => "taken");
        return;
      case "end":
        return open(core, "end");
      case "endLink":
      case "endInstance":
        kind = action === "endLink" ? "link" : "instance";
        return open(core, "end");
      case "stop":
        if (step === "end") return ask({ action: "end", kind }, () => (owner ? "owner" : "manager"));
    }
  }, "read");
}
