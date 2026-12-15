// The Screens page (os/screens): a screen's versions side by side, each with
// a small preview, its marks and its counts. Anyone in the account likes or
// dislikes them; someone who may manage also chooses the one everyone sees,
// generates more and sets the account's look. Every answer of the instance
// replaces what the page holds: the page never counts a vote itself.
import type { ApiOutcome, ApiPort } from "../ports";
import type { FlowState, Item } from "../state";
import { parseView } from "../view";
import { systemClock } from "../http/clock";
import { callEnd, makeFlow, type Core, type Flow } from "./flow";
import { apiNotice } from "./refusal";
import { accountIdOf, factsOf, type FlowOptions } from "./home";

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
 * time: while it runs the state is busy, and a press or a pick does nothing.
 * A session that has ended calls ends.signOut; a look saved calls
 * ends.lookChanged.
 */
export function screensFlow(
  api: ApiPort,
  device: Mode,
  ends: { openHome(): void; signOut(): void; lookChanged(): void },
  options: FlowOptions = {},
): Flow {
  const words = options.words ?? {};
  const word = (id: string, or = id) => (Object.hasOwn(words, id) ? words[id]! : or);

  let account = "";
  /** The rows of currentUser and myAccounts, for the facts of home's preview. */
  let user: Loose[] = [];
  let mine: Loose[] = [];
  let looks: string[] = [];
  let list: Listing | undefined;
  /** The view of the chosen screen in the chosen look, as read, and a count of the views read. */
  let view: Loose = {};
  let viewsRead = 0;
  let chosen: { screen: string; look: string; mode: Mode } = { screen: FIRST_SCREEN, look: "", mode: device };
  let calling = false;
  /** Each version's preview, by id, kept while the view, the mode and what a preview lists stay the same. */
  let previews = new Map<string, Preview>();
  let previewsFor = "";
  /** The run going, or the last one. */
  let going: Promise<void> = Promise.resolve();

  const signOut = () => void callEnd(() => ends.signOut());
  const values = (): Record<string, string> => ({ ...chosen });
  const listCall = (screen: string) => api.call("interfaceVersionList", { accountId: account, screen });
  const viewCall = (screen: string, look: string) => api.call("interfaceViewRead", { accountId: account, screen, look });
  const run = (core: Core, work: Parameters<Core["run"]>[0]) => (going = core.run(work));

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

  /** A version's item, with the preview given. */
  const itemOf = (v: Version, preview?: Preview): Item => {
    const item: Item = {
      id: v.id,
      label: v.made === "starter" ? `${word("starter")} ${v.name}` : `${word("generated")} ${v.id.slice(0, 8)}`,
      note: `${word("likes")} ${v.likes} · ${word("dislikes")} ${v.dislikes}`,
    };
    if (v.id === list?.default) {
      item.marks = [word("default")];
      item.off = ["make-default"];
    }
    if (v.mine === "like" || v.mine === "dislike") item.on = [v.mine];
    if (preview) item.preview = preview;
    return item;
  };

  /**
   * The version's preview: the view read, with the version's arrangement and
   * id, at the screen's first step that is not busy, in the chosen mode. Home's
   * shows the person's own facts; the Screens page's lists the items inner.
   */
  const previewOf = (v: Version, inner: Item[]): Preview | undefined => {
    const kept = previews.get(v.id);
    if (kept) return kept;
    try {
      const shown = parseView({ ...view, version: v.id, arrangement: v.arrangement }).view;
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
    const key = JSON.stringify([viewsRead, chosen.mode, inner]);
    if (key !== previewsFor) {
      previews = new Map();
      previewsFor = key;
    }
    core.show({
      options: {
        screen: l.screens.map((s) => ({ id: s.name, label: s.label })),
        look: looks.map((id) => ({ id, label: word(`look-${id}`, id) })),
      },
      items: l.versions.map((v) => itemOf(v, previewOf(v, inner))),
    });
    core.go(l.mayManage ? "manage" : "browse", notice, values());
  };

  /** Draws the step again as it is, with the choices held: a pick not applied is put back. */
  const again = (core: Core) => {
    const s = core.state();
    core.go(s.step, s.notice, values());
  };

  const load = (core: Core) =>
    run(core, async ({ live }) => {
      core.go("loading");
      const [u, m] = await Promise.all([api.query("currentUser"), api.call("myAccounts")]);
      if (!live()) return;
      if (u.kind === "signedOut" || m.kind === "signedOut") return signOut();
      if (m.kind !== "rows") return core.go("problem", apiNotice(m));
      // Without the person's name, home's preview shows no facts; the page still works.
      user = u.kind === "rows" ? u.rows : [];
      mine = u.kind === "rows" ? m.rows : [];
      account = accountIdOf(m.rows);
      const a = await api.call("interfaceAppearanceRead", { accountId: account });
      if (!live()) return;
      if (a.kind === "signedOut") return signOut();
      if (!takeAppearance(a)) return core.go("problem", noticeOf(a));
      chosen = { screen: FIRST_SCREEN, look: rowOf(a)!["look"] as string, mode: device };
      const [l, v] = await Promise.all([listCall(FIRST_SCREEN), viewCall(FIRST_SCREEN, chosen.look)]);
      if (!live()) return;
      if (l.kind === "signedOut" || v.kind === "signedOut") return signOut();
      if (!takeList(l)) return core.go("problem", noticeOf(l));
      if (!takeView(v)) return core.go("problem", noticeOf(v));
      chosen.screen = list!.screen;
      present(core);
    });

  /**
   * Sends a change and shows the answer, which take holds, with the notice
   * done. A failure shows its notice, then reads the list again, once, so
   * that what the page shows is what the instance holds.
   */
  const change = (core: Core, send: () => Promise<ApiOutcome>, take: (o: ApiOutcome) => boolean, done?: string, invalid?: string, after?: () => void) =>
    run(core, async ({ live }) => {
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
    });

  /** A pick of a choice: a new mode reads nothing; a new screen reads its list and view, a new look its view. */
  const pick = async (core: Core, does: string, picked: Record<string, string>) => {
    if (calling) return again(core);
    if (does === "pickMode") {
      chosen = { ...chosen, mode: picked["mode"] === "dark" ? "dark" : "light" };
      return present(core, core.state().notice);
    }
    const screen = (does === "pickScreen" ? picked["screen"] : undefined) ?? chosen.screen;
    const look = (does === "pickLook" ? picked["look"] : undefined) ?? chosen.look;
    if (screen === chosen.screen && look === chosen.look) return again(core);
    let ran = false;
    await run(core, async ({ live }) => {
      ran = true;
      const was = chosen;
      chosen = { ...chosen, screen, look };
      const current = () => live() && chosen.screen === screen && chosen.look === look;
      calling = true;
      again(core);
      try {
        const [l, v] = await Promise.all([screen === was.screen ? undefined : listCall(screen), viewCall(screen, look)]);
        if (!current()) return;
        if (l?.kind === "signedOut" || v.kind === "signedOut") return signOut();
        const failed = l && !listOf(l) ? l : rowOf(v) ? undefined : v;
        calling = false;
        if (failed || !takeView(v)) {
          chosen = was;
          return present(core, noticeOf(failed ?? v));
        }
        if (l) takeList(l);
        present(core);
      } finally {
        if (live() && calling) {
          calling = false;
          chosen = was;
          again(core);
        }
      }
    });
    if (!ran) again(core);
  };

  const flow = makeFlow(options.clock ?? systemClock, "loading", ["loading"], async (core, does, picked, id) => {
    const at = core.state().step;
    if (does === "load" && (at === "loading" || at === "problem")) return load(core);
    if (at === "loading") return;
    if (does === "openHome") return void callEnd(() => ends.openHome());
    if (does === "signOut") return signOut();
    if ((at !== "manage" && at !== "browse") || !list) return;
    if (does.startsWith("pick")) return pick(core, does, picked);
    if (calling) return;
    const manage = at === "manage";
    const screen = list.screen;
    const v = list.versions.find((x) => x.id === id);
    if ((does === "like" || does === "dislike") && v) {
      const value = v.mine === does ? "none" : does;
      return change(core, () => api.call("interfaceVersionVote", { accountId: account, screen, versionId: v.id, value }), takeList);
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
      const look = chosen.look;
      return change(core, () => api.call("interfaceAppearanceSet", { accountId: account, look, draw: "plain" }), takeAppearance, "saved", undefined, () => ends.lookChanged());
    }
  });

  /** The state as drawn: busy too while a call runs. */
  const busyOf = (s: FlowState): FlowState => (calling && !s.busy ? { ...s, busy: true } : s);

  void flow.act("load");
  return {
    state: () => busyOf(flow.state()),
    act: flow.act,
    watch: (seen) => flow.watch((s) => seen(busyOf(s))),
    reset() {
      const was = going;
      calling = false;
      flow.reset();
      // The gate lets the load start once the run that was going has ended.
      void was.then(() => flow.act("load"));
    },
  };
}
