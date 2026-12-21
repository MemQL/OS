// Browser entries carry only an opaque, per-visit reference, and the address
// of the screen, which names identifiers only. Filters, cursors, drafts and
// return positions live only in this signed-in visit.
import type { WayToDraw, Drawing, Link, Shell } from "../draw/way";
import type { ApiPort } from "../ports";
import type { FlowState, Item } from "../state";
import type { Action, Step, View } from "../view";
import type { Flow } from "./flow";
import type { Preview } from "./screens";
import * as address from "./address";
import { checks, directory, type App, type Choice, type Description, type Page, type Target } from "./destinations";
import { surroundings } from "./around";

export { Visit } from "./preferences";
import type { Visit } from "./preferences";
import type { OwnerPort } from "./owner-settings";
import type { Draft, EditorHost } from "./editor";

type Actions = typeof import("./actions");
type Guide = typeof import("./guide");
/** Loads one of the workspace's later bundles, the actions, the guide or the ownership ceremonies, from its address. */
export type LoadBundle = <T>(address: string) => Promise<T>;
const load: LoadBundle = (address) => import(address);

interface Entry {
  // The account an address opened here names. Its screen is checked again
  // before it is drawn, and what is not there gets the answer a missing one does.
  opened?: string;
  review?: string;
  message?: string;
  target?: Target;
  focus?: string;
  filter?: string;
  offset?: number;
  cursors?: { cursor: string; before: number }[];
  top?: number;
  scroll?: number;
}

export interface Trail {
  token: string;
  entries: Entry[];
  index: number;
  scope: string;
  account?: string;
  /** The account's name, as the shell shows it. */
  name?: string;
}

const button = (id: string, label: string, weight: Action["weight"] = "secondary"): Action => ({
  id,
  label,
  weight,
  does: id,
});
const size = 8;
// The same page: its app, kind or page, list, record, task and view.
const marks = ["app", "place", "list", "task", "sensitive", "protected", "explain", "compare", "measurement", "ownership", "reminder"] as const;
const same = (a: Target | undefined, b: Target) =>
  !!a &&
  marks.every((k) => (a[k] ?? false) === (b[k] ?? false)) &&
  a.record?.recordId === b.record?.recordId &&
  a.record?.recordType === b.record?.recordType;

// The directory is a live extension to the saved Home arrangement. Preserve
// saved version IDs and put it beside Home's actions in any supported frame.
// Screens, Your look and Sign out are the person's menu's, in the shell.
export function withDirectory(view: View): View {
  const contents = {
    ...view.contents,
    steps: view.contents.steps.map((step) => {
      const actions = step.actions?.filter((a) => !["openScreens", "openLook", "signOut"].includes(a.does));
      return step.id === "home"
        ? {
            ...step,
            actions: [...(actions ?? []), button("measure", "Usage measurement", "quiet")],
            collection: {
              id: "apps",
              label: "Your apps",
              heading: true,
              empty: "No apps available.",
              actions: [button("explore", "Explore")],
            },
          }
        : { ...step, actions };
    }),
  };
  const regions = { ...view.arrangement.regions };
  for (const id of Object.keys(regions) as (keyof typeof regions)[]) {
    const roles = regions[id]!;
    if (roles.includes("actions")) {
      regions[id] = roles.slice();
      regions[id]!.splice(roles.indexOf("actions") + 1, 0, "collection");
    }
  }
  const options = { ...view.arrangement.options };
  if (options.width === "narrow" && options.actions === "full") {
    options.width = "wide";
    options.actions = "start";
  }
  return { ...view, contents, arrangement: { ...view.arrangement, regions, options } };
}

/**
 * A version of Home as the workspace draws it, for the gallery's preview:
 * with the directory, inside the shell, in the account its facts name, at
 * Home. The gallery reads no apps, so the directory's list is left out.
 */
export function previewed(p: Preview): Preview | undefined {
  if (p.view.screen !== "os/home") return undefined;
  const home: Link = { label: "Home", current: "page" };
  return {
    ...p,
    view: withDirectory(p.view),
    state: { ...p.state, off: ["collection.apps"] },
    shell: { account: p.state.facts?.["account"], places: [home], crumbs: [home], menu: [] },
  };
}

