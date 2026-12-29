// What a signed-in person sees: home, the Screens page on /screens, Your look
// on /look, or the way into a sandbox when the page was opened with a
// sandbox's link. Before the first screen is drawn, for VIEW_TIMEOUT_MS at
// most, the person's look is read and kept in step with the browser's entry
// (ownlook.ts). A screen is drawn when it opens, from the view the API reads
// for the person's account, in the person's light or dark, or from the page's
// own in the brand last seen when that read fails or runs out of time; while
// it waits, Loading is shown in that brand. A look saved on Screens or Your
// look reads the view again and, when it can be drawn, draws the screen anew
// in it. Your look and home's cards start a visit of the welcome in the host,
// which this part saves. After the sign-in that ended the person's earlier
// access, they read that first, once, on any path (earlieraccess.ts). The
// access token is kept here, in memory only, while the person is signed in.
import type { ApiOutcome, ApiPort, Clock, IdentityPort, Result, Session } from "./ports";
import { suggestionProblem } from "./flow/forms";
import type { View } from "./view";
import type { Drawing, WayToDraw } from "./draw/way";
import { appearanceSuggestion } from "./appearance";
import type { SignedIn } from "./welcome/main";
import type { Result as Picked } from "./welcome/rules";
import { VIEW_TIMEOUT_MS } from "./http/views";
import { show, type Flow } from "./flow/flow";
import apps from "./builtin/apps.json";
import { GENERATED_STEPS, generatedLoader, generatedRuntime, type LoadGenerated } from "./flow/load-generated";
import type { Call, Ownership } from "./flow/ownership";
import type { Named, TeamMate } from "./flow/team/common";
import { HOME_STEPS, accountIdOf, homeFlow } from "./flow/home";
import { SANDBOX_STEPS, readSandboxLink, sandboxFlow } from "./flow/sandbox";
import { SCREENS_STEPS, screensFlow } from "./flow/screens";
import { ADD_PASSKEY_STEPS, addOwnPasskeyFlow } from "./flow/addpasskey";
import { keepTold, toldFlow, TOLD_STEPS, yetToTell, type ToldKeep } from "./earlieraccess";
import { NO_PLACE_STEPS, noPlaceFlow } from "./noplace";
import { LOOK_STEPS, lookFlow, type Examples, type LookName } from "./flow/look";
import { httpLookNames, kitsIn } from "./http/looks";
import { signOut as endSession } from "./flow/session";
import { wearSkin } from "./draw/plain/skin";
import { dress } from "./draw/plain/tokens";
import { loadWelcome, type Loaded, type WelcomePort } from "./firstvisit";
import { combinationOf, knownOf, listedKit, personEntry, personLookOf, saveVisit, settleLook, takeMark, type EntryKeep, type PersonLook, type Settled } from "./ownlook";
import { loadOwnership, loadTeam, notCome, LOADING_DELAY_MS, pageTitle, piecesCome, still, viewFor, viewIn, type LoadOwnership, type LoadTeam, type TeamModule, type ShellPlace } from "./shell";

/** What a page about who has the instance works with, and where it leads. */
type TeamWorld = Omit<import("./flow/team/common").TeamPorts<never>, "call"> & { ownership: Call };
interface TeamEnds {
  open(path: string): void;
  /** The person's session is over. */
  left(): void;
}

/** The pages about who has the instance, where one person owns it, by their address. The letters and the apps lead there. */
const TEAM_PAGES: Record<string, { screen: string; steps(m: TeamModule): readonly string[]; flow(m: TeamModule, world: TeamWorld, ends: TeamEnds): Flow }> = {
  "/identity/ownership": {
    screen: "identity/ownership",
    steps: (m) => m.HAND_ON_STEPS,
    flow: (m, { ownership, ...ports }, ends) => m.handOnFlow({ ...ports, call: ownership }, { home: () => ends.open("/"), manager: () => ends.open("/identity/manager") }),
  },
};

