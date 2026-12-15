// The page's shell: it shows the screen the address names, keeps the session
// in memory, and hands a signed-in person to the page with the way to the
// signed-out screen.
// It writes nothing to the browser's storage or cookies. Every screen it draws
// names its step and its brand in the page's title.
import type { Ports, Session } from "./ports";
import type { FlowState } from "./state";
import { fallbackArrangement, parseView, type View } from "./view";
import type { Drawing, WayToDraw } from "./draw/way";
import type { ViewPort } from "./http/views";
import { callEnd, makeFlow, show, type Flow } from "./flow/flow";
import { SIGN_IN_STEPS, signInFlow } from "./flow/signin";
import { ADD_PASSKEY_STEPS, addPasskeyFlow } from "./flow/addpasskey";
import { resume } from "./flow/session";
import { wearSkin } from "./draw/plain/skin";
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

/** Sets the page's title. */
export function pageTitle(text: string): void {
  document.title = text;
}

/** The view with an arrangement the way to draw can draw: its own, or the built-in one. */
function drawable(way: WayToDraw, view: View): View {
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
  return viewIn(way, screen, steps, json) ?? drawable(way, parseView(BUILTIN[screen]).view);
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

  const live = (mine: number) => !stopped && mine === generation;

  const clear = () => {
    shown?.drawing.destroy();
    shown = undefined;
  };

  const mount = (view: View, flow: Flow) => {
    clear();
    shown = { flow, drawing: show(ports.way, host, view, flow, { mode: "auto", title: pageTitle }) };
  };

  /**
   * The screen's view as read, or the built-in one when the read fails or
   * what it gives cannot be drawn; once its look's skin has loaded, failed or
   * been waited for long enough, when it has one.
   */
  const viewOf = async (screen: string, steps: readonly string[]): Promise<View> => {
    let json: unknown;
    try {
      const answer = await ports.views.read(screen);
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

  /** What each address shows, by path. Any other path shows what / shows. */
  const ROUTES: Record<string, (mine: number) => Promise<void>> = {
    async "/identity/enroll"(mine) {
      // The code leaves the address before anything else is done.
      const code = new URLSearchParams(place.hash.slice(1)).get("code") ?? "";
      place.replace("/identity/enroll");
      const view = await viewOf("identity/add-passkey", ADD_PASSKEY_STEPS);
      if (!live(mine)) return;
      if (!code) {
        mount(view, still({ step: "refused", busy: false, held: false, values: {}, notice: { id: "link-invalid" } }));
        return;
      }
      mount(view, addPasskeyFlow(ports, code, { goSignIn: home }));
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

  /**
   * Signs in: the session on return, or the sign-in screen. While resume has
   * not answered, nothing is drawn for a moment, then the step loading.
   */
  const signIn = async (mine: number) => {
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
    let session: Session | null;
    try {
      session = await resume(ports.identity);
    } finally {
      waited();
    }
    if (!live(mine)) return;
    if (session) {
      try {
        enter(session, read);
      } catch (e) {
        reportError(e);
      }
      return;
    }
    const view = await viewing;
    if (!live(mine)) return;
    const flow = signInFlow(ports, {
      signedIn(s) {
        try {
          enter(s, view);
        } catch (e) {
          // The flow shows its problem on the screen it was on.
          mount(view, flow);
          throw e;
        }
      },
    });
    mount(view, flow);
  };

  /** Shows what the path shows. It runs at once up to its first wait. */
  const open = async (path: string) => {
    const mine = ++generation;
    const route = Object.hasOwn(ROUTES, path) ? ROUTES[path]! : signIn;
    try {
      await route(mine);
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
