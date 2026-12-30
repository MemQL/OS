// Home: the signed-in person's name, the account the session is in and their
// role in it, read from the instance's own data, with the way to Screens, to
// Your look and to sign out. It says when a recovery key was used and waits,
// and when an Instance Owner has none. When the person's look says a card is
// due, and the welcome's examples have loaded, home offers it instead: an
// invitation to pick a look for the first time, or to a check-in.
import type { Ownership } from "./ownership";
import type { ApiOutcome, ApiPort, Clock, Result } from "../ports";
import type { PersonLook } from "../ownlook";
import type { Examples } from "./look";
import { personLookOf } from "../ownlook";
import { systemClock } from "../http/clock";
import { VIEW_TIMEOUT_MS } from "../http/views";
import { callEnd, makeFlow, type Core, type Flow } from "./flow";
import apps from "../builtin/apps.json";
import { apiNotice } from "./refusal";

/**
 * The steps of os/home that this flow goes through, in order: a view is drawn
 * only when it has each, the cards' among them. Its step access-ended is
 * another flow's (earlieraccess.ts).
 */
export const HOME_STEPS: readonly string[] = ["loading", "home", "first", "checkin", "problem"];

/**
 * The cards home may offer, each a step of its own beside home: the card's
 * title and words are the step's title and lead, with nothing between them
 * and its actions, Start, Not now and Your look. The page's vocabulary has no
 * card of its own; a step of its own is the nearest thing.
 */
const CARDS: readonly string[] = ["first", "checkin"];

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

/** What home says of recovery keys: its notice, and from when a key that waits works. */
interface Recovery {
  notice: { id: string };
  waits: boolean;
  from?: string;
}

/**
 * What myAccounts' row tells this person of recovery keys, if anything: that
 * one was used and waits, theirs, the other owner's or somebody else's, or
 * that they are the Instance Owner and have none.
 */
function recoveryOf(mine: Loose[]): Recovery | undefined {
  const said = mine[0]?.["recoveryKey"];
  if (!isObject(said)) return undefined;
  if (said["missing"] === true) return { notice: { id: "recovery-missing" }, waits: false };
  // The day begins with the letter about it, so until that is out there is no time.
  const owed = said["letterOwed"] === true;
  if (!owed && !text(said["opensAt"])) return undefined;
  const opens = new Date(text(said["opensAt"]));
  const whose = said["own"] === true ? "own" : text(said["owns"]) ? "owner" : "other";
  return { notice: { id: `recovery-${whose}` }, waits: true, ...(owed ? { from: "A day after its letter goes out. It hasn’t yet: if none comes, tell whoever runs the instance." } : Number.isNaN(opens.getTime()) ? {} : { from: opens.toLocaleString() }) };
}

/**
 * The home flow. It loads at once, and again on load from its problem step;
 * a session that has ended calls ends.signOut. Sign out calls it too, busy
 * until it answers: a notice it gives is shown on the step problem.
 *
 * With ends.startPicking and options.examples, home also reads the person's
 * look (interfaceLookRead). When its card is first or checkin and the
 * examples load, home is shown at the step of that card: Start calls
 * ends.startPicking with the person's look; Not now puts the card off
 * (interfaceLookSnooze) and goes to the step home, whatever the answer; Your
 * look opens it, as from home. A look that cannot be read, or examples that
 * do not load, give home with no card. The read waits VIEW_TIMEOUT_MS at
 * most, as the first screen after sign-in does: past it, home is shown with
 * no card, and the read may end behind it.
 *
 * While a recovery key waits, home says so before anything else: no card is
 * offered, and Ownership opens only by its action.
 */
