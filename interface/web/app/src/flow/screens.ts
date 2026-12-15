// The Screens page (os/screens): a screen's versions side by side, each with
// a small preview, its marks and its counts. Anyone in the account likes or
// dislikes them, and chooses one to use for themselves; someone who may
// manage also chooses the one everyone sees,
// generates more and sets the account's look and room. Every answer of the
// instance replaces what the page holds: the page never counts a vote itself.
import type { ApiOutcome, ApiPort } from "../ports";
import type { FlowState, Item } from "../state";
import { DENSITIES, parseView, type Density } from "../view";
import { systemClock } from "../http/clock";
import { callEnd, makeFlow, type Core, type Flow } from "./flow";
import { PAUSE_MS } from "./gate";
import { apiNotice } from "./refusal";
import { accountIdOf, factsOf, type FlowOptions } from "./home";
import { lookLabel, type LookName } from "./look";

/** The steps of os/screens, in order. */
export const SCREENS_STEPS: readonly string[] = ["loading", "manage", "browse", "problem"];

/** The catalogue's first screen, whose versions the page shows first. */
const FIRST_SCREEN = "identity/sign-in";

type Loose = Record<string, unknown>;
type Mode = "light" | "dark";
type Preview = NonNullable<Item["preview"]>;

/** A version as the list gives it. */
interface Version {
  id: string;
  arrangement: unknown;
  made: string;
  name: string;
  likes: number;
  dislikes: number;
  mine: string;
}

/** The answer of the version operations: a screen's versions as they now stand. */
interface Listing {
  screen: string;
  default: string;
  mayManage: boolean;
  limit: number;
  generated: number;
  versions: Version[];
  screens: { name: string; label: string }[];
  /** The version the person chose for themselves, or "". */
  mine?: string;
}

/** The one row of an answer, if it has exactly one. */
function rowOf(o: ApiOutcome): Loose | undefined {
  return o.kind === "rows" && o.rows.length === 1 ? o.rows[0] : undefined;
}

function listOf(o: ApiOutcome): Listing | undefined {
  const r = rowOf(o);
  return r && typeof r["screen"] === "string" && Array.isArray(r["versions"]) && Array.isArray(r["screens"]) ? (r as unknown as Listing) : undefined;
}

/**
 * The notice for an answer that is not what was asked for: refused for a
 * refusal of PermissionDenied, invalid for one of InvalidArgument, else the
 * server's or unreachable, with the reference when there is one.
 */
function noticeOf(o: ApiOutcome, refused = "server", invalid = "server"): FlowState["notice"] {
  if (o.kind === "rows" || o.kind === "signedOut") return { id: "server" };
  const id = o.kind !== "refused" ? "server" : o.code === "PermissionDenied" ? refused : o.code === "InvalidArgument" ? invalid : "server";
  return apiNotice(o, id);
}

/**
 * The Screens page's flow. It loads at once, and again on load from its
 * problem step. device is the mode the previews start in. One call runs at a
 * time: while it runs the state is busy, and a press of a version's action,
 * Generate more or Use this look does nothing. The last pick of a screen or a
 * look wins: it stays chosen while a call runs or the gate's pause lasts, and
 * is read once a run may start; a pick of a room or of light or dark is
 * applied at once, to the previews. Use this look saves the room with the
 * look. Use for me chooses a version for the person alone, marked Yours;
 * on that version the action reads Stop using for me and clears the choice.
 * The list each answers is shown, with Saved, so the change of the action's
 * words is heard.
 * A session that has ended calls ends.signOut; Sign out calls it too and is
 * busy until it answers, a notice it gives shown on the step. A look saved
 * calls ends.lookChanged.
 * The looks offered are the account's appearance's, each named as Your look
 * names it, from names(), read with the appearance at each load; a look
 * names() does not name, or every look when it gives none, shows its id.
 */