export function homeNavigation(
  {
    show,
    fallbackArrangement,
    formProblems,
    visit,
    signOut,
    following,
  }: {
    show: typeof import("./flow").show;
    fallbackArrangement: typeof import("../view").fallbackArrangement;
    formProblems: typeof import("./forms").formProblems;
    visit: Visit;
    /** Ends the session; a failure answers with its notice. */
    signOut?: () => unknown;
    /**
     * The outcome of a sign-out asked on a screen this one was drawn in place
     * of, while it is not yet told: undefined when there is none.
     */
    following?: () => unknown;
  },
  way: WayToDraw,
  host: HTMLElement,
  view: View,
  home: Flow,
  api: ApiPort,
  options: { title: (s: string) => void; keepFocus: boolean },
  restart: (resume?: Trail, here?: boolean) => void,
  launch: ReadonlyMap<string, { inventory: string; open: () => void }>,
  remember: (trail: Trail) => void,
  trail?: Trail,
  loadBundle: LoadBundle = load,
  owner?: OwnerPort,
  at?: { pathname: string; search?: string },
): Drawing {
  const pilot = visit.pilot;
  let drawing: Drawing | undefined;
  let capture: (() => void) | undefined;
  const drafts = new Map<string, Draft>();
  let module: Actions | undefined;
  let data: import("./data").DataManager | undefined;
  let notify: ((id?: string) => void) | undefined;
  // The result of the change that led to a list, kept for that visit only.
  let kept: { mine: number; text: string } | undefined;
  let slow: number | undefined;
  let destinationRead = new AbortController();
  // A later bundle is waited for ten seconds at most, and each load after
  // one that failed asks an address of its own, past what the browser kept.
  const later = <T>(name: string) => {
    let attempts = 0;
    return async () => {
      let timer = 0;
      try {
        return await Promise.race([
          loadBundle<T>("/" + name + ".js" + (attempts ? "?retry=" + attempts : "")),
          new Promise<never>((_, reject) => {
            timer = window.setTimeout(reject, 10000);
          }),
        ]);
      } catch (e) {
        attempts++;
        throw e;
      } finally {
        clearTimeout(timer);
      }
    };
  };
  const actionsBundle = later<Actions>("actions"),
    guideBundle = later<Guide>("guide"),
    ownershipBundle = later<typeof import("./ownership")>("ownership");
  const actions = async () => (module = await actionsBundle());
  // The layouts' guide, loaded with the actions: Home needs neither.
  let guide: Guide | undefined;
  let generation = 0,
    stopped = false,
    scope = trail?.scope ?? "";
  let index = trail?.index ?? 0,
    entries: Entry[] = trail?.entries ?? [{}],
    waiting = false;
  let apps: Item[] = [{ id: "loading", label: "Checking available apps…", off: ["explore"] }];
  // The person's apps as the directory last gave them, and the app last described.
  let listed: App[] = [];
  let seen: { app: Description; selected?: Description } | undefined;
  let mounted = false;
  // A sign-out asked for and not yet answered: nothing acts meanwhile.
  let leaving = false;
  // A sign-out that failed, told on the screen shown until the person moves
  // on: to another screen, or with an action of Home's.
  let told = false;
  let token = trail?.token ?? "";
  // The session's account, which each address names, and its name, once read.
  let account = trail?.account ?? "",
    name = trail?.name;
  // An address of another of the person's accounts asks before switching.
  let asking: { account: string; target: Target } | undefined;
  if (at && !trail) {
    const s = address.screenAt(at.pathname, at.search);
    if (s && !s.target) sync("/");
    else entries = [{ target: s ? s.target : { app: "" }, opened: s?.account ?? "" }];
  }
  const priorScroll = history.scrollRestoration;
  const live = (n: number) => !stopped && n === generation;
  const around = surroundings({
    parentOf: address.parentOf,
    to: (label, t, opened) => ({
      label,
      href: t ? address.addressOf(t, account) : "/",
      // Home anew when this visit came back from a page of its own.
      open: () => leaving || (t ? enter({ ...t }, "", undefined, opened) : trail?.index ? reset() : enter(undefined, "")),
    }),
    menu: [
      { label: "Appearance", href: "/look", open: () => launchTo("/look") },
      { label: "Screens", href: "/screens", open: () => launchTo("/screens") },
      { label: "Sign out", open: () => void leave() },
    ],
  });

  // The shell of the screen of here, headed title.
  const shell = (title: string, here?: Target): Shell => around.shell(name, listed, title, here, seen, module?.destination);

  // The browser's entries of this visit carry its reference from the first.
  function mark() {
    if (token) return;
    token = crypto.randomUUID();
    history.replaceState({ visit: token, at: 0 }, "");
    history.scrollRestoration = "manual";
  }

  // A page of its own, such as Your look: Back returns to this screen.
  function launchTo(key: string) {
    const go = launch.get(key)?.open;
    if (!go || waiting || stopped || leaving) return;
    mark();
    history.pushState(null, "");
    remember({ entries, index, scope, token, account, name });
    go();
  }

  // While a sign-out is out, the page says it is busy, and each control that
  // would act says it is disabled, as it is: the screen's, the places and
  // levels of the shell, and the items of the person's menu. A drawing made
  // meanwhile, such as the screen Back opens, is held as it comes.
  const holding = new MutationObserver(() => hold(true));
  function hold(on: boolean) {
    holding.disconnect();
    if (on) host.setAttribute("aria-busy", "true");
    else host.removeAttribute("aria-busy");
    for (const c of host.querySelectorAll<HTMLElement>(on ? "main :is(a[href], button, input, select, textarea), nav a, [role=menuitem]" : "[data-held]"))
      if (!on) {
        c.removeAttribute("aria-disabled");
        delete c.dataset.held;
      } else if (c.getAttribute("aria-disabled") !== "true") {
        c.setAttribute("aria-disabled", "true");
        c.dataset.held = "";
      }
    if (on) holding.observe(host, { subtree: true, childList: true, attributeFilter: ["aria-disabled"] });
  }

  // Home's own Sign out once Home has loaded; elsewhere, and while Home
  // loads, the session is ended as from any other screen.
  function leave() {
    if (leaving || stopped) return;
    const own = mounted && home.state().step !== "loading";
    void follow(own ? home.act("signOut", {}).then(() => home.state().notice?.id) : signOut?.(), own);
  }

  // The page is held until a sign-out's outcome comes, which wins over
  // whatever was pressed, read or gone Back to meanwhile: signed out, the
  // page stops; a failure is told by Home in its own words when Home asked
  // and is shown, else on a page of its own, over which nothing that answers
  // late draws. Taken down first, this page tells nothing, and leaves the
  // page drawn in its place as it is.
  async function follow(outcome: unknown, own = false) {
    leaving = true;
    hold(true);
    try {
      const notice = await outcome;
      const text = view.contents.steps.find((s) => s.id === "problem")?.notices?.find((n) => n.id === notice)?.text;
      if (!text || stopped) return;
      told = true;
      if (!own || !mounted) render({ step: "signout", title: "Unable to sign out", lead: text }, entries[index]!, ++generation);
    } finally {
      leaving = false;
      if (!stopped) hold(false);
    }
  }

  // Home again, or with here, this address opened anew.
  function reset(resume?: Trail, here = false) {
    if (!here) sync("/");
    restart(resume, here);
  }

  // The address of the screen shown. A review keeps its form's.
  function sync(to: string) {
    if (location.pathname + location.search !== to) history.replaceState(history.state, "", to);
  }

  // A screen opened from its address has no entry before it: it gives way
  // to the screen above it, which takes that screen's address once read.
  function up(t: Target) {
    entries[0] = { target: t === asking?.target ? undefined : address.parentOf(t) };
  }

  function restore(entry: Entry, choices?: Choice[]) {
    if (entry.focus) {
      const id = choices ? String(choices.findIndex((c) => c.key === entry.focus)) : entry.focus;
      const item = Array.from(host.querySelectorAll<HTMLElement>("li[data-item]")).find(
        (node) => node.dataset.item === id,
      );
      const focus = item?.querySelector("button") ?? host.querySelector<HTMLElement>('[data-role="title"]');
      focus?.focus({ preventScroll: true });
    }
    host.scrollTop = entry.scroll ?? 0;
    window.scrollTo(0, entry.top ?? 0);
  }

  function save(key: string) {
    const here = entries[index]!;
    here.focus = key;
    here.top = window.scrollY;
    here.scroll = host.scrollTop;
  }

  // With opened, the app's answer says where the target is, as for an address.
  function enter(target: Target | undefined, key: string, review?: string, opened?: boolean) {
    if (waiting || stopped) return;
    if (!review) save(key);
    mark();
    history.pushState(
      { visit: token, at: index + 1 },
      "",
      review ? undefined : !target ? "/" : account ? address.addressOf(target, account) : undefined,
    );
    entries.splice(++index, entries.length, { target, review, opened: opened ? account : undefined });
    void read();
  }

  // Settings, automatic reminders and the Identity directory share the
  // same history. Home can finish before the directory or the drawing.
  // Only over Home, drawn, and never while a sign-out is out or its failure
  // is told: the reminder waits until the person moves on.
  function ownership() {
    if (!owner || !owner.requested || stopped || leaving || told || !mounted || index || entries[0]!.target || !scope) return;
    owner.requested = false;
    if (apps.some((a) => a.id === "identity"))
      enter({ app: "identity", ownership: true, reminder: owner.reminder }, "identity");
  }
  if (owner) owner.open = ownership;

  function back(count = 1) {
    if (waiting) return;
    if (!index) {
      // A screen opened from its address leads up to the screen above it,
      // and a page shown in Home's place, as a failed sign-out is, to Home.
      const t = entries[0]!.target;
      if (t) up(t);
      else if (mounted) return;
      else {
        drawing?.destroy();
        mountHome();
      }
      void read();
      return;
    }
    waiting = true;
    // Suppress double activation until the browser confirms the traversal.
    for (const b of host.querySelectorAll("button")) b.disabled = true;
    history.go(-count);
  }

  function pop(event: PopStateEvent) {
    if (stopped) return;
    const state = event.state;
    waiting = false;
    // Back out of this visit waits for a sign-out that is out.
    if (!token || state?.visit !== token || !Number.isInteger(state.at) || !entries[state.at]) return leaving ? undefined : reset(undefined, true);
    if (state.at < index) pilot.back();
    if (entries[state.at]?.target?.task !== entries[index]?.target?.task) pilot.leave();
    index = state.at;
    void read();
  }

  // Do not offer measurement until this visit has a verified access scope.
  function extend(s: FlowState): FlowState {
    if (s.step !== "home") return s;
    return { ...s, items: apps, off: scope ? s.off : [...(s.off ?? []), "measure"] };
  }

  function mountHome() {
    drawing = show(
      way,
      host,
      withDirectory(view),
      {
        ...home,
        state: () => extend(home.state()),
        watch: (seen) => home.watch((state) => seen(extend(state))),
        act: async (does, values, id) => {
          if (stopped || leaving || entries[index]?.target) return;
          told = false;
          if (does === "measure" && home.state().step === "home") {
            if (scope) enter({ app: "interface", measurement: true }, "measure");
            return;
          }
          if (does !== "explore") return home.act(does, values, id);
          if (home.state().step !== "home" || !id || !apps.some((a) => a.id === id)) return;
          if (id === ":retry") return read();
          if (scope) enter({ app: id }, id);
        },
      },
      { ...options, mode: view.mode, shell: shell("") },
    );
    mounted = true;
  }

  // Keep the person's safe visual options. The regions belong to this
  // particular step, never reuse Home's content or its role ordering.
  function arrangementFor(contents: View["contents"]) {
    const layout = fallbackArrangement(contents);
    const options = { ...view.arrangement.options };
    // A narrow sign-in style provides too little space for a record list.
    if (options.width === "narrow") {
      options.width = "medium";
      if (options.actions === "full") {
        options.actions = "start";
        options.collection = "rows";
      }
    }
    return { ...layout, options };
  }

  function render(page: Page, entry: Entry, mine: number, next?: string) {
    if (!live(mine)) return;
    if (page.step !== "loading") clearTimeout(slow);
    const gone = page.step === "unavailable";
    const actions: Action[] = gone ? [button("home", "Home", "primary")] : [button("back", "Back")];
    const step: Step = {
      id: page.step,
      title: page.title,
      lead: page.lead,
      facts: [],
      actions,
    };
    const { choices, matched, start, items } = page.choices
      ? module!.collection(page, step, entry, size, button, next)
      : { choices: undefined, matched: undefined, start: 0, items: undefined };
    const measuring = page.step === "measurement";
    const counts: Record<string, string> = {};
    if (page.panel) {
      for (const [id, label] of page.panel.controls)
        actions.push(button(id, label, id === "accept" ? "primary" : "secondary"));
      page.panel.facts?.forEach(([label, value], i) => {
        const id = "order" + i;
        step.facts!.push({ id, label });
        counts[id] = value;
      });
    }
    if (measuring) {
      const on = pilot.enabled();
      step.lead = on
        ? "On for this visit. Turning it off erases these totals. They also disappear after 30 minutes, on reload, sign-out or an access change."
        : "Off. Count starts, completions, cancellations, validation issues, recoveries, repeated Back and approximate duration for selected tasks. Counts stay in memory in this tab for up to 30 minutes. No form values, names or links are recorded. Nothing is sent.";
      actions.push(
        on ? button("disable", "Turn off and erase") : button("enable", "Turn on for this visit", "primary"),
      );
      const summary = pilot.summary();
      if (on && summary.length) actions.push(button("clear", "Clear counts", "quiet"));
      if (on && !summary.length) step.lead += " No measured tasks yet.";
      summary.forEach(({ label, value }, i) => {
        const id = "count" + i;
        step.facts!.push({ id, label });
        counts[id] = value;
      });
      pilot.onExpire = () => {
        if (live(mine)) render(page, entry, mine);
      };
    }
    if (page.step === "records") step.notices = data!.notices;
    if (page.step === "problem") actions.push(button("retry", "Try again", "primary"));
    if (page.launch && launch.has(page.launch))
      actions.push(button("launch", page.launchLabel ?? "Open " + page.title, "primary"));
    // A list redraws as it loads and updates, so it keeps the result.
    const message =
      page.step === "record" || page.step === "records"
        ? (entry.message ?? (kept?.mine === mine ? kept.text : undefined))
        : undefined;
    if (message) {
      step.notices = [{ id: "saved", tone: "success", text: message }, ...(step.notices ?? [])];
      kept = page.step === "records" ? { mine, text: message } : undefined;
      entry.message = undefined;
    }
    const contents = { screen: "os/apps", format: 1, steps: [step] };
    const arrangement = arrangementFor(contents);
    const roles = arrangement.regions.main!;
    if (roles.includes("collection")) {
      roles.splice(roles.indexOf("actions"), 1);
      roles.splice(roles.indexOf("collection"), 0, "actions");
    }

    const screen = { ...view, screen: contents.screen, contents, arrangement };
    const state: FlowState = {
      step: step.id,
      notice: message ? { id: "saved" } : undefined,
      held: false,
      busy: false,
      values: { filter: entry.filter ?? "" },
      facts: counts,
      items,
    };
    drawing?.destroy();
    mounted = false;
    drawing = way.mount(
      host,
      screen,
      state,
      (does, values, id) => {
        if (!live(mine) || waiting || leaving) return;
        if (does === "back") return back();
        if (gone) return reset();
        if (page.panel?.controls.some(([key]) => key === does)) return page.panel.choose(does);
        if (measuring) {
          if (does === "disable") pilot.disable();
          else if (does === "clear") pilot.clear();
          else if (does === "enable" && !pilot.enabled()) pilot.enable();
          else return;
          render(page, entry, mine);
          return;
        }
        if (does === "retry") return void read();
        if (does === "refresh") return data?.refresh(true);
        if (page.step === "records" && data?.offline) return;
        // Existing screens still own their actions. Give them a distinct
        // entry so Back can re-resolve this parent using a fresh scope.
        if (does === "launch" && page.launch) return launchTo(page.launch);
        if (does === "open" && id !== undefined) {
          const choice = choices?.[Number(id)];
          if (choice) enter(choice.target, choice.key);
          return;
        }
        if (!matched) return;
        if (does === "filter") {
          entry.filter = (values.filter ?? "").trim().slice(0, 128);
          entry.cursors = undefined;
          entry.offset = 0;
        } else if (does === "next" && start + size < matched.length) entry.offset = start + size;
        else if (does === "previous" && start) entry.offset = start - size;
        else if ((does === "next" && next) || (does === "previous" && entry.cursors?.length)) {
          if (does === "next" && next)
            (entry.cursors ??= []).push({ cursor: next, before: (entry.cursors.at(-1)?.before ?? 0) + matched.length });
          else entry.cursors?.pop();
          // Reverse traversal lands on the last slice of the previous batch.
          entry.offset = does === "previous" ? Number.MAX_SAFE_INTEGER : 0;
        } else return;
        entry.focus = undefined;
        entry.top = entry.scroll = 0;
        void read(true);
      },
      // A page that is not there, or could not be read, is in no app.
      { mode: view.mode, shell: shell(page.title, page.step === "unavailable" || page.step === "problem" ? { app: "" } : entry.target) },
    );
    if (page.step === "records")
      notify = (id) => {
        if (live(mine))
          drawing?.update({
            ...state,
            values: drawing.values?.() ?? state.values,
            notice: id ? { id } : kept?.mine === mine ? { id: "saved" } : undefined,
            off: id === "offline" ? ["refresh", "filter", "next", "previous"] : undefined,
            items: id === "offline" ? state.items?.map((row) => ({ ...row, off: ["open"] })) : state.items,
          });
      };
    options.title(step.title + " · " + view.brand.name);
    if (page.step !== "loading") restore(entry, choices);
    return choices?.map((c) => c.key) ?? [];
  }

  // Bind a checked form to the same view, browser trail and return target
  // as its originating list. Values never go into Entry or history.state.
  function editor(entry: Entry, mine: number, offer: EditorHost["offer"]): EditorHost {
    const target = entry.target!;
    const task = offer.tasks.find((t) => t.id === target.task);
    const key = task && task.id === task.operation + "." + task.intent ? offer.id + "." + task.id : "";
    return {
      api,
      visit,
      offer,
      target,
      drafts,
      review: entry.review,
      validate: formProblems,
      offline: () => data!.offline,
      invalidate: () => data!.invalidate(target.app),
      live: () => live(mine) && !waiting,
      authorized: async () => {
        const now = await directory(api);
        return now.scope === scope && now.apps.some((a) => a.id === target.app);
      },
      describe: (record) => module!.describe(checks, api, target.app, scope, record),
      // A switch asked for by an address opens that address again.
      switchTo: target === asking?.target ? asking.account : undefined,
      reset: () => reset(undefined, target === asking?.target),
      next: (key) => enter(target, "", key),
      back: () => back(),
      reload: () => {
        if (entry.review) back();
        else void read();
      },
      exit: (record, message) => {
        if (!live(mine) || waiting) return;
        if (message) pilot.finish();
        const editIndex = index - (entry.review ? 1 : 0);
        let at = editIndex - (record && !target.record ? 0 : 1);
        // A form opened from its address returns to the screen above it.
        if (at < 0) {
          at = 0;
          up(target);
        }
        // A change reached through a group of actions returns to the page it
        // started from, so Back leads on from there and not to the change.
        if (record) {
          for (let i = at; i >= 0; i--)
            if (same(entries[i]?.target, record)) {
              at = i;
              break;
            }
          entries[at] = { target: record, message };
        }
        // Forward can no longer lead to an old review or a discarded draft.
        entries.length = at + 1;
        if (index === at) void read();
        else back(index - at);
      },
      draw: (step, values, facts, act, leave) => {
        const kind = step.id === "details" ? "record" : step.id === "edit" ? "form" : "";
        const explained =
          kind &&
          guide!.explainStep(
            kind,
            step,
            facts,
            offer,
            target,
            visit.layouts,
            () => enter({ ...target, explain: true }, "explain"),
            () => void read(),
          );
        if (explained) ({ step, values: facts } = explained);
        clearTimeout(slow);
        if (step.id === "edit" || step.id === "review") pilot.begin(key);
        if (step.id === "review") pilot.ready();
        if (step.id === "problem" || step.id === "recovery" || step.id === "conflict") pilot.problem();
        if (step.id === "saved") pilot.finish();
        const contents = { screen: "os/apps", format: 1, steps: [step] };
        const arrangement = arrangementFor(contents);
        drawing?.destroy();
        const state = { step: step.id, busy: step.id === "saving", held: false, values, facts };
        const current = way.mount(
          host,
          { ...view, screen: contents.screen, contents, arrangement },
          state,
          (id, values) => {
            if (live(mine) && !waiting && !leaving && drawing === current) {
              if (explained && explained.choose(id)) return;
              if (id === "cancel") pilot.cancel();
              act(id, values);
            }
          },
          { mode: view.mode, shell: shell(step.title, target) },
        );
        drawing = current;
        capture = leave ? () => leave(current.values?.() ?? values) : undefined;
        options.title(step.title + " · " + view.brand.name);
        restore({});
        return {
          ...current,
          fieldErrors(issues: ReadonlyMap<string, string>) {
            if (!live(mine) || drawing !== current) return;
            if (issues.size && pilot.enabled()) {
              const fields = current.values?.() ?? {};
              pilot.invalid(step.fields?.some((f) => f.required && issues.has(f.id) && !fields[f.id]?.trim()) ?? false);
            }
            current.fieldErrors?.(issues);
          },
        };
      },
    };
  }

  async function read(local = false) {
    clearTimeout(slow);
    destinationRead.abort();
    destinationRead = new AbortController();
    const { signal } = destinationRead;
    data?.leave(local);
    notify = undefined;
    capture?.();
    capture = undefined;
    const mine = ++generation;
    told = false;
    const entry = entries[index]!;
    const target = entry.target;
    const opened = entry.opened !== undefined;
    // Once this visit has written an address, Home has its own again.
    const known = account;
    pilot.onExpire = undefined;
    if (!target?.task) pilot.leave();
    if (!target?.ownership) drafts.delete("identity/ownership");
    const problem: Page = {
      step: "problem",
      title: "Unable to open this page",
      lead: "Check your connection or go back to see what is available now.",
    };
    // What an address names and the person cannot open, as if it were not there.
    const gone = () =>
      void render(
        {
          step: "unavailable",
          title: "This page is not available",
          lead: "It may have been removed, or you may not have access to it. Go Home to see what you can open.",
        },
        entry,
        mine,
      );
    const refuse = () => (opened ? gone() : reset());
    if (!target) {
      if (trail?.index) return reset({ token, entries, index: 0, scope, account, name });
      if (known) sync("/");
      try {
        // Each address names the session's account: read it with the apps.
        const [answer, who] = await Promise.all([
          directory(api, signal),
          account || address.accountsOf(api, signal).catch(() => undefined),
        ]);
        if (!live(mine)) return;
        if (typeof who === "object") ({ session: account, name } = who);
        if (scope && answer.scope !== scope) return reset();
        scope = answer.scope;
        visit.bind(scope);
        apps = (listed = answer.apps).map(around.item);
      } catch {
        if (!live(mine)) return;
        scope = "";
        visit.reset();
        listed = [];
        apps = [{ id: ":retry", label: "Apps could not load", says: { explore: "Try again" } }];
      }
      if (!mounted) {
        drawing?.destroy();
        mountHome();
      } else {
        drawing!.surround?.(shell(""));
        if (home.state().step === "home") drawing!.update(extend(home.state()));
      }
      if (token) restore(entry);
      ownership();
      return;
    }
    // Remove the previous drawing before awaiting authorization. A slow
    // answer must not repaint after Back, a newer selection or sign-out.
    drawing?.destroy();
    drawing = undefined;
    mounted = false;
    slow = window.setTimeout(() => render({ step: "loading", title: "Loading" }, entry, mine), 180);
    try {
      if (opened && !scope) {
        // Check the address again: the person's access and account now.
        const [now, mineNow] = await Promise.all([directory(api, signal), address.accountsOf(api, signal)]);
        if (!live(mine)) return;
        scope = now.scope;
        visit.bind(scope);
        apps = (listed = now.apps).map(around.item);
        ({ session: account, name } = mineNow);
        if (account !== entry.opened) {
          if (!mineNow.ids.includes(entry.opened!)) return gone();
          asking = { account: entry.opened!, target: { app: "identity", task: "accounts.switch" } };
          entry.target = asking.target;
          return void read();
        }
      }
      account ||= await address.accountsOf(api, signal).then(
        (a) => ((name = a.name), a.session),
        () => "",
      );
      if (!live(mine)) return;
      if (account && target !== asking?.target) sync(address.addressOf(target, account));
      if (target.measurement) {
        const current = await directory(api, signal);
        if (!live(mine)) return;
        if (current.scope !== scope) return refuse();
        render({ step: "measurement", title: "Usage measurement" }, entry, mine);
        return;
      }
      const [
        { describe, destination, addLaunch, listProblem, observeRecords, preserve, DataManager, edit, located, recordName },
        { arrange, compare, explainFields, explainRows },
      ] = await Promise.all([module ?? actions(), guide ?? guideBundle().then((g) => (guide = g))]);
      if (!live(mine)) return;
      data ??= new DataManager(scope);
      const app = await describe(checks, api, target.app, scope, undefined, signal);
      if (!live(mine)) return;
      if (!app) return refuse();
      seen = { app };
      if (opened) {
        // An address names a kind or page, and a record by its kind: its
        // target, made only for this entry, takes the list the kind is drawn
        // from. The switch asked for takes the page it is on.
        const found = located(app, target);
        if (!found) return refuse();
        Object.assign(target, found);
      }
      const selected = target.record
        ? await describe(checks, api, target.app, scope, target.record, signal)
        : undefined;
      if (!live(mine)) return;
      if (target.record && !selected) return refuse();
      seen.selected = selected;
      // A record opened from its address is named by its kind's read.
      if (target.record && target.recordLabel === undefined) {
        target.recordLabel = await recordName(api, selected!, target, signal).catch(() => undefined);
        if (!live(mine)) return;
      }
      if (target.explain) {
        const { explain, ...base } = target;
        // An address explains only what it would open: a kind's reviewed list,
        // or a task of its kind or page or of the record itself, whose fields
        // are offered.
        if (
          (opened && base.task && destination(app, base, selected)?.step != "task") ||
          !explainFields({
            api,
            d: selected ?? app,
            target: base,
            signal,
            saved: visit.layouts,
            draw: (screen) => {
              if (live(mine) && !waiting) render(screen, entry, mine);
            },
            back: () => {
              if (live(mine)) back();
            },
            reread: () => describe(checks, api, app.id, scope, target.record, signal),
            reset: () => {
              if (live(mine)) refuse();
            },
          })
        )
          return opened ? gone() : back();
        return;
      }
      if (target.ownership && app.id === "identity") {
        if (!owner || !app.ownerRevision) return refuse();
        const { ownerSettings } = await ownershipBundle();
        if (!live(mine)) return;
        const host = editor(entry, mine, app);
        return await ownerSettings(host, owner, signal, index > 1 || opened, (home, reminder) => {
          if (!live(mine) || waiting) return;
          if (home) return reset();
          let root = index;
          while (root && entries[root]!.review) root--;
          entries[root]!.target!.reminder = reminder;
          entries.length = root + 1;
          if (root === index) void read();
          else back(index - root);
        });
      }
      const page = destination(app, target, selected);
      if (page?.step === "records") {
        let keys: string[] | undefined;
        observeRecords(api, data, app, target, entry, size, !local, {
          describe: (signal) => describe(checks, api, target.app, scope, undefined, signal),
          denied: () => {
            if (live(mine)) refuse();
          },
          status: (id) => notify?.(id),
          failed: (reason) => {
            if (reason === "denied") drafts.clear();
            render(listProblem(problem, reason), entry, mine);
          },
          show(choices, next, checked) {
            if (!live(mine) || waiting) return;
            if (next && entry.cursors?.some((c) => c.cursor === next)) throw Error();
            // The kind's other tasks as the offer that read these rows has them.
            const shown = destination(checked, target);
            if (shown?.step !== "records") return refuse();
            shown.choices = choices;
            explainRows(
              shown,
              checked,
              target,
              visit.layouts,
              () => enter({ ...target, explain: true }, "explain"),
              () => void read(true),
            );
            const draw = () => (keys = render(shown, entry, mine, next) ?? []);
            if (keys) preserve(host, keys, draw);
            else draw();
          },
        });
      } else {
        if (opened && (!page || (page.step === "record" && !page.choices))) return refuse();
        if (page?.step === "app") {
          const available = await addLaunch(page, app, apps, launch, (id) =>
            describe(checks, api, id, scope, undefined, signal),
          );
          if (!live(mine)) return;
          if (!available) return refuse();
        }
        // A grant may have changed while the earlier response was in flight.
        const now = await directory(api, signal);
        if (!live(mine)) return;
        if (now.scope !== scope || !now.apps.some((a) => a.id === app.id)) return refuse();
        if (page?.launch && !now.apps.some((a) => a.id === page.launch)) page.launch = undefined;
        if (page?.step === "app") {
          const original = page.choices;
          const offer = arrange(page, app, visit.layouts, {
            compare: () => enter({ app: app.id, compare: true }, "compare"),
            restore: () => {
              entry.offset = 0;
              void read();
            },
          });
          if (target.compare) {
            if (!offer || !original) return opened ? gone() : back();
            return compare(
              api,
              app,
              original,
              page,
              offer,
              signal,
              (screen) => {
                if (live(mine) && !waiting) render(screen, entry, mine);
              },
              () => {
                if (live(mine)) back();
              },
              async () => {
                const current = await describe(checks, api, app.id, scope, undefined, signal);
                if (!live(mine) || waiting) return false;
                if (
                  !current ||
                  current.revision !== app.revision ||
                  JSON.stringify(current.guide) !== JSON.stringify(offer)
                ) {
                  reset();
                  return false;
                }
                return true;
              },
              visit.layouts,
            );
          }
        }
        if (page && target.task && (await edit(editor(entry, mine, selected ?? app), page, signal))) return;
        render(page ?? problem, entry, mine);
      }
    } catch {
      if (live(mine)) render(problem, entry, mine);
    }
  }

  // A sign-out asked on the screen this one is drawn in place of, and not
  // told yet, holds this page from its first drawing and is told here.
  const out = following?.();
  if (out) void follow(out);
  if (token) history.scrollRestoration = "manual";
  window.addEventListener("popstate", pop);
  if (index) {
    // Refresh available launch destinations before returning from a
    // separate screen. Never rely on a saved permission or old label.
    const mine = ++generation;
    void directory(api, destinationRead.signal)
      .then((now) => {
        if (!live(mine)) return;
        if (now.scope !== scope) return reset();
        apps = (listed = now.apps).map(around.item);
        void read();
      })
      .catch(() => {
        if (live(mine)) reset();
      });
  } else {
    if (!entries[0]!.target) mountHome();
    void read();
  }
  return {
    update: (s) => drawing?.update(s),
    held: () => leaving || told,
    destroy() {
      stopped = true;
      hold(false);
      pilot.onExpire = undefined;
      pilot.leave();
      capture = undefined;
      clearTimeout(slow);
      destinationRead.abort();
      data?.close();
      drafts.clear();
      window.removeEventListener("popstate", pop);
      if (token) history.scrollRestoration = priorScroll;
      entries = [];
      apps = [];
      drawing?.destroy();
    },
  };
}
