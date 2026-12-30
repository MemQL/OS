// The page's shell: it shows the screen the address names, keeps the session
// in memory, and hands a signed-in person to the page with the way to the
// signed-out screen. A first visit to / with no session opens with the
// welcome, when the page was given the welcome's port.
// It writes no cookie, and nothing to the browser's storage but the welcome's
// one entry and its tab mark, through that port. Every screen it draws names
// its step and its brand in the page's title.
import type { Ports, Session, SetupCall } from "./ports";
import type { FlowState } from "./state";
import { fallbackArrangement, parseView, type Action, type View } from "./view";
import type { Drawing, Mode, WayToDraw } from "./draw/way";
import type { ViewPort, Wear } from "./http/views";
import { callEnd, makeFlow, show, type Flow } from "./flow/flow";
import { EMAIL_STEPS, SIGN_IN_STEPS, signInFlow } from "./flow/signin";
import { LINK_PASSKEY_STEPS, addPasskeyFlow } from "./flow/addpasskey";
import { resume } from "./flow/session";
import { wearSkin } from "./draw/plain/skin";
import { dress } from "./draw/plain/tokens";
import { loadPieces } from "./draw/plain/pieces";
import { doneEntry, loadWelcome, readEntry, skippedEntry, type Kept, type WelcomePort } from "./firstvisit";
import apps from "./builtin/apps.json";
import builtinViews from "./builtin/views.json";

/** Where the page is. replace changes the address without loading. */
export interface ShellPlace {
  pathname: string;
  hash: string;
  replace(path: string): void;
}

export interface ShellPorts extends Ports {
  views: ViewPort;
  way: WayToDraw;
  /** What the welcome needs of the browser. Without it there is no welcome, and nothing is kept. */
  welcome?: WelcomePort;
  /** The module of the pages about the owners, loaded on demand from this same origin. */
  loadOwnership?: LoadOwnership;
  loadTeam?: LoadTeam;
  /** Leaves for the sign-in node's page on which a person removes a passkey. */
  openPasskeys?(): void;
}

/**
 * Where the shell hands over, with the place: the path the person came to,
 * and the hash it held at load, which it gives once; and the view it read
 * before sign-in, whose brand, look and colours the person saw last, when it
 * has read one. From signedIn on, the host is the page's, until signedOut,
 * which shows the signed-out screen once the session has ended.
 */
export interface ShellEnds {
  signedIn(session: Session, signedOut: () => void, place: ShellPlace, seen?: View): void;
}

/** How long resume may take before the shell shows that it is loading, in milliseconds. */
export const LOADING_DELAY_MS = 1000;

/** The views built into the page, by screen name, for when one cannot be read. */
const BUILTIN = builtinViews as Record<string, unknown>;

/** By screen, the text of a notice or a word, by its id. */
export type Says = Record<string, Record<string, string>>;
let says: Says | undefined;
let people: boolean | undefined;
/** Has the built-in views say this instance's own words, as the views that it answers do, and home lead to MemQL OS's page about the people. */
export function sayAsHere(here?: Says, leads?: boolean): void {
  says = here;
  people = leads;
}

/** The built-in view of a screen, in this instance's words. */
function builtinOf(screen: string): unknown {
  const here = says?.[screen];
  return here ? JSON.parse(JSON.stringify(BUILTIN[screen]), (id, v) => (typeof v === "string" ? here[id] ?? v : v?.text && here[v.id] ? { ...v, text: here[v.id] } : v)) : BUILTIN[screen];
}

/** Sets the page's title. */
export function pageTitle(text: string): void {
  document.title = text;
}

/**
 * What the welcome is handed to ask for the pieces' bundle: the plain way's
 * own loader, settled either way. A load that failed is tried again by the
 * screen that draws a piece.
 */
export const piecesCome = (): Promise<void> => loadPieces().then(() => {}, () => {});

type OwnershipModule = typeof import("./flow/ownership");
export type LoadOwnership = (address: string) => Promise<OwnershipModule>;
/** The pages about who has the instance where one person owns it. */
export type TeamModule = typeof import("./flow/team");
export type LoadTeam = (address: string) => Promise<TeamModule>;