export function screensFlow(
  api: ApiPort,
  device: Mode,
  ends: { openHome(): void; signOut(): unknown; lookChanged(): void },
  options: FlowOptions = {},
  names: () => Promise<LookName[] | undefined> = () => Promise.resolve(undefined),
): Flow {
  const words = options.words ?? {};
  const clock = options.clock ?? systemClock;
  const word = (id: string, or = id) => (Object.hasOwn(words, id) ? words[id]! : or);

  let account = "";
  /** The rows of currentUser and myAccounts, for the facts of home's preview. */
  let user: Loose[] = [];
  let mine: Loose[] = [];
  let looks: string[] = [];
  /** Each look's name as the looks' names give it, by id. */
  let lookNames = new Map<string, string>();
  let list: Listing | undefined;
  /** The view of the chosen screen in the chosen look, as read, and a count of the views read. */
  let view: Loose = {};
  let viewsRead = 0;
  /** The choices the list and view held belong to, and the room the previews are drawn in. */
  let chosen: { screen: string; look: string; room: Density; mode: Mode } = { screen: FIRST_SCREEN, look: "", room: "normal", mode: device };
  /** The latest pick of a screen or a look, until it is read or given up. */
  let latest: { screen: string; look: string } | undefined;
  /** The list held may be older than the instance's: a change failed and its list was not read again. */
  let stale = false;
  let calling = false;
  /** Each version's preview, by id, kept while the view, the mode and what a preview lists stay the same. */
  let previews = new Map<string, Preview>();
  let previewsFor = "";
  /** Whether a run is going, which one, when the last started, and the wait for the pause to end, if any. */
  let running = false;
  let runs = 0;
  let startedAt = -Infinity;
  let retry: (() => void) | undefined;

  /** Forgets the pick that waits, and any wait for it. */
  const forget = () => {
    latest = undefined;
    retry?.();
    retry = undefined;
  };
  const signOut = () => {
    forget();
    callEnd(() => ends.signOut());
  };
  const values = (): Record<string, string> => ({ ...chosen, ...latest });
  /** The looks' names, or none when they cannot be read. */
  const readNames = async (): Promise<LookName[] | undefined> => {
    try {
      return await names();
    } catch (e) {
      reportError(e);
      return undefined;
    }
  };
  const listCall = (screen: string) => api.call("interfaceVersionList", { accountId: account, screen });
  const viewCall = (screen: string, look: string) => api.call("interfaceViewRead", { accountId: account, screen, look });

  /** Takes the view in the answer, when it is one this page can read. */
  const takeView = (o: ApiOutcome): boolean => {
    const r = rowOf(o);
    try {
      if (!r) return false;
      parseView(r);
    } catch {
      return false;
    }
    view = r;
    viewsRead++;
    return true;
  };

  const takeList = (o: ApiOutcome): boolean => {
    const l = listOf(o);
    if (l) list = l;
    return !!l;
  };

  const takeAppearance = (o: ApiOutcome): boolean => {
    const r = rowOf(o);
    if (typeof r?.["look"] !== "string") return false;
    looks = Array.isArray(r["looks"]) ? r["looks"].filter((l): l is string => typeof l === "string") : [r["look"]];
    return true;
  };

  /** The room of the appearance in the answer, or normal when it names none this page knows. */
  const roomOf = (o: ApiOutcome): Density => {
    const d = rowOf(o)?.["density"];
    return (DENSITIES as readonly unknown[]).includes(d) ? (d as Density) : "normal";
  };

  /** A version's item, with the preview given. */
  const itemOf = (v: Version, preview?: Preview): Item => {
    const item: Item = {
      id: v.id,
      label: v.made === "starter" ? `${word("starter")} ${v.name}` : `${word("generated")} ${v.id.slice(0, 8)}`,
      note: `${word("likes")} ${v.likes} · ${word("dislikes")} ${v.dislikes}`,
    };
    const marks: string[] = [];
    const off: string[] = [];
    if (v.id === list?.default) {
      marks.push(word("default"));
      off.push("make-default");
    }
    if (v.id === list?.mine) {
      marks.push(word("yours"));
      item.says = { "use-mine": word("stop-mine", "Stop using for me") };
    }
    if (marks.length) item.marks = marks;
    if (off.length) item.off = off;
    if (v.mine === "like" || v.mine === "dislike") item.on = [v.mine];
    if (preview) item.preview = preview;
    return item;
  };

  /**
   * The version's preview: the view read, with the version's arrangement and
   * id, at the screen's first step that is not busy, in the chosen room and
   * mode. Home's shows the person's own facts; the Screens page's lists the
   * items inner.
   */
  const previewOf = (v: Version, inner: Item[]): Preview | undefined => {
    const kept = previews.get(v.id);
    if (kept) return kept;
    try {
      const shown = parseView({ ...view, version: v.id, arrangement: v.arrangement, density: chosen.room }).view;
      const step = shown.contents.steps.find((s) => !s.busy);
      if (!step) return undefined;
      const state: FlowState = { step: step.id, busy: false, held: false, values: {} };
      if (shown.screen === "os/home") state.facts = factsOf(user, mine, shown.contents.words ?? {});
      if (shown.screen === "os/screens") state.items = inner;
      const preview = { view: shown, state, mode: chosen.mode };
      previews.set(v.id, preview);
      return preview;
    } catch {
      return undefined;
    }
  };

  /** Shows the list held, its choices and the notice, at manage or browse as the list says. */
  const present = (core: Core, notice?: FlowState["notice"]) => {
    const l = list!;
    const inner = l.screen === "os/screens" ? l.versions.slice(0, 3).map((v) => itemOf(v)) : [];
    const key = JSON.stringify([viewsRead, chosen.room, chosen.mode, inner]);
    if (key !== previewsFor) {
      previews = new Map();
      previewsFor = key;
    }
    core.show({
      options: {
        screen: l.screens.map((s) => ({ id: s.name, label: s.label })),
        look: looks.map((id) => ({ id, label: lookNames.get(id) ?? id })),
      },
      items: l.versions.map((v) => itemOf(v, previewOf(v, inner))),
    });
    core.go(l.mayManage ? "manage" : "browse", notice, values());
  };

  /** Draws the step again as it is, with the choices held and the latest pick. */
  const again = (core: Core) => {
    const s = core.state();
    core.go(s.step, s.notice, values());
  };

  /**
   * Runs the work through the gate: whether it started, and its end. When it
   * ends, the latest pick is read, if one waits.
   */
  const start = (core: Core, work: Parameters<Core["run"]>[0]): { ran: boolean; done: Promise<void> } => {
    let ran = false;
    let mine = 0;
    const done = core
      .run((r) => {
        ran = true;
        running = true;
        mine = ++runs;
        startedAt = clock.now();
        return work(r);
      })
      .then(() => {
        if (!ran) return;
        if (mine === runs) running = false;
        void readLatest(core);
      });
    return { ran, done };
  };

  /**
   * Reads the latest pick when a run may start. While one runs, its end
   * reads it; within the pause, the end of the pause does.
   */
  const readLatest = (core: Core): Promise<void> => {
    retry?.();
    retry = undefined;
    const want = latest;
    if (!want) return Promise.resolve();
    if (want.screen === chosen.screen && want.look === chosen.look) {
      latest = undefined;
      again(core);
      return Promise.resolve();
    }
    const started = start(core, (r) => readPick(core, want, r));
    if (!started.ran && !running) retry = clock.after(Math.max(1, startedAt + PAUSE_MS - clock.now()), () => void readLatest(core));
    return started.done;
  };

  const load = (core: Core) =>
    start(core, async ({ live }) => {
      core.go("loading");
      const [u, m] = await Promise.all([api.query("currentUser"), api.call("myAccounts")]);
      if (!live()) return;
      if (u.kind === "signedOut" || m.kind === "signedOut") return signOut();
      if (m.kind !== "rows") return core.go("problem", apiNotice(m));
      // Without the person's name, home's preview shows no facts; the page still works.
      user = u.kind === "rows" ? u.rows : [];
      mine = u.kind === "rows" ? m.rows : [];
      account = accountIdOf(m.rows);
      const [a, named] = await Promise.all([api.call("interfaceAppearanceRead", { accountId: account }), readNames()]);
      if (!live()) return;
      lookNames = new Map((named ?? []).map((l) => [l.id, lookLabel(l)]));
      if (a.kind === "signedOut") return signOut();
      if (!takeAppearance(a)) return core.go("problem", noticeOf(a, "refused"));
      chosen = { screen: FIRST_SCREEN, look: rowOf(a)!["look"] as string, room: roomOf(a), mode: device };
      const [l, v] = await Promise.all([listCall(FIRST_SCREEN), viewCall(FIRST_SCREEN, chosen.look)]);
      if (!live()) return;
      if (l.kind === "signedOut" || v.kind === "signedOut") return signOut();
      if (!takeList(l)) return core.go("problem", noticeOf(l, "refused"));
      if (!takeView(v)) return core.go("problem", noticeOf(v, "refused"));
      chosen.screen = list!.screen;
      present(core);
    }).done;

  /**
   * Sends a change and shows the answer, which take holds, with the notice
   * done. A failure shows its notice, then reads the list again, once, so
   * that what the page shows is what the instance holds; when a pick waits,
   * the pick's read is that read.
   */
  const change = (core: Core, send: () => Promise<ApiOutcome>, take: (o: ApiOutcome) => boolean, done?: string, invalid?: string, after?: () => void) =>
    start(core, async ({ live }) => {
      const screen = chosen.screen;
      const current = () => live() && chosen.screen === screen;
      calling = true;
      again(core);
      try {
        const answer = await send();
        if (!current()) return;
        if (answer.kind === "signedOut") return signOut();
        if (take(answer)) {
          calling = false;
          present(core, done ? { id: done } : undefined);
          if (after) callEnd(after);
          return;
        }
        const notice = noticeOf(answer, "refused", invalid);
        if (latest) {
          stale = true;
          calling = false;
          return present(core, notice);
        }
        const fresh = await listCall(screen);
        if (!current()) return;
        if (fresh.kind === "signedOut") return signOut();
        takeList(fresh);
        calling = false;
        present(core, notice);
      } finally {
        if (live() && calling) {
          calling = false;
          again(core);
        }
      }
    }).done;

  /**
   * Reads the list (when the screen is new, or the list held is stale) and
   * the view for the pick, and shows them. An answer for a pick that is no
   * longer the latest is dropped. A refusal shows problem; another failure
   * goes back to the choices the list held belongs to, with its notice.
   */
  const readPick = async (core: Core, want: { screen: string; look: string }, { live }: { live(): boolean }) => {
    calling = true;
    again(core);
    try {
      const [l, v] = await Promise.all([
        want.screen === chosen.screen && !stale ? undefined : listCall(want.screen),
        viewCall(want.screen, want.look),
      ]);
      if (!live() || latest !== want) return;
      latest = undefined;
      if (l?.kind === "signedOut" || v.kind === "signedOut") return signOut();
      calling = false;
      const refusal = [l, v].find((o) => o?.kind === "refused" && o.code === "PermissionDenied");
      if (refusal) return core.go("problem", noticeOf(refusal, "refused"));
      const failed = l && !listOf(l) ? l : rowOf(v) ? undefined : v;
      if (failed || !takeView(v)) return present(core, noticeOf(failed ?? v));
      if (l) {
        takeList(l);
        stale = false;
      }
      chosen = { ...chosen, screen: want.screen, look: want.look };
      present(core);
    } finally {
      if (live() && calling) {
        calling = false;
        again(core);
      }
    }
  };

  /**
   * A pick of a choice: a new room or mode is applied at once and reads
   * nothing; a room this page does not know changes nothing. A new screen or
   * look becomes the latest pick, read as soon as a run may start.
   */
  const pick = (core: Core, does: string, picked: Record<string, string>) => {
    if (does === "pickMode") {
      chosen = { ...chosen, mode: picked["mode"] === "dark" ? "dark" : "light" };
      return present(core, core.state().notice);
    }
    if (does === "pickRoom") {
      const room = picked["room"];
      if ((DENSITIES as readonly unknown[]).includes(room)) chosen = { ...chosen, room: room as Density };
      return present(core, core.state().notice);
    }
    const base = latest ?? chosen;
    latest = {
      screen: (does === "pickScreen" ? picked["screen"] : undefined) ?? base.screen,
      look: (does === "pickLook" ? picked["look"] : undefined) ?? base.look,
    };
    again(core);
    return readLatest(core);
  };

  const flow = makeFlow(clock, "loading", ["loading"], async (core, does, picked, id) => {
    const at = core.state().step;
    if (does === "load" && (at === "loading" || at === "problem")) return load(core);
    if (at === "loading") return;
    if (does === "openHome") return void callEnd(() => ends.openHome());
    if (does === "signOut") return core.leave(() => ends.signOut(), at);
    if ((at !== "manage" && at !== "browse") || !list) return;
    if (does.startsWith("pick")) return pick(core, does, picked);
    if (calling || latest) return;
    const manage = at === "manage";
    const screen = list.screen;
    const v = list.versions.find((x) => x.id === id);
    if ((does === "like" || does === "dislike") && v) {
      const value = v.mine === does ? "none" : does;
      return change(core, () => api.call("interfaceVersionVote", { accountId: account, screen, versionId: v.id, value }), takeList);
    }
    if (does === "useForMe" && v && v.id === list.mine) {
      return change(core, () => api.call("interfaceOwnChoiceClear", { accountId: account, screen }), takeList, "saved");
    }
    if (does === "useForMe" && v) {
      return change(core, () => api.call("interfaceOwnChoiceSet", { accountId: account, screen, versionId: v.id }), takeList, "saved");
    }
    if (!manage) return;
    if (does === "makeDefault" && v && v.id !== list.default) {
      return change(core, () => api.call("interfaceDefaultSelect", { accountId: account, screen, versionId: v.id }), takeList, "saved");
    }
    if (does === "generateMore") {
      if (list.generated >= list.limit) return core.go(at, { id: "full" }, values());
      return change(core, () => api.call("interfaceVersionGenerate", { accountId: account, screen }), takeList, "made", "full");
    }
    if (does === "useLook") {
      const { look, room } = chosen;
      return change(core, () => api.call("interfaceAppearanceSet", { accountId: account, look, draw: "plain", density: room }), takeAppearance, "saved", undefined, () => ends.lookChanged());
    }
  }, "load");

  /** The state as drawn: busy too while a call runs or a pick waits. */
  const busyOf = (s: FlowState): FlowState => ((calling || latest) && !s.busy ? { ...s, busy: true } : s);

  return {
    state: () => busyOf(flow.state()),
    act: flow.act,
    watch: (seen) => flow.watch((s) => seen(busyOf(s))),
    reset() {
      calling = false;
      running = false;
      forget();
      flow.reset();
    },
  };
}
