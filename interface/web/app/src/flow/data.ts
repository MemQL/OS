// One manager per signed-in visit. Only allow reviewed, projected choices
// here. Discovery, record checks, private fields and writes bypass this path.
import type { Choice } from "./destinations";
import type { ApiPort } from "../ports";
import type { Notice } from "../view";

export interface Selection {
  app: string;
  operation: string;
  channel: string;
  revision: string;
  projection: string;
  args: Record<string, string>;
}
type Page = { choices: Choice[]; next?: string };
type Entry = {
  app: string;
  controller: AbortController;
  result: Promise<Page>;
  expires?: number;
};
type Observer = {
  app: string;
  operation?: string;
  page?: string;
  api: ApiPort;
  load(fresh: boolean, signal: AbortSignal): Promise<void>;
  status(id?: string): void;
};
const interrupted = () => new DOMException("Obsolete read", "AbortError");

export class DataManager {
  private entries = new Map<string, Entry>();
  private closed = false;
  private observer?: Observer;
  private run?: AbortController;
  private timer?: number;
  private failures = 0;
  private cursor = "";
  offline = navigator.onLine === false;
  readonly notices: Notice[] = [
    {
      id: "offline",
      tone: "problem",
      text: "You’re offline. This list may be out of date. It will refresh when you reconnect.",
    },
    {
      id: "stale",
      tone: "problem",
      text: "Updates interrupted. This list may be out of date. Retrying automatically.",
    },
    { id: "refreshing", tone: "info", text: "Refreshing this list…" },
    { id: "updated", tone: "success", text: "List refreshed." },
  ];

  constructor(
    private scope: string,
    private now = Date.now,
  ) {
    window.addEventListener("offline", this.connectivity);
    window.addEventListener("online", this.connectivity);
    document.addEventListener("visibilitychange", this.visibility);
  }

  async read(q: Selection, load: (signal: AbortSignal) => Promise<Page>, fresh = false): Promise<Page> {
    if (this.closed || this.offline) throw interrupted();
    const key = JSON.stringify([
      this.scope,
      q.app,
      q.operation,
      q.channel,
      q.revision,
      q.projection,
      Object.keys(q.args)
        .sort()
        .map((k) => [k, q.args[k]]),
    ]);
    const old = this.entries.get(key);
    if (!fresh && old && (old.expires === undefined || this.now() < old.expires)) return old.result;
    if (old) this.remove(key, old);
    while (this.entries.size >= 16) {
      const [first, entry] = this.entries.entries().next().value!;
      this.remove(first, entry);
    }
    const controller = new AbortController();
    const entry: Entry = {
      app: q.app,
      controller,
      result: Promise.resolve().then(async () => {
        if (controller.signal.aborted) throw interrupted();
        const page = await load(controller.signal);
        if (controller.signal.aborted) throw interrupted();
        entry.expires = this.now() + 15000;
        return page;
      }),
    };
    this.entries.set(key, entry);
    try {
      return await entry.result;
    } catch (error) {
      if (this.entries.get(key) === entry) this.entries.delete(key);
      throw error;
    }
  }
  private remove(key: string, entry: Entry) {
    this.entries.delete(key);
    entry.controller.abort();
  }
  private discard(pendingOnly: boolean, app?: string) {
    for (const [key, entry] of this.entries) {
      if ((!pendingOnly || entry.expires === undefined) && (!app || entry.app === app)) this.remove(key, entry);
    }
  }
  invalidate(app: string) {
    this.discard(false, app);
    // A late save may finish after Back has already reopened the list.
    if (this.observer?.app === app) this.refresh();
  }
  private stop() {
    clearTimeout(this.timer);
    this.run?.abort();
    this.discard(true);
  }
  leave(keepCursor = false) {
    this.stop();
    this.observer = undefined;
    this.failures = 0;
    if (!keepCursor) this.cursor = "";
  }
  close() {
    this.closed = true;
    this.leave();
    this.discard(false);
    window.removeEventListener("offline", this.connectivity);
    window.removeEventListener("online", this.connectivity);
    document.removeEventListener("visibilitychange", this.visibility);
  }
  private connectivity = (event: Event) => {
    this.offline = event.type === "offline";
    this.stop();
    this.discard(false);
    if (this.offline) this.observer?.status("offline");
    else this.refresh();
  };
  private visibility = () => {
    if (document.hidden) this.stop();
    else this.refresh();
  };

  observe(observer: Observer, fresh: boolean) {
    this.observer = observer;
    this.start(fresh, false);
  }
  refresh(manual = false) {
    this.start(true, manual);
  }
  private start(fresh: boolean, manual: boolean) {
    this.stop();
    const view = this.observer;
    if (!view || this.closed) return;
    if (this.offline) {
      view.status("offline");
      return;
    }
    if (document.hidden) return;
    const controller = (this.run = new AbortController());
    const signal = controller.signal;
    const schedule = (delay: number, load: boolean) => {
      if (!signal.aborted) this.timer = window.setTimeout(() => void tick(load, false), delay);
    };
    const changes = async (after: string) => {
      const result = await view.api.changes!(view.operation!, this.scope, after, signal, view.page);
      const row = result.kind === "rows" && result.rows.length === 1 ? result.rows[0] : undefined;
      if (row?.scope !== this.scope || typeof row.revision !== "string" || !/^[a-f0-9]{64}$/.test(row.revision))
        throw Error();
      return row.revision;
    };
    const tick = async (load: boolean, initial: boolean) => {
      let slow: number | undefined;
      const feed = !!(view.api.changes && view.operation);
      let interrupted = false;
      try {
        if (manual && initial)
          slow = window.setTimeout(() => {
            if (!signal.aborted) view.status("refreshing");
          }, 180);
        if (feed) {
          // Take a baseline before reading the list. A later write during
          // that read is visible to the first wait, with no subscription gap.
          try {
            const next = await changes(initial || load ? "" : this.cursor);
            if (signal.aborted) return;
            if (next !== this.cursor && this.cursor) load = true;
            this.cursor = next;
          } catch {
            if (signal.aborted) return;
            // Failure or denial must recheck access through the normal
            // read path, even on installations without a working feed.
            interrupted = load = true;
          }
        }
        if (initial || load) {
          await view.load(load, signal);
          if (signal.aborted) return;
        }
        if (interrupted) throw Error();
        this.failures = 0;
        if (initial || load) view.status(manual && initial ? "updated" : undefined);
        schedule(feed ? 250 : 30000, !feed);
      } catch {
        if (signal.aborted) return;
        this.discard(false, view.app);
        view.status("stale");
        schedule(Math.min(30000, 1000 * 2 ** Math.min(this.failures++, 5)), true);
      } finally {
        clearTimeout(slow);
      }
    };
    void tick(fresh, true);
  }
}