/** The loads of each module that failed. A browser keeps a failed import, so the next one asks at a fresh address. */
const failures: Record<string, number> = {};

function loadModule<M>(address: string, load: (address: string) => Promise<M>): Promise<M> {
  const failed = failures[address] ?? 0;
  return load(failed ? `${address}?retry=${failed}` : address).catch((e: unknown) => {
    failures[address] = failed + 1;
    throw e;
  });
}

/** The pages about the owners are loaded only when a person needs them. */
export const loadOwnership = (load: LoadOwnership = (address) => import(address)): Promise<OwnershipModule> => loadModule("/ownership.js", load);
export const loadTeam = (load: LoadTeam = (address) => import(address)): Promise<TeamModule> => loadModule("/team.js", load);

/** Says in the host that a page has not come, beside a way to try again. */
export function notCome(host: HTMLElement, words: string, retry: () => void): void {
  const again = document.createElement("button");
  again.textContent = "Try again";
  again.onclick = () => {
    again.disabled = true;
    retry();
  };
  host.replaceChildren(words + " ", again);
}

/**
 * The view with an arrangement the way to draw can draw: its own, or the built-in one. Where
 * MemQL OS has the page about the people, home leads there in the place of the deployables, which
 * it has as well: a step has room for five actions.
 */
function drawable(way: WayToDraw, view: View): View {
  if (people) view = withActions(view, (all) => all.map((a) => (a.does === "openApp" ? { ...a, id: "people", label: "People", does: "openPeople" } : a)));
  const a = view.arrangement;
  const can =
    way.frames.includes(a.frame) &&
    Object.values(a.regions).every((roles) => (roles ?? []).every((r) => way.roles.includes(r)));
  return can ? view : { ...view, arrangement: fallbackArrangement(view.contents) };
}

/**
 * The screen's view in json, or the built-in one when there is none, it
 * cannot be read, it is another screen's, or it lacks a step the screen's
 * flow goes to; with an arrangement the way can draw.
 */
export function viewFor(way: WayToDraw, screen: string, steps: readonly string[], json?: unknown): View {
  return viewIn(way, screen, steps, json) ?? drawable(way, parseView(builtinOf(screen)).view);
}

/**
 * The screen's view in json, with an arrangement the way can draw; undefined
 * when there is none, it cannot be read, it is another screen's, or it lacks
 * a step the screen's flow goes to.
 */
export function viewIn(way: WayToDraw, screen: string, steps: readonly string[], json?: unknown): View | undefined {
  let view: View | undefined;
  try {
    view = json === undefined ? undefined : parseView(json).view;
  } catch {
    return undefined;
  }
  const ids = view?.contents.steps.map((s) => s.id) ?? [];
  if (!view || view.screen !== screen || !steps.every((s) => ids.includes(s))) return undefined;
  return drawable(way, view);
}

/** The steps of identity/signed-out. */
const SIGNED_OUT_STEPS: readonly string[] = ["start"];

/** The states in which Identity says that this instance has no owner yet. */
const NO_OWNER: readonly string[] = ["locked", "details", "sent", "verified", "finishing", "expired"];

/**
 * The page's order, decided in this one place once resume has answered, for
 * every path but those the shell's routes take whatever the session (the
 * add-passkey link, an owner's link and the signed-out screen). An instance
 * with no owner yet shows its setup in place of the last two columns:
 *
 * | The browser    | has a session        | no session, an entry          | no session, no entry |
 * |----------------|----------------------|-------------------------------|----------------------|
 * | /              | home (after 1)       | sign-in in the entry's look   | the welcome          |
 * | any other path | as today             | as today, in the entry's look | as today             |
 *
 * (1) The signed-in part reads the person's look and keeps the browser's
 * entry in step with it before it draws home (signedin.ts, ownlook.ts).
 * "As today": with a session, the signed-in part shows what the path shows;
 * with none, sign-in, after which it does. "In the entry's look": every
 * screen before sign-in is read wearing what a finished welcome picked
 * (wearFor). The welcome opens only the page's first screen, on /, and only
 * when the page has the welcome's port; otherwise that cell is sign-in.
 */
