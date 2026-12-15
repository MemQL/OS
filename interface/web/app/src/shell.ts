// The page's shell: it shows the screen the address names, keeps the session
// in memory, and hands a signed-in person to the page with a way to sign out.
// It writes nothing to the browser's storage or cookies.
import type { Ports, Session } from "./ports";
import type { FlowState } from "./state";
import { fallbackArrangement, parseView, type View } from "./view";
import type { Drawing, WayToDraw } from "./draw/way";
import type { ViewPort } from "./http/views";
import { callEnd, makeFlow, show, type Flow } from "./flow/flow";
import { SIGN_IN_STEPS, signInFlow } from "./flow/signin";
import { ADD_PASSKEY_STEPS, addPasskeyFlow } from "./flow/addpasskey";
import { resume, signOut } from "./flow/session";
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

/** Where the shell hands over. From signedIn on, the host is the page's. */
export interface ShellEnds {
  signedIn(session: Session, signOut: () => Promise<void>): void;
}

/** The views built into the page, by screen name, for when one cannot be read. */
const BUILTIN = builtinViews as Record<string, unknown>;

/** The steps of identity/signed-out. */
const SIGNED_OUT_STEPS: readonly string[] = ["start"];

/** A flow that stays at the state: a screen with nothing to do. */
function still(state: FlowState): Flow {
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
    shown = { flow, drawing: show(ports.way, host, view, flow, { mode: "auto" }) };
  };

  /** The view with an arrangement the way to draw can draw: its own, or the built-in one. */
  const drawable = (view: View): View => {
    const { way } = ports;
    const a = view.arrangement;
    const can =
      way.frames.includes(a.frame) &&
      Object.values(a.regions).every((roles) => (roles ?? []).every((r) => way.roles.includes(r)));
    return can ? view : { ...view, arrangement: fallbackArrangement(view.contents) };
  };

  /**
   * The screen's view as read, or the built-in one when the read fails, the
   * view cannot be read, or it lacks a step the screen's flow goes to.
   */
  const viewOf = async (screen: string, steps: readonly string[]): Promise<View> => {
    let view: View | undefined;
    try {
      const answer = await ports.views.read(screen);
      if (answer.ok) view = parseView(answer.value).view;
    } catch {
      view = undefined;
    }
    const ids = view?.contents.steps.map((s) => s.id) ?? [];
    if (!view || view.screen !== screen || !steps.every((s) => ids.includes(s))) {
      view = parseView(BUILTIN[screen]).view;
    }
    return drawable(view);
  };

  /** Ends the session, then shows the signed-out screen. */
  const leave = async () => {
    await signOut(ports.identity);
    if (stopped) return;
    place.replace("/signed-out");
    await open("/signed-out");
  };

  /** Hands the session to the page, whose the host is from then on. */
  const enter = (session: Session) => {
    clear();
    ends.signedIn(session, leave);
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

  /** Signs in: the session on return, or the sign-in screen. */
  const signIn = async (mine: number) => {
    const viewing = viewOf("identity/sign-in", SIGN_IN_STEPS);
    const session = await resume(ports.identity);
    if (!live(mine)) return;
    if (session) {
      try {
        enter(session);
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
          enter(s);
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
