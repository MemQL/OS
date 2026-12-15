// What a signed-in person sees: home, the Screens page on /screens, Your look
// on /look, or the way into a sandbox when the page was opened with a
// sandbox's link. A screen is drawn when it opens, from the view the API reads
// for the person's account, in the person's light or dark, or from the page's
// own in the brand last seen when that read fails or runs out of time; while
// it waits, Loading is shown in that brand. A look saved on Screens or Your
// look reads the view again and, when it can be drawn, draws the screen anew
// in it. The access token is kept here, in memory only, while the person is
// signed in.
import type { ApiOutcome, ApiPort, Clock, IdentityPort, Result, Session } from "./ports";
import type { View } from "./view";
import type { Drawing, WayToDraw } from "./draw/way";
import { VIEW_TIMEOUT_MS } from "./http/views";
import { show, type Flow } from "./flow/flow";
import { HOME_STEPS, accountIdOf, homeFlow } from "./flow/home";
import { SANDBOX_STEPS, readSandboxLink, sandboxFlow } from "./flow/sandbox";
import { SCREENS_STEPS, screensFlow } from "./flow/screens";
import { LOOK_STEPS, lookFlow, type LookName } from "./flow/look";
import { httpLookNames } from "./http/looks";
import { signOut as endSession } from "./flow/session";
import { wearSkin } from "./draw/plain/skin";
import { LOADING_DELAY_MS, pageTitle, still, viewFor, viewIn, type ShellPlace } from "./shell";

/** What the signed-in part works with. */
export interface SignedInDeps {
  /** The sign-in node: its refresh renews the session when the API says it has ended, its logout ends it. */
  identity: IdentityPort;
  /** The API as the person: the token of the moment, the way to renew it, and a time limit when one is given. */
  api(token: () => string | undefined, renew: () => Promise<Result<Session>>, timeoutMs?: number): ApiPort;
  way: WayToDraw;
  clock: Clock;
  /** The page's own host name: a sandbox's link must name a host of its domain. */
  ownHost: string;
  /** Leaves the page for the address, without keeping the page in the history. */
  leave(address: string): void;
  /** The names of the instance's looks, for Screens and Your look; read from the page's own address when not given. */
  lookNames?: () => Promise<LookName[] | undefined>;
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
    if (renewed.ok) token = renewed.value.accessToken;
    return renewed;
  };
  /** The API, where an answer that the session has ended ends it here at once. */
  const ending = (port: ApiPort): ApiPort => {
    const seenEnd = (o: ApiOutcome) => {
      if (o.kind === "signedOut") ended();
      return o;
    };
    return { call: (name, args) => port.call(name, args).then(seenEnd), query: (name) => port.query(name).then(seenEnd) };
  };
  const api = ending(deps.api(() => token, renew));
  /** The view of a screen is read within the time a view before sign-in is. */
  const reader = ending(deps.api(() => token, renew, VIEW_TIMEOUT_MS));
  // The link is read once, from the hash the page held at load.
  const link = place.pathname === "/sandbox" ? readSandboxLink(place.hash, deps.ownHost) : null;

  /** Counts the screens opened: work for an older one changes nothing. */
  let generation = 0;
  let stopped = false;
  /** A screen's Sign out: the person's ask while the screen is the one open. */
  const signOutOf = (mine: number) => () => (live(mine) ? leave() : undefined);
  /** The screen open: its flow, its Loading while it waits, and its drawing once drawn. */
  let shown: { flow: Flow; loading?: Drawing; drawing?: Drawing } | undefined;
  const live = (mine: number) => !stopped && mine === generation;

  const clear = () => {
    shown?.loading?.destroy();
    shown?.drawing?.destroy();
    shown = undefined;
  };

  /** The view in the brand, look and colours the person saw last. */
  const asSeen = (view: View): View => (seen ? { ...view, brand: seen.brand, look: seen.look, colours: seen.colours, mode: seen.mode } : view);
  /**
   * The names of the looks, for Screens and Your look: deps.lookNames, else a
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
    const sandbox = path === "/sandbox" && link !== null;
    const screens = path === "/screens";
    const look = path === "/look";
    const screen = sandbox ? "os/sandbox" : screens ? "os/screens" : look ? "os/look" : "os/home";
    const steps = sandbox ? SANDBOX_STEPS : screens ? SCREENS_STEPS : look ? LOOK_STEPS : HOME_STEPS;
    const builtin = viewFor(deps.way, screen, steps);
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
    const device = seen?.mode === "light" || seen?.mode === "dark" ? seen.mode : window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
    const flow =
      sandbox && link !== null
        ? sandboxFlow(api, link, { leave: (address) => when(() => deps.leave(address))(), openHome: goTo("/"), signOut: signOutOf(mine) }, { clock: deps.clock })
        : screens
          ? screensFlow(api, device, { openHome: goTo("/"), signOut: signOutOf(mine), lookChanged }, options, lookNames)
          : look
            ? lookFlow(api, lookNames, { openHome: goTo("/"), signOut: signOutOf(mine), lookChanged }, options)
            : homeFlow(api, { openScreens: goTo("/screens"), openLook: goTo("/look"), signOut: signOutOf(mine) }, options);
    const now: { flow: Flow; loading?: Drawing; drawing?: Drawing } = { flow };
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
      const loading = asSeen(builtin);
      now.loading = show(deps.way, host, loading, still({ step: steps[0]!, busy: true, held: false, values: {} }), {
        mode: loading.mode ?? "auto",
        title: pageTitle,
      });
    });
    const ranOut = deps.clock.after(VIEW_TIMEOUT_MS, () => draw(asSeen(builtin)));
    readView(screen, steps)
      .then((view) => draw(view ?? asSeen(builtin)))
      .catch(reportError);
  };

  window.addEventListener("pageshow", restored);
  open(place.pathname);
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
  if (active instanceof HTMLSelectElement || active instanceof HTMLInputElement) {
    const name = CSS.escape(active.name);
    return () => (own(`input[name="${name}"]:checked`)[0] ?? own(`[name="${name}"]`)[0])?.focus();
  }
  return () => {};
}