/** What the signed-in part works with. */
export interface SignedInDeps {
  /** The sign-in node: its refresh renews the session when the API says it has ended, its logout ends it. */
  identity: IdentityPort;
  passkey?: import("./ports").PasskeyPort;
  views?: import("./http/views").ViewPort;
  /** The API as the person: the token of the moment, the way to renew it, and a time limit when one is given. */
  api(token: () => string | undefined, renew: () => Promise<Result<Session>>, timeoutMs?: number): ApiPort;
  way: WayToDraw;
  clock: Clock;
  /** The page's own host name: a sandbox's link must name a host of its domain. */
  ownHost: string;
  /** Leaves the page for the address, without keeping the page in the history. */
  leave(address: string): void;
  /** The names of the instance's looks, for Your look; read from the page's own address when not given. */
  lookNames?: () => Promise<LookName[] | undefined>;
  /** The browser's entry of the welcome and the tab's mark, kept in step with the person's look; without it, the browser is left as it is. */
  keep?: EntryKeep;
  /** What the browser keeps of what the person was told about their earlier access; without it, each start of the page tells them. */
  told?: ToldKeep;
  /** The welcome's loads, for picking from its examples on Your look and home; without it, neither offers them. */
  welcome?: WelcomePort;
  /** The generated app module, loaded on demand from this same origin. */
  loadGenerated?: LoadGenerated;
  /** The module of the pages about the owners, loaded the same way. */
  loadOwnership?: LoadOwnership;
  loadTeam?: LoadTeam;
}

/**
 * Shows what the place's path shows to a signed-in person: the sandbox flow
 * on /sandbox when the place held a link at load, the Screens page on
 * /screens, Your look on /look, home on any other path. Each screen is drawn
 * in the mode its view carries, auto when it carries none. signedOut shows the signed-out screen;
 * it is called once, when the sign-in node has ended the session the person
 * asked to end, or when the session has ended. seen is the view the person
 * saw last, if any: its brand, look and colours are kept until a screen's own
 * view is read. stop() takes the screen down, forgets the token and makes
 * anything still running change nothing.
 */
