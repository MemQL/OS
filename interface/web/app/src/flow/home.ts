// Home: the signed-in person's name, the account the session is in and their
// role in it, read from the instance's own data, with the way to Screens, to
// Your look and to sign out.
import type { ApiPort, Clock } from "../ports";
import { systemClock } from "../http/clock";
import { callEnd, makeFlow, type Core, type Flow } from "./flow";
import { apiNotice } from "./refusal";

/** The steps of os/home, in order. */
export const HOME_STEPS: readonly string[] = ["loading", "home", "problem"];

/** What a signed-in flow may be given: the clock of its gate, and the words of its screen. */
export interface FlowOptions {
  clock?: Clock;
  words?: Record<string, string>;
}

type Loose = Record<string, unknown>;

function isObject(value: unknown): value is Loose {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function text(value: unknown): string {
  return typeof value === "string" ? value : "";
}

/** The accounts in myAccounts' row, and the account the session is in, as given. */
function accountsIn(rows: Loose[]): { accounts: Loose[]; session: string } {
  const row = rows[0] ?? {};
  const accounts = Array.isArray(row["accounts"]) ? row["accounts"].filter(isObject) : [];
  return { accounts, session: text(row["sessionAccountId"]) };
}

/**
 * The account whose screens a signed-in person sees, from myAccounts' rows:
 * the session's account, else the primary one, else self. It is the id as
 * the wire gave it, never made full.
 */
export function accountIdOf(rows: Loose[]): string {
  const { accounts, session } = accountsIn(rows);
  return session || text(accounts.find((a) => a["primary"] === true)?.["accountId"]) || "self";
}

/** Home's facts from the rows of currentUser and myAccounts. A fact with no value is left out. */
export function factsOf(user: Loose[], mine: Loose[], words: Record<string, string>): Record<string, string> {
  const { accounts, session } = accountsIn(mine);
  const account = (session ? accounts.find((a) => a["accountId"] === session) : undefined) ?? accounts.find((a) => a["primary"] === true);
  const role = text(account?.["role"]);
  const word = role && Object.hasOwn(words, `role-${role}`) ? words[`role-${role}`]! : role;
  const facts: Record<string, string> = { name: text(user[0]?.["displayName"]), account: text(account?.["name"]), role: word };
  for (const id of Object.keys(facts)) if (!facts[id]) delete facts[id];
  return facts;
}

/**
 * The home flow. It loads at once, and again on load from its problem step;
 * a session that has ended calls ends.signOut. Sign out calls it too, busy
 * until it answers: a notice it gives is shown on the step problem.
 */
export function homeFlow(api: ApiPort, ends: { openScreens(): void; openLook(): void; signOut(): unknown }, options: FlowOptions = {}): Flow {
  const words = options.words ?? {};

  const load = (core: Core) =>
    core.run(async ({ live }) => {
      core.go("loading");
      const [user, mine] = await Promise.all([api.query("currentUser"), api.call("myAccounts")]);
      if (!live()) return;
      if (user.kind === "signedOut" || mine.kind === "signedOut") {
        callEnd(() => ends.signOut());
        return;
      }
      if (user.kind !== "rows") return core.go("problem", apiNotice(user));
      if (mine.kind !== "rows") return core.go("problem", apiNotice(mine));
      core.show({ facts: factsOf(user.rows, mine.rows, words) });
      core.go("home");
    });

  return makeFlow(
    options.clock ?? systemClock,
    "loading",
    ["loading"],
    async (core, does) => {
      const at = core.state().step;
      if (does === "load" && (at === "loading" || at === "problem")) return load(core);
      if (does === "openScreens" && at === "home") callEnd(() => ends.openScreens());
      if (does === "openLook" && at === "home") callEnd(() => ends.openLook());
      if (does === "signOut" && (at === "home" || at === "problem")) return core.leave(() => ends.signOut(), "problem");
    },
    "load",
  );
}