export function homeFlow(
  api: ApiPort,
  ends: { ownership?(v:Ownership):void; readOwnership?():Promise<Result<Ownership>>; openApp?(): void; openPeople?(): void; openScreens(): void; openLook(): void; signOut(): unknown; startPicking?(person: PersonLook): void },
  options: FlowOptions & { oneOwner?: boolean | undefined; examples?: () => Promise<Examples | null> } = {},
): Flow {
  const words = options.words ?? {};
  let accountId = "";
  let appAllowed = false;
  let owners:Ownership|undefined;
  const hidden=()=>[...(appAllowed?[]:["deployables"]),...(owners?[]:["ownership"])];
  const readOwners=async()=>{
    if(!ends.readOwnership)return;
    let cancel=()=>{};
    const timeout=new Promise<undefined>(done=>{cancel=(options.clock??systemClock).after(VIEW_TIMEOUT_MS,()=>done(undefined))});
    try{const answer=await Promise.race([ends.readOwnership(),timeout]);return answer?.ok?answer.value:undefined;}catch{return;}finally{cancel();}
  };
  /** The person's look, when home offers its card. */
  let person: PersonLook | undefined;
  /** What home says of recovery keys, as last loaded. */
  let recovery: Recovery | undefined;

  /** The card due, when the person's look says one is and the examples have come; else none. */
  const cardDue = async (rows: Record<string, unknown>[]): Promise<string | undefined> => {
    if (!ends.startPicking || !options.examples) return undefined;
    accountId = accountIdOf(rows);
    let limit = () => {};
    const late = new Promise<ApiOutcome>((resolve) => (limit = (options.clock ?? systemClock).after(VIEW_TIMEOUT_MS, () => resolve({ kind: "unreachable" }))));
    const read = await Promise.race([api.call("interfaceLookRead", { accountId }), late]);
    limit();
    const p = personLookOf(read);
    if (!p || !CARDS.includes(p.card)) return undefined;
    let examples: Examples | null = null;
    try {
      examples = await options.examples();
    } catch (e) {
      reportError(e);
    }
    if (!examples) return undefined;
    person = p;
    return p.card;
  };

  const load = (core: Core) =>
    core.run(async ({ live }) => {
      core.go("loading");
      person = undefined;
      const [user, mine, owner] = await Promise.all([api.query("currentUser"), api.call("myAccounts"),readOwners()]);
      if (!live()) return;
      if (user.kind === "signedOut" || mine.kind === "signedOut") {
        callEnd(() => ends.signOut());
        return;
      }
      if (user.kind !== "rows") return core.go("problem", apiNotice(user));
      if (mine.kind !== "rows") return core.go("problem", apiNotice(mine));
      owners=owner;
      recovery = recoveryOf(mine.rows);
      // One Owner has nothing to choose, and is reminded of nothing.
      const offer = !options.oneOwner && !recovery?.waits && owner && (owner.reminder || (owner.choose && !owner.deferred && !owner.pending));
      // An unavailable app never delays the rest of home or moves focus.
      appAllowed = false;
      if (ends.openApp) {
        void api.call(apps[0]!.inventory, {accountId:accountIdOf(mine.rows)}).then((app) => {
          if (!live() || app.kind !== "rows" || app.rows.length !== 1 || !Array.isArray(app.rows[0]?.records)) return;
          // Whoever sees no websites, only a part of some, has a page there to open only for repositories.
          if (app.rows[0].onlyParts === true && app.rows[0].canRegister !== true) return;
          appAllowed = true;
          if (core.state().step !== "loading") core.show({off:hidden()});
        }).catch(() => {});
      }
      const card = offer || recovery?.waits ? undefined : await cardDue(mine.rows);
      if (!live()) return;
      const facts=factsOf(user.rows,mine.rows,words);
      if (owner) facts.role = words[options.oneOwner?"role-owner":owner.instance?(owner.organization?"role-both":"role-instance-owner"):"role-organization-owner"]||facts.role||"";
      if (recovery?.from) facts.recovery = recovery.from;
      core.show({ facts, off:hidden() });
      if (card) core.go(card);
      else core.go("home", recovery?.notice);
      // A failed load of the ownership module always leaves Home usable.
      if(offer && owner && ends.ownership) callEnd(()=>ends.ownership!(owner));
    });

  /** Not now: the card is put off and goes. */
  const notNow = (core: Core) =>
    core.run(async ({ live }) => {
      person = undefined;
      const answer = await api.call("interfaceLookSnooze", { accountId });
      if (!live()) return;
      if (answer.kind === "signedOut") return void callEnd(() => ends.signOut());
      if (answer.kind !== "rows") reportError(new Error(`home: the card could not be put off (${answer.kind})`));
      core.go("home", recovery?.notice);
    });

  return makeFlow(
    options.clock ?? systemClock,
    "loading",
    ["loading"],
    async (core, does) => {
      const at = core.state().step;
      const home = at === "home" || CARDS.includes(at);
      if (does === "load" && (at === "loading" || at === "problem")) return load(core);
      if (does==="openOwnership" && home && owners && ends.ownership) callEnd(()=>ends.ownership!(owners!));
      if (does === "openApp" && at === "home" && appAllowed && ends.openApp) callEnd(ends.openApp);
      if (does === "openPeople" && at === "home" && ends.openPeople) callEnd(ends.openPeople);
      if (does === "openScreens" && home) callEnd(() => ends.openScreens());
      if (does === "openLook" && home) callEnd(() => ends.openLook());
      if (does === "startPicking" && CARDS.includes(at) && person && ends.startPicking) {
        const p = person;
        callEnd(() => ends.startPicking!(p));
      }
      if (does === "notNow" && CARDS.includes(at)) return notNow(core);
      if (does === "signOut" && (home || at === "problem")) return core.leave(() => ends.signOut(), "problem");
    },
    "load",
  );
}