export function firstShown(o: { first: boolean; session: boolean; entry: Kept["state"]; welcome: boolean }): "signedIn" | "signIn" | "welcome" {
  if (o.session) return "signedIn";
  return o.first && o.entry === "none" && o.welcome ? "welcome" : "signIn";
}

/** The view with the actions of each step as change makes them. */
function withActions(view: View, change: (all: Action[]) => Action[]): View {
  const steps = view.contents.steps.map((step) => ({ ...step, actions: step.actions && change(step.actions) }));
  return { ...view, contents: { ...view.contents, steps } };
}

/** The view with only the actions that keep keeps. */
const offering = (view: View, keep: (does: string) => boolean): View => withActions(view, (all) => all.filter((a) => keep(a.does)));

/** A flow that stays at the state: a screen with nothing to do. */
export function still(state: FlowState): Flow {
  return { state: () => state, act: async () => {}, watch: () => () => {}, reset: () => {} };
}

/**
 * Shows the screen for the place in the host, drawn the way the ports name.
 * stop() takes the screen down and makes anything still running change
 * nothing.
 */
export function startShell(host: HTMLElement, place: ShellPlace, ports: ShellPorts, ends: ShellEnds): { stop(): void } {
  /** Counts the screens opened: work for an older one changes nothing. */
  let generation = 0;
  let stopped = false;
  let shown: { flow: Flow; drawing: Drawing } | undefined;
  /** The welcome, while it has the host. */
  let welcome: { stop(): void } | undefined;

  // A session or another tab can update the browser's choice while the
  // shell is idle. Read it on each entry, never while someone is typing.
  let kept: Kept = { state: "skipped" };
  /** The welcome opens the page only: a screen reached later, by signing out or from a link, is never it. */
  let opening = true;

  const live = (mine: number) => !stopped && mine === generation;

  const clear = () => {
    welcome?.stop();
    welcome = undefined;
    shown?.drawing.destroy();
    shown = undefined;
  };

  /** The mode the screens before sign-in are drawn in: the entry's, or as the system says. */
  const mode = (): Mode => (kept.state === "done" ? kept.mode : "auto");

  /** What the entry asks a screen before sign-in to wear, the way for sign-in only; undefined with no finished welcome. */
  const wearFor = (screen: string): Wear | undefined => {
    if (kept.state !== "done") return undefined;
    const wear: Wear = { look: kept.look, kit: kept.kit, density: kept.density };
    if ((screen === "identity/sign-in" || screen === "identity/email-sign-in") && kept.way !== undefined) wear.way = kept.way;
    return wear;
  };

  const mount = (view: View, flow: Flow) => {
    clear();
    shown = { flow, drawing: show(ports.way, host, view, flow, { mode: mode(), title: pageTitle }) };
  };

  /**
   * The screen's view as read, in what the welcome's entry says when a
   * welcome was finished, or the built-in one when the read fails or what it
   * gives cannot be drawn; once its look's skin has loaded, failed or been
   * waited for long enough, when it has one.
   */
  const viewOf = async (screen: string, steps: readonly string[]): Promise<View> => {
    let json: unknown;
    try {
      const wear = wearFor(screen);
      const answer = await (wear ? ports.views.read(screen, wear) : ports.views.read(screen));
      if (answer.ok) json = answer.value;
    } catch {
      json = undefined;
    }
    const view = viewFor(ports.way, screen, steps, json);
    if (view.look.skin) await wearSkin(view.look);
    return view;
  };

  /**
   * The built-in view of home at its step loading, in the brand, look and
   * colours of the view given, when there is one.
   */
  const loadingView = (like?: View): View => {
    const home = viewFor(ports.way, "os/home", ["loading"]);
    return like ? { ...home, brand: like.brand, look: like.look, colours: like.colours } : home;
  };

  /** Shows the signed-out screen: the session has ended. */
  const leave = () => {
    if (stopped) return;
    place.replace("/signed-out");
    void open("/signed-out");
  };

  /** Hands the session to the page, whose the host is from then on. */
  const enter = (session: Session, seen?: View) => {
    clear();
    ends.signedIn(session, leave, place, seen);
  };

  /** Goes to / and shows what it shows. */
  const home = () => {
    place.replace("/");
    void open("/");
  };

  /**
   * Shows a page about the owners once its code and its view have come. When
   * one has not, the words say so beside a way to try again, which keeps what
   * the link held: it has left the address by then.
   */
  const ownerPage = async <M>(mine: number, screen: string, words: string, load: () => Promise<M>, steps: (m: M) => readonly string[], flow: (m: M) => Flow): Promise<void> => {
    const loaded = await Promise.all([load(), ports.views.read(screen)]).catch(reportError);
    if (!live(mine)) return;
    const view = loaded?.[1].ok ? viewIn(ports.way, screen, steps(loaded[0]), loaded[1].value) : undefined;
    if (loaded && view) return mount(view, flow(loaded[0]));
    clear();
    notCome(host, words, () => void ownerPage(mine, screen, words, load, steps, flow).catch(reportError));
  };
  const ofOwners = () => loadOwnership(ports.loadOwnership);
  const ofTeam = () => loadTeam(ports.loadTeam);

  /** Shows the setup of the first owner at the state Identity names, with what the link holds. */
  const settingUp = (mine: number, setup: SetupCall, state: string, link = new URLSearchParams()) => {
    const invite = link.get("invite") ?? "";
    const proof = link.get("verify") ?? "";
    let first = state === "claimed" || NO_OWNER.includes(state) ? state : "error";
    if (first === "locked" && invite) first = "invite";
    if (proof && !["claimed", "finishing", "verified", "error"].includes(first)) first = first === "sent" ? "verify" : "expired";
    return ownerPage(mine, "identity/first-owner", "Setup unavailable. Reload this page to try again.", ofOwners, (m) => m.OWNER_STEPS,
      (m) => m.firstOwnerFlow(ports, setup, first, first === "invite" ? invite : proof, home));
  };

  /** What each address shows, by path. Any other path shows what / shows. */
  const ROUTES: Record<string, (mine: number) => Promise<void>> = {
    /** Where the emails and the installer send an owner: an invitation to accept, or the setup of the first owner. */
    async "/identity/setup"(mine) {
      const { firstOwner, ownership, team } = ports.identity;
      const link = new URLSearchParams(place.hash.slice(1));
      const proof = link.get("handoff");
      const manager = link.get("manager");
      const words = "Invitation unavailable. Reopen your link to try again.";
      const state = manager || proof || !firstOwner ? "claimed" : await firstOwner("status");
      if (!live(mine)) return;
      if (team && state === "claimed" && !link.has("invite") && !link.has("verify")) {
        const on = (path: string) => ({ clock: ports.clock, passkey: ports.passkey, call: (body: Record<string, unknown>) => team(path, body) });
        return manager
          ? ownerPage(mine, "identity/accept-manager", words, ofTeam, (m) => m.TAKE_PLACE_STEPS, (m) => m.takePlaceFlow(on("manager"), manager, home))
          : ownerPage(mine, "identity/accept-owner", words, ofTeam, (m) => m.TAKE_ON_STEPS, (m) => m.takeOnFlow(on("ownership"), proof ?? "", home));
      }
      if (!firstOwner) return signIn(mine, false);
      if (proof && ownership) {
        return ownerPage(mine, "identity/accept-owner", words, ofOwners, (m) => m.ACCEPT_STEPS,
          (m) => m.acceptOwnerFlow(ports.clock, ownership, ports.passkey, proof, home));
      }
      await settingUp(mine, firstOwner, state, link);
    },

    async "/identity/enroll"(mine) {
      // The code leaves the address before anything else is done.
      const code = new URLSearchParams(place.hash.slice(1)).get("code") ?? "";
      place.replace("/identity/enroll");
      // Going on is for a signed-in person: whoever has only a link has no page to go on to.
      const view = offering(await viewOf("identity/add-passkey", LINK_PASSKEY_STEPS), (does) => does !== "goOn");
      if (!live(mine)) return;
      if (!code) {
        mount(view, still({ step: "refused", busy: false, held: false, values: {}, notice: { id: "link-invalid" } }));
        return;
      }
      mount(view, addPasskeyFlow(ports, code, { goSignIn: home, openPasskeys: () => ports.openPasskeys?.() }));
    },

    async "/signed-out"(mine) {
      const view = await viewOf("identity/signed-out", SIGNED_OUT_STEPS);
      if (!live(mine)) return;
      const flow = makeFlow(ports.clock, "start", [], async (_core, does) => {
        if (does === "goSignIn") callEnd(home);
      });
      mount(view, flow);
    },
  };

  /** Shows the sign-in screen, drawn as the view says. */
  const appPath = apps.find((app) => app.path === place.pathname)?.path;
  let link = place.pathname === "/" || appPath ? /^#signin=([a-zA-Z0-9_-]{43})$/.exec(place.hash)?.[1] : undefined;
  let emailEnabled = false;
  let transfer = false, pending = false;
  const signInOn = async (fallback: View, mine: number) => {
    const readSignIn = () => emailEnabled ? viewOf("identity/email-sign-in", EMAIL_STEPS) : viewOf("identity/sign-in", SIGN_IN_STEPS);
    let view = emailEnabled ? await readSignIn() : fallback;
    if (!live(mine)) return;
    const port = ports.welcome;
    const flow: Flow = signInFlow(ports, {
      ...(port ? { changeLook: async (): Promise<boolean> => {
        const opened = await welcomed(mine, port, Promise.resolve(view), async () => {
          const next = await readSignIn();
          if (!live(mine)) return;
          // Use the same view during the account handoff that the person
          // saw when they signed in, including an edit from this form.
          view = next;
          mount(view, flow);
        });
        if (!opened && live(mine) && !shown) mount(view, flow);
        return opened;
      }} : {}),
      signedIn(s) {
        try {
          enter(s, view);
        } catch (e) {
          // The flow shows its problem on the screen it was on.
          mount(view, flow);
          throw e;
        }
      },
    }, {enabled: emailEnabled, token: link, path: appPath, transfer, pending});
    link = undefined;
    mount(offering(view, (does) => (!!port || does !== "changeLook") && (transfer || does !== "useAnotherBrowser")), flow);
  };

  /**
   * Opens with the welcome, when its three loads come in time, and says
   * whether it did. The welcome then has the host until it ends. The page
   * writes the entry then, and marks the tab of a finished one, and shows
   * sign-in: in what was picked, read anew, or as the instance draws it for
   * someone who already has an account. Nothing is written when the loads
   * fail or are late, so the next visit tries again.
   */
  const welcomed = async (mine: number, port: WelcomePort, viewing: Promise<View>, resumeForm?: () => Promise<void>): Promise<boolean> => {
    const loaded = await loadWelcome(port, ports.clock);
    if (!loaded || !live(mine)) return false;
    const { doc } = loaded;
    let ended = false;
    clear();
    try {
      welcome = loaded.welcome.start(host, {
        doc,
        ...(resumeForm ? {
          revisit: kept.state === "done" ? { applied: kept, way: kept.way } : {},
          mode: mode(),
        } : {}),
        way: ports.way,
        wearSkin(id) {
          const look = doc.looks.find((l) => l.id === id);
          return look ? wearSkin(look.values) : Promise.resolve();
        },
        dress,
        pieces: piecesCome,
        seed: port.seed(),
        reducedMotion: () => port.reducedMotion(),
        after: (ms, run) => ports.clock.after(ms, run),
        title: pageTitle,
        done(outcome) {
          if (ended || !live(mine)) return;
          ended = true;
          if (resumeForm) {
            if (outcome.kind === "finished") {
              const entry = doneEntry(outcome.result, ports.clock.now(), mode());
              try { port.keep.write(entry); } catch { /* Still apply it in this tab. */ }
              kept = readEntry(entry);
            }
            void resumeForm().catch(reportError);
            return;
          }
          const entry = outcome.kind === "finished" ? doneEntry(outcome.result, ports.clock.now()) : skippedEntry(ports.clock.now());
          try {
            // Put off, which only a later visit offers, leaves the browser as it was.
            if (outcome.kind !== "notNow") port.keep.write(entry);
            if (outcome.kind === "finished") port.keep.mark();
          } catch {
            // A browser that keeps nothing still goes on to sign-in, as picked.
          }
          kept = readEntry(entry);
          const next = outcome.kind === "finished" ? viewOf("identity/sign-in", SIGN_IN_STEPS) : viewing;
          // The welcome stays, no longer answering, until sign-in can be drawn.
          next
            .then((view) => {
              if (live(mine)) return signInOn(view,mine);
            })
            .catch(reportError);
        },
      });
    } catch (e) {
      reportError(e);
      return false;
    }
    return true;
  };

  /**
   * Signs in: the session on return, or the sign-in screen; or, at the page's
   * start on / with no session and no entry, the welcome (firstShown). Until
   * one of them is shown, nothing is drawn for a moment, then the step
   * loading: while resume has not answered, and while the welcome or the
   * sign-in screen loads. An instance with no owner yet shows its setup to a
   * person with no session; a state Identity did not give changes nothing.
   */
  const signIn = async (mine: number, first: boolean) => {
    const viewing = viewOf("identity/sign-in", SIGN_IN_STEPS);
    let read: View | undefined;
    // Not awaited when a session is found: it must not reject alone.
    viewing.then(
      (view) => (read = view),
      () => {},
    );
    const waited = ports.clock.after(LOADING_DELAY_MS, () => {
      if (live(mine)) mount(loadingView(read), still({ step: "loading", busy: true, held: false, values: {} }));
    });
    // Asked beside the session, so that nobody waits longer for it.
    const setup = ports.identity.firstOwner;
    const claim = setup?.("status").catch(() => "error");
    try {
      const session = await resume(ports.identity);
      if (!live(mine)) return;
      if (!session && setup) {
        const state = (await claim) ?? "error";
        if (!live(mine)) return;
        if (NO_OWNER.includes(state)) return await settingUp(mine, setup, state);
      }
      const shows = firstShown({ first, session: session !== null, entry: kept.state, welcome: ports.welcome !== undefined });
      const discover = async () => {
        const methods = () => ports.identity.email?.("methods").catch(() => undefined);
        let discovered = await methods();
        // The address has already been cleaned. A slow first request on
        // mobile should not silently drop a single-use email link.
        if (link && live(mine) && !discovered?.ok) discovered = await methods();
        const method = discovered?.ok && discovered.value;
        emailEnabled = !!method;
        transfer = typeof method === "object" && method.transfer;
        pending = typeof method === "object" && method.pending;
      };
      // A mailbox may already be signed in. A different browser can show
      // the code without replacing that browser's existing session.
      if (link && session) {
        await discover();
        if (!live(mine)) return;
      }
      // A pending cookie on a signed-in mailbox may belong to another
      // request. Never discard the incoming link or replace this session.
      if (session && link && transfer) pending = false;
      if (session && shows === "signedIn" && !(link && transfer)) {
        try {
          link = undefined;
          enter(session, read);
        } catch (e) {
          reportError(e);
        }
        return;
      }
      if (!session) {
        await discover();
        if (!live(mine)) return;
      }
      if (!link && !pending && shows === "welcome" && ports.welcome) {
        if (await welcomed(mine, ports.welcome, viewing)) return;
        if (!live(mine)) return;
      }
      const view = await viewing;
      if (!live(mine)) return;
      await signInOn(view,mine);
    } finally {
      waited();
    }
  };

  /** Shows what the path shows. It runs at once up to its first wait. */
  const open = async (path: string) => {
    const mine = ++generation;
    if (ports.welcome) {
      try {
        kept = readEntry(ports.welcome.keep.read());
      } catch {
        kept = { state: "skipped" };
      }
    }
    const first = opening && path === "/";
    opening = false;
    try {
      await (Object.hasOwn(ROUTES, path) ? ROUTES[path]!(mine) : signIn(mine, first));
    } catch (e) {
      reportError(e);
    }
  };

  /** A page shown again from the back-forward cache starts its screen again. */
  const restored = (e: PageTransitionEvent) => {
    if (e.persisted) shown?.flow.reset();
  };

  window.addEventListener("pageshow", restored);
  void open(place.pathname);

  return {
    stop() {
      stopped = true;
      generation++;
      window.removeEventListener("pageshow", restored);
      shown?.flow.reset();
      clear();
    },
  };
}
