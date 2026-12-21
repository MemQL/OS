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
// which this part saves. The access token is kept here, in memory only, while
// the person is signed in.
import type { ApiOutcome, ApiPort, Clock, IdentityPort, Result, Session } from "./ports";
import { formProblems,suggestionProblem } from "./flow/forms";
import {fallbackArrangement, type View} from "./view";
import type { Drawing, WayToDraw } from "./draw/way";
import { appearanceSuggestion } from "./appearance";
import type { SignedIn } from "./welcome/main";
import type { Result as Picked } from "./welcome/rules";
import { VIEW_TIMEOUT_MS } from "./http/views";
import { makeFlow,show, type Flow } from "./flow/flow";
import apps from "memql:routes";
import { GENERATED_STEPS, generatedLoader, generatedRuntime, type LoadGenerated } from "./flow/load-generated";
import type { OwnerPort } from "./flow/owner-settings";
import type { Trail, LoadBundle } from "./flow/navigation";
import { HOME_STEPS, accountIdOf, homeFlow } from "./flow/home";
import { SANDBOX_STEPS, readSandboxLink, sandboxFlow } from "./flow/sandbox";
import { SCREENS_STEPS, screensFlow } from "./flow/screens";
import { LOOK_STEPS, lookFlow, type Examples, type LookName } from "./flow/look";
import { httpLookNames, kitsIn } from "./http/looks";
import { signOut as endSession } from "./flow/session";
import { wearSkin } from "./draw/plain/skin";
import { dress } from "./draw/plain/tokens";
import { loadWelcome, type Loaded, type WelcomePort } from "./firstvisit";
import { combinationOf, knownOf, listedKit, personEntry, personLookOf, saveVisit, settleLook, takeMark, type EntryKeep, type PersonLook, type Settled } from "./ownlook";
import { loadOwnership, LOADING_DELAY_MS, pageTitle, piecesCome, still, viewFor, viewIn, type ShellPlace } from "./shell";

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
  /** The welcome's loads, for picking from its examples on Your look and home; without it, neither offers them. */
  welcome?: WelcomePort;
  /** The generated app module, loaded on demand from this same origin. */
  loadGenerated?: LoadGenerated;
  /** The workspace's later bundles, loaded on demand from this same origin. */
  loadBundle?: LoadBundle;
  loadWorkspace?:(address:string)=>Promise<typeof import("./flow/navigation")>;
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
  let workspace:typeof import("./flow/navigation")|undefined;
  let attempts=0;
  const getWorkspace=async()=>{
    const path="/workspace.js"+(attempts?"?retry="+attempts:"");
    attempts++;
    try{
      const module=await (deps.loadWorkspace?.(path)??(attempts===1?import("./flow/navigation"):import(path)));
      if(typeof module?.Visit==="function"&&typeof module?.homeNavigation==="function")return module as typeof import("./flow/navigation");
    }catch{}
    return undefined;
  };
  let visit:import("./flow/preferences").Visit|undefined;
  let token: string | undefined = session.accessToken;
  /** Once stopped, nothing asks the sign-in node to renew. */
  const renew = async (): Promise<Result<Session>> => {
    if (stopped) return { ok: false, failure: { kind: "unreachable" } };
    const renewed = await deps.identity.refresh();
    if (stopped) return { ok: false, failure: { kind: "unreachable" } };
    if (renewed.ok) token = renewed.value.accessToken;
    return renewed;
  };
  /** The API, where an answer that the session has ended ends it here at once. */
  const ending = (port: ApiPort): ApiPort => {
    const seenEnd = (o: ApiOutcome) => {
      if (o.kind === "signedOut") ended();
      return o;
    };
    return {
      changes: port.changes?.bind(port),
      changeSelf: port.changeSelf && ((op,values,signal)=>port.changeSelf!(op,values,signal).then(seenEnd)),
      call: (name, args, signal) => port.call(name, args, signal).then(seenEnd),
      query: (name, args, signal, cursor) => port.query(name, args, signal, cursor).then(seenEnd),
    };
  };
  const api = ending(deps.api(() => token, renew));
  const loadApp = generatedLoader(deps.clock, deps.loadGenerated);
  let generated: typeof import("./flow/generated") | undefined;
  /** The view of a screen is read within the time a view before sign-in is. */
  const reader = ending(deps.api(() => token, renew, VIEW_TIMEOUT_MS));
  // The link is read once, from the hash the page held at load.
  const link = place.pathname === "/sandbox" ? readSandboxLink(place.hash, deps.ownHost) : null;

  /** Counts the screens opened: work for an older one changes nothing. */
  let generation = 0;
  let stopped = false;
  /** A screen's Sign out: the person's ask while the screen is the one open. */
  const signOutOf = (mine: number) => () => (live(mine) ? leave(mine) : undefined);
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
    const density=seen?.density??person?.effective.density??view.density;
    const like = seen ? { ...view, density, brand: seen.brand, look: seen.look, colours: seen.colours } : {...view,density};
    return mode ? { ...like, mode } : like;
  };
  /**
   * The names of the looks, for Your look: deps.lookNames, else a
   * reader of this signed-in part's own, which fetches them when first asked
   * and keeps them, fetching again only after a read that gave none.
   */
  const lookNames = deps.lookNames ?? httpLookNames("");

  // The initial signed-in Home owns reminder presentation. App discovery,
  // Back and settings inspection never acknowledge a reminder.
  let landing = true;
  const owners: OwnerPort | undefined = deps.identity.ownership && deps.passkey ? {
    call: body => deps.identity.ownership!(body, token),
    async approve(call, request, signal) {
      const ceremony = await loadOwnership();
      if (!signal.aborted) return ceremony.confirm(call, deps.passkey!, request, signal);
    },
  } : undefined;
  let resumeHome = false;
  const hide = (e: PageTransitionEvent) => {
    visit?.reset();
    if (!e.persisted) return;
    returning = undefined;
    if (shown?.screen === "os/home") {
      resumeHome = true;
      generation++;
      clear();
    }
  };
  const restored = (e: PageTransitionEvent) => {
    if (!e.persisted) return;
    if (resumeHome || shown?.screen === "os/home") {
      resumeHome = false;
      returning = undefined;
      account = undefined;
      open(place.pathname);
    } else shown?.flow.reset();
  };

  let returning:Trail|undefined;
  const resumeNavigation=(event:PopStateEvent)=>{
    const saved=returning;
    returning=undefined;
    if (stopped) return;
    if(!saved || event.state?.visit!==saved.token || !Number.isInteger(event.state.at) || !saved.entries[event.state.at]){
      // Back or Forward from another screen to Home or a workspace address opens it.
      if (shown?.screen !== "os/home" && /^\/(apps(\/|$)|$)/.test(place.pathname)) {
        account = undefined;
        open(place.pathname);
      }
      return;
    }
    account=undefined;
    open("/",{...saved,index:event.state.at});
  };

  const stop = () => {
    stopped = true;
    visit?.reset();
    token = undefined;
    generation++;
    window.removeEventListener("pageshow", restored);
    window.removeEventListener("pagehide", hide);
    window.removeEventListener("popstate",resumeNavigation);
    returning=undefined;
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
   * Asks the sign-in node to end the session. The signed-out screen comes
   * once it says the session is ended; otherwise the notice for why it is
   * not, and the person stays signed in where they were.
   */
  const end = async (): Promise<"unreachable" | "server" | undefined> => {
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

  /**
   * The outcome of the sign-out the person asked for, from the ask until a
   * screen has told it. It is kept here, not by the screen that asked: that
   * screen may be taken down while the call is out, as the workspace is when
   * it is drawn anew, and the page drawn in its place tells it instead.
   */
  let signingOut: ReturnType<typeof end> | undefined;

  /**
   * The person asks, on the screen of mine, to sign out. Once answered, the
   * screen of mine tells the outcome when it is still the one open; else the
   * outcome is kept for the workspace drawn in its place (following).
   */
  const leave = (mine: number) => {
    const now = end();
    const answered = () => {
      if (signingOut === now && live(mine)) signingOut = undefined;
    };
    signingOut = now;
    void now.then(answered, answered);
    return now;
  };

  /**
   * For the workspace the screen of mine draws: the outcome of a sign-out
   * not yet told, which it tells. It is no longer kept once handed to the
   * screen still open.
   */
  const following = (mine: number) => () => {
    const now = signingOut;
    return now?.then((notice) => {
      if (signingOut === now && live(mine)) signingOut = undefined;
      return notice;
    });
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

  /** The screen a path shows, and its steps. */
  const screenOf = (path: string) => {
    const app = apps.find((a) => a.path === path);
    const sandbox = path === "/sandbox" && link !== null;
    const screens = path === "/screens";
    const look = path === "/look";
    const screen = app ? app.screen : sandbox ? "os/sandbox" : screens ? "os/screens" : look ? "os/look" : "os/home";
    const steps = app ? GENERATED_STEPS : sandbox ? SANDBOX_STEPS : screens ? SCREENS_STEPS : look ? LOOK_STEPS : HOME_STEPS;
    return { app, sandbox, screens, look, screen, steps };
  };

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
  const open = (path: string, trail?:Trail) => {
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
    const { app, sandbox, screens, look, screen, steps } = screenOf(path);
    const builtin = viewFor(deps.way, screen, steps);
    // A failed optional module must not silently hide the directory or
    // ownership settings. The built-in recovery step still allows sign-out.
    if(screen==="os/home"&&!workspace){
      const flow=makeFlow(deps.clock,"problem",["loading"],async(core,does)=>{
        if(does==="signOut")return core.leave(signOutOf(mine),"problem");
        if(does!=="load")return;
        await core.run(async run=>{
          core.go("loading");
          let cancel=()=>{};
          const late=new Promise<undefined>(finish=>{cancel=deps.clock.after(VIEW_TIMEOUT_MS,()=>finish(undefined))});
          const ready=await Promise.race([late,getWorkspace()]).finally(cancel);
          if(!live(mine)||!run.live())return;
          if(!ready)return core.go("problem",{id:"unreachable"});
          workspace=ready;
          visit=new ready.Visit();
          open(path);
        });
      });
      const view=asSeen(builtin);
      shown={flow,screen,drawing:show(deps.way,host,view,flow,{mode:view.mode,title:pageTitle})};
      return;
    }
    if (app && !generated) {
      // The built-in loading and problem steps also work when the network
      // is down. Starting the app afresh reads the current account and view.
      const flow = loadApp(async module => {
        await visit?.prepare(reader,()=>live(mine));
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
     * been asked for, or the drawing is held (a sign-out it asked for is out,
     * or it tells that one failed), the drawing stays as it stands.
     */
    const lookChanged = when(() => {
      const read = ++reads;
      void readView(screen, steps).then((view) => {
        if (!view || !live(mine) || !now.drawing || now.drawing.held?.() || read !== reads) return;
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
    // A browser return to a nested page must not activate Home's prompts.
    const flow = trail?.index ? still({ step: "loading", busy: true, held: false, values: {} }) :
      app && generated ? generated.generatedFlow(generatedRuntime, app, api, { ownHost:deps.ownHost, leave:(address)=>when(()=>deps.leave(address))(), openHome: goTo("/"), signOut: signOutOf(mine) }, {
      ...options, reports:visit?.reports(app.screen),pilot:visit?.pilot,
    }) :
      sandbox && link !== null
        ? sandboxFlow(api, link, { leave: (address) => when(() => deps.leave(address))(), openHome: goTo("/"), signOut: signOutOf(mine) }, { clock: deps.clock })
        : screens
          ? screensFlow(api, device, { openHome: goTo("/"), signOut: signOutOf(mine), lookChanged() {
              void remember().catch(reportError);
              lookChanged();
            } }, { ...options, workspace: (p) => workspace?.previewed(p) })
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
                { profile:value=>{if(live(mine))visit?.profile(value)}, ...(owners && workspace ? {
                  readOwnership:async()=>{
                    const first=landing;
                    landing=false;
                    const v=await owners.call({action:"settings"});
                    if(v && !first) return {...v,deferred:true,reminder:owners.requested && owners.reminder};
                    return v;
                  },
                  ownership:(v)=>{ if(live(mine)){ owners.requested=true;owners.reminder=v.reminder;owners.open?.(); } }
                }:{}),
                  openApp: goTo(apps[0]!.path), openScreens: goTo("/screens"), openLook: goTo("/look"), signOut: signOutOf(mine), ...(deps.welcome ? { startPicking: pickFrom("/") } : {}) },
                { ...options, ...(deps.welcome ? { examples } : {}) },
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
      const options = { mode: view.mode ?? "auto", keepFocus, title: pageTitle };
      now.drawing = screen === "os/home" && workspace && visit ? workspace.homeNavigation({show,fallbackArrangement,formProblems,visit,signOut:signOutOf(mine),following:following(mine)},deps.way,host,view,flow,reader,options,
        (resume, here) => {
          if (!live(mine)) return;
          account = undefined;
          // A reset may follow an account switch or a revoked grant. Drop the
          // previous scope even if the next view falls back to the built-in one.
          if (!resume) {
            visit?.reset();
            edits++;
            seen = person = returning = undefined;
          }
          // With here, the address shown is opened anew and checked again.
          open(here ? place.pathname : "/", resume);
        },
        new Map<string,{inventory:string;open:()=>void}>(apps.map(a => [a.screen.split("/")[0]!, { inventory: a.inventory, open: goTo(a.path) }]))
          .set("/look",{inventory:"",open:goTo("/look")}).set("/screens",{inventory:"",open:goTo("/screens")}),
        saved=>{returning=saved},trail,deps.loadBundle,owners,
        // A workspace address opens its own screen.
        !trail && /^\/apps(\/|$)/.test(path) ? place : undefined) :
        show(deps.way, host, view, flow, options);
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
   * read again what they show, so home's card and Your look's values follow;
   * unless the drawing is held, when nothing changes.
   */
  const lookSaved = () => {
    if (stopped || !shown?.lookChanged || shown.drawing?.held?.()) return;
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
    const loading = getWorkspace();
    let limit = () => {};
    const late = new Promise<"late">((resolve) => (limit = deps.clock.after(VIEW_TIMEOUT_MS, () => resolve("late"))));
    const [first, module] = await Promise.all([Promise.race([settling, late]),Promise.race([loading,late])]);
    if(live(mine)&&module&&module!=="late"){
      workspace=module;
      visit=new module.Visit();
    }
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
  window.addEventListener("pagehide", hide);
  window.addEventListener("popstate",resumeNavigation);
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
