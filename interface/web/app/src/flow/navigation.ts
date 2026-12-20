// Browser entries carry only an opaque, per-visit reference. Targets,
// filters, cursors and return positions live only in this signed-in visit.
import type { WayToDraw, Drawing } from "../draw/way";
import type { ApiPort } from "../ports";
import type { FlowState, Item } from "../state";
import { fallbackArrangement, type Action, type Step, type View } from "../view";
import { show, type Flow } from "./flow";
import { describe, directory, type Choice, type Page, type Target } from "./destinations";

import { formProblems } from "./forms";
import type { OwnerPort } from "./owner-settings";
import type { Draft, EditorHost } from "./editor";

type Actions = typeof import("./actions");
export type LoadActions = (address: string) => Promise<Actions>;
const load: LoadActions = (address) => import(address);

interface Entry {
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
}

const button = (id: string, label: string, weight: Action["weight"] = "secondary"): Action => ({
  id,
  label,
  weight,
  does: id,
});
const size = 8;

// The directory is a live extension to the saved Home arrangement. Preserve
// saved version IDs and put it beside Home's actions in any supported frame.
function withDirectory(view: View): View {
  const contents = {
    ...view.contents,
    steps: view.contents.steps.map((step) =>
      step.id === "home"
        ? {
            ...step,
            collection: {
              id: "apps",
              label: "Your apps",
              heading: true,
              empty: "No apps available.",
              actions: [button("explore", "Explore")],
            },
          }
        : step,
    ),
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

export function homeNavigation(
  way: WayToDraw,
  host: HTMLElement,
  view: View,
  home: Flow,
  api: ApiPort,
  options: { title: (s: string) => void; keepFocus: boolean },
  reset: (resume?: Trail) => void,
  launch: ReadonlyMap<string, { inventory: string; open: () => void }>,
  remember: (trail: Trail) => void,
  trail?: Trail,
  loadActions: LoadActions = load,
  owner?: OwnerPort,
): Drawing {
  let drawing: Drawing | undefined;
  let capture: (() => void) | undefined;
  const drafts = new Map<string, Draft>();
  let module: Actions | undefined;
  let data: import("./data").DataManager | undefined;
  let notify: ((id?: string) => void) | undefined;
  let slow: number | undefined;
  let destinationRead = new AbortController();
  let attempts = 0;
  async function actions() {
    const url = attempts ? "/actions.js?retry=" + attempts : "/actions.js";
    let timer = 0;
    try {
      const deadline = new Promise<never>((_, reject) => {
        timer = window.setTimeout(reject, 10000);
      });
      module = await Promise.race([loadActions(url), deadline]);
      return module;
    } catch (e) {
      attempts++;
      throw e;
    } finally {
      clearTimeout(timer);
    }
  }
  let generation = 0,
    stopped = false,
    scope = trail?.scope ?? "";
  let index = trail?.index ?? 0,
    entries: Entry[] = trail?.entries ?? [{}],
    waiting = false;
  let apps: Item[] = [{ id: "loading", label: "Checking available apps…", off: ["explore"] }];
  let mounted = false;
  let token = trail?.token ?? "";
  const priorScroll = history.scrollRestoration;
  const live = (n: number) => !stopped && n === generation;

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

  function enter(target: Target, key: string, review?: string) {
    if (waiting || stopped) return;
    if (!review) save(key);
    if (!token) {
      token = crypto.randomUUID();
      history.replaceState({ visit: token, at: 0 }, "");
      history.scrollRestoration = "manual";
      window.addEventListener("popstate", pop);
    }
    history.pushState({ visit: token, at: index + 1 }, "");
    entries.splice(++index, entries.length, { target, review });
    void read();
  }

  // Settings, automatic reminders and the Identity directory share the
  // same history. Home can finish before the directory or the drawing.
  function ownership() {
    if (!owner || !owner.requested || stopped || index || !scope) return;
    owner.requested = false;
    if (apps.some((a) => a.id === "identity"))
      enter({ app: "identity", ownership: true, reminder: owner.reminder }, "identity");
  }
  if (owner) owner.open = ownership;

  function back(count = 1) {
    if (waiting || !index) return;
    waiting = true;
    // Suppress double activation until the browser confirms the traversal.
    for (const b of host.querySelectorAll("button")) b.disabled = true;
    history.go(-count);
  }

  function pop(event: PopStateEvent) {
    if (stopped) return;
    const state = event.state;
    waiting = false;
    if (state?.visit !== token || !Number.isInteger(state.at) || !entries[state.at]) return reset();
    index = state.at;
    void read();
  }

  function mountHome() {
    const extend = (s: FlowState): FlowState => (s.step === "home" ? { ...s, items: apps } : s);
    drawing = show(
      way,
      host,
      withDirectory(view),
      {
        ...home,
        state: () => extend(home.state()),
        watch: (seen) => home.watch((state) => seen(extend(state))),
        act: async (does, values, id) => {
          if (stopped || index) return;
          if (does !== "explore") return home.act(does, values, id);
          if (home.state().step !== "home" || !id || !apps.some((a) => a.id === id)) return;
          if (id === ":retry") return read();
          if (scope) enter({ app: id }, id);
        },
      },
      { ...options, mode: view.mode },
    );
    mounted = true;
  }

  function render(page: Page, entry: Entry, mine: number, next?: string) {
    if (!live(mine)) return;
    if (page.step !== "loading") clearTimeout(slow);
    const list = page.choices;
    const query = entry.filter?.trim().toLocaleLowerCase();
    const matched = list?.filter((c) => !query || c.label.toLocaleLowerCase().includes(query));
    const start = Math.min(entry.offset ?? 0, Math.max(0, Math.floor(((matched?.length ?? 0) - 1) / size) * size));
    if (page.step === "records") entry.offset = start;
    const choices = matched?.slice(start, start + size);
    const actions: Action[] = [button("back", "Back")];
    const step: Step = {
      id: page.step,
      title: page.title,
      lead: page.lead,
      facts: [{ id: "path", label: "Location" }],
      actions,
    };
    if (choices && matched) {
      const before = entry.cursors?.at(-1)?.before ?? 0;
      const paged = matched.length > size || !!next || !!entry.cursors?.length;
      const range =
        paged && choices.length
          ? " · " +
            (before + start + 1) +
            "–" +
            (before + start + choices.length) +
            (next ? "" : " of " + (before + matched.length))
          : "";
      step.collection = {
        id: "options",
        label: (page.step === "records" ? "Records" : "Options") + range,
        heading: paged,
        empty: query ? "No matching items. Clear the filter to see everything." : "Nothing available here.",
        actions: [button("open", "Open")],
      };
      if (page.step === "records" || (list?.length ?? 0) > size || query) {
        step.fields = [{ id: "filter", kind: "text", label: "Filter this list", required: false }];
        step.submit = "filter";
        actions.push(button("filter", "Filter", "primary"));
      }
      if (start || entry.cursors?.length) actions.push(button("previous", "Previous"));
      if (start + size < matched.length || next) actions.push(button("next", "Next"));
    }
    if (page.step === "records") {
      step.notices = data!.notices;
      actions.push(button("refresh", "Refresh"));
    }
    if (page.step === "problem") actions.push(button("retry", "Try again", "primary"));
    if (page.launch && launch.has(page.launch))
      actions.push(button("launch", page.launchLabel ?? "Open " + page.title, "primary"));
    const message = page.step === "record" ? entry.message : undefined;
    if (message) {
      step.notices = [{ id: "saved", tone: "success", text: message }];
      entry.message = undefined;
    }
    const contents = { screen: "os/apps", format: 1, steps: [step] };
    const arrangement = fallbackArrangement(contents);
    arrangement.options.width = "medium";
    arrangement.options.actions = "start";
    const roles = arrangement.regions.main!;
    if (roles.includes("collection")) {
      roles.splice(roles.indexOf("actions"), 1);
      roles.splice(roles.indexOf("collection"), 0, "actions");
    }
    arrangement.options.collection = "rows";
    const screen = { ...view, screen: contents.screen, contents, arrangement };
    const state: FlowState = {
      step: step.id,
      notice: message ? { id: "saved" } : undefined,
      held: false,
      busy: false,
      values: { filter: entry.filter ?? "" },
      facts: { path: page.path },
      items: choices?.map((c, i) => ({
        id: String(i),
        label: c.label,
        note: c.note,
        marks: c.mark ? [c.mark] : undefined,
        says: {
          open: c.editor
            ? "Open form"
            : c.target.task
              ? "Details"
              : c.target.list && !c.target.record
                ? "Browse"
                : "Open",
        },
      })),
    };
    drawing?.destroy();
    mounted = false;
    drawing = way.mount(
      host,
      screen,
      state,
      (does, values, id) => {
        if (!live(mine) || waiting) return;
        if (does === "back") return back();
        if (does === "retry") return void read();
        if (does === "refresh") return data?.refresh(true);
        if (page.step === "records" && data?.offline) return;
        if (does === "launch" && page.launch) {
          const go = launch.get(page.launch)?.open;
          if (!go) return;
          // Existing screens still own their actions. Give them a distinct
          // entry so Back can re-resolve this parent using a fresh scope.
          history.pushState(null, "");
          remember({ entries, index, scope, token });
          go();
          return;
        }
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
      { mode: view.mode },
    );
    if (page.step === "records")
      notify = (id) => {
        if (live(mine))
          drawing?.update({
            ...state,
            values: drawing.values?.() ?? state.values,
            notice: id ? { id } : undefined,
            off: id === "offline" ? ["refresh", "filter", "next", "previous"] : undefined,
            items: id === "offline" ? state.items?.map((row) => ({ ...row, off: ["open"] })) : state.items,
          });
      };
    options.title((page.step === "record" ? "Selected record" : step.title) + " · " + view.brand.name);
    if (page.step !== "loading") restore(entry, choices);
    return choices?.map((c) => c.key) ?? [];
  }

  // Bind a checked form to the same view, browser trail and return target
  // as its originating list. Values never go into Entry or history.state.
  function editor(entry: Entry, mine: number, offer: EditorHost["offer"]): EditorHost {
    const target = entry.target!;
    return {
      api,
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
      describe: (record) => describe(api, target.app, scope, record),
      reset: () => reset(),
      next: (key) => enter(target, "", key),
      back: () => back(),
      reload: () => {
        if (entry.review) back();
        else void read();
      },
      exit: (record, message) => {
        if (!live(mine) || waiting) return;
        const editIndex = index - (entry.review ? 1 : 0);
        const at = editIndex - (record && !target.record ? 0 : 1);
        if (record) entries[at] = { target: record, message };
        // Forward can no longer lead to an old review or a discarded draft.
        entries.length = at + 1;
        if (index === at) void read();
        else back(index - at);
      },
      draw: (step, values, facts, act, leave) => {
        clearTimeout(slow);
        const contents = { screen: "os/apps", format: 1, steps: [step] };
        const arrangement = fallbackArrangement(contents);
        arrangement.options.width = "medium";
        arrangement.options.actions = "start";
        drawing?.destroy();
        const state = { step: step.id, busy: step.id === "saving", held: false, values, facts };
        const current = way.mount(
          host,
          { ...view, screen: contents.screen, contents, arrangement },
          state,
          (id, values) => {
            if (live(mine) && !waiting && drawing === current) act(id, values);
          },
          { mode: view.mode },
        );
        drawing = current;
        capture = leave ? () => leave(current.values?.() ?? values) : undefined;
        options.title(step.title + " · " + view.brand.name);
        restore({});
        return current;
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
    const entry = entries[index]!;
    const target = entry.target;
    if (!target?.ownership) drafts.delete("identity/ownership");
    const problem: Page = {
      step: "problem",
      title: "Unable to open this page",
      path: "Home / Apps",
      lead: "Check your connection or go back to see what is available now.",
    };
    if (!target) {
      if (trail?.index) return reset({ token, entries, index: 0, scope });
      try {
        const answer = await directory(api, signal);
        if (!live(mine)) return;
        if (scope && answer.scope !== scope) return reset();
        scope = answer.scope;
        apps = answer.apps.map((a) => ({ id: a.id, label: a.name, note: a.purpose }));
      } catch {
        if (!live(mine)) return;
        apps = [{ id: ":retry", label: "Apps could not load", says: { explore: "Try again" } }];
      }
      if (!mounted) {
        drawing?.destroy();
        mountHome();
      } else if (home.state().step === "home") drawing!.update({ ...home.state(), items: apps });
      if (token) restore(entry);
      ownership();
      return;
    }
    // Remove the previous drawing before awaiting authorization. A slow
    // answer must not repaint after Back, a newer selection or sign-out.
    drawing?.destroy();
    drawing = undefined;
    mounted = false;
    slow = window.setTimeout(
      () => render({ step: "loading", title: "Loading", path: "Home / Apps" }, entry, mine),
      180,
    );
    try {
      const { destination, observeRecords, preserve, DataManager, edit, ownerSettings } = module ?? (await actions());
      if (!live(mine)) return;
      data ??= new DataManager(scope);
      const app = await describe(api, target.app, scope, undefined, signal);
      if (!live(mine)) return;
      if (!app) return reset();
      const selected = target.record ? await describe(api, target.app, scope, target.record, signal) : undefined;
      if (!live(mine)) return;
      if (target.record && !selected) return reset();
      if (target.ownership && app.id === "identity") {
        if (!owner || !app.ownerRevision) return reset();
        const host = editor(entry, mine, app);
        return await ownerSettings(host, owner, signal, index > 1, (home, reminder) => {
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
      if (target.list && !target.record) {
        let keys: string[] | undefined;
        observeRecords(api, data, app, target, entry, size, !local, {
          describe: (signal) => describe(api, target.app, scope, undefined, signal),
          denied: () => {
            if (live(mine)) reset();
          },
          status: (id) => notify?.(id),
          failed: (reason) => {
            if (reason === "denied") {
              drafts.clear();
              render(
                {
                  step: "forbidden",
                  title: "Access has changed",
                  path: problem.path,
                  lead: "This list is no longer available to you. Go back to see what you can open.",
                },
                entry,
                mine,
              );
            } else
              render(
                reason
                  ? {
                      ...problem,
                      title: reason === "offline" ? "You’re offline" : "Unable to refresh this list",
                      lead: "This list will retry automatically when the connection is available.",
                    }
                  : problem,
                entry,
                mine,
              );
          },
          show(choices, next) {
            if (!live(mine) || waiting) return;
            if (next && entry.cursors?.some((c) => c.cursor === next)) throw Error();
            const draw = () =>
              (keys =
                render(
                  {
                    step: "records",
                    title: "Select " + (/^[aeiou]/i.test(target.subject!) ? "an " : "a ") + target.subject,
                    path: "Home / " + app.name,
                    choices,
                  },
                  entry,
                  mine,
                  next,
                ) ?? []);
            if (keys) preserve(host, keys, draw);
            else draw();
          },
        });
      } else {
        const page = destination(app, target, selected);
        if (page?.step === "app") {
          const needsSite = app.id === "wholesale" || app.id === "commerce";
          const id = needsSite ? "deployables" : app.id;
          const route = launch.get(id);
          if (route && apps.some((a) => a.id === id)) {
            const source = needsSite ? await describe(api, id, scope, undefined, signal) : app;
            if (!live(mine)) return;
            if (!source) return reset();
            if (
              source.tasks.some(
                (t) => t.operation === route.inventory && t.intent === "list" && t.channel === "builtin",
              )
            ) {
              page.launch = id;
              if (needsSite) {
                page.launchLabel = "Choose website";
                page.lead = app.purpose + " Choose a website to see the options you can use.";
              }
            }
          }
        }
        // A grant may have changed while the earlier response was in flight.
        const now = await directory(api, signal);
        if (!live(mine)) return;
        if (now.scope !== scope || !now.apps.some((a) => a.id === app.id)) return reset();
        if (page?.launch && !now.apps.some((a) => a.id === page.launch)) page.launch = undefined;
        if (page?.step === "task" && (await edit(editor(entry, mine, selected ?? app)))) return;
        render(page ?? problem, entry, mine);
      }
    } catch {
      if (live(mine)) render(problem, entry, mine);
    }
  }

  if (token) {
    history.scrollRestoration = "manual";
    window.addEventListener("popstate", pop);
  }
  if (index) {
    // Refresh available launch destinations before returning from a
    // separate screen. Never rely on a saved permission or old label.
    const mine = ++generation;
    void directory(api, destinationRead.signal)
      .then((now) => {
        if (!live(mine)) return;
        if (now.scope !== scope) return reset();
        apps = now.apps.map((a) => ({ id: a.id, label: a.name, note: a.purpose }));
        void read();
      })
      .catch(() => {
        if (live(mine)) reset();
      });
  } else {
    mountHome();
    void read();
  }
  return {
    update: (s) => drawing?.update(s),
    destroy() {
      stopped = true;
      capture = undefined;
      clearTimeout(slow);
      destinationRead.abort();
      data?.close();
      drafts.clear();
      if (token) {
        window.removeEventListener("popstate", pop);
        history.scrollRestoration = priorScroll;
      }
      entries = [];
      apps = [];
      drawing?.destroy();
    },
  };
}