export function startSignedIn(
  host: HTMLElement,
  place: ShellPlace,
  session: Session,
  signedOut: () => void,
  deps: SignedInDeps,
  seen?: View,
): { stop(): void } {
  let token: string | undefined = session.accessToken;
  /** Once stopped, nothing asks the sign-in node to renew. */
  const renew = async (): Promise<Result<Session>> => {
    if (stopped) return { ok: false, failure: { kind: "unreachable" } };
    const renewed = await deps.identity.refresh();
    if (stopped) return { ok: false, failure: { kind: "unreachable" } };
    // The browser may hold somebody else's session by now, signed in in another
    // tab. What the person is told is theirs alone, and a passkey added there
    // would let them into the other's account for good: the page ends here, and
    // the other's session stays. The person themselves goes on, also when they
    // signed in again and the new session names no time. The time tells the
    // sessions apart only where the token names nobody.
    if (renewed.ok && untold !== undefined && (session.person !== undefined ? renewed.value.person !== session.person : renewed.value.earlierAccessEndedAt !== untold)) {
      out();
      return { ok: false, failure: { kind: "unreachable" } };
    }
    if (renewed.ok) token = renewed.value.accessToken;
    return renewed;
  };
  /** The API, where an answer that the session has ended ends it here at once. */
  const ending = (port: ApiPort): ApiPort => {
    const seenEnd = (o: ApiOutcome) => {
      if (o.kind === "signedOut") ended();
      else if (o.kind === "refused" && o.protocol === "no_place") outside();
      return o;
    };
    return { call: (name, args) => port.call(name, args).then(seenEnd), query: (name) => port.query(name).then(seenEnd) };
  };
  const api = ending(deps.api(() => token, renew));
  const loadApp = generatedLoader(deps.clock, deps.loadGenerated);
  let generated: typeof import("./flow/generated") | undefined;
  /** The view of a screen is read within the time a view before sign-in is. */
  const reader = ending(deps.api(() => token, renew, VIEW_TIMEOUT_MS));
  /** When the person's earlier access ended, until they have read that it did. */
  let untold = yetToTell(session, deps.told);
  /** They asked for a passkey there. */
  let addingPasskey = false;
  // The link is read once, from the hash the page held at load.
  const link = place.pathname === "/sandbox" ? readSandboxLink(place.hash, deps.ownHost) : null;

  /** They have no place in the organization, so every path says that and nothing else. */
  let placeless = false;

  /** Counts the screens opened: work for an older one changes nothing. */
  let generation = 0;
  let stopped = false;
  /** A screen's Sign out: the person's ask while the screen is the one open. */
  const signOutOf = (mine: number) => () => (live(mine) ? leave() : undefined);
  /** The screen open: its flow, its Loading while it waits, its drawing once drawn, and how a look saved draws it again. */
  let shown: { flow: Flow; loading?: Drawing; drawing?: Drawing; screen?: string; lookChanged?: () => void } | undefined;
  /** A visit of the welcome, while it has the host. */
  let picking: { stop(): void } | undefined;
  const live = (mine: number) => !stopped && mine === generation;
  /** The person's look as last answered: read before the first screen is drawn. */
  let person: PersonLook | undefined;

  const clear = () => {
    picking?.stop();
    picking = undefined;
    shown?.flow.dispose?.();
    shown?.loading?.destroy();
    shown?.drawing?.destroy();
    shown = undefined;
  };

  /** The light or dark the person saw last: the last view's, else their look's. */
  const lastMode = () => seen?.mode ?? person?.effective.mode;
  /** The view in the brand, look and colours the person saw last, in the light or dark they saw last. */
  const asSeen = (view: View): View => {
    const mode = lastMode();
    const like = seen ? { ...view, brand: seen.brand, look: seen.look, colours: seen.colours } : view;
    return mode ? { ...like, mode } : like;
  };
  /**
   * The names of the looks, for Your look: deps.lookNames, else a
   * reader of this signed-in part's own, which fetches them when first asked
   * and keeps them, fetching again only after a read that gave none.
   */
  const lookNames = deps.lookNames ?? httpLookNames("");

  const restored = (e: PageTransitionEvent) => {
    if (e.persisted) shown?.flow.reset();
  };

  const stop = () => {
    stopped = true;
    token = undefined;
    generation++;
    window.removeEventListener("pageshow", restored);
    clear();
  };

  /**
   * Sets the browser's entry to the person's look, with a kit of kits, those
   * the welcome's document lists; a browser that keeps nothing changes
   * nothing.
   */
  const keepLook = (p: PersonLook, kits: readonly string[]) => {
    const kit = listedKit(p, kits);
    if (kit === undefined) return;
    try {
      deps.keep?.write(personEntry(p, deps.clock.now(), kit));
    } catch (e) {
      reportError(e);
    }
  };

  /** The welcome's three loads, as a first visit makes them: the module, the stylesheet and the document, within the same wait. */
  const loadExamples = async (): Promise<Loaded | null> => (deps.welcome ? loadWelcome(deps.welcome, deps.clock) : null);

  /** The kits the welcome's document lists, read as it is for the welcome; undefined when it cannot be read. */
  let publicKits: readonly string[] | undefined;
  const listedKits = async () => publicKits ??= deps.welcome ? kitsIn(await deps.welcome.document()) : undefined;

  // A direct edit returns the effective personal choice. Account edits
  // require a fresh read, since personal overrides still take precedence.
  let edits = 0;
  const remember = async (choice?: PersonLook) => {
    if (stopped || !deps.keep) return;
    const edit = ++edits;
    if (!choice) {
      const accountId = await accountOf();
      if (!accountId || stopped || edit !== edits) return;
      choice = personLookOf(await reader.call("interfaceLookRead", { accountId }));
    }
    const kits = publicKits ?? await listedKits();
    if (!choice || stopped || edit !== edits) return;
    person = choice;
    if (kits) keepLook(choice, kits);
  };

  /** Puts home's card off. A failure is reported, and changes nothing else. */
  const snooze = async () => {
    const accountId = await accountOf();
    if (accountId === undefined) return;
    const answer = await api.call("interfaceLookSnooze", { accountId });
    person = personLookOf(answer) ?? person;
    if (answer.kind !== "rows" && answer.kind !== "signedOut") reportError(new Error(`the card could not be put off (${answer.kind})`));
  };

  /**
   * Starts a visit of the welcome in the host, from the person's look, in
   * their light or dark, with no opening: a check-in when checkin says so,
   * else the first visit's steps. back is the path it came from. The welcome
   * hands this part its result to save (saveVisit) and waits for the answer
   * before it says so; a save that did not go through gives it that screen's
   * notice, and a refusal is reported. When it ends, the path back is shown
   * again; Not now from home puts home's card off first.
   */
  const pickAgain = (loaded: Loaded, from: PersonLook, back: string, checkin: boolean) => {
    const port = deps.welcome;
    if (stopped || !port) return;
    const mine = ++generation;
    clear();
    const { doc } = loaded;
    const kits = doc.kits.map((k) => k.id);
    const { screen, steps } = screenOf(back);
    const contents = viewFor(deps.way, screen, steps).contents;
    /** The screen's notice of a save of picks: Your look's step look gives them, and home's cards. */
    const notices = contents.steps.find((s) => s.id === (screen === "os/look" ? "look" : "first"))?.notices ?? [];
    const noticeOf = (id: string) => (notices.find((n) => n.id === id) ?? notices.find((n) => n.id === "unsaved"))?.text ?? "";
    let ended = false;
    const goBack = () => {
      if (!live(mine)) return;
      place.replace(back);
      open(back);
    };
    const signedIn: SignedIn = {
      current: knownOf(from, kits),
      back: contents.words?.["back"] ?? "",
      // What applies to a part the visit does not ask, as saveVisit keeps it.
      applied: { look: from.effective.look, kit: listedKit(from, kits) ?? "", density: from.effective.density },
      async save(r: Picked) {
        try {
          const accountId = await accountOf();
          if (accountId === undefined) return noticeOf("server");
          const saved = await saveVisit(api, accountId, from, r);
          if (saved.kind === "signedOut") return undefined;
          if (saved.kind === "saved") {
            if (live(mine)) {
              edits++;
              person = saved.person;
              keepLook(saved.person, kits);
            }
            return undefined;
          }
          if (saved.notice === "unsaved" || saved.notice === "changed") reportError(new Error(`picking: ${saved.reason}`));
          return noticeOf(saved.notice);
        } catch (e) {
          reportError(e);
          return noticeOf("server");
        }
      },
    };
    try {
      picking = loaded.welcome.start(host, {
        doc,
        way: deps.way,
        wearSkin(id) {
          const look = doc.looks.find((l) => l.id === id);
          return look ? wearSkin(look.values) : Promise.resolve();
        },
        dress,
        pieces: piecesCome,
        seed: port.seed(),
        reducedMotion: () => port.reducedMotion(),
        after: (ms, run) => deps.clock.after(ms, run),
        title: pageTitle,
        mode: from.effective.mode,
        ...(checkin ? { later: knownOf(from, kits) } : {}),
        signedIn,
        ...(from.previewRevision ? { validateRequest: suggestionProblem, suggest: appearanceSuggestion(api, accountOf, from.previewRevision, () => live(mine) && !ended) } : {}),
        done(outcome) {
          if (ended || !live(mine)) return;
          ended = true;
          if (outcome.kind === "notNow" && screen === "os/home") void snooze().catch(reportError).then(goBack);
          else goBack();
        },
      });
    } catch (e) {
      reportError(e);
      goBack();
    }
  };

  /** Takes the screen down and shows the signed-out screen, once. */
  const out = () => {
    if (stopped) return;
    stop();
    try {
      signedOut();
    } catch (e) {
      reportError(e);
    }
  };

  /**
   * The session has ended: the signed-out screen at once. The sign-in node
   * is still asked to end it; a failure of that changes nothing.
   */
  const ended = () => {
    if (stopped) return;
    endSession(deps.identity).catch(reportError);
    out();
  };

  /**
   * The instance answers that the person has no place in the organization. A
   * screen that is open already gives way to the page that says so; what they
   * have yet to be told comes first, and the first screen opens by itself.
   */
  const outside = () => {
    if (stopped || placeless) return;
    placeless = true;
    if (generation > 0 && untold === undefined) open(place.pathname);
  };

  /**
   * The person asks to sign out. The signed-out screen comes once the
   * sign-in node says the session is ended; otherwise the notice for why it
   * is not, and the person stays signed in where they were.
   */
  const leave = async (): Promise<"unreachable" | "server" | undefined> => {
    if (stopped) return undefined;
    let answer: Result<null> | undefined;
    try {
      answer = await endSession(deps.identity);
    } catch (e) {
      reportError(e);
    }
    if (stopped) return undefined;
    if (!answer) return "server";
    if (!answer.ok) return answer.failure.kind === "unreachable" ? "unreachable" : "server";
    out();
    return undefined;
  };

  /** The account whose views are read: known once myAccounts has answered. */
  let account: string | undefined;
  const accountOf = async (): Promise<string | undefined> => {
    if (account !== undefined) return account;
    const answer = await reader.call("myAccounts");
    if (answer.kind === "rows") account = accountIdOf(answer.rows);
    return account;
  };

  /**
   * The screen's view as the API reads it, once its look's skin has loaded,
   * failed or been waited for long enough; or undefined when that read fails
   * or gives no view this page can draw.
   */
  const readView = async (screen: string, steps: readonly string[]): Promise<View | undefined> => {
    let json: unknown;
    try {
      const accountId = await accountOf();
      const answer = accountId === undefined ? undefined : await reader.call("interfaceViewRead", { accountId, screen });
      if (answer?.kind === "rows" && answer.rows.length === 1) json = answer.rows[0];
    } catch (e) {
      reportError(e);
    }
    const view = viewIn(deps.way, screen, steps, json);
    if (view?.look.skin) await wearSkin(view.look);
    return view;
  };

  /** The screen a path shows, and its steps. What the person has yet to be told, a step of home, comes before any, and the passkey they ask for there. */
  const screenOf = (path: string) => {
    if (untold !== undefined) {
      const at = addingPasskey ? { screen: "identity/add-passkey", steps: ADD_PASSKEY_STEPS } : { screen: "os/home", steps: TOLD_STEPS };
      return { app: undefined, sandbox: false, screens: false, look: false, ...at };
    }
    if (placeless) return { app: undefined, sandbox: false, screens: false, look: false, screen: "os/home", steps: NO_PLACE_STEPS };
    const app = apps.find((a) => a.path === path);
    const sandbox = path === "/sandbox" && link !== null;
    const screens = path === "/screens";
    const look = path === "/look";
    const screen = app ? app.screen : sandbox ? "os/sandbox" : screens ? "os/screens" : look ? "os/look" : "os/home";
    const steps = app ? GENERATED_STEPS : sandbox ? SANDBOX_STEPS : screens ? SCREENS_STEPS : look ? LOOK_STEPS : HOME_STEPS;
    return { app, sandbox, screens, look, screen, steps };
  };

  /** All rows of a list that comes in pages, or undefined when one could not be read. */
  const wholeList = async (name: string, of: string): Promise<Record<string, unknown>[] | undefined> => {
    const all: Record<string, unknown>[] = [];
    for (let after = "", pages = 0; pages < 100; pages++) {
      const answer = await api.call(name, after ? { after } : {});
      const row = answer.kind === "rows" ? answer.rows[0] : undefined;
      if (!row || !Array.isArray(row[of])) return undefined;
      all.push(...(row[of] as Record<string, unknown>[]));
      if (typeof row["next"] !== "string" || !row["next"]) return all;
      after = row["next"];
    }
    return undefined;
  };
  const textOf = (value: unknown) => (typeof value === "string" ? value : "");
  const people = async (): Promise<TeamMate[] | undefined> =>
    (await wholeList("peopleList", "people"))?.map((one) => ({ id: textOf(one["id"]), name: textOf(one["name"]) || textOf(one["email"]), email: textOf(one["email"]), role: textOf(one["role"]), me: one["me"] === true }));
  const rolesOfTheTeam = async (): Promise<Named[] | undefined> =>
    (await wholeList("teamRoles", "roles"))?.map((one) => ({ id: textOf(one["id"]), name: textOf(one["name"]) }));

  /** Shows Loading of the screen, in the brand, look and light or dark last seen; nothing on it can be pressed. */
  const loadingOf = (screen: string, steps: readonly string[]): Drawing => {
    const loading = asSeen(viewFor(deps.way, screen, steps));
    return show(deps.way, host, loading, still({ step: steps[0]!, busy: true, held: false, values: {} }), {
      mode: loading.mode ?? "auto",
      title: pageTitle,
    });
  };

  /**
   * Shows what the path shows. The flow starts at once. After a moment with
   * no view, Loading is shown in the brand last seen. The screen is drawn
   * once when it opens: with its view when that is read, or with the page's
   * own in the brand last seen when the read fails or runs out of its time;
   * a look saved draws it again (lookChanged).
   */
  const open = (path: string) => {
    const mine = ++generation;
    clear();
    const when = (run: () => void) => () => {
      if (live(mine)) run();
    };
    const goTo = (to: string) =>
      when(() => {
        place.replace(to);
        open(to);
      });
    // A token lasts minutes and a form can stay open for longer: a call that
    // meets a 401 renews once and is sent once more, as the API's calls are.
    const asPerson = async <T>(call: () => Promise<Result<T>>): Promise<Result<T>> => {
      const over = (answer: Result<unknown>) => !answer.ok && answer.failure.kind === "refused" && answer.failure.status === 401;
      let answer = await call();
      if (!over(answer)) return answer;
      const renewed = await renew();
      answer = renewed.ok ? await call() : renewed;
      if (over(answer)) ended();
      return answer;
    };
    const ownership = deps.identity.ownership;
    const ownerCall: Call = (body) => asPerson(() => ownership!(body, token));
    const { passkey, views } = deps;
    if (Object.hasOwn(TEAM_PAGES, path) && deps.identity.oneOwner && passkey && views && untold === undefined && !placeless) {
      const { screen, steps, flow } = TEAM_PAGES[path]!;
      const waited = deps.clock.after(LOADING_DELAY_MS, () => {
        if (live(mine)) shown = { flow: still({ step: "loading", busy: true, held: false, values: {} }), loading: loadingOf("os/home", HOME_STEPS) };
      });
      void Promise.all([views.read(screen), loadTeam(deps.loadTeam)]).catch(reportError).then((loaded) => {
        waited();
        if (!live(mine)) return;
        clear();
        const view = loaded?.[0].ok ? viewIn(deps.way, screen, steps(loaded[1]), loaded[0].value) : undefined;
        if (!loaded || !view) return notCome(host, "This page has not come.", () => open(path));
        const made = flow(loaded[1], { clock: deps.clock, passkey, people, roles: rolesOfTheTeam, ownership: ownerCall }, { open: (to) => goTo(to)(), left: when(ended) });
        shown = { flow: made, screen, drawing: show(deps.way, host, view, made, { title: pageTitle }) };
      });
      return;
    }
    const { app, sandbox, screens, look, screen, steps } = screenOf(path);
    const builtin = viewFor(deps.way, screen, steps);
    if (app && !generated) {
      // The built-in loading and problem steps also work when the network
      // is down. Starting the app afresh reads the current account and view.
      const flow = loadApp(module => {
        if (!live(mine)) return;
        generated = module;
        open(path);
      }, goTo("/"));
      const view = asSeen(builtin);
      shown = { flow, screen, drawing: show(deps.way, host, view, flow, { mode: view.mode ?? "auto", title: pageTitle }) };
      return;
    }
    const options = { clock: deps.clock, words: builtin.contents.words ?? {} };
    /** Counts the reads of a look saved: only the latest draws. */
    let reads = 0;
    /**
     * A look saved: the page's view is read again and, when it can be drawn,
     * the screen is drawn anew with it and the same flow, so what it shows
     * stays, and a step's action or a field's control that had the focus has
     * it again (a radio button's group, its checked one). When the read
     * fails or gives no view this page can draw, or a later save's read has
     * been asked for, the drawing stays as it stands.
     */
    const lookChanged = when(() => {
      const read = ++reads;
      void readView(screen, steps).then((view) => {
        if (!view || !live(mine) || !now.drawing || read !== reads) return;
        const again = focusAgain(host);
        now.drawing.destroy();
        now.drawing = undefined;
        draw(view, true);
        again();
      }).catch(reportError);
    });
    // The previews start in the person's light or dark as last seen, else in the device's.
    const last = lastMode();
    const device = last === "light" || last === "dark" ? last : window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
    /** The welcome's examples for this screen, once loaded; a visit starts from them. */
    let loaded: Loaded | null = null;
    const examples = async (): Promise<Examples | null> => {
      const l = await loadExamples();
      loaded = l;
      return l ? { combination: (p) => combinationOf(l, knownOf(p, l.doc.kits.map((k) => k.id))) } : null;
    };
    /** A visit from the path: home's check-in card runs a check-in; its first card and Your look, the first visit's steps. */
    const pickFrom = (back: string) => (p: PersonLook) =>
      when(() => {
        if (loaded) pickAgain(loaded, p, back, back === "/" && p.card === "checkin");
      })();
    const openOwnership = async (initial:Ownership)=>{
      const screen="identity/ownership";
      const loaded=await Promise.all([deps.views!.read(screen),loadOwnership(deps.loadOwnership)]).catch(()=>undefined);
      if (!live(mine)||!loaded)return;
      const [result,{ownershipFlow,OWNER_SETTINGS}]=loaded;
      const v=viewIn(deps.way,screen,OWNER_SETTINGS,result.ok?result.value:undefined);
      if (!v) return;
      const visit=++generation;
      clear();
      const flow=ownershipFlow(deps.clock,ownerCall,deps.passkey!,initial,()=>{if(live(visit))open("/")});
      shown={flow,screen,drawing:show(deps.way,host,v,flow,{title:pageTitle})};
    };
    /** What the person is told, or the passkey they asked for there; what they came for follows. */
    const tell = (at: string): Flow => {
      const goOn = when(() => {
        untold = undefined;
        keepTold(at, deps.told);
        open(path);
      });
      const { identity, passkey } = deps;
      if (!passkey) return toldFlow(deps.clock, goOn);
      if (!addingPasskey) return toldFlow(deps.clock, goOn, when(() => {
        addingPasskey = true;
        open(path);
      }));
      return addOwnPasskeyFlow({ passkey, clock: deps.clock }, {
        begin: (label) => asPerson(() => identity.registerBegin("Bearer " + token, label)),
        finish: async (challengeId, label, credential) => {
          const kept = await asPerson(() => identity.registerFinish("Bearer " + token, challengeId, label, credential));
          // With a new passkey, what they were told is behind them: a reload does not say it again.
          if (kept.ok) keepTold(at, deps.told);
          return kept;
        },
      }, goOn);
    };
    const flow = untold !== undefined ? tell(untold) : placeless ? noPlaceFlow(deps.clock, signOutOf(mine)) : app && generated ? generated.generatedFlow(generatedRuntime, app, api, { ownHost:deps.ownHost, leave:(address)=>when(()=>deps.leave(address))(), openHome: goTo("/"), signOut: signOutOf(mine) }, {
      ...options, reports:{
        period:()=>localStorage.getItem("memql.interface.period."+app.screen),
        remember:value=>localStorage.setItem("memql.interface.period."+app.screen,value),
        visible:()=>!document.hidden,
        whenVisible(wake) {
          const show = () => { if (!document.hidden) wake(); };
          document.addEventListener("visibilitychange", show);
          return () => document.removeEventListener("visibilitychange", show);
        },
      },
    }) :
      sandbox && link !== null
        ? sandboxFlow(api, link, { leave: (address) => when(() => deps.leave(address))(), openHome: goTo("/"), signOut: signOutOf(mine) }, { clock: deps.clock })
        : screens
          ? screensFlow(api, device, { openHome: goTo("/"), signOut: signOutOf(mine), lookChanged() {
              void remember().catch(reportError);
              lookChanged();
            } }, options)
          : look
            ? lookFlow(
                api,
                lookNames,
                { openHome: goTo("/"), signOut: signOutOf(mine), lookChanged(_field, choice) {
                  void remember(choice).catch(reportError);
                  lookChanged();
                }, ...(deps.welcome ? { pickFromExamples: pickFrom("/look") } : {}) },
                { ...options, ...(deps.welcome ? { examples } : {}) },
              )
            : homeFlow(
                api,
                { ...(ownership && deps.passkey && deps.views ? {readOwnership:()=>ownerCall({action:"home"}),ownership:deps.identity.oneOwner?goTo("/identity/ownership"):openOwnership}:{}),
                  openApp: goTo(apps[0]!.path), openScreens: goTo("/screens"), openLook: goTo("/look"), signOut: signOutOf(mine), ...(deps.welcome ? { startPicking: pickFrom("/") } : {}) },
                { ...options, oneOwner: deps.identity.oneOwner, ...(deps.welcome ? { examples } : {}) },
              );
    const now: { flow: Flow; loading?: Drawing; drawing?: Drawing; screen?: string; lookChanged?: () => void } = { flow, screen, lookChanged };
    shown = now;
    /** Draws the screen with its flow, once; Loading is taken down first. keepFocus leaves the focus where it is. */
    function draw(view: View, keepFocus = false) {
      if (!live(mine) || now.drawing) return;
      waited();
      ranOut();
      now.loading?.destroy();
      now.loading = undefined;
      now.drawing = show(deps.way, host, view, flow, { mode: view.mode ?? "auto", keepFocus, title: pageTitle });
      seen = view;
    }
    // Loading is not the flow's drawing: it shows the screen's first step,
    // whatever step the flow has reached, and nothing on it can be pressed.
    const waited = deps.clock.after(LOADING_DELAY_MS, () => {
      if (!live(mine) || now.drawing || now.loading) return;
      now.loading = loadingOf(screen, steps);
    });
    const ranOut = deps.clock.after(VIEW_TIMEOUT_MS, () => draw(asSeen(builtin)));
    readView(screen, steps)
      .then((view) => draw(view ?? asSeen(builtin)))
      .catch(reportError);
  };

  /**
   * The person's look after sign-in (settleLook), kept in step with the
   * browser's entry with the kits the welcome's document lists; undefined
   * when the account could not be read. The tab's mark is taken off first,
   * before anything waits, and settleLook is told what it was; a sign-in
   * that has stopped saves nothing more and writes no entry.
   */
  const settle = async (): Promise<Settled | undefined> => {
    const own = deps.keep;
    const marked = takeMark(own);
    const keep: EntryKeep | undefined = own && { read: () => own.read(), write: (text) => own.write(text), marked: () => marked, unmark: () => {} };
    try {
      const accountId = await accountOf();
      if (accountId !== undefined) return await settleLook(api, accountId, keep, () => deps.clock.now(), listedKits, () => !stopped && edits === 0);
      if (keep && !stopped) reportError(new Error("after sign-in: the person's account could not be read"));
    } catch (e) {
      reportError(e);
    }
    return undefined;
  };

  /**
   * Picks saved after the first screen was drawn: the screen is drawn again
   * in the look saved, as a change of look draws it, and home and Your look
   * read again what they show, so home's card and Your look's values follow.
   */
  const lookSaved = () => {
    if (stopped || !shown?.lookChanged) return;
    shown.lookChanged();
    if (shown.screen === "os/home" || shown.screen === "os/look") shown.flow.reset();
  };

  /**
   * Right after sign-in: the person's look is read and kept in step with the
   * browser's entry (settle), so the first screen is read and drawn in the
   * look as saved, and in the person's light or dark. While it runs, after a
   * moment, Loading is shown. The first screen waits for it VIEW_TIMEOUT_MS
   * at most, and opens then while it goes on behind; if it then saves picks,
   * lookSaved. Nothing in it stops the first screen.
   */
  const begin = async () => {
    const mine = generation;
    const { screen, steps } = screenOf(place.pathname);
    const waiting = deps.clock.after(LOADING_DELAY_MS, () => {
      if (live(mine) && !shown) shown = { flow: still({ step: steps[0]!, busy: true, held: false, values: {} }), loading: loadingOf(screen, steps) };
    });
    const settling = settle();
    let limit = () => {};
    const late = new Promise<"late">((resolve) => (limit = deps.clock.after(VIEW_TIMEOUT_MS, () => resolve("late"))));
    const first = await Promise.race([settling, late]);
    limit();
    waiting();
    if (first !== "late") person = first?.person ?? person;
    if (live(mine)) open(place.pathname);
    if (first !== "late") return;
    const settled = await settling;
    if (stopped || !settled || edits) return;
    if (settled.saved) {
      person = settled.person ?? person;
      lookSaved();
    } else person ??= settled.person;
  };

  window.addEventListener("pageshow", restored);
  void begin();
  return { stop };
}

/**
 * What has the focus in the host's own drawing, as a way to give it the
 * focus again once the drawing is made anew: a step's action by its id, a
 * field's control by its name (a radio button's group, its checked one).
 */
function focusAgain(host: HTMLElement): () => void {
  const active = document.activeElement;
  if (!(active instanceof HTMLElement) || !host.contains(active) || active.closest(".mi") !== host) return () => {};
  const own = (selector: string) => [...host.querySelectorAll<HTMLElement>(selector)].filter((e) => e.closest(".mi") === host);
  const action = active.dataset.action;
  if (action) return () => own("[data-action]").find((e) => e.dataset.action === action)?.focus();
  if (active instanceof HTMLSelectElement || active instanceof HTMLInputElement || active instanceof HTMLTextAreaElement) {
    const name = CSS.escape(active.name);
    return () => (own(`input[name="${name}"]:checked`)[0] ?? own(`[name="${name}"]`)[0])?.focus();
  }
  return () => {};
}
